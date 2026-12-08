package ui

import (
	"bytes"
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/hacke-rc/poste/internal/mailbox"
)

func TestAttachmentSelectionIsolationAndReturn(t *testing.T) {
	t.Setenv("POSTE_NO_IMAGES", "1")
	m := fixture(t)
	m.letter.Body = strings.Repeat("A line of mail\n", 80)
	m.letter.HTML = ""
	m.updateBody()
	m.viewport.SetYOffset(12)
	m.thread.open = true
	m.thread.letter = &mailbox.Letter{Attachments: []mailbox.Attachment{
		{Name: "reply.txt", Data: []byte(strings.Repeat("reply attachment\n", 80))},
		{Name: "second.txt", Data: []byte("second attachment")},
	}}
	m, first := key(m, "A")
	if !m.attachments.open || first == nil || m.attachments.parts[0].Name != "reply.txt" {
		t.Fatal("picker did not use opened reply")
	}
	stale := first()
	m, second := key(m, "j")
	n, _ := m.Update(second())
	m = n.(Model)
	n, _ = m.Update(stale)
	m = n.(Model)
	if !strings.Contains(m.attachments.viewport.View(), "second attachment") {
		t.Fatal("stale preview replaced current file")
	}
	for _, k := range []string{"enter", "r", "s", "u", "#", "c"} {
		m, _ = key(m, k)
	}
	if m.mode != modeMail || m.confirm != confirmNone || !m.messages[0].Unread || m.busy {
		t.Fatal("attachment keys mutated mail")
	}
	m, _ = key(m, "esc")
	if m.attachments.open || !m.thread.open || m.viewport.YOffset() != 12 {
		t.Fatal("return lost conversation or scroll position")
	}
	n, _ = m.Update(stale)
	if n.(Model).attachments.open {
		t.Fatal("late preview reopened picker")
	}
}

func TestAttachmentSingleSaveAndMouseSelection(t *testing.T) {
	t.Setenv("POSTE_NO_IMAGES", "1")
	t.Setenv("HOME", t.TempDir())
	m := fixture(t)
	m, _ = key(m, "A")
	n, cmd := m.Update(mouseMsg{X: m.width - 10, Y: mailTopPadding + 4, Button: tea.MouseLeft, Action: mousePress})
	m = n.(Model)
	if m.attachments.selected != 2 || cmd == nil {
		t.Fatal("file row click missed target")
	}
	m, cmd = key(m, "D")
	r := cmd().(savedAttachments)
	if r.err != nil || r.count != 1 {
		t.Fatalf("save selected: %+v", r)
	}
	files, err := os.ReadDir(r.path)
	if err != nil || len(files) != 1 {
		t.Fatal("saved unselected files")
	}
	data, err := os.ReadFile(filepath.Join(r.path, files[0].Name()))
	if err != nil || !bytes.Equal(data, m.attachments.parts[2].Data) {
		t.Fatal("saved wrong attachment")
	}
	m.resetAttachments()
}

func TestTextAttachmentSanitizationAndLimits(t *testing.T) {
	for _, tc := range []struct {
		data []byte
		want string
	}{
		{[]byte("hello\x1b[31m\x1b]52;c;secret\a\nworld"), "hello"},
		{[]byte{0, 1, 2, 255}, "No preview"},
		{[]byte{}, "No text"},
		{[]byte(strings.Repeat("界", previewTextLimit)), "Preview shortened"},
	} {
		r := previewAttachment(context.Background(), mailbox.Attachment{Name: "file.txt", Data: tc.data}, 1, 1, 50, 20, false)
		if r.err != nil || !strings.Contains(r.body, tc.want) || strings.Contains(r.body, "\x1b") || !utf8.ValidString(r.body) {
			t.Fatalf("bad preview: %v", r.err)
		}
		if len(r.body) > previewTextLimit+100 {
			t.Fatal("unbounded preview")
		}
	}
	var b previewBuffer
	input := bytes.Repeat([]byte("a"), previewTextLimit*2)
	if n, err := b.Write(input); n != len(input) || err != nil || b.Len() != previewTextLimit || !b.truncated {
		t.Fatal("converter output not bounded")
	}
}

