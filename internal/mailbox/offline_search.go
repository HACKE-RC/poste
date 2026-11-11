package mailbox

import (
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode"
)

const LocalCacheNotice = "Local cached mail only · uncached messages and bodies are not searched"

type localTerm struct {
	field, text string
	date        time.Time
	negate      bool
}

func localTerms(query string) ([]localTerm, error) {
	tokens, err := localTokens(query)
	if err != nil {
		return nil, err
	}
	var terms []localTerm
	for _, token := range tokens {
		term, err := parseLocalTerm(token)
		if err != nil {
			return nil, err
		}
		terms = append(terms, term)
	}
	return terms, nil
}

func localTokens(query string) ([]string, error) {
	var tokens []string
	var word strings.Builder
	quoted, escaped := false, false
	for _, r := range query {
		if escaped {
			word.WriteRune(r)
			escaped = false
			continue
		}
		if r == '\\' && quoted {
			escaped = true
			continue
		}
		if r == '"' {
			quoted = !quoted
			continue
		}
		if !quoted && strings.ContainsRune("(){}", r) {
			return nil, fmt.Errorf("local search does not support grouping; use text, from:, to:, subject:, is:unread, is:starred, before:, after:, or date:")
		}
		if !quoted && unicode.IsSpace(r) {
			if word.Len() > 0 {
				tokens = append(tokens, word.String())
				word.Reset()
			}
			continue
		}
		word.WriteRune(r)
	}
	if quoted || escaped {
		return nil, fmt.Errorf("local search has an unfinished quoted phrase")
	}
	if word.Len() > 0 {
		tokens = append(tokens, word.String())
	}
	return tokens, nil
}

func parseLocalTerm(token string) (localTerm, error) {
	term := localTerm{}
	if strings.HasPrefix(token, "-") {
		term.negate = true
		token = token[1:]
	}
	if token == "OR" || token == "AND" || token == "NOT" {
		return term, fmt.Errorf("local search does not support %s; space-separated terms are combined with AND", token)
	}
	term.field, term.text, _ = strings.Cut(token, ":")
	if !strings.Contains(token, ":") {
		term.field, term.text = "text", token
	}
	term.field, term.text = strings.ToLower(term.field), strings.ToLower(term.text)
	if term.text == "" {
		return term, fmt.Errorf("local search requires a value for %s", term.field)
	}
	switch term.field {
	case "text", "from", "to", "subject":
	case "is":
		if term.text != "unread" && term.text != "read" && term.text != "starred" && term.text != "unstarred" {
			return term, fmt.Errorf("local search does not support is:%s", term.text)
		}
	case "before", "after", "date":
		var err error
		term.date, err = time.Parse("2006-01-02", strings.ReplaceAll(term.text, "/", "-"))
		if err != nil {
			return term, fmt.Errorf("local search %s: requires YYYY-MM-DD", term.field)
		}
	default:
		return term, fmt.Errorf("local search does not support %s:; reconnect for provider search", term.field)
	}
	return term, nil
}

func localMatch(msg Message, body string, terms []localTerm) bool {
	contains := func(value, query string) bool { return strings.Contains(strings.ToLower(value), query) }
	for _, term := range terms {
		matches := false
		switch term.field {
		case "text":
			matches = contains(msg.Subject, term.text) ||
				contains(msg.From, term.text) ||
				contains(msg.Address, term.text) ||
				contains(msg.To, term.text) ||
				contains(msg.CC, term.text) ||
				contains(body, term.text)
		case "from":
			matches = contains(msg.From, term.text) || contains(msg.Address, term.text)
		case "to":
			matches = contains(msg.To, term.text)
		case "subject":
			matches = contains(msg.Subject, term.text)
		case "is":
			switch term.text {
			case "unread":
				matches = msg.Unread
			case "read":
				matches = !msg.Unread
			case "starred":
				matches = msg.Starred
			case "unstarred":
				matches = !msg.Starred
			}
		case "before":
			matches = !msg.Date.IsZero() && msg.Date.Before(term.date)
		case "after":
			matches = !msg.Date.IsZero() && !msg.Date.Before(term.date)
		case "date":
			matches = !msg.Date.Before(term.date) && msg.Date.Before(term.date.AddDate(0, 0, 1))
		}
		if matches == term.negate {
			return false
		}
	}
	return true
}

