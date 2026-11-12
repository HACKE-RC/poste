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
	m.query = "older query"
	m.requestSearchExcerpts()
	oldBatch := m.searchExcerpts.pending
	m.query = "headshot"
	if m.requestSearchExcerpts() == nil {
		t.Fatal("results did not start excerpt reads")
	}
	if m.requestSearchExcerpts() != nil {
		t.Fatal("rows were read twice")
	}
	key := m.searchExcerptKey(m.messages[0])
	image := findSearchExcerpt(mailbox.Letter{HTML: `<img alt="Dylan headshot">`}, searchHighlightsFor(m.query).body)
	image.done, image.downloadOK = true, true
	next, _ := m.Update(searchExcerptResult{batch: oldBatch, rows: []searchExcerptAnswer{{key, image}}})
	m = next.(Model)
	if strings.Contains(ansi.Strip(m.messageList(m.listWidth(), m.contentHeight())), "Dylan") {
		t.Fatal("an excerpt for an older query was shown")
	}
	next, _ = m.Update(searchExcerptResult{batch: m.searchExcerpts.pending, rows: []searchExcerptAnswer{{key, image}}})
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

func TestVisibleHeaderMatchDoesNotClaimHiddenContent(t *testing.T) {
	for _, msg := range []mailbox.Message{
		{UID: 1, Subject: "Friday plans"},
		{UID: 2, From: "Friday studio"},
		{UID: 3, Address: "friday@example.test"},
	} {
		m := fixture(t)
		m.query = "Friday"
		plain := func(s string) string { return s }
		for _, done := range []bool{false, true} {
			m.searchExcerpts = searchExcerptState{
				query: m.query,
				rows: map[string]searchExcerpt{
					m.searchExcerptKey(msg): {done: done, downloadOK: done},
				},
			}
			if row := m.searchExcerptRow(msg, 40, plain, plain); row != "" {
				t.Fatalf("visible header match received an unrelated explanation: %q", row)
			}
		}
		// An actual body hit remains useful context even when the header matches.
		hit := findSearchExcerpt(mailbox.Letter{Body: "Meet on Friday afternoon"}, searchHighlightsFor(m.query).body)
		hit.done, hit.downloadOK = true, true
		m.searchExcerpts.rows[m.searchExcerptKey(msg)] = hit
		if row := ansi.Strip(m.searchExcerptRow(msg, 40, plain, plain)); !strings.Contains(row, "Friday") {
			t.Fatal("visible header suppressed an actual body match")
		}
	}
}

func TestReaderSearchNoteTracksOpenedMessage(t *testing.T) {
	m := fixture(t)
	m.width, m.height = 140, 40
	m.query = "headshot"
	first := mailbox.Letter{Message: m.messages[0], HTML: `<p>Conference news</p><img alt="Dylan headshot">`, HTMLKnown: true}
	second := mailbox.Letter{Message: m.messages[1], HTML: `<p>Workshop news</p><img alt="Morgan headshot">`, HTMLKnown: true}
	m.messages = []mailbox.Message{first.Message, second.Message}
	m.letter = &first
	m.updateBody()
	source, top, height := m.readerFind.source, m.readerBodyTop(), m.readerBodyHeight()
	m.requestSearchExcerpts()
	reader := func() string { return ansi.Strip(m.reader(m.readerWidth(), m.contentHeight())) }
	if strings.Contains(reader(), "Dylan headshot") {
		t.Fatal("hidden content appeared before its excerpt was available")
	}
	complete := func(letter mailbox.Letter) {
		excerpt := findSearchExcerpt(letter, searchHighlightsFor(m.query).body)
		excerpt.done, excerpt.downloadOK = true, true
		next, _ := m.Update(searchExcerptResult{batch: m.searchExcerpts.pending, rows: []searchExcerptAnswer{{m.searchExcerptKey(letter.Message), excerpt}}})
		m = next.(Model)
	}
	complete(first)
	if !strings.Contains(reader(), "Dylan headshot") {
		t.Fatal("opened email did not explain its hidden image match")
	}
	if m.readerFind.source != source || m.readerBodyTop() != top || m.readerBodyHeight() != height {
		t.Fatal("the note changed message text or reader hit coordinates")
	}
	complete(second)
	if strings.Contains(reader(), "Morgan headshot") {
		t.Fatal("an unrelated result changed the open email's note")
	}
	m.showLetter(second)
	if !strings.Contains(reader(), "Morgan headshot") || strings.Contains(reader(), "Dylan headshot") {
		t.Fatal("note did not follow the opened message")
	}
	m.focus = paneReader
	m.startReaderFind()
	if strings.Contains(reader(), "Morgan headshot") {
		t.Fatal("note displaced the find-in-message input")
	}
	m, _ = key(m, "esc")
	if !strings.Contains(reader(), "Morgan headshot") {
		t.Fatal("closing find did not restore the search note")
	}
	m.query = "different"
	if strings.Contains(reader(), "Morgan headshot") {
		t.Fatal("old query's note survived changing the search")
	}
	m.query = ""
	if strings.Contains(reader(), "Morgan headshot") {
		t.Fatal("note survived clearing the search")
	}
}

func TestReaderSearchNoteFitsAndMasksPrivateText(t *testing.T) {
	m := fixture(t)
	m.query = "headshot"
	letter := mailbox.Letter{Message: m.letter.Message, HTML: `<img alt="Send headshot to private@example.test">`}
	excerpt := findSearchExcerpt(letter, searchHighlightsFor(m.query).body)
	excerpt.done, excerpt.downloadOK = true, true
	m.searchExcerpts = searchExcerptState{query: m.query, rows: map[string]searchExcerpt{m.searchExcerptKey(letter.Message): excerpt}}
	m.prefs.HideEmailAddresses = true
	for _, width := range []int{18, 32, 74} {
		note := ansi.Strip(m.readerSearchMatchNote(width))
		if ansi.StringWidth(note) > width || !strings.Contains(note, "headshot") || strings.Contains(note, "private@example.test") {
			t.Fatalf("width=%d note clipped the hit, overflowed or leaked an address: %q", width, note)
		}
	}
	other := letter
	other.UID++
	m.thread.open, m.thread.letter = true, &other
	if m.readerSearchMatchNote(74) != "" {
		t.Fatal("conversation reply inherited a different message's explanation")
	}
}
