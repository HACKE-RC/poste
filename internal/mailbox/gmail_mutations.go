package mailbox

import (
	"errors"
	"fmt"
	"github.com/emersion/go-imap"
	"github.com/emersion/go-imap/client"
	"github.com/emersion/go-imap/responses"
	"github.com/emersion/go-imap/utf7"
	"slices"
)

func fetchState(c *client.Client, folder string, msg Message) (MailState, error) {
	if err := selectMessage(c, folder, msg, false); err != nil {
		return MailState{}, err
	}
	ch := make(chan *imap.Message, 1)
	done := make(chan error, 1)
	go func() {
		done <- c.UidFetch(uidSet(msg.UID), []imap.FetchItem{imap.FetchUid, imap.FetchFlags, "X-GM-MSGID", "X-GM-LABELS"}, ch)
	}()
	state := MailState{Folder: folder, Message: msg}
	found := false
	var parseErr error
	for raw := range ch {
		// Unsolicited flag updates can accompany FETCH. They are not the row
		// being checked and must not replace its identity or captured labels.
		if raw.Uid != msg.UID {
			continue
		}
		found = true
		state.Message.GmailID = extensionID(raw.Items["X-GM-MSGID"])
		state.Message.Unread = true
		state.Message.Starred = false
		for _, f := range raw.Flags {
			if f == imap.SeenFlag {
				state.Message.Unread = false
			}
			if f == imap.FlaggedFlag {
				state.Message.Starred = true
			}
		}
		if labels, ok := raw.Items["X-GM-LABELS"].([]interface{}); ok {
			for _, v := range labels {
				label, err := imap.ParseString(v)
				if err != nil {
					parseErr = err
					continue
				}
				decoded, err := utf7.Encoding.NewDecoder().String(label)
				if err == nil {
					state.Labels = append(state.Labels, decoded)
				} else {
					parseErr = err
				}
			}
		} else {
			parseErr = fmt.Errorf("Gmail did not return message labels")
		}
	}
	if parseErr != nil {
		<-done
		return MailState{}, parseErr
	}
	if err := <-done; err != nil {
		return MailState{}, err
	}
	if !found {
		return MailState{}, ErrMessageGone
	}
	if state.Message.GmailID == "" {
		return MailState{}, fmt.Errorf("could not establish Gmail message identity")
	}
	if msg.GmailID != "" && state.Message.GmailID != msg.GmailID {
		return MailState{}, ErrMailboxChanged
	}
	return state, nil
}
func findState(c *client.Client, folder string, msg Message) (MailState, error) {
	if extensionID(msg.GmailID) != msg.GmailID || msg.GmailID == "" {
		return MailState{}, ErrUndoUnavailable
	}
	box, err := selectMailbox(c, folder, false)
	if err != nil {
		return MailState{}, err
	}
	cmd := &imap.Command{Name: "UID SEARCH", Arguments: []interface{}{imap.RawString("X-GM-MSGID"), imap.RawString(msg.GmailID)}}
	search := new(responses.Search)
	status, err := c.Execute(cmd, search)
	if err != nil {
		return MailState{}, err
	}
	if err = status.Err(); err != nil {
		return MailState{}, err
	}
	if len(search.Ids) != 1 {
		return MailState{}, ErrMessageGone
	}
	msg.UID, msg.Validity = search.Ids[0], box.UidValidity
	return fetchState(c, folder, msg)
}
func storeLabels(c *client.Client, uid uint32, operation string, labels []string) error {
	values := make([]interface{}, 0, len(labels))
	for _, label := range labels {
		encoded, err := utf7.Encoding.NewEncoder().String(label)
		if err != nil {
			return err
		}
		values = append(values, encoded)
	}
	cmd := &imap.Command{Name: "UID STORE", Arguments: []interface{}{uidSet(uid), imap.RawString(operation + "X-GM-LABELS.SILENT"), values}}
	status, err := c.Execute(cmd, nil)
	if err != nil {
		return err
	}
	return status.Err()
}
func storeFlag(c *client.Client, uid uint32, flag string, value bool) error {
	if flag != imap.SeenFlag && flag != imap.FlaggedFlag {
		return fmt.Errorf("unsupported flag")
	}
	op := imap.RemoveFlags
	if value {
		op = imap.AddFlags
	}
	return c.UidStore(uidSet(uid), imap.FormatFlagsOp(imap.FlagsOp(op), true), []interface{}{flag}, nil)
}
func (g *Gmail) Apply(change Mutation) (Receipt, error) {
	var receipt Receipt
	err := g.withClient(func(c *client.Client) error {
		before, err := fetchState(c, change.Folder, change.Message)
		if (errors.Is(err, ErrMessageGone) || errors.Is(err, ErrMailboxChanged)) && change.Message.GmailID != "" {
			// A cached UID can become obsolete after moving a message out and
			// back. Resolve its immutable Gmail ID within the requested folder.
			before, err = findState(c, change.Folder, change.Message)
			if errors.Is(err, ErrMessageGone) && change.Kind == "move" {
				if after, destErr := findState(c, change.Destination, change.Message); destErr == nil {
					// Already at its destination. Do not replay the move or claim
					// an undo receipt for an action we did not perform.
					receipt = Receipt{Mutation: change, After: after}
					return nil
				}
			}
		}
		if err != nil {
			return err
		}
		receipt = Receipt{Mutation: change, Before: before}
		destination := change.Folder
		switch change.Kind {
		case "flag":
			err = storeFlag(c, before.Message.UID, change.Flag, change.Value)
		case "move":
			var supported bool
			supported, err = c.Support("MOVE")
			if err == nil && !supported {
				err = fmt.Errorf("server does not support safe MOVE")
			}
			if err == nil {
				err = c.UidMove(uidSet(before.Message.UID), change.Destination)
			}
			destination = change.Destination
		case "label":
			if !validLabel(change.Label) {
				return fmt.Errorf("invalid user label")
			}
			op := "-"
			if change.Value {
				op = "+"
			}
			err = storeLabels(c, before.Message.UID, op, []string{change.Label})
		default:
			err = fmt.Errorf("unsupported action")
		}
		if err != nil {
			return err
		}
		// The mutation already succeeded. A failed follow-up must not turn it into
		// an apparent failure that invites duplicate actions; simply omit Undo.
		after, findErr := findState(c, destination, before.Message)
		if findErr == nil {
			receipt.After = after
			receipt.Undoable = true
		}
		return nil
	})
	if err != nil {
		return Receipt{}, err
	}
	return receipt, nil
}
func (g *Gmail) Undo(r Receipt) error {
	if !r.Undoable {
		return ErrUndoUnavailable
	}
	return g.withClient(func(c *client.Client) error {
		current, err := findState(c, r.After.Folder, r.After.Message)
		if err != nil {
			return err
		}
		switch r.Mutation.Kind {
		case "flag":
			if flagValue(current.Message, r.Mutation.Flag) != flagValue(r.After.Message, r.Mutation.Flag) {
				return ErrUndoConflict
			}
			return storeFlag(c, current.Message.UID, r.Mutation.Flag, flagValue(r.Before.Message, r.Mutation.Flag))
		case "label":
			label := r.Mutation.Label
			if slices.Contains(current.Labels, label) != slices.Contains(r.After.Labels, label) {
				return ErrUndoConflict
			}
			op := "-"
			if slices.Contains(r.Before.Labels, label) {
				op = "+"
			}
			return storeLabels(c, current.Message.UID, op, []string{label})
		case "move":
			if !labelsEqual(current.Labels, r.After.Labels) {
				return ErrUndoConflict
			}
			// Gmail models mailboxes as labels, but replacing X-GM-LABELS with a
			// captured set can acknowledge the command without restoring the Inbox
			// system label. MOVE back to the original mailbox performs the inverse
			// operation Gmail itself exposes and preserves unrelated labels.
			supported, err := c.Support("MOVE")
			if err != nil {
				return err
			}
			if !supported {
				return fmt.Errorf("server does not support safe MOVE")
			}
			return c.UidMove(uidSet(current.Message.UID), r.Before.Folder)
		}
		return ErrUndoUnavailable
	})
}
