package ui

import (
	"strings"
	"testing"
	"time"

	"github.com/hacke-rc/poste/internal/mailbox"

	"github.com/charmbracelet/x/ansi"
)

// Each feature's setting turns it off: no hover tint, no live matches, no
// spelling check and no new-mail toast. Every one is on by default.
func TestFeatureSettingsTurnTheirFeatureOff(t *testing.T) {
	m := fixture(t)
	m.width, m.height = 120, 34
	p := m.prefs
	if !p.HoverHighlight || !p.LiveSearch || !p.SpellCheck || !p.MailToasts || !p.RenderMarkdown {
		t.Fatalf("a feature is off by default: %+v", p)
	}
	for section, ids := range map[menuKind][]string{
		menuAppearance: {"hover"}, menuReading: {"markdown", "live-search"},
		menuComposing: {"editor", "spelling"}, menuNotifications: {"mail-toasts"},
	} {
		for _, id := range ids {
			found := false
			for _, s := range m.settings(section) {
				found = found || s.id == id
			}
			if !found {
				t.Errorf("%s has no %q setting", section, id)
			}
		}
	}

	m.prefs.HoverHighlight = false
	m.pointer, m.pointerIn = screenPoint{30, 6}, true
	if _, ok := m.hovered(func() zones { _, z := m.screen(); return z }()); ok {
		t.Error("hover tint with the setting off")
	}

	m.prefs.LiveSearch = false
	m.startSearch()
	m.search.SetValue("Dinner")
	if cmd := m.requestSpotlight(); cmd != nil {
		t.Error("live matches were requested with the setting off")
	}
	if !strings.Contains(ansi.Strip(m.frame()), "Live matches are off") {
		t.Error("the popup does not say live matches are off")
	}
	m.searching = false

	m.prefs.SpellCheck = false
	m.mode = modeCompose
	m.body.SetValue("Helo wrld")
	if m.checkSpelling() != nil {
		t.Error("spelling was checked with the setting off")
	}
	m.mode = modeMail

	m.prefs.MailToasts = false
	shown := append([]mailbox.Message(nil), m.messages...)
	arrival := shown[0]
	arrival.UID, arrival.GmailID, arrival.Date = 9002, "new", shown[0].Date.Add(time.Hour)
	for _, msg := range shown {
		if msg.Date.After(arrival.Date) {
			arrival.Date = msg.Date.Add(time.Hour)
		}
	}
	m.displayedKey = m.pageKey()
	m.messages = append([]mailbox.Message{arrival}, shown...)
	m.announceArrivals(loaded{}, m.displayedKey, shown)
	if len(m.toasts) != 0 {
		t.Errorf("new mail was announced with the setting off: %+v", m.toasts)
	}
	m.prefs.MailToasts = true
	if m.announceArrivals(loaded{}, m.displayedKey, shown); len(m.toasts) != 1 {
		t.Fatal("setup: the arrival is not announced with the setting on")
	}
}
