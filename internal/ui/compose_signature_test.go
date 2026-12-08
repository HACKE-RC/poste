package ui

import (
	"strings"
	"testing"

	"github.com/hacke-rc/poste/internal/account"
	"github.com/hacke-rc/poste/internal/mailbox"
)

func TestComposeSignaturePlacesCursorAtTop(t *testing.T) {
	m := fixture(t)
	m.identities = []account.Identity{{
		Email:     m.email,
		Signature: "Best,\nJane",
	}}

	// Reply opens with focus directly in the body above the signature.
	m.startCompose(true)
	if m.body.Line() != 0 {
		t.Fatalf("reply with signature opened on line %d, want 0", m.body.Line())
	}
	if col := m.body.LineInfo().CharOffset; col != 0 {
		t.Fatalf("reply with signature opened at column %d, want 0", col)
	}
	m, _ = key(m, "Hello")
	if got := m.body.Value(); !strings.HasPrefix(got, "Hello\n\n-- \nBest,\nJane") {
		t.Fatalf("typing in reply did not insert before signature: %q", got)
	}

	// New message also starts the body cursor at line 0 above the signature.
	m.mode = modeMail
	m.startCompose(false)
	m.focusCompose(2)
	if m.body.Line() != 0 {
		t.Fatalf("new message with signature opened on line %d, want 0", m.body.Line())
	}
	m, _ = key(m, "Hi there")
	if got := m.body.Value(); !strings.HasPrefix(got, "Hi there\n\n-- \nBest,\nJane") {
		t.Fatalf("typing in new message did not insert before signature: %q", got)
	}

	// Opening a draft containing only a signature also places the cursor at line 0.
	m.openDraft(mailbox.Draft{Body: "\n\n--\nJane"})
	m.focusCompose(2)
	if m.body.Line() != 0 {
		t.Fatalf("draft with signature opened on line %d, want 0", m.body.Line())
	}
	m, _ = key(m, "First line")
	if got := m.body.Value(); got != "First line\n\n--\nJane" {
		t.Fatalf("typing in draft did not insert before signature: %q", got)
	}
}
