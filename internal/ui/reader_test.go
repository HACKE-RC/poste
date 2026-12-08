package ui

import (
	"strings"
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

func TestMoveDownAndEnterReadsImmediatelyAndSurvivesSamePageRefresh(t *testing.T) {
	m := fixture(t)
	m.demo = false
	m.online = true
	m.focus = paneList
	m.cursor = 0
	m.displayedKey = m.pageKey()
	m.pendingKey = m.displayedKey
	if len(m.messages) < 2 {
		t.Fatal("fixture needs at least 2 messages")
	}
	target := m.messages[1]

	// j moves to row 1 and arms the 60ms debounce tick (m.reading = true, letter = nil).
	m, _ = key(m, "j")
	if m.cursor != 1 || !m.reading || m.letter != nil {
		t.Fatalf("j did not start pending preview: cursor=%d reading=%v letter=%v", m.cursor, m.reading, m.letter)
	}

	// Hitting Enter immediately starts reading the message without waiting for previewDelay.
	m, enterCmd := key(m, "enter")
	if enterCmd == nil || m.focus != paneReader || !m.reading {
		t.Fatalf("Enter did not start immediate read: cmd=%v focus=%v reading=%v", enterCmd != nil, m.focus, m.reading)
	}
	readToken := m.previewToken

	// A same-page background refresh must not drop the in-flight previewToken.
	_ = m.loadPage(true)
	if m.previewToken != readToken || !m.reading {
		t.Fatalf("same-page refresh dropped in-flight read: token=%d (want %d) reading=%v", m.previewToken, readToken, m.reading)
	}

	// Executing the Enter command delivers readResult and renders the target message.
	m = runCmds(m, enterCmd)
	if m.reading || m.letter == nil || m.letter.UID != target.UID {
		t.Fatalf("Enter did not render next message: reading=%v letter=%v wantUID=%d", m.reading, m.letter, target.UID)
	}
}

func TestEnterOnUncachedOfflineMessageReconnectsAndShowsHint(t *testing.T) {
	m := cachedStartup(t)
	m.online = false
	m.restoring = false
	m.letter = nil
	m.reading = false
	m.messages[0].UID = 99999 // not present in m.store

	view := m.reader(80, 20)
	if !strings.Contains(view, "Message is not cached yet") {
		t.Fatalf("offline uncached reader showed wrong placeholder:\n%s", view)
	}

	m, cmd := key(m, "enter")
	if cmd == nil || !m.restoring {
		t.Fatalf("Enter on uncached offline message did not trigger reconnect: cmd=%v restoring=%v", cmd != nil, m.restoring)
	}
}

func TestScrollPastEndOfEmailShowsEndOfMessageHint(t *testing.T) {
	m := fixture(t)
	m.width, m.height = 120, 32
	m.focus = paneReader
	m.showLetter(mailbox.Letter{
		Message: mailbox.Message{UID: 77, Validity: 1, From: "Mira", Subject: "Short note"},
		Body:    "Just one short paragraph.",
	})
	if m.readerAtEndHint || strings.Contains(m.reader(80, 24), "End of message") {
		t.Fatal("end-of-message hint appeared before scrolling past the end")
	}

	// Scrolling down past the end shows the quiet end-of-message cue.
	m, _ = key(m, "j")
	if !m.readerAtEndHint || m.status != "End of message" || m.failure {
		t.Fatalf("scrolling past end did not set quiet hint: hint=%v status=%q failure=%v", m.readerAtEndHint, m.status, m.failure)
	}
	if !strings.Contains(m.reader(80, 24), "End of message") {
		t.Fatal("reader did not render End of message hint below short email")
	}

	// Scrolling back up clears the cue.
	m, _ = key(m, "k")
	if m.readerAtEndHint || m.status != "" {
		t.Fatalf("scrolling up did not clear end-of-message cue: hint=%v status=%q", m.readerAtEndHint, m.status)
	}
}
