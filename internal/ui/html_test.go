package ui

import (
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"
	"poste/internal/mailbox"
)

func TestStyledHTMLStructureAndSanitization(t *testing.T) {
	profile := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.TrueColor)
	t.Cleanup(func() { lipgloss.SetColorProfile(profile) })
	raw := `<h1>A proper heading</h1><p>Hello <b>important</b> and <em>emphasis</em>.</p><ol><li>First item</li><li>Second item</li></ol><table><tr><th>Item</th><th>Total</th></tr><tr><td>Coffee</td><td>$12</td></tr></table><p><a href="https://example.com/notes">Read notes</a></p><pre>  code
    indentation</pre><p hidden>preheader</p><script>secret</script><blockquote>old reply</blockquote>`
	for _, width := range []int{22, 40, 80} {
		text := styledHTML(raw, width, true)
		plain := ansi.Strip(text)
		for _, want := range []string{"A proper heading", "important", "1. First item", "2. Second item", "Coffee", "$12", "Read notes [1]", "example.com/notes", "    indentation", "Quoted history"} {
			if !strings.Contains(plain, want) {
				t.Fatalf("missing %q at width %d: %s", want, width, plain)
			}
		}
		for _, bad := range []string{"preheader", "secret", "old reply", "<h1>"} {
			if strings.Contains(plain, bad) {
				t.Fatalf("unwanted %s", bad)
			}
		}
		if text == plain {
			t.Fatal("no terminal styling")
		}
		for _, line := range strings.Split(text, "\n") {
			if ansi.StringWidth(line) > width {
				t.Fatalf("HTML exceeds width %d: %q", width, line)
			}
		}
	}
	tracking := "https://clicks.example.com/ss/c/" + strings.Repeat("opaque", 90) + "?token=secret"
	preview := styledHTML(`<a href="`+tracking+`">Continue</a>`, 40, false)
	if strings.Contains(ansi.Strip(preview), "opaque") || !strings.Contains(preview, "\x1b]8;;"+tracking+"\x1b\\") {
		t.Fatal("tracking URL cluttered text or lost its hyperlink destination")
	}
	text := styledHTML("<p>\x1b]52;c;secret\aHello</p><a href='javascript:bad()'>bad link</a>", 40, false)
	if strings.Contains(text, "52;c") || strings.Contains(text, "javascript:") {
		t.Fatal("terminal control or unsafe link survived")
	}
}

func TestOriginalHTMLToggleAndStaleResults(t *testing.T) {
	t.Setenv("TERM", "xterm-kitty")
	t.Setenv("TMUX", "")
	t.Setenv("POSTE_NO_IMAGES", "")
	m := fixture(t)
	m.letter.HTML = "<h1>Current message</h1>" + strings.Repeat("<p>Long message</p>", 60)
	m.updateBody()
	m.viewport.SetYOffset(14)
	m, cmd := key(m, "H")
	if cmd == nil || !m.html.original || !m.html.loading || !strings.Contains(m.viewport.View(), "Long message") {
		t.Fatal("styled text disappeared during rendering")
	}
	token := m.html.token
	n, _ := m.Update(htmlResult{token: token, content: "original pixels"})
	m = n.(Model)
	if !strings.Contains(m.viewport.View(), "original pixels") {
		t.Fatal("original view missing")
	}
	m, _ = key(m, "H")
	if m.html.original || m.viewport.YOffset != 14 {
		t.Fatal("toggle lost styled reading position")
	}
	n, _ = m.Update(htmlResult{token: token, content: "stale"})
	if strings.Contains(n.(Model).viewport.View(), "stale") {
		t.Fatal("stale HTML replaced text")
	}
	m, _ = key(m, "H")
	token = m.html.token
	m, _ = key(m, "A")
	n, _ = m.Update(htmlResult{token: token, protocol: "stale graphics"})
	if n.(Model).imageProtocol == "stale graphics" {
		t.Fatal("HTML overwrote attachment preview")
	}
	m.resetAttachments()
	m.resetHTML()
}

func TestHTMLFallbackAndThreadTarget(t *testing.T) {
	t.Setenv("POSTE_NO_IMAGES", "1")
	m := fixture(t)
	m.thread.open = true
	m.thread.letter = &mailbox.Letter{HTML: "<h1>The opened reply</h1>", HTMLKnown: true}
	m.updateBody()
	if !strings.Contains(m.viewport.View(), "The opened reply") || strings.Contains(m.viewport.View(), "weekend escape") {
		t.Fatal("styled reader targeted inbox instead of reply")
	}
	m, cmd := key(m, "H")
	if cmd != nil || m.html.original || !strings.Contains(m.status, "Kitty") {
		t.Fatal("non-Kitty did not keep styled fallback")
	}
	_, _ = m.Update(tea.WindowSizeMsg{Width: 65, Height: 30})
}
