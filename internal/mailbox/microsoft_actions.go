package mailbox

import (
	"context"
	"encoding/json"
	"fmt"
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
	size, err := validateDraftSize("microsoft", g.Email, d)
	if err != nil {
		return err
	}
	if graphBase64Size(size) <= graphRequestLimit {
		encoded, err := graphDraftMIME(g.Email, d)
		if err != nil {
			return err
		}
		ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
		defer cancel()
		if _, err = g.request(ctx, "POST", "/me/sendMail", "text/plain", encoded); err != nil {
			return fmt.Errorf("%w: Outlook did not confirm submission; check Sent before retrying", ErrDeliveryUncertain)
		}
		return nil
	}
	metadata := d
	metadata.Attachments = nil
	encoded, err := graphDraftMIME(g.Email, metadata)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	data, err := g.request(ctx, "POST", "/me/messages", "text/plain", encoded)
	cancel()
	if err != nil {
		return fmt.Errorf("Outlook did not confirm draft creation; no send was attempted; check Drafts before retrying")
	}
	var created struct {
		ID string `json:"id"`
	}
	if json.Unmarshal(data, &created) != nil || created.ID == "" {
		return fmt.Errorf("Outlook did not identify the created draft; no send was attempted; check Drafts before retrying")
	}
	path := "/me/messages/" + url.PathEscape(created.ID)
	if err = g.uploadDraftAttachments(created.ID, d.Attachments); err != nil {
		// Only this invocation's positively identified new draft is ours to
		// remove. Upload failures can never delete a resumed or user draft.
		if cleanupErr := g.json("DELETE", "/me/mailFolders/drafts/messages/"+url.PathEscape(created.ID), nil, nil); cleanupErr != nil {
			return fmt.Errorf("%w; an incomplete draft may remain in Outlook Drafts", err)
		}
		return err
	}
	if err = g.json("POST", path+"/send", nil, nil); err != nil {
		// The send may have committed. Neither retry nor delete this message:
		// immutable IDs can still identify it after it moves into Sent.
		return fmt.Errorf("%w: Outlook did not confirm submission; check Sent and Drafts before retrying", ErrDeliveryUncertain)
	}
	return nil
}
