package mailbox

import (
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/emersion/go-imap"
	"github.com/emersion/go-imap/client"
	"github.com/emersion/go-imap/responses"
)

// Gmail's X-GM-RAW keeps the familiar from:, is:unread, and subject: syntax.
// Pass the query as a string argument so the IMAP writer handles quoting/literals.
func gmailSearchCommand(query string) *imap.Command {
	return &imap.Command{Name: "UID SEARCH", Arguments: []interface{}{imap.RawString("X-GM-RAW"), query}}
}
func searchUIDs(c *client.Client, query string) ([]uint32, error) {
	query = strings.TrimSpace(query)
	if query != "" {
		supported, err := c.Support("X-GM-EXT-1")
		if err != nil {
			return nil, err
		}
		if supported {
			result := new(responses.Search)
			status, err := c.Execute(gmailSearchCommand(query), result)
			if err != nil {
				return nil, err
			}
			if err = status.Err(); err != nil {
				return nil, fmt.Errorf("Gmail search failed: %w", err)
			}
			return result.Ids, nil
		}
	}
	return c.UidSearch(plainSearchCriteria(query))
}

// plainSearchCriteria reads the few Gmail operators that standard IMAP SEARCH
// can express, so from:, to:, subject: and is: work on every server. Other
// words, quoted phrases included, must all appear somewhere in the message.
func plainSearchCriteria(query string) *imap.SearchCriteria {
	criteria := imap.NewSearchCriteria()
	for _, word := range searchWords(query) {
		op, value, ok := strings.Cut(word, ":")
		lower := strings.ToLower(value)
		switch strings.ToLower(op) {
		case "from", "to", "cc", "subject":
			if ok && value != "" {
				criteria.Header.Add(op, value)
				continue
			}
		case "is":
			switch lower {
			case "unread":
				criteria.WithoutFlags = append(criteria.WithoutFlags, imap.SeenFlag)
				continue
			case "read":
				criteria.WithFlags = append(criteria.WithFlags, imap.SeenFlag)
				continue
			case "starred", "flagged":
				criteria.WithFlags = append(criteria.WithFlags, imap.FlaggedFlag)
				continue
			}
		}
		criteria.Text = append(criteria.Text, word)
	}
	return criteria
}

// searchWords splits a query at spaces, keeping "quoted phrases" whole and
// unquoted, including after an operator such as subject:"two words".
func searchWords(query string) []string {
	var words []string
	var word strings.Builder
	quoted := false
	for _, r := range query {
		switch {
		case r == '"':
			quoted = !quoted
		case r == ' ' && !quoted:
			if word.Len() > 0 {
				words = append(words, word.String())
				word.Reset()
			}
		default:
			word.WriteRune(r)
		}
	}
	if word.Len() > 0 {
		words = append(words, word.String())
	}
	return words
}

// searchUIDPage slices a sorted, immutable snapshot without copying or sorting
// it again. The exact total remains the length of the unsliced snapshot.
func searchUIDPage(uids []uint32, before uint32, limit int) ([]uint32, uint32) {
	end := len(uids)
	if before != 0 {
		end = sort.Search(len(uids), func(i int) bool { return uids[i] >= before })
	}
	start := max(0, end-limit)
	if start == 0 {
		return uids[:end], 0
	}
	return uids[start:end], uids[start]
}

func (l *gmailListings) listSearch(c *client.Client, box *imap.MailboxStatus, folder, query string, before uint32, limit int) (Page, error) {
	key := searchMemoKey{folder: folder, query: query, validity: box.UidValidity}
	uids, generation, cached := l.searchSnapshot(key, before)
	for {
		if !cached {
			var err error
			uids, err = searchUIDs(c, query)
			if err != nil {
				return Page{}, err
			}
			slices.Sort(uids)
		}
		page := Page{Total: len(uids), Validity: box.UidValidity}
		var wanted []uint32
		wanted, page.NextBefore = searchUIDPage(uids, before, limit)
		if len(wanted) > 0 {
			items, err := fetchMetadata(c)
			if err != nil {
				l.invalidateSearches()
				return Page{}, err
			}
			set := new(imap.SeqSet)
			set.AddNum(wanted...)
			err = uidFetch(c, set, items, func(raw *imap.Message) {
				if raw.Envelope != nil {
					page.Messages = append(page.Messages, envelope(raw, box.UidValidity))
				}
			})
			if err != nil {
				l.invalidateSearches()
				return Page{}, err
			}
		}
		if cached && len(page.Messages) != len(wanted) {
			// An expunge made this continuation incomplete. Re-search once,
			// restoring both a full page and its exact current total. A row
			// disappearing during that fresh FETCH keeps the usual semantics.
			uids, generation, cached = l.searchSnapshot(key, 0)
			continue
		}
		if !cached && len(page.Messages) == len(wanted) {
			l.rememberSearch(key, uids, generation)
		}
		return page, nil
	}
}
