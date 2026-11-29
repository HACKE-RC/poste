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
	gmail, err := c.Support("X-GM-EXT-1")
	if err != nil {
		return MailState{}, err
	}
	state := MailState{Folder: folder, Message: msg}
	found := false
	var parseErr error
	items := []imap.FetchItem{imap.FetchUid, imap.FetchFlags, "X-GM-MSGID", "X-GM-LABELS"}
	if !gmail {
		// Plain IMAP has no labels and no permanent message ID; the
		// Message-ID header is what identifies the message across mailboxes.
		items = []imap.FetchItem{imap.FetchUid, imap.FetchFlags, imap.FetchEnvelope}
	}
	fetchErr := uidFetch(c, uidSet(msg.UID), items, func(raw *imap.Message) {
		// Unsolicited flag updates can accompany FETCH. They are not the row
		// being checked and must not replace its identity or captured labels.
		if raw.Uid != msg.UID {
			return
		}
		found = true
		if !gmail {
			if raw.Envelope != nil {
				state.Message.MessageID = raw.Envelope.MessageId
			}
		} else {
			state.Message.GmailID = extensionID(raw.Items["X-GM-MSGID"])
		}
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
		if !gmail {
			return
		}
		labels, err := gmailLabels(raw)
		state.Labels = labels
		if err != nil {
			parseErr = err
		}
	})
	if parseErr != nil {
		return MailState{}, parseErr
	}
	if fetchErr != nil {
		return MailState{}, fetchErr
	}
	if !found {
		return MailState{}, ErrMessageGone
	}
	if !gmail {
		if msg.MessageID != "" && state.Message.MessageID != msg.MessageID {
			return MailState{}, ErrMailboxChanged
		}
		return state, nil
	}
	if state.Message.GmailID == "" {
		return MailState{}, fmt.Errorf("could not establish Gmail message identity")
	}
	if msg.GmailID != "" && state.Message.GmailID != msg.GmailID {
		return MailState{}, ErrMailboxChanged
	}
	return state, nil
}

// gmailLabels decodes X-GM-LABELS, returning what it could read together with
// the last failure: a partial label set must never pass for the whole.
func gmailLabels(raw *imap.Message) ([]string, error) {
	values, ok := raw.Items["X-GM-LABELS"].([]interface{})
	if !ok {
		return nil, fmt.Errorf("Gmail did not return message labels")
	}
	var labels []string
	var failure error
	for _, v := range values {
		label, err := imap.ParseString(v)
		if err != nil {
			failure = err
			continue
		}
		decoded, err := utf7.Encoding.NewDecoder().String(label)
		if err != nil {
			failure = err
			continue
		}
		labels = append(labels, decoded)
	}
	return labels, failure
}

// traceable reports whether msg can be found again after its UID changes: by
// its Gmail message ID, or on other servers by its Message-ID header.
func traceable(c *client.Client, msg Message) (bool, error) {
	gmail, err := c.Support("X-GM-EXT-1")
	if err != nil {
		return false, err
	}
	if gmail {
		return msg.GmailID != "" && extensionID(msg.GmailID) == msg.GmailID, nil
	}
	return msg.MessageID != "", nil
}

func findState(c *client.Client, folder string, msg Message) (MailState, error) {
	ok, err := traceable(c, msg)
	if err != nil {
		return MailState{}, err
	}
	if !ok {
		return MailState{}, ErrUndoUnavailable
	}
	box, err := selectMailbox(c, folder, false)
	if err != nil {
		return MailState{}, err
	}
	gmail, err := c.Support("X-GM-EXT-1")
	if err != nil {
		return MailState{}, err
	}
	var ids []uint32
	if gmail && msg.GmailID != "" && extensionID(msg.GmailID) == msg.GmailID {
		cmd := &imap.Command{Name: "UID SEARCH", Arguments: []interface{}{imap.RawString("X-GM-MSGID"), imap.RawString(msg.GmailID)}}
		search := new(responses.Search)
		status, err := c.Execute(cmd, search)
		if err != nil {
			return MailState{}, err
		}
		if err = status.Err(); err != nil {
			return MailState{}, err
		}
		ids = search.Ids
	} else {
		criteria := imap.NewSearchCriteria()
		criteria.Header.Add("Message-Id", msg.MessageID)
		criteria.WithoutFlags = []string{imap.DeletedFlag}
		if ids, err = c.UidSearch(criteria); err != nil {
			return MailState{}, err
		}
	}
	if len(ids) != 1 {
		return MailState{}, ErrMessageGone
	}
	msg.UID, msg.Validity = ids[0], box.UidValidity
	// fetchState confirms the exact Message-ID: HEADER search matches substrings.
	return fetchState(c, folder, msg)
}

