package mailbox

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/mail"
	"net/url"
	"strings"
	"time"
)

func graphMessagePath(m Message) (string, error) {
	if m.RemoteID == "" {
		return "", fmt.Errorf("Microsoft message identity is missing; refresh the mailbox")
	}
	return "/me/messages/" + url.PathEscape(m.RemoteID), nil
}
func (g *Microsoft) Flag(_ string, m Message, flag string, value bool) error {
	path, err := graphMessagePath(m)
	if err != nil {
		return err
	}
	var patch any
	switch flag {
	case `\Seen`:
		patch = map[string]any{"isRead": value}
	case `\Flagged`:
		status := "notFlagged"
		if value {
			status = "flagged"
		}
		patch = map[string]any{"flag": map[string]string{"flagStatus": status}}
	default:
		return fmt.Errorf("unsupported Outlook flag")
	}
	return g.json("PATCH", path, patch, nil)
}
func (g *Microsoft) Move(_ string, m Message, destination string) error {
	_, err := g.moveMessage(m, destination)
	return err
}
func (g *Microsoft) moveMessage(m Message, destination string) (graphMessage, error) {
	path, err := graphMessagePath(m)
	if err != nil {
		return graphMessage{}, err
	}
	if destination == "graph:all" {
		destination = "archive"
	}
	if destination == "" || strings.HasPrefix(destination, "graph:") {
		return graphMessage{}, fmt.Errorf("choose an Outlook folder as the destination")
	}
	var result graphMessage
	body, _ := json.Marshal(map[string]string{"destinationId": destination})
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	data, err := g.request(ctx, "POST", path+"/move", "application/json", body)
	if err != nil {
		return result, err
	}
	// A successful HTTP response commits the move. Missing receipt metadata
	// disables Undo; it must not restore the row or invite repeating the move.
	_ = json.Unmarshal(data, &result)
	return result, nil
}
func (g *Microsoft) state(m Message) (MailState, error) {
	path, err := graphMessagePath(m)
	if err != nil {
		return MailState{}, err
	}
	var raw graphMessage
	if err = g.json("GET", path+"?$select="+graphFields, nil, &raw); err != nil {
		return MailState{}, err
	}
	message, err := g.message(raw)
	return MailState{Folder: raw.ParentFolderID, Message: message}, err
}
func (g *Microsoft) Apply(change Mutation) (Receipt, error) {
	before, err := g.state(change.Message)
	if err != nil {
		return Receipt{}, err
	}
	r := Receipt{Mutation: change, Before: before, After: before, Undoable: true}
	switch change.Kind {
	case "flag":
		if err = g.Flag(before.Folder, before.Message, change.Flag, change.Value); err != nil {
			return Receipt{}, err
		}
		setFlag(&r.After.Message, change.Flag, change.Value)
	case "move":
		raw, err := g.moveMessage(before.Message, change.Destination)
		if err != nil {
			return Receipt{}, err
		}
		if raw.ID == "" || raw.ParentFolderID == "" {
			r.Undoable = false
			return r, nil
		}
		r.After.Message, err = g.message(raw)
		if err != nil {
			r.Undoable = false
			return r, nil
		}
		r.After.Folder = raw.ParentFolderID
	default:
		return Receipt{}, fmt.Errorf("Outlook uses folders; use Move to organize this message")
	}
	return r, nil
}
func (g *Microsoft) Undo(r Receipt) error {
	current, err := g.state(r.After.Message)
	if err != nil {
		return err
	}
	switch r.Mutation.Kind {
	case "flag":
		if flagValue(current.Message, r.Mutation.Flag) != flagValue(r.After.Message, r.Mutation.Flag) {
			return ErrUndoConflict
		}
		return g.Flag(current.Folder, current.Message, r.Mutation.Flag, flagValue(r.Before.Message, r.Mutation.Flag))
	case "move":
		if current.Folder != r.After.Folder {
			return ErrUndoConflict
		}
		return g.Move(current.Folder, current.Message, r.Before.Folder)
	}
	return ErrUndoUnavailable
}
func (g *Microsoft) Send(d Draft) error {
	data, _, err := Encode(g.Email, d)
	if err != nil {
		return err
	}
	// SMTP uses envelope recipients; Graph's MIME endpoint instead needs Bcc in
	// the submission. Microsoft strips this header on delivered recipient copies.
	if strings.TrimSpace(d.BCC) != "" {
		addresses, err := mail.ParseAddressList(d.BCC)
		if err != nil {
			return err
		}
		var list []string
		for _, a := range addresses {
			list = append(list, a.String())
		}
		data = append([]byte("Bcc: "+strings.Join(list, ", ")+"\r\n"), data...)
	}
	encoded := make([]byte, base64.StdEncoding.EncodedLen(len(data)))
	base64.StdEncoding.Encode(encoded, data)
	if len(encoded) > 4<<20 {
		return fmt.Errorf("Outlook mail with attachments must fit within 4 MB encoded; remove or reduce the attachments")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	if _, err = g.request(ctx, "POST", "/me/sendMail", "text/plain", encoded); err != nil {
		return fmt.Errorf("Outlook did not confirm submission; check Sent before retrying: %w", err)
	}
	return nil
}
