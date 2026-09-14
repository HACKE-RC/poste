package mailbox

import (
	"fmt"
	"github.com/emersion/go-imap"
	"github.com/emersion/go-imap/client"
	"github.com/emersion/go-imap/responses"
	"strings"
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
	criteria := imap.NewSearchCriteria()
	if query != "" {
		criteria.Text = []string{query}
	}
	return c.UidSearch(criteria)
}
