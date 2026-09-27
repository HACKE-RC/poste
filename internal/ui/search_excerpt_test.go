package ui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"poste/internal/mailbox"
)

func TestSearchExcerptExplainsWhereTheMatchIs(t *testing.T) {
	pattern := searchHighlightsFor(`"headshot"`).body
	for _, tc := range []struct {
		name   string
		letter mailbox.Letter
		where  string
		hit    string
		found  bool
	}{
		{"text body wins", mailbox.Letter{Body: "Please send a headshot today", HTML: `<img alt="Dylan headshot">`}, "", "headshot", true},
		{"visible HTML text", mailbox.Letter{HTML: "<p>Your <b>Headshot</b> is ready</p>"}, "", "Headshot", true},
		{"hidden image description", mailbox.Letter{Body: "Config is next month", HTML: `<p>Config</p><img src="a.png" alt="Dylan headshot"/>`}, "image", "headshot", true},
		{"link target", mailbox.Letter{HTML: `<a href="https://example.com/headshot.png">photo</a>`}, "link", "headshot", true},
		{"attachment name", mailbox.Letter{Body: "See attached", Attachments: []mailbox.Attachment{{Name: "headshot.jpg"}}}, "attachment", "headshot", true},
		{"nowhere Poste can see", mailbox.Letter{Body: "Nothing relevant", HTML: "<p>Nothing</p>"}, "", "", false},
	} {
		got := findSearchExcerpt(tc.letter, pattern)
		if got.found != tc.found || got.where != tc.where || got.hit != tc.hit {
			t.Errorf("%s: got found=%v where=%q hit=%q", tc.name, got.found, got.where, got.hit)
		}
	}
	long := strings.Repeat("word ", 40) + "headshot" + strings.Repeat(" tail", 40)
	got := findSearchExcerpt(mailbox.Letter{Body: long}, pattern)
	if !strings.HasPrefix(got.before, "…") || !strings.HasSuffix(got.after, "…") || !strings.HasSuffix(got.before, " ") {
		t.Fatalf("long context not trimmed around the hit: %q|%q|%q", got.before, got.hit, got.after)
	}
}

func TestSearchResultRowShowsExcerptAndStaysClickable(t *testing.T) {
	m := fixture(t)
	m.query = "headshot"
	m.messages = []mailbox.Message{{UID: 1, From: "Figma", Subject: "Config is next month"}, {UID: 2, From: "Readwise", Subject: "Wisereads"}}
	m.cursor = 0
	if m.requestSearchExcerpts() == nil {
		t.Fatal("results did not start excerpt reads")
	}
	if m.requestSearchExcerpts() != nil {
		t.Fatal("rows were read twice")
	}
	key := m.searchExcerptKey(m.messages[0])
	image := findSearchExcerpt(mailbox.Letter{HTML: `<img alt="Dylan headshot">`}, searchHighlightsFor(m.query).body)
	image.done, image.downloadOK = true, true
	next, _ := m.Update(searchExcerptResult{query: "older query", key: key, excerpt: image})
	m = next.(Model)
	if strings.Contains(ansi.Strip(m.messageList(m.listWidth(), m.contentHeight())), "Dylan") {
		t.Fatal("an excerpt for an older query was shown")
	}
	next, _ = m.Update(searchExcerptResult{query: m.query, key: key, excerpt: image})
	m = next.(Model)
	list := ansi.Strip(m.messageList(m.listWidth(), m.contentHeight()))
	if !strings.Contains(list, "image: Dylan headshot") || !strings.Contains(list, "finding the match…") {
		t.Fatalf("excerpt rows missing:\n%s", list)
	}
	// The excerpt is part of its row: clicking it selects that message.
	top := mailTopPadding + m.listHeaderHeight()
	next, _ = m.Update(tea.MouseMsg{X: 25, Y: top + m.rowHeight() + 2, Button: tea.MouseButtonLeft, Action: tea.MouseActionPress})
	if next.(Model).cursor != 1 {
		t.Fatalf("clicking the second row's excerpt selected %d", next.(Model).cursor)
	}
	m.query = ""
	if m.searchExcerptsActive() || strings.Contains(ansi.Strip(m.messageList(m.listWidth(), m.contentHeight())), "Dylan") {
		t.Fatal("excerpt line outlived the search")
	}
}
