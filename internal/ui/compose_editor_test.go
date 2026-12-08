package ui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
)

// The editor's file comes back as the body of the draft it was taken
// from, without the newline editors add, and is deleted afterwards.
func TestEditorReturnsTheBody(t *testing.T) {
	t.Setenv("TMPDIR", t.TempDir())
	m := fixture(t)
	m, _ = key(m, "c")
	m.body.SetValue("Hi Arjun,")
	if _, cmd := m.Update(tea.KeyPressMsg{Code: 'e', Mod: tea.ModAlt}); cmd == nil {
		t.Fatal("Alt+E did not start the editor")
	}

	write := func(text string) string {
		path := filepath.Join(t.TempDir(), "body.txt")
		if err := os.WriteFile(path, []byte(text), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	stale := write("from another draft\n")
	m.acceptEditor(editorDone{id: "another-draft", path: stale})
	if m.body.Value() != "Hi Arjun," {
		t.Fatalf("another draft's editor changed this one: %q", m.body.Value())
	}
	if _, err := os.Stat(stale); !os.IsNotExist(err) {
		t.Fatal("the editor's file was left behind")
	}

	m.acceptEditor(editorDone{id: m.draftID, path: write("Hi Arjun,\n\nSaturday works.\n")})
	if got := m.body.Value(); got != "Hi Arjun,\n\nSaturday works." || m.composeField != 2 {
		t.Fatalf("body %q, field %d", got, m.composeField)
	}
}

func TestEditorCommandPrefersSettingThenEnvironment(t *testing.T) {
	m := fixture(t)
	t.Setenv("VISUAL", "")
	t.Setenv("EDITOR", "")
	if got := m.editorCommand(); len(got) != 1 || got[0] != "vi" {
		t.Fatalf("fallback: %q", got)
	}
	t.Setenv("EDITOR", "nano")
	t.Setenv("VISUAL", "code -w")
	if got := m.editorCommand(); len(got) != 2 || got[0] != "code" || got[1] != "-w" {
		t.Fatalf("VISUAL: %q", got)
	}
	m.prefs.Editor = "hx"
	if got := m.editorCommand(); got[0] != "hx" {
		t.Fatalf("setting: %q", got)
	}
}

func TestEditorCommandParsesQuotedPathsWithSpaces(t *testing.T) {
	m := fixture(t)
	m.prefs.Editor = ""
	t.Setenv("VISUAL", "")
	t.Setenv("EDITOR", `"/Applications/Visual Studio Code.app/Contents/Resources/app/bin/code" -w`)
	got := m.editorCommand()
	want := []string{"/Applications/Visual Studio Code.app/Contents/Resources/app/bin/code", "-w"}
	if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("quoted path: got %q, want %q", got, want)
	}

	t.Setenv("VISUAL", `open -W -a "Sublime Text"`)
	got = m.editorCommand()
	want = []string{"open", "-W", "-a", "Sublime Text"}
	if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] || got[2] != want[2] || got[3] != want[3] {
		t.Fatalf("open -W -a: got %q, want %q", got, want)
	}

	// Unclosed quotes fall back to whitespace splitting.
	t.Setenv("VISUAL", `"code -w`)
	got = m.editorCommand()
	want = []string{`"code`, "-w"}
	if len(got) != len(want) || got[0] != want[0] || got[1] != want[1] {
		t.Fatalf("unclosed quote fallback: got %q, want %q", got, want)
	}
}

// Alt+E on a reply opens the original quoted below the body, once: after
// the editor returns it, the quote is part of the body and is not added
// again. A new message has nothing to quote.
func TestEditorQuotesTheOriginalOfAReply(t *testing.T) {
	m := fixture(t)
	original := m.letter
	m, _ = key(m, "r")
	if m.mode != modeCompose || m.replyID == "" {
		t.Fatal("setup: r did not start a reply")
	}
	m.body.SetValue("Sounds good.")
	text := m.editorText()
	first := strings.Split(strings.TrimSpace(original.Body), "\n")[0]
	if !strings.HasPrefix(text, "Sounds good.\n\nOn ") || !strings.Contains(text, original.From+" <"+original.Address+"> wrote:\n> "+first) {
		t.Fatalf("editor text:\n%s", text)
	}
	for _, line := range strings.Split(strings.TrimSuffix(text, "\n"), "\n")[3:] {
		if !strings.HasPrefix(line, ">") {
			t.Fatalf("an unquoted line in the quote: %q\n%s", line, text)
		}
	}

	path := filepath.Join(t.TempDir(), "body.txt")
	if err := os.WriteFile(path, []byte("Saturday works.\n"+text[len("Sounds good."):]), 0o600); err != nil {
		t.Fatal(err)
	}
	m.acceptEditor(editorDone{id: m.draftID, path: path})
	if got := m.editorText(); got != m.body.Value() || strings.Count(got, " wrote:") != 1 || !strings.HasPrefix(got, "Saturday works.") {
		t.Fatalf("the quote came back twice or the body was lost:\n%s", got)
	}

	m.prefs.HideEmailAddresses = true
	if strings.Contains(m.quoteLetter(original), original.Address) {
		t.Fatal("the quote shows the sender's address with addresses hidden")
	}

	m.mode = modeMail
	m, _ = key(m, "c")
	m.body.SetValue("Hello")
	if got := m.editorText(); got != "Hello" {
		t.Fatalf("a new message quotes something: %q", got)
	}
}

// A reply shows its original folded in a Quote row. Alt+Q or a click puts
// it below the text and takes it out again; a new message has no row.
func TestQuoteRowTogglesTheOriginalInTheBody(t *testing.T) {
	m := fixture(t)
	m.width, m.height = 120, 34
	m, _ = key(m, "r")
	m.body.SetValue("Sounds good.")
	screen := func() string { return ansi.Strip(m.frame()) }
	if s := screen(); !strings.Contains(s, "Quote   ▸ ") || !strings.Contains(s, "Alt+Q add") {
		t.Fatalf("no folded Quote row:\n%s", s)
	}
	altQ := func() { n, _ := m.Update(tea.KeyPressMsg{Code: 'q', Mod: tea.ModAlt}); m = n.(Model) }
	altQ()
	if got := m.body.Value(); got != "Sounds good.\n\n"+m.replyQuote || !strings.Contains(screen(), "in the message") {
		t.Fatalf("Alt+Q did not add the quote: %q", got)
	}
	altQ()
	if got := m.body.Value(); got != "Sounds good." {
		t.Fatalf("Alt+Q did not take the quote out: %q", got)
	}

	var x, y int
	for row, line := range strings.Split(screen(), "\n") {
		if i := strings.Index(line, "Quote   ▸"); i >= 0 {
			x, y = ansi.StringWidth(line[:i]), row
		}
	}
	m = spotlightClickAt(m, x+2, y)
	if !m.quoteIncluded() {
		t.Fatal("a click on the Quote row did not add the quote")
	}
	m.body.SetValue(strings.Replace(m.body.Value(), "\n> ", "\n> edited ", 1))
	if altQ(); !m.quoteIncluded() || !m.failure {
		t.Fatal("an edited quote was removed")
	}

	m.mode = modeMail
	m, _ = key(m, "c")
	if strings.Contains(screen(), "Quote   ") {
		t.Fatal("a new message shows a Quote row")
	}
}
