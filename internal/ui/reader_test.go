package ui

import (
	"testing"

	"github.com/hacke-rc/poste/internal/mailbox"
)

func TestShowLetterOriginalHTMLRespectsPrivacyAndAvoidsRedundantImageRender(t *testing.T) {
	t.Setenv("TERM", "xterm-kitty")
	t.Setenv("TMUX", "")
	t.Setenv("POSTE_NO_IMAGES", "")

	letter := mailbox.Letter{
		Message: mailbox.Message{UID: 42, Validity: 1, From: "Mira", Subject: "HTML note"},
		Body:    "Plain fallback",
		HTML:    "<p>Hello world</p>",
	}

	t.Run("skips toggleHTML when HideEmailAddresses is enabled", func(t *testing.T) {
		m := fixture(t)
		m.prefs.OriginalHTML = true
		m.prefs.HideEmailAddresses = true
		m.status = ""

		_ = m.showLetter(letter)
		if m.html.original {
			t.Fatal("original HTML enabled while HideEmailAddresses is on")
		}
		if m.status != "" {
			t.Fatalf("unexpected status spam on message selection: %q", m.status)
		}
	})

	t.Run("opens original HTML without wasted renderImages call", func(t *testing.T) {
		m := fixture(t)
		m.prefs.OriginalHTML = true
		m.prefs.HideEmailAddresses = false
		beforeImageToken := m.imageToken

		cmd := m.showLetter(letter)
		if m.html.cancel != nil {
			defer m.html.cancel()
		}
		if !m.html.original || cmd == nil {
			t.Fatal("expected original HTML render to start")
		}
		// Only renderHTML -> resetImages should bump imageToken, not an extra renderImages() beforehand.
		if m.imageToken != beforeImageToken+1 {
			t.Fatalf("expected single imageToken bump, got %d -> %d", beforeImageToken, m.imageToken)
		}
	})
}
