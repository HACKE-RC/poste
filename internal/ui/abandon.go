package ui

import "context"

// abandonable is provider work whose answer is wanted only while token stays
// the Model's current one. Once the token has moved on the work is cancelled,
// so the provider stops instead of finishing a request nobody will read.
type abandonable struct {
	token  int
	ctx    context.Context
	cancel context.CancelFunc
}

// begin replaces whatever was running with new work for token.
func (a *abandonable) begin(token int) context.Context {
	a.stop()
	a.token = token
	a.ctx, a.cancel = context.WithCancel(context.Background())
	return a.ctx
}

func (a *abandonable) stop() {
	if a.cancel != nil {
		a.cancel()
		a.ctx, a.cancel = nil, nil
	}
}

// abandonSuperseded stops provider work whose result no handler would accept.
// Tokens move in many handlers; Update calls this after each message, which
// covers all of them.
func (m *Model) abandonSuperseded() {
	if m.searchListing.token != m.loadToken {
		m.searchListing.stop()
	}
	if m.notificationLookup.token != m.previewToken {
		m.notificationLookup.stop()
	}
}
