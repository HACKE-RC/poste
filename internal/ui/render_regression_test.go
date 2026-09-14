package ui

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"
)

func TestNestedHTMLStylesHaveNoLiteralStyleCodes(t *testing.T) {
	previous := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.TrueColor)
	t.Cleanup(func() { lipgloss.SetColorProfile(previous) })
	for _, body := range []string{
		`<p>English only</p><a href="https://example.com/help"><img alt="Say 'Hi' to Tia"></a>`,
		`<p>कृपया अपना अनुभव साझा करें हमारी सेवाओं को बेहतर बनाने में हमारी सहायता करें।</p><a href="https://example.com/help"><img alt="Say 'Hi' to Tia"></a>`,
		`<a href="https://example.com/help"><span style="color:#888"><strong>Nested label</strong></span></a>`,
		`<u><strong>Underlined emphasis</strong></u><del><em>Deleted emphasis</em></del>`,
	} {
		text := styledHTML(body, 70, false)
		if plain := ansi.Strip(text); strings.Contains(plain, "[0m") || strings.Contains(plain, "[38;") {
			t.Errorf("Visible style codes: %q", plain)
		}
	}
}

func TestFrameRepaintWithIndicText(t *testing.T) {
	if os.Getenv("POSTE_TERMINAL_TEST") != "1" {
		t.Skip("set POSTE_TERMINAL_TEST=1 for terminal replay")
	}
	previous := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.TrueColor)
	t.Cleanup(func() { lipgloss.SetColorProfile(previous) })
	dir := t.TempDir()
	// Prime the screen with stale rows, then replay a partial repaint exactly as
	// Bubble Tea does: identical rows only move down; changed rows are emitted.
	old := paintFrame("poste\nInbox\nपहले वाला संदेश\nold message", 40, 8)
	newFrame := paintFrame("poste\nInbox\nकृपया अपना अनुभव साझा करें।\nnew message", 40, 8)
	oldLines, newLines := strings.Split(old, "\n"), strings.Split(newFrame, "\n")
	var stream strings.Builder
	stream.WriteString("\x1b[H" + strings.Join(oldLines, "\r\n"))
	// The repaint must target the correct rows and cover the Hindi line.
	stream.WriteString("\x1b[H")
	for i, line := range newLines {
		if oldLines[i] != line {
			stream.WriteString(line)
			if i < len(newLines)-1 {
				stream.WriteString("\r\n")
			}
		} else if i < len(newLines)-1 {
			stream.WriteString("\n")
		}
	}
	path := filepath.Join(dir, "frame.ansi")
	if err := os.WriteFile(path, []byte(stream.String()), 0600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("uv", "run", "--with", "pyte==0.8.2", "python", "-c", `import pyte,sys
s=pyte.Screen(40,8); pyte.Stream(s).feed(open(sys.argv[1], newline='').read())
assert s.display[1].strip()=='Inbox',repr(s.display)
assert 'new message' in s.display[3],repr(s.display)
for x in range(40):
 assert s.buffer[2][x].bg=='181b20',f'unpainted Hindi cell {x}: {s.buffer[2][x]}'
`, path)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("terminal replay: %v\n%s", err, out)
	}
}
