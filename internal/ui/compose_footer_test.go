package ui

import (
	"fmt"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"poste/internal/mailbox"
)

func TestComposerModeGuidanceFitsBelowActions(t *testing.T) {
	for _, width := range []int{60, 80, 120} {
		for _, height := range []int{18, 24, 36} {
			t.Run(fmt.Sprintf("%dx%d", width, height), func(t *testing.T) {
				m := privacyFixture(t)
				m.width, m.height = width, height
				m.prefs.VimBindings = true
				m.openDraft(mailbox.Draft{To: "friend@example.com", Body: "Draft body"})
				m.setStatus("Draft saved · conflict: draft changed remotely; local changes were kept as a conflict", true)
				firstBodyRow := -1
				for _, normal := range []bool{false, true} {
					m.vim.normal = normal
					frame := ansi.Strip(m.View())
					rows := strings.Split(frame, "\n")
					if len(rows) != height {
						t.Fatalf("frame height=%d want %d", len(rows), height)
					}
					actionRow, modeRow, bodyRow := -1, -1, -1
					for i, row := range rows {
						if ansi.StringWidth(row) != width {
							t.Fatalf("row %d width=%d", i, ansi.StringWidth(row))
						}
						if strings.Contains(row, "Ctrl+X") {
							actionRow = i
						}
						if strings.Contains(row, "VIM ") {
							modeRow = i
						}
						if strings.Contains(row, "Draft body") {
							bodyRow = i
						}
					}
					if actionRow < 0 || modeRow <= actionRow || modeRow >= height-1 {
						t.Fatalf("missing lower mode guidance: %s", frame)
					}
					for _, row := range rows[modeRow+1:] {
						if strings.Contains(row, "Ctrl+") || strings.Contains(row, "hjkl") || strings.Contains(row, "Esc") {
							t.Fatal("shortcut appeared below Vim mode row")
						}
					}
					if bodyRow < 0 {
						t.Fatal("footer displaced entire message body")
					}
					if firstBodyRow >= 0 && firstBodyRow != bodyRow {
						t.Fatal("mode change moved message body")
					}
					firstBodyRow = bodyRow
				}
			})
		}
	}
}
