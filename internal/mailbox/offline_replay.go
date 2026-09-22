package mailbox

import (
	"errors"
	"fmt"
	"net/url"
	"strings"

	"github.com/emersion/go-imap/client"
)

var ErrReconcileUnavailable = errors.New("provider cannot safely confirm this move")

// MutationReconciler only observes remote state. It must never repeat a move
// whose response was lost, even when the source message is still visible.
type MutationReconciler interface {
	ReconcileMutation(Mutation) (Receipt, error)
}

func ReconcileMutation(service Service, change Mutation) (Receipt, error) {
	if change.Kind != "move" {
		return Receipt{}, ErrReconcileUnavailable
	}
	if reconciler, ok := service.(MutationReconciler); ok {
		return reconciler.ReconcileMutation(change)
	}
	return Receipt{}, ErrReconcileUnavailable
}
func (c *Cached) ReconcileMutation(change Mutation) (Receipt, error) {
	return ReconcileMutation(c.Service, change)
}
func (p *Persistent) ReconcileMutation(change Mutation) (Receipt, error) {
	return ReconcileMutation(p.Service, change)
}

func (g *Gmail) ReconcileMutation(change Mutation) (Receipt, error) {
	if change.Kind != "move" || change.Message.GmailID == "" {
		return Receipt{}, ErrReconcileUnavailable
	}
	var after MailState
	err := g.withClient(func(c *client.Client) error {
		_, sourceErr := findState(c, change.Folder, change.Message)
		if sourceErr == nil {
			return fmt.Errorf("message is still in the source mailbox")
		}
		if !errors.Is(sourceErr, ErrMessageGone) {
			return sourceErr
		}
		var err error
		after, err = findState(c, change.Destination, change.Message)
		return err
	})
	if err != nil {
		return Receipt{}, err
	}
	// No trustworthy before-state survived; do not invent an undo receipt.
	return Receipt{Mutation: change, After: after}, nil
}

func (g *Microsoft) ReconcileMutation(change Mutation) (Receipt, error) {
	if change.Kind != "move" {
		return Receipt{}, ErrReconcileUnavailable
	}
	state, err := g.state(change.Message)
	if err != nil {
		return Receipt{}, err
	}
	destination := change.Destination
	if destination == "graph:all" {
		destination = "archive"
	}
	// Well-known folder aliases must be resolved to the opaque parentFolderId.
	if destination == "archive" || destination == "inbox" || destination == "deleteditems" || destination == "sentitems" || destination == "drafts" || destination == "junkemail" {
		var folder struct {
			ID string `json:"id"`
		}
		if err := g.json("GET", "/me/mailFolders/"+url.PathEscape(destination)+"?$select=id", nil, &folder); err != nil {
			return Receipt{}, err
		}
		destination = folder.ID
	}
	if destination == "" || strings.HasPrefix(destination, "graph:") || state.Folder != destination {
		return Receipt{}, fmt.Errorf("message is not confirmed in its destination")
	}
	return Receipt{Mutation: change, After: state}, nil
}

// NativeOperationService resolves a merged view to the originating provider;
// callers journal native identities and never submit synthetic merged UIDs.
func (u *Unified) NativeOperationService(key string) (Service, error) {
	for _, source := range u.sources {
		if !strings.EqualFold(source.Key, key) {
			continue
		}
		service, _, err := source.connect()
		return service, err
	}
	return nil, errors.New("the message's account is no longer available")
}
