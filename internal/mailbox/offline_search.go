package mailbox

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"sort"
	"strings"
	"time"
	"unicode"
)

const LocalCacheNotice = "Local cached mail only · uncached messages and bodies are not searched"

const localPreviewNotice = "Incomplete local preview · " + LocalCacheNotice

// Fold text once when a cache file changes, not for every submitted query.
type localSearchText struct {
	subject, from, address, to, cc, body string
}

func searchText(msg Message, body string) localSearchText {
	return localSearchText{
		subject: strings.ToLower(msg.Subject), from: strings.ToLower(msg.From),
		address: strings.ToLower(msg.Address), to: strings.ToLower(msg.To),
		cc: strings.ToLower(msg.CC), body: strings.ToLower(body),
	}
}

type localTerm struct {
	field, text   string
	date, dateEnd time.Time
	negate        bool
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
		if term.field == "date" {
			term.dateEnd = term.date.AddDate(0, 0, 1)
		}
	default:
		return term, fmt.Errorf("local search does not support %s:; reconnect for provider search", term.field)
	}
	return term, nil
}

func localMatchTerm(msg Message, text localSearchText, term localTerm) bool {
	contains := strings.Contains
	matches := false
	switch term.field {
	case "text":
		matches = contains(text.subject, term.text) ||
			contains(text.from, term.text) ||
			contains(text.address, term.text) ||
			contains(text.to, term.text) ||
			contains(text.cc, term.text) ||
			contains(text.body, term.text)
	case "from":
		matches = contains(text.from, term.text) || contains(text.address, term.text)
	case "to":
		matches = contains(text.to, term.text)
	case "subject":
		matches = contains(text.subject, term.text)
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
		end := term.dateEnd
		if end.IsZero() {
			end = term.date.AddDate(0, 0, 1)
		}
		matches = !msg.Date.Before(term.date) && msg.Date.Before(end)
	}
	return matches != term.negate
}

func localMatch(msg Message, text localSearchText, terms []localTerm) bool {
	for _, term := range terms {
		if !localMatchTerm(msg, text, term) {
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
	text    localSearchText
	saved   time.Time
}

// SearchCached evaluates a deliberately small search language against the bounded
// account cache, never a provider. The count describes cached matches, not mail on
// the server. Body-less cached rows can match headers but not unknown body text.
func (s *Store) SearchCached(folder, query string, before, validity uint32, limit int) (Page, error) {
	return s.searchCached(context.Background(), folder, query, before, validity, limit, nil, false)
}

func localMessageKey(msg Message) string {
	return fmt.Sprintf("%d:%d:%s:%s", msg.Validity, msg.UID, msg.GmailID, msg.RemoteID)
}

func (s *Store) searchCached(ctx context.Context, folder, query string, before, validity uint32, limit int, pending func(time.Time) ([]Mutation, error), preview bool) (Page, error) {
	if err := ctx.Err(); err != nil {
		return Page{}, err
	}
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
	candidates, limited, err := s.localCandidates(ctx, folder, floor, preview)
	if err != nil {
		return Page{}, err
	}
	messages, err := localMatches(ctx, folder, candidates, terms, pending)
	if err != nil {
		return Page{}, err
	}
	page, err := localPage(folder, query, messages, before, validity, limit, preview)
	if err != nil {
		return Page{}, err
	}
	if limited {
		page.Notice = appendNotice(page.Notice, "search index limits reached; some cached text is omitted")
	}
	if err := ctx.Err(); err != nil {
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

// localMatches projects queued changes onto each candidate, asking the journal
// once per snapshot time, and returns the visible matches newest first.
func localMatches(ctx context.Context, folder string, candidates map[string]localCandidate, terms []localTerm, pending func(time.Time) ([]Mutation, error)) ([]Message, error) {
	// Partition terms into immutable (text/header/date) and mutable (is: flag)
	// so candidates failing immutable terms skip journal lookup and projection.
	var immutable, flagTerms []localTerm
	for _, term := range terms {
		if term.field == "is" {
			flagTerms = append(flagTerms, term)
		} else {
			immutable = append(immutable, term)
		}
	}
	var messages []Message
	bySnapshot := map[time.Time][]Mutation{}
	for _, candidate := range candidates {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		if len(immutable) > 0 && !localMatch(candidate.message, candidate.text, immutable) {
			continue
		}
		savedKey := candidate.saved.Round(0)
		changes, known := bySnapshot[savedKey]
		if !known && pending != nil {
			var err error
			changes, err = pending(candidate.saved)
			if err != nil {
				return nil, err
			}
			bySnapshot[savedKey] = changes
		}
		msg, visible := ProjectMessage(folder, candidate.message, changes)
		if visible && (len(flagTerms) == 0 || localMatch(msg, candidate.text, flagTerms)) {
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

func localPage(folder, query string, messages []Message, before, validity uint32, limit int, preview bool) (Page, error) {
	var fingerprint uint32
	if !preview || before != 0 {
		fingerprint = localFingerprint(folder, query, messages)
	}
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
	end := start + min(limit, len(messages)-start)
	page := Page{Messages: messages[start:end], Total: len(messages), Validity: fingerprint, Notice: LocalCacheNotice}
	if !preview && end < len(messages) {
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
