package ui

import (
	"context"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/hacke-rc/poste/internal/mailbox"
)

// spotlightAt finds text inside the card and returns its cell.
func spotlightAt(t *testing.T, m Model, text string) (int, int) {
	t.Helper()
	card := false
	for y, line := range strings.Split(ansi.Strip(m.frame()), "\n") {
		card = card || strings.Contains(line, "╭")
		if i := strings.Index(line, text); card && i >= 0 {
			return ansi.StringWidth(line[:i]), y
		}
	}
	t.Fatalf("%q is not on screen:\n%s", text, ansi.Strip(m.frame()))
	return 0, 0
}

func spotlightClickAt(m Model, x, y int) Model {
	n, cmd := m.Update(mouseMsg{X: x, Y: y, Button: tea.MouseLeft, Action: mousePress})
	return runCmds(n.(Model), cmd)
}

// / opens search as a card over the dimmed mail: the cursor sits in its
// field, typing lists cached matches live without touching the applied
// search, Esc keeps the old one and Enter applies the new one.
func TestSpotlightSearchesLiveAndAppliesOnEnter(t *testing.T) {
	for _, width := range []int{60, 109, 140} {
		m := fixture(t)
		m.width, m.height = width, 30
		m.query = "weekly"
		m, cmd := key(m, "/")
		if !m.searching || !m.search.Focused() || cmd == nil {
			t.Fatal("slash did not open the spotlight")
		}
		x, y := spotlightAt(t, m, "/ weekly")
		if _, c := m.frameAndCursor(); c == nil || c.Y != y || c.X != x+2+len("weekly") {
			t.Fatalf("width %d: cursor %+v, field at %d,%d", width, c, x, y)
		}
		for _, row := range strings.Split(ansi.Strip(m.frame()), "\n") {
			if ansi.StringWidth(row) > width {
				t.Fatalf("width %d: row overflows: %q", width, row)
			}
		}

		m.search.SetValue("")
		m, cmd = key(m, "Dinner")
		m = runCmds(m, cmd)
		if m.query != "weekly" || len(m.spot.page.Messages) == 0 {
			t.Fatalf("typing changed the search or found nothing: query %q, matches %d", m.query, len(m.spot.page.Messages))
		}
		spotlightAt(t, m, "Arjun Pat")

		m, _ = key(m, "esc")
		if m.searching || m.query != "weekly" {
			t.Fatal("Esc changed the applied search")
		}
		m, _ = key(m, "/")
		if m.search.Value() != "weekly" {
			t.Fatal("cancelled edits came back")
		}
		m, _ = key(m, " report")
		if m, cmd = key(m, "enter"); m.searching || m.query != "weekly report" || cmd == nil {
			t.Fatal("Enter did not apply the query")
		}
	}
}

// Everything in the card answers a click: tabs pick the mailbox, a chip
// edits its filter and its × removes it, a suggestion completes, a match
// searches and opens that message, and a click outside closes the card.
func TestSpotlightMouse(t *testing.T) {
	m := fixture(t)
	m.width, m.height = 120, 34
	m.query = "from:a is:unread"
	m.startSearch()

	broad, _ := m.broadSearchFolder()
	x, y := spotlightAt(t, m, broad.Name)
	m = spotlightClickAt(m, x, y)
	if m.searchScopePath() != broad.Path || !m.searching {
		t.Fatalf("tab click: scope %q", m.searchScopePath())
	}

	x, y = spotlightAt(t, m, " is:unread ×")
	m = spotlightClickAt(m, x+len(" is:unread "), y) // its ×
	if m.search.Value() != "from:a" || m.query != "from:a is:unread" || !m.searching {
		t.Fatalf("× removed the wrong filter or applied: %q", m.search.Value())
	}
	x, y = spotlightAt(t, m, " from:a ×")
	m = spotlightClickAt(m, x+2, y)
	if !m.search.Focused() || m.search.Position() != len("from:a") {
		t.Fatal("a chip click did not edit its filter")
	}

	m.search.SetValue("is:st")
	m.search.CursorEnd()
	m.refreshSearchCompletions()
	x, y = spotlightAt(t, m, "is:starred")
	if m = spotlightClickAt(m, x, y); m.search.Value() != "is:starred " {
		t.Fatalf("suggestion click: %q", m.search.Value())
	}

	m.search.SetValue("Dinner")
	m.searchUI.scopePath = m.searchUI.homePath
	n, cmd := m.Update(tea.KeyPressMsg{Code: tea.KeyEnd})
	m = runCmds(n.(Model), cmd)
	x, y = spotlightAt(t, m, "Dinner on Saturday")
	m = spotlightClickAt(m, x, y)
	if item, ok := m.selected(); m.searching || m.query != "Dinner" || !ok || item.Subject != "Dinner on Saturday?" {
		t.Fatalf("match click: searching %v, query %q, selected %+v", m.searching, m.query, item)
	}

	m.startSearch()
	if m = spotlightClickAt(m, 0, m.height-1); m.searching || m.query != "Dinner" {
		t.Fatal("a click outside did not close the card")
	}
}

