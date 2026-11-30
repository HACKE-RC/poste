package ui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hacke-rc/poste/internal/mailbox"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

// Dropping files on the composer attaches them, whichever way the terminal
// pastes the paths; a paste that is not only existing files stays text.
func TestDroppingFilesOnTheComposerAttachesThem(t *testing.T) {
	dir := t.TempDir()
	contents := map[string]string{}
	write := func(name, data string) string {
		contents[name] = data
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(data), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	plan := write("Q3 plan.pdf", "plan")
	notes := write("it's notes.txt", "notes")
	photo := write("photo 1.jpg", "photo")

	for _, tc := range []struct {
		name, paste string
		want        []string
	}{
		{"single-quoted", "'" + plan + "'", []string{"Q3 plan.pdf"}},
		{"backslash-escaped, two files", strings.ReplaceAll(plan, " ", `\ `) + " " + strings.ReplaceAll(strings.ReplaceAll(notes, "'", `\'`), " ", `\ `), []string{"Q3 plan.pdf", "it's notes.txt"}},
		{"double-quoted with a newline after", `"` + photo + "\"\n", []string{"photo 1.jpg"}},
		{"file URIs, one per line", "file://" + strings.ReplaceAll(plan, " ", "%20") + "\r\nfile://" + strings.ReplaceAll(photo, " ", "%20"), []string{"Q3 plan.pdf", "photo 1.jpg"}},
		{"one missing file", "'" + plan + "' '" + filepath.Join(dir, "gone.pdf") + "'", nil},
		{"a folder", "'" + dir + "'", nil},
		{"unquoted path with a space", plan, nil},
		{"ordinary text", "see you at 5", nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := fixture(t)
			m, _ = key(m, "c")
			m.focusCompose(2)
			next, _ := m.Update(tea.PasteMsg{Content: tc.paste})
			m = next.(Model)
			var got []string
			for _, a := range m.draftFiles {
				got = append(got, a.Name)
				if string(a.Data) != contents[a.Name] {
					t.Fatalf("%s holds %q", a.Name, a.Data)
				}
			}
			if strings.Join(got, "|") != strings.Join(tc.want, "|") {
				t.Fatalf("attached %q, want %q", got, tc.want)
			}
			typed := strings.Contains(m.body.Value(), strings.TrimSpace(tc.paste))
			if typed == (tc.want != nil) {
				t.Fatalf("body is %q after pasting %q", m.body.Value(), tc.paste)
			}
			if tc.want != nil && !strings.HasPrefix(m.status, "Attached ") {
				t.Fatalf("the status line says %q after the drop", m.status)
			}
		})
	}
}

// The composer lists its files with sizes, and ^D removes them one at a time
// while the list stays open.
func TestComposerAttachmentsShowAndRemove(t *testing.T) {
	m := fixture(t)
	m, _ = key(m, "c")
	if bottom := ansi.Strip(m.composeBottom(84)); strings.Contains(bottom, "Files") || !strings.Contains(bottom, "^O attach") {
		t.Fatalf("a message without files shows a Files row, or hides ^O: %q", bottom)
	}
	m.draftFiles = []mailbox.Attachment{{Name: "a.pdf", Data: make([]byte, 3000)}, {Name: "b.jpg", Data: make([]byte, 5)}}
	row := ansi.Strip(m.composeBottom(84))
	for _, want := range []string{"a.pdf 3 KB", "b.jpg 5 B", "2 files"} {
		if !strings.Contains(row, want) {
			t.Fatalf("Files row %q lacks %q", row, want)
		}
	}
	// A click on the Files row opens the list, as ^D does.
	frame := strings.Split(ansi.Strip(m.frame()), "\n")
	y := -1
	for i, line := range frame {
		if strings.Contains(line, "Files   a.pdf") {
			y = i
		}
	}
	if y < 0 {
		t.Fatalf("no Files row on screen:\n%s", strings.Join(frame, "\n"))
	}
	x := ansi.StringWidth(frame[y][:strings.Index(frame[y], "a.pdf")])
	n, _ := m.Update(mouseMsg{X: x, Y: y, Button: tea.MouseLeft, Action: mousePress})
	if m = n.(Model); m.menu.kind != menuComposeFiles {
		t.Fatal("clicking the Files row did not open the attachments list")
	}
	m, _ = key(m, "x")
	if m.menu.kind != menuComposeFiles || len(m.draftFiles) != 1 || m.draftFiles[0].Name != "b.jpg" {
		t.Fatalf("after one removal: menu %q, files %+v", m.menu.kind, m.draftFiles)
	}
	if row := ansi.Strip(m.composeBottom(84)); !strings.Contains(row, "1 file ") {
		t.Fatalf("Files row %q does not count one file", row)
	}
	m, _ = key(m, "enter")
	if m.menu.kind != menuNone || len(m.draftFiles) != 0 {
		t.Fatal("removing the last file did not return to the composer")
	}
}
