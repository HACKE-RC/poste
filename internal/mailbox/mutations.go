package mailbox

import (
	"fmt"
	"slices"
	"strings"
)

type Mutation struct {
	Kind, Folder, Destination, Flag, Label string
	Message                                Message
	Value                                  bool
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
var ErrUndoConflict = fmt.Errorf("message changed since this action; refresh before retrying")
var ErrMessageGone = fmt.Errorf("message is no longer in this mailbox")

func Apply(s Service, change Mutation) (Receipt, error) {
	if r, ok := s.(Reversible); ok {
		return r.Apply(change)
	}
	var err error
	switch change.Kind {
	case "flag":
		err = s.Flag(change.Folder, change.Message, change.Flag, change.Value)
	case "move":
		err = s.Move(change.Folder, change.Message, change.Destination)
	default:
		err = fmt.Errorf("label changes unavailable")
	}
	return Receipt{Mutation: change}, err
}
func Undo(s Service, r Receipt) error {
	if u, ok := s.(Reversible); ok && r.Undoable {
		return u.Undo(r)
	}
	return ErrUndoUnavailable
}
func (c *Cached) Apply(m Mutation) (Receipt, error)     { return Apply(c.Service, m) }
func (c *Cached) Undo(r Receipt) error                  { return Undo(c.Service, r) }
func (p *Persistent) Apply(m Mutation) (Receipt, error) { return Apply(p.Service, m) }
func (p *Persistent) Undo(r Receipt) error              { return Undo(p.Service, r) }

func flagValue(m Message, flag string) bool {
	if flag == `\Seen` {
		return !m.Unread
	}
	return m.Starred
}
func setFlag(m *Message, flag string, value bool) {
	if flag == `\Seen` {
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
	if !ok {
		return Receipt{}, fmt.Errorf("message no longer exists")
	}
	before := MailState{Folder: d.folders[l.UID], Message: l.Message, Labels: slices.Clone(d.labels[l.UID])}
	switch change.Kind {
	case "flag":
		setFlag(&l.Message, change.Flag, change.Value)
		d.letters[l.UID] = l
	case "move":
		d.folders[l.UID] = change.Destination
	case "label":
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
	case "move":
		if d.folders[l.UID] != r.After.Folder {
			return ErrUndoConflict
		}
		d.folders[l.UID] = r.Before.Folder
	case "flag":
		if flagValue(l.Message, r.Mutation.Flag) != flagValue(r.After.Message, r.Mutation.Flag) {
			return ErrUndoConflict
		}
		setFlag(&l.Message, r.Mutation.Flag, flagValue(r.Before.Message, r.Mutation.Flag))
		d.letters[l.UID] = l
	case "label":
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
