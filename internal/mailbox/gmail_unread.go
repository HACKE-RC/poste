package mailbox

import (
	"context"
	"errors"
	"fmt"

	"github.com/emersion/go-imap"
	"github.com/emersion/go-imap/client"
	"github.com/emersion/go-imap/responses"
	"github.com/emersion/go-imap/utf7"
)

// UnreadCounts returns the unread total of every selectable mailbox, without
// selecting any. Gmail answers each command about a third of a second after
// it is sent, whatever the command, so a server with LIST-STATUS is asked for
// all of them in one command; other servers get one STATUS per mailbox. The
// counting runs on the background session, where it never delays a listing
// or a message the reader is waiting for.
func (g *Gmail) UnreadCounts() (map[string]uint32, error) {
	var counts map[string]uint32
	err := g.withBackground(context.Background(), func(c *client.Client) error {
		together, err := c.Support("LIST-STATUS")
		if err != nil {
			return err
		}
		if together {
			counts, err = listUnread(c)
			return err
		}
		folders, err := listFolders(c)
		if err != nil {
			return err
		}
		counts = make(map[string]uint32, len(folders))
		for _, folder := range folders {
			status, err := c.Status(folder.Path, []imap.StatusItem{imap.StatusUnseen})
			if err != nil {
				return err
			}
			if _, ok := status.Items[imap.StatusUnseen]; !ok {
				return errUnreadOmitted
			}
			counts[folder.Path] = status.Unseen
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return counts, nil
}

var errUnreadOmitted = errors.New("Gmail omitted the unread count")

// listUnread asks for every mailbox and its unread total in one LIST command
// (RFC 5819). The server sends a STATUS response for each selectable mailbox;
// a selectable mailbox without one is an error, never a zero.
func listUnread(c *client.Client) (map[string]uint32, error) {
	command := &imap.Command{Name: "LIST", Arguments: []interface{}{
		"", "*", imap.RawString("RETURN"),
		[]interface{}{imap.RawString("STATUS"), []interface{}{imap.RawString(string(imap.StatusUnseen))}},
	}}
	var selectable []string
	unseen := map[string]uint32{}
	status, err := c.Execute(command, responses.HandlerFunc(func(resp imap.Resp) error {
		name, fields, ok := imap.ParseNamedResp(resp)
		if !ok {
			return responses.ErrUnhandled
		}
		switch name {
		case "LIST":
			info := &imap.MailboxInfo{}
			if err := info.Parse(fields); err != nil {
				return err
			}
			if _, ok := gmailRole(info); ok {
				selectable = append(selectable, info.Name)
			}
			return nil
		case "STATUS":
			mailbox, count, counted, err := parseUnseenStatus(fields)
			if err != nil {
				return err
			}
			if counted {
				unseen[mailbox] = count
			}
			return nil
		}
		return responses.ErrUnhandled
	}))
	if err != nil {
		return nil, err
	}
	if err = status.Err(); err != nil {
		return nil, fmt.Errorf("Gmail could not count unread mail: %w", err)
	}
	counts := make(map[string]uint32, len(selectable))
	for _, mailbox := range selectable {
		count, ok := unseen[mailbox]
		if !ok {
			return nil, errUnreadOmitted
		}
		counts[mailbox] = count
	}
	return counts, nil
}

// parseUnseenStatus reads the fields of one STATUS response: the mailbox name
// and its item list. counted is false when the list has no UNSEEN item.
func parseUnseenStatus(fields []interface{}) (mailbox string, count uint32, counted bool, err error) {
	if len(fields) < 2 {
		return "", 0, false, errors.New("STATUS response is missing its mailbox or items")
	}
	encoded, err := imap.ParseString(fields[0])
	if err != nil {
		return "", 0, false, err
	}
	decoded, err := utf7.Encoding.NewDecoder().String(encoded)
	if err != nil {
		return "", 0, false, err
	}
	items, ok := fields[1].([]interface{})
	if !ok {
		return "", 0, false, errors.New("STATUS response has no item list")
	}
	var status imap.MailboxStatus
	if err = status.Parse(items); err != nil {
		return "", 0, false, err
	}
	_, counted = status.Items[imap.StatusUnseen]
	return imap.CanonicalMailboxName(decoded), status.Unseen, counted, nil
}
