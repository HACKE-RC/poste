package ui

import (
	"context"

	"github.com/hacke-rc/poste/internal/mailbox"
)

// abandonable is provider work whose answer is wanted only while key still
// describes what the Model shows. Once it does not, the work is cancelled, so
// the provider stops instead of finishing a request nobody will read.
type abandonable[K comparable] struct {
	key    K
	ctx    context.Context
	cancel context.CancelFunc
}

// begin replaces whatever was running with new work for key.
func (a *abandonable[K]) begin(key K) context.Context {
	a.stop()
	a.key = key
	a.ctx, a.cancel = context.WithCancel(context.Background())
	return a.ctx
}

// during returns the context of the work running for key, beginning it when
// nothing is. Requests that belong together, or that ask again for what is
// already on its way, share one context and are abandoned together.
func (a *abandonable[K]) during(key K) context.Context {
	if a.cancel == nil || a.key != key {
		return a.begin(key)
	}
	return a.ctx
}

func (a *abandonable[K]) stop() {
	if a.cancel != nil {
		a.cancel()
		a.ctx, a.cancel = nil, nil
	}
}

// mailView identifies the listing on screen.
type mailView struct {
	account, folder, query string
}

func (m Model) mailView() mailView {
	return mailView{m.email, m.folderPath(), m.effectiveQuery()}
}

// readTarget identifies one message of a listing.
type readTarget struct {
	view          mailView
	uid, validity uint32
	remoteID      string
}

func (m Model) readTarget(message mailbox.Message) readTarget {
	return readTarget{m.mailView(), message.UID, message.Validity, message.RemoteID}
}

// previewContext is the context of the read that fills the reader with
// message. It lasts for as long as that message stays selected, so a refresh
// asking for the same message again joins the read instead of restarting it.
func (m *Model) previewContext(message mailbox.Message) context.Context {
	return m.previewRead.during(m.readTarget(message))
}

// abandonSuperseded stops provider work whose result nobody would look at.
// What the Model shows changes in many handlers; Update calls this after each
// message, which covers all of them.
func (m *Model) abandonSuperseded() {
	if m.searchListing.key != m.loadToken {
		m.searchListing.stop()
	}
	if m.notificationLookup.key != m.previewToken {
		m.notificationLookup.stop()
	}
	if m.threadRead.key != m.thread.readToken {
		m.threadRead.stop()
	}
	if selected, ok := m.selected(); !ok || m.previewRead.key != m.readTarget(selected) {
		m.previewRead.stop()
	}
	view := m.mailView()
	if m.lookahead.key != view {
		m.lookahead.stop()
	}
	if m.excerptRead.key != view {
		m.excerptRead.stop()
	}
}
