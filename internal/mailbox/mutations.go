package mailbox

import (
	"fmt"
	"slices"
	"strings"
)

type MutationKind string

const (
	MutationFlag  MutationKind = "flag"
	MutationMove  MutationKind = "move"
	MutationLabel MutationKind = "label"
)

type Mutation struct {
	Kind                MutationKind
	Folder, Destination string
	Flag                Flag
	Label               string
	Message             Message
	Value               bool
}
type MailState struct {
	Folder  string
	Message Message
	Labels  []string
}
type Receipt struct {
	SourceAccount string   `json:",omitempty"`
	SourceReceipt *Receipt `json:",omitempty"`
	Mutation      Mutation
	Before, After MailState
	Undoable      bool
}
type Reversible interface {
	Apply(Mutation) (Receipt, error)
	Undo(Receipt) error
}

var ErrUndoUnavailable = fmt.Errorf("undo is unavailable for this operation")
var ErrUndoConflict = fmt.Errorf("message changed since this action; undo is no longer possible")
var ErrMessageGone = fmt.Errorf("message is no longer in this mailbox")

func Apply(s Service, change Mutation) (Receipt, error) {
	if r, ok := As[Reversible](s); ok {
		return r.Apply(change)
	}
	var err error
	switch change.Kind {
	case MutationFlag:
		err = s.Flag(change.Folder, change.Message, change.Flag, change.Value)
	case MutationMove:
		err = s.Move(change.Folder, change.Message, change.Destination)
	default:
		err = fmt.Errorf("label changes unavailable")
	}
	return Receipt{Mutation: change}, err
}

func Undo(s Service, r Receipt) error {
	if u, ok := As[Reversible](s); ok && r.Undoable {
		return u.Undo(r)
	}
	return ErrUndoUnavailable
}

// MessageFlagValue reads the local representation of a provider flag.
// Unknown flags retain the historical starred fallback, including journal replay.
func MessageFlagValue(m Message, flag Flag) bool {
	if flag == FlagSeen {
		return !m.Unread
	}
	return m.Starred
}

// SetMessageFlag updates the local representation of a provider flag.
// Like MessageFlagValue, unknown flags retain the historical starred fallback.
func SetMessageFlag(m *Message, flag Flag, value bool) {
	if flag == FlagSeen {
		m.Unread = !value
	} else {
		m.Starred = value
	}
}
func labelsEqual(a, b []string) bool {
	a = slices.Clone(a)
	b = slices.Clone(b)
	slices.Sort(a)
	slices.Sort(b)
	return slices.Equal(a, b)
}

func (d *Demo) Apply(change Mutation) (Receipt, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	l, ok := d.letters[change.Message.UID]
	if !ok && change.Kind == MutationFlag && change.Message.ThreadID != "" {
		entries := d.threads[change.Message.ThreadID]
		for i := range entries {
			if entries[i].UID == change.Message.UID || (change.Message.GmailID != "" && entries[i].GmailID == change.Message.GmailID) {
				before := MailState{Folder: change.Folder, Message: entries[i].Message}
				SetMessageFlag(&entries[i].Message, change.Flag, change.Value)
				after := MailState{Folder: change.Folder, Message: entries[i].Message}
				return Receipt{Mutation: change, Before: before, After: after, Undoable: true}, nil
			}
		}
	}
	if !ok {
		return Receipt{}, fmt.Errorf("message no longer exists")
	}
	before := MailState{Folder: d.folders[l.UID], Message: l.Message, Labels: slices.Clone(d.labels[l.UID])}
	switch change.Kind {
	case MutationFlag:
		SetMessageFlag(&l.Message, change.Flag, change.Value)
		d.letters[l.UID] = l
	case MutationMove:
		d.folders[l.UID] = change.Destination
	case MutationLabel:
		labels := slices.Clone(d.labels[l.UID])
		labels = slices.DeleteFunc(labels, func(v string) bool { return v == change.Label })
		if change.Value {
			labels = append(labels, change.Label)
		}
		d.labels[l.UID] = labels
	default:
		return Receipt{}, fmt.Errorf("unsupported action")
	}
	after := MailState{Folder: d.folders[l.UID], Message: l.Message, Labels: slices.Clone(d.labels[l.UID])}
	return Receipt{Mutation: change, Before: before, After: after, Undoable: true}, nil
}
func (d *Demo) Undo(r Receipt) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	l, ok := d.letters[r.After.Message.UID]
	if !ok {
		return ErrUndoConflict
	}
	switch r.Mutation.Kind {
	case MutationMove:
		if d.folders[l.UID] != r.After.Folder {
			return ErrUndoConflict
		}
		d.folders[l.UID] = r.Before.Folder
	case MutationFlag:
		if MessageFlagValue(l.Message, r.Mutation.Flag) != MessageFlagValue(r.After.Message, r.Mutation.Flag) {
			return ErrUndoConflict
		}
		SetMessageFlag(&l.Message, r.Mutation.Flag, MessageFlagValue(r.Before.Message, r.Mutation.Flag))
		d.letters[l.UID] = l
	case MutationLabel:
		if !labelsEqual(d.labels[l.UID], r.After.Labels) {
			return ErrUndoConflict
		}
		d.labels[l.UID] = slices.Clone(r.Before.Labels)
	}
	return nil
}
func validLabel(label string) bool {
	return strings.TrimSpace(label) != "" && !strings.ContainsAny(label, "\r\n\x00") && !strings.HasPrefix(label, "\\")
}
