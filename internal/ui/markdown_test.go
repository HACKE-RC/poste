package ui

import (
	"strings"
	"testing"

	"github.com/hacke-rc/poste/internal/mailbox"

	"github.com/charmbracelet/x/ansi"
)

// A plain-text body written in Markdown is drawn like styled mail: no
// markup left over, links numbered, raw HTML dropped. Ordinary plain mail,
// even with a dash or one bold word, keeps its lines as written.
func TestPlainMarkdownMailIsRendered(t *testing.T) {
	t.Setenv("POSTE_NO_IMAGES", "1")
	m := fixture(t)
	m.width, m.height = 130, 50
	read := func(body string) string {
		m.letter = &mailbox.Letter{Message: m.messages[0], Body: body}
		m.updateBody()
		return ansi.Strip(m.viewport.GetContent())
	}

	got := read("## Release v2.4\n\nAdds **hover** and fixes the `z` hang.\n\n- Toasts\n- Resize\n\n```\nmake test\n```\n\n| OS | Status |\n|---|---|\n| Linux | ok |\n\nSee [the notes](https://example.com/notes).\n<script>alert(1)</script>\n--\nThe team\n")
	for _, want := range []string{"Release v2.4", "Adds hover and fixes the z hang.", "• Toasts", "make test", "OS", "│", "See the notes [1]", "--\nThe team"} {
		if !strings.Contains(got, want) {
			t.Errorf("rendered Markdown lacks %q:\n%s", want, got)
		}
	}
	for _, markup := range []string{"##", "**", "`", "```", "](", "|---", "alert", "<script"} {
		if strings.Contains(got, markup) {
			t.Errorf("rendered Markdown shows %q:\n%s", markup, got)
		}
	}
	if len(m.readerLinks) != 1 || m.readerLinks[0] != "https://example.com/notes" {
		t.Errorf("links %q", m.readerLinks)
	}

	plain := "Hi Sam,\n\nThe meeting moved to 3pm - see you there. It is **really** on.\n\n- Anna\n"
	if got := read(plain); !strings.Contains(got, "It is **really** on.") || !strings.Contains(got, "- Anna") {
		t.Errorf("plain mail was restyled:\n%s", got)
	}

	// Settings › Reading can turn it off: the body shows as written.
	m.prefs.RenderMarkdown = false
	if got := read("## Release v2.4\n\n- Toasts\n"); !strings.Contains(got, "## Release v2.4") {
		t.Errorf("Markdown was formatted with the setting off:\n%s", got)
	}
}