// With addresses hidden, the card shows none, even in the query.
func TestSpotlightHidesAddresses(t *testing.T) {
	m := fixture(t)
	m.width, m.height = 60, 18
	m.prefs.HideEmailAddresses = true
	m.query = "from:private-address@example.com"
	m.startSearch()
	if strings.Contains(ansi.Strip(m.frame()), "private-address") {
		t.Fatalf("an address showed:\n%s", ansi.Strip(m.frame()))
	}
}

// Clicking a non-first spotlight match lands on that exact message in both
// cached/same-query listings and live SearchPreviewer flows.
func TestSpotlightClickNonFirstMatch(t *testing.T) {
	t.Run("demo multiple matches", func(t *testing.T) {
		m := fixture(t)
		m.width, m.height = 120, 34
		m, cmd := key(m, "/")
		m = runCmds(m, cmd)
		m.search.SetValue("a")
		m.searchUI.scopePath = m.searchUI.homePath
		n, cmd := m.Update(tea.KeyPressMsg{Code: tea.KeyEnd})
		m = runCmds(n.(Model), cmd)
		if len(m.spot.page.Messages) < 2 {
			t.Fatalf("expected at least 2 spotlight matches, got %d", len(m.spot.page.Messages))
		}
		target := m.spot.page.Messages[1]
		x, y := spotlightAt(t, m, oneLine(target.Subject))
		m = spotlightClickAt(m, x, y)
		got, ok := m.selected()
		if m.searching || !ok || got.UID != target.UID {
			t.Fatalf("clicking 2nd match landed on %+v (cursor=%d), want UID %d (%q)", got, m.cursor, target.UID, target.Subject)
		}

		// Re-opening spotlight on the same query and clicking a third match also moves selection.
		m, cmd = key(m, "/")
		m = runCmds(m, cmd)
		if len(m.spot.page.Messages) >= 3 {
			third := m.spot.page.Messages[2]
			x, y = spotlightAt(t, m, oneLine(third.Subject))
			m = spotlightClickAt(m, x, y)
			got, ok = m.selected()
			if m.searching || !ok || got.UID != third.UID {
				t.Fatalf("clicking 3rd match on same query landed on %+v (cursor=%d), want UID %d (%q)", got, m.cursor, third.UID, third.Subject)
			}
		}
	})

	t.Run("live search previewer", func(t *testing.T) {
		m, provider := localPreviewFixture(t)
		m.width, m.height = 120, 34
		m.query = ""
		m.search.SetValue("")

		now := time.Now()
		localFirst := mailbox.Message{UID: 10, RemoteID: "r1", MessageID: "<r1@example.com>", From: "Alice", Subject: "Alpha First", Date: now}
		localSecond := mailbox.Message{UID: 11, RemoteID: "r2", MessageID: "<r2@example.com>", From: "Bob", Subject: "Alpha Second", Date: now.Add(-time.Minute)}
		liveFirst := localFirst
		liveFirst.UID = 210
		liveSecond := localSecond
		liveSecond.UID = 211

		provider.local = func(context.Context) (mailbox.Page, error) {
			return mailbox.Page{Messages: []mailbox.Message{localFirst, localSecond}, Total: 2}, nil
		}
		liveGate := make(chan struct{})
		provider.live = func(context.Context) (mailbox.Page, error) {
			<-liveGate
			return mailbox.Page{Messages: []mailbox.Message{liveFirst, liveSecond}, Total: 2}, nil
		}

		m, cmd := key(m, "/")
		m = runCmds(m, cmd)
		m.search.SetValue("Alpha")
		m.searchUI.scopePath = m.searchUI.homePath
		m.spot.token++
		m.spot.query, m.spot.scope = "Alpha", m.searchUI.homePath
		m.spot.page = mailbox.Page{Messages: []mailbox.Message{localFirst, localSecond}, Total: 2}
		m.spot.pending = false

		x, y := spotlightAt(t, m, "Alpha Second")
		next, clickCmd := m.Update(mouseMsg{X: x, Y: y, Button: tea.MouseLeft, Action: mousePress})
		m = next.(Model)
		if m.searching {
			t.Fatal("clicking match did not close spotlight")
		}
		if got, ok := m.selected(); !ok || got.RemoteID != localSecond.RemoteID || m.cursor != 1 {
			t.Fatalf("provisional selection landed on %+v (cursor=%d), want %q", got, m.cursor, localSecond.Subject)
		}

		// Deliver the authoritative provider page (with different display UIDs).
		close(liveGate)
		results := make(chan tea.Msg, 16)
		var run func(tea.Cmd)
		run = func(c tea.Cmd) {
			if c == nil {
				return
			}
			msg := c()
			if batch, ok := msg.(tea.BatchMsg); ok {
				for _, sub := range batch {
					run(sub)
				}
				return
			}
			if msg != nil {
				results <- msg
			}
		}
		go run(clickCmd)
		for {
			msg := <-results
			updated, _ := m.Update(msg)
			m = updated.(Model)
			if _, ok := msg.(loaded); ok {
				break
			}
		}
		if got, ok := m.selected(); !ok || got.RemoteID != liveSecond.RemoteID || m.cursor != 1 {
			t.Fatalf("authoritative search page landed on %+v (cursor=%d), want %q", got, m.cursor, liveSecond.Subject)
		}
	})
}

