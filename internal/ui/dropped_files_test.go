package ui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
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