type searchablePage struct {
	pageSnapshot
	Folder string
	Query  string
}

type localCandidate struct {
	message Message
	body    string
	saved   time.Time
}

// candidateSet keeps the newest cached envelope of each message. Snapshots
// at or before the projection floor predate a pruned journal and are ignored.
type candidateSet struct {
	floor time.Time
	byKey map[string]localCandidate
}

func (c candidateSet) addPage(page Page, saved time.Time) {
	if !c.floor.IsZero() && !saved.After(c.floor) {
		return
	}
	for _, msg := range page.Messages {
		key := localMessageKey(msg)
		old := c.byKey[key]
		if old.saved.IsZero() || saved.After(old.saved) {
			old.message, old.saved = msg, saved
		}
		c.byKey[key] = old
	}
}

// SearchCached evaluates a deliberately small search language against the bounded
// account cache, never a provider. The count describes cached matches, not mail on
// the server. Body-less cached rows can match headers but not unknown body text.
func (s *Store) SearchCached(folder, query string, before, validity uint32, limit int) (Page, error) {
	return s.searchCached(folder, query, before, validity, limit, nil)
}

func localMessageKey(msg Message) string {
	return fmt.Sprintf("%d:%d:%s:%s", msg.Validity, msg.UID, msg.GmailID, msg.RemoteID)
}

func (s *Store) searchCached(folder, query string, before, validity uint32, limit int, pending func(time.Time) ([]Mutation, error)) (Page, error) {
	terms, err := localTerms(query)
	if err != nil {
		return Page{}, err
	}
	if limit <= 0 {
		return Page{}, fmt.Errorf("invalid local page size")
	}
	floor, err := s.ProjectionFloor()
	if err != nil {
		return Page{}, err
	}
	candidates, err := s.localCandidates(folder, floor)
	if err != nil {
		return Page{}, err
	}
	messages, err := localMatches(folder, candidates, terms, pending)
	if err != nil {
		return Page{}, err
	}
	page, err := localPage(folder, query, messages, before, validity, limit)
	if err != nil {
		return Page{}, err
	}
	latestFloor, err := s.ProjectionFloor()
	if err != nil {
		return Page{}, err
	}
	if latestFloor.After(floor) {
		return Page{}, ErrMailboxChanged
	}
	return page, nil
}

func (s *Store) localCandidates(folder string, floor time.Time) (map[string]localCandidate, error) {
	entries, err := os.ReadDir(s.dir)
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	candidates := candidateSet{floor: floor, byKey: map[string]localCandidate{}}
	s.addPageChain(candidates, folder)
	// Envelopes first: under a projection floor a letter may only supply the
	// body of a row that a page snapshot already established.
	s.addPageSnapshots(candidates, folder, entries)
	s.addLetterBodies(candidates, folder, entries)
	return candidates.byKey, nil
}

// Legacy snapshots did not carry folder metadata. Recover their ordinary
// page chain; new snapshots are self-describing and include search pages.
func (s *Store) addPageChain(candidates candidateSet, folder string) {
	anchor := uint32(0)
	seen := map[uint32]bool{}
	for !seen[anchor] {
		seen[anchor] = true
		page, saved, err := s.Page(folder, "", anchor)
		if err != nil {
			return
		}
		candidates.addPage(page, saved)
		if page.NextBefore == 0 {
			return
		}
		anchor = page.NextBefore
	}
}

func (s *Store) addPageSnapshots(candidates candidateSet, folder string, entries []os.DirEntry) {
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasPrefix(entry.Name(), "page-") {
			continue
		}
		var snapshot searchablePage
		if s.read(entry.Name(), &snapshot) == nil && snapshot.Folder == folder {
			candidates.addPage(snapshot.Page, snapshot.Saved)
		}
	}
}