func TestPDFPagesAndCleanup(t *testing.T) {
	for _, tool := range []string{"pdfinfo", "pdftotext"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip(tool + " unavailable")
		}
	}
	t.Setenv("POSTE_NO_IMAGES", "1")
	tmp := t.TempDir()
	t.Setenv("TMPDIR", tmp)
	m := fixture(t)
	m, _ = key(m, "A")
	m, cmd := key(m, "j")
	n, _ := m.Update(cmd())
	m = n.(Model)
	if m.attachments.pages != 2 || !strings.Contains(m.attachments.viewport.View(), "Friday") {
		t.Fatal("first PDF page missing")
	}
	m, cmd = key(m, "n")
	n, _ = m.Update(cmd())
	m = n.(Model)
	if m.attachments.page != 2 || !strings.Contains(m.attachments.viewport.View(), "Walking shoes") || strings.Contains(m.attachments.viewport.View(), "Friday") {
		t.Fatal("PDF paging did not isolate page")
	}
	m, cmd = key(m, "n")
	if cmd != nil || m.attachments.page != 2 {
		t.Fatal("went past last page")
	}
	bad := previewAttachment(context.Background(), mailbox.Attachment{Name: "broken.pdf", Data: []byte("%PDF-broken")}, 1, 1, 50, 20, false)
	if bad.err == nil {
		t.Fatal("invalid PDF accepted")
	}
	files, err := os.ReadDir(tmp)
	if err != nil || len(files) != 0 {
		t.Fatal("private PDF temporary files leaked")
	}
	m.resetAttachments()
}

func TestAttachmentResizeAndScrolling(t *testing.T) {
	t.Setenv("POSTE_NO_IMAGES", "1")
	for _, width := range []int{60, 80, 109, 120, 160} {
		m := fixture(t)
		m.letter.Attachments = []mailbox.Attachment{{Name: "text.txt", Data: []byte(strings.Repeat("scroll this line\n", 200))}}
		m, _ = key(m, "A")
		n, cmd := m.Update(tea.WindowSizeMsg{Width: width, Height: 30})
		m = n.(Model)
		n, _ = m.Update(cmd())
		m = n.(Model)
		m, _ = key(m, "tab")
		m, _ = key(m, "j")
		if m.attachments.viewport.YOffset() != 1 {
			t.Fatal("preview did not scroll")
		}
		for _, line := range strings.Split(m.frame(), "\n") {
			if ansi.StringWidth(line) != width {
				t.Fatal("attachment pane exceeds canvas")
			}
		}
		m.resetAttachments()
	}
}

func TestPDFKittyPageRendering(t *testing.T) {
	for _, tool := range []string{"pdfinfo", "pdftotext", "pdftoppm", "kitten"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip(tool + " unavailable")
		}
	}
	t.Setenv("TERM", "xterm-kitty")
	t.Setenv("TMUX", "")
	t.Setenv("POSTE_NO_IMAGES", "")
	m := fixture(t)
	r := previewAttachment(context.Background(), m.letter.Attachments[1], 9, 1, 50, 20, true)
	if r.err != nil || r.pages != 2 || !strings.Contains(r.protocol, "a=T") || !strings.Contains(r.body, "\U0010eeee") {
		t.Fatalf("missing PDF page image: %v", r.err)
	}
	if len(strings.Split(r.body, "\n")) <= 20 {
		t.Fatal("PDF was shrunk to a thumbnail instead of a scrollable page")
	}
	for _, line := range strings.Split(r.body, "\n") {
		if ansi.StringWidth(line) > 50 {
			t.Fatal("PDF exceeds reader width")
		}
	}
}

func TestAttachmentReaderMasksEmailsInFilenames(t *testing.T) {
	t.Setenv("POSTE_NO_IMAGES", "1")
	m := fixture(t)
	m.prefs.HideEmailAddresses = true
	m.letter.Attachments = []mailbox.Attachment{
		{Name: "invoice-alice@example.com.txt", Data: []byte("hello")},
	}
	m, _ = key(m, "A")
	defer m.resetAttachments()

	rendered := ansi.Strip(m.attachmentReader(60, 20))
	if strings.Contains(rendered, "alice@example.com") {
		t.Fatalf("attachment reader leaked email address in filename: %q", rendered)
	}
}