// setLabel adds or removes one Gmail label and leaves the others alone.
func setLabel(c *client.Client, uid uint32, label string, present bool) error {
	if gmail, err := c.Support("X-GM-EXT-1"); err != nil || !gmail {
		return errors.Join(err, errors.New("labels need Gmail; use folders on this account"))
	}
	encoded, err := utf7.Encoding.NewEncoder().String(label)
	if err != nil {
		return err
	}
	operation := "-"
	if present {
		operation = "+"
	}
	cmd := &imap.Command{Name: "UID STORE", Arguments: []interface{}{uidSet(uid), imap.RawString(operation + "X-GM-LABELS.SILENT"), []interface{}{encoded}}}
	status, err := c.Execute(cmd, nil)
	if err != nil {
		return err
	}
	return status.Err()
}

func storeFlag(c *client.Client, uid uint32, flag Flag, value bool) error {
	if flag != FlagSeen && flag != FlagStarred {
		return fmt.Errorf("unsupported flag")
	}
	op := imap.RemoveFlags
	if value {
		op = imap.AddFlags
	}
	return c.UidStore(uidSet(uid), imap.FormatFlagsOp(imap.FlagsOp(op), true), []interface{}{string(flag)}, nil)
}

// Never use the library's MOVE fallback: it can expunge unrelated deleted mail.
func safeMove(c *client.Client, uid uint32, destination string) error {
	supported, err := c.Support("MOVE")
	if err != nil {
		return err
	}
	if supported {
		return c.UidMove(uidSet(uid), destination)
	}
	// Without MOVE, copy then expunge this one UID. A plain EXPUNGE would also
	// remove any other mail already marked deleted, so UIDPLUS is required.
	if supported, err = c.Support("UIDPLUS"); err != nil {
		return err
	}
	if !supported {
		return fmt.Errorf("server supports neither MOVE nor UIDPLUS; poste cannot move mail safely")
	}
	if err = c.UidCopy(uidSet(uid), destination); err != nil {
		return err
	}
	if err = c.UidStore(uidSet(uid), imap.FormatFlagsOp(imap.AddFlags, true), []interface{}{imap.DeletedFlag}, nil); err != nil {
		return err
	}
	status, err := c.Execute(&imap.Command{Name: "UID EXPUNGE", Arguments: []interface{}{uidSet(uid)}}, nil)
	if err != nil {
		return err
	}
	return status.Err()
}

// applyChange performs one mutation and names the mailbox that then holds the message.
func applyChange(c *client.Client, uid uint32, change Mutation) (string, error) {
	switch change.Kind {
	case MutationFlag:
		return change.Folder, storeFlag(c, uid, change.Flag, change.Value)
	case MutationMove:
		return change.Destination, safeMove(c, uid, change.Destination)
	case MutationLabel:
		if !validLabel(change.Label) {
			return "", fmt.Errorf("invalid user label")
		}
		return change.Folder, setLabel(c, uid, change.Label, change.Value)
	}
	return "", fmt.Errorf("unsupported action")
}

func (g *Gmail) Apply(change Mutation) (Receipt, error) {
	var receipt Receipt
	err := g.withClient(func(c *client.Client) error {
		defer g.listings.invalidateSearches()
		before, err := fetchState(c, change.Folder, change.Message)
		if errors.Is(err, ErrMessageGone) || errors.Is(err, ErrMailboxChanged) {
			if ok, traceErr := traceable(c, change.Message); traceErr != nil || !ok {
				return errors.Join(err, traceErr)
			}
			// A cached UID can become obsolete after moving a message out and
			// back. Resolve its immutable Gmail ID within the requested folder.
			before, err = findState(c, change.Folder, change.Message)
			if errors.Is(err, ErrMessageGone) && change.Kind == MutationMove {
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
		destination, err := applyChange(c, before.Message.UID, change)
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
		defer g.listings.invalidateSearches()
		current, err := findState(c, r.After.Folder, r.After.Message)
		if err != nil {
			return err
		}
		switch r.Mutation.Kind {
		case MutationFlag:
			if MessageFlagValue(current.Message, r.Mutation.Flag) != MessageFlagValue(r.After.Message, r.Mutation.Flag) {
				return ErrUndoConflict
			}
			return storeFlag(c, current.Message.UID, r.Mutation.Flag, MessageFlagValue(r.Before.Message, r.Mutation.Flag))
		case MutationLabel:
			label := r.Mutation.Label
			if slices.Contains(current.Labels, label) != slices.Contains(r.After.Labels, label) {
				return ErrUndoConflict
			}
			return setLabel(c, current.Message.UID, label, slices.Contains(r.Before.Labels, label))
		case MutationMove:
			if !labelsEqual(current.Labels, r.After.Labels) {
				return ErrUndoConflict
			}
			// Gmail models mailboxes as labels, but replacing X-GM-LABELS with a
			// captured set can acknowledge the command without restoring the Inbox
			// system label. MOVE back to the original mailbox performs the inverse
			// operation Gmail itself exposes and preserves unrelated labels.
			return safeMove(c, current.Message.UID, r.Before.Folder)
		}
		return ErrUndoUnavailable
	})
}