func (s *Store) addLetterBodies(candidates candidateSet, folder string, entries []os.DirEntry) {
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasPrefix(entry.Name(), "letter-") {
			continue
		}
		// Do not decode attachment blobs or HTML merely to search text.
		var letter struct {
			Message
			Body string
		}
		data, err := os.ReadFile(filepath.Join(s.dir, entry.Name()))
		if err != nil || json.Unmarshal(data, &letter) != nil || entry.Name() != letterFile(folder, letter.Message) {
			continue
		}
		key := localMessageKey(letter.Message)
		old, exists := candidates.byKey[key]
		if !exists {
			// Letter envelopes may have been supplied by a cached row before
			// a concurrent prune. With a fence, only refreshed page envelopes
			// can establish searchable state; the body remains reusable.
			if !candidates.floor.IsZero() {
				continue
			}
			old.message = letter.Message
			if info, err := entry.Info(); err == nil {
				old.saved = info.ModTime()
			}
		}
		old.body = letter.Body
		candidates.byKey[key] = old
	}
}

// localMatches projects queued changes onto each candidate, asking the journal
// once per snapshot time, and returns the visible matches newest first.
func localMatches(folder string, candidates map[string]localCandidate, terms []localTerm, pending func(time.Time) ([]Mutation, error)) ([]Message, error) {
	var messages []Message
	bySnapshot := map[time.Time][]Mutation{}
	for _, candidate := range candidates {
		changes, known := bySnapshot[candidate.saved]
		if !known && pending != nil {
			var err error
			changes, err = pending(candidate.saved)
			if err != nil {
				return nil, err
			}
			bySnapshot[candidate.saved] = changes
		}
		msg, visible := ProjectMessage(folder, candidate.message, changes)
		if visible && localMatch(msg, candidate.body, terms) {
			messages = append(messages, msg)
		}
	}
	sort.Slice(messages, func(i, j int) bool {
		if messages[i].Date.Equal(messages[j].Date) {
			return localMessageKey(messages[i]) < localMessageKey(messages[j])
		}
		return messages[i].Date.After(messages[j].Date)
	})
	return messages, nil
}

// A fingerprint rejects pagination against a changed local result set.
func localFingerprint(folder, query string, messages []Message) uint32 {
	hash := sha256.New()
	fmt.Fprintf(hash, "%s\x00%s", folder, query)
	for _, msg := range messages {
		fmt.Fprintf(hash, "\x00%s", localMessageKey(msg))
	}
	fingerprint := binary.BigEndian.Uint32(hash.Sum(nil)[:4])
	if fingerprint == 0 {
		return 1
	}
	return fingerprint
}

func localPage(folder, query string, messages []Message, before, validity uint32, limit int) (Page, error) {
	fingerprint := localFingerprint(folder, query, messages)
	if before != 0 && validity != fingerprint {
		return Page{}, ErrMailboxChanged
	}
	start := 0
	if before != 0 {
		start = int(before - 1)
	}
	if start > len(messages) {
		return Page{}, ErrMailboxChanged
	}
	end := min(start+limit, len(messages))
	page := Page{Messages: messages[start:end], Total: len(messages), Validity: fingerprint, Notice: LocalCacheNotice}
	if end < len(messages) {
		page.NextBefore = uint32(end + 1)
	}
	return page, nil
}

// ProjectMessage applies durable local intent without changing cached provider
// identities. A queued move hides the source row, never invents a destination UID.
func ProjectMessage(folder string, msg Message, changes []Mutation) (Message, bool) {
	visible := true
	for _, change := range changes {
		if !SameNativeMessage(change.Folder, change.Message, folder, msg) {
			continue
		}
		switch change.Kind {
		case MutationFlag:
			SetMessageFlag(&msg, change.Flag, change.Value)
		case MutationMove:
			if change.Folder == folder {
				visible = false
			}
		case MutationLabel:
			if !change.Value && change.Label == folder {
				visible = false
			}
		}
	}
	return msg, visible
}

func SameNativeMessage(aFolder string, a Message, bFolder string, b Message) bool {
	if a.Source != nil || b.Source != nil {
		return false
	}
	if a.RemoteID != "" || b.RemoteID != "" {
		return a.RemoteID != "" && a.RemoteID == b.RemoteID
	}
	if a.GmailID != "" || b.GmailID != "" {
		return a.GmailID != "" && a.GmailID == b.GmailID
	}
	return aFolder == bFolder && a.Validity != 0 && a.Validity == b.Validity && a.UID != 0 && a.UID == b.UID
}
