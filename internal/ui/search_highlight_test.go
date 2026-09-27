package ui

import (
	"regexp"
	"strings"
	"testing"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"
	"poste/internal/mailbox"
)

func TestSearchHighlightsRouteTermsByField(t *testing.T) {
	h := searchHighlightsFor(`weekly -spam from:alex subject:"q3 plan" is:unread label:work OR (budget)`)
	for _, tc := range []struct {
		name    string
		pattern *regexp.Regexp
		text    string
		want    []string
	}{
		{"subject", h.subject, "Weekly Q3 plan budget from alex about spam, unread work", []string{"Weekly", "Q3 plan", "budget"}},
		{"sender", h.sender, "Alex weekly q3 plan spam", []string{"Alex", "weekly"}},
		{"body", h.body, "weekly alex q3 plan budget spam work", []string{"weekly", "budget"}},
	} {
		if got := tc.pattern.FindAllString(tc.text, -1); strings.Join(got, "|") != strings.Join(tc.want, "|") {
			t.Errorf("%s matches = %q; want %q", tc.name, got, tc.want)
		}
	}
	if searchHighlightsFor("is:unread -from:alex has:attachment").subject != nil {
		t.Fatal("filters and negated terms produced highlights")
	}
}

func TestSearchHighlightMarksResultsWithoutChangingText(t *testing.T) {
	previous := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.TrueColor)
	t.Cleanup(func() { lipgloss.SetColorProfile(previous) })
	m := fixture(t)
	m.query = "weekly"
	m.messages = []mailbox.Message{{UID: 1, From: "Alex", Subject: "Weekly report, weekly notes"}}
	m.cursor = 0
	list := m.messageList(m.listWidth(), m.contentHeight())
	hit := searchHitStyle()
	if strings.Count(list, hit.Render("Weekly")) != 1 || strings.Count(list, hit.Render("weekly")) != 1 {
		t.Fatalf("result subject hits were not marked:\n%q", list)
	}
	m.query = ""
	plain := m.messageList(m.listWidth(), m.contentHeight())
	row := func(list string) string {
		for _, line := range strings.Split(ansi.Strip(list), "\n") {
			if strings.Contains(line, "Weekly report") {
				return line
			}
		}
		return ""
	}
	if row(list) == "" || row(list) != row(plain) || strings.Contains(plain, hit.Render("Weekly")) {
		t.Fatal("highlighting changed the row text or outlived the search")
	}
}