func TestSpotlightClicksRefreshLiveMatches(t *testing.T) {
	m := fixture(t)
	m.width, m.height = 120, 34
	m.query = "from:a is:unread"
	m, cmd := key(m, "/")
	m = runCmds(m, cmd)
	if m.spot.query != "from:a is:unread" || m.spot.scope != m.searchUI.homePath {
		t.Fatalf("initial spotlight state: query=%q scope=%q", m.spot.query, m.spot.scope)
	}

	// Clicking a scope tab refreshes live matches for the new scope.
	broad, ok := m.broadSearchFolder()
	if !ok {
		t.Fatal("fixture has no broad search folder")
	}
	x, y := spotlightAt(t, m, broad.Name)
	m = spotlightClickAt(m, x, y)
	if m.spot.scope != broad.Path || m.spot.pending {
		t.Fatalf("scope tab click left spotlight stale: scope=%q (want %q), pending=%v", m.spot.scope, broad.Path, m.spot.pending)
	}

	// Clicking × on a filter chip refreshes live matches for the trimmed query.
	x, y = spotlightAt(t, m, " is:unread ×")
	m = spotlightClickAt(m, x+len(" is:unread "), y)
	if m.search.Value() != "from:a" || m.spot.query != "from:a" || m.spot.pending {
		t.Fatalf("filter remove click left spotlight stale: value=%q spot.query=%q pending=%v", m.search.Value(), m.spot.query, m.spot.pending)
	}

	// Clicking a completion suggestion refreshes live matches for the completed query.
	m.searchUI.filterFocus = false
	m.search.Focus()
	m.search.SetValue("is:st")
	m.search.CursorEnd()
	m.refreshSearchCompletions()
	x, y = spotlightAt(t, m, "is:starred")
	m = spotlightClickAt(m, x, y)
	if m.spot.query != "is:starred" || m.spot.pending {
		t.Fatalf("completion click left spotlight stale: value=%q spot.query=%q pending=%v", m.search.Value(), m.spot.query, m.spot.pending)
	}
}
