package ui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/x/ansi"
	"poste/internal/mailbox"
)

func TestFullscreenAttachmentsStayBesideEmail(t *testing.T) {
	t.Setenv("POSTE_NO_IMAGES", "1")
	m := fixture(t)
	m.letter.HTML = ""
	m.letter.Body = "Body stays visible."
	m.letter.Attachments = []mailbox.Attachment{{Name: "notes.txt", Data: []byte("Preview on the right")}}
	m.updateBody()
	m, _ = key(m, "F")
	if m.readerLeft() != 0 || m.readerWidth()+m.attachmentSidebarWidth() != m.width {
		t.Fatal("reader and sidebar widths disagree")
	}
	view := ansi.Strip(m.View())
	if !strings.Contains(view, "notes.txt") || strings.Contains(ansi.Strip(m.viewport.View()), "notes.txt") {
		t.Fatal("attachments are not confined to sidebar")
	}
	m, cmd := key(m, "a")
	if cmd == nil || !m.attachments.open {
		t.Fatal("a did not open attachments")
	}
	next, _ := m.Update(cmd())
	m = next.(Model)
	view = ansi.Strip(m.View())
	if !strings.Contains(view, "Body stays visible.") || !strings.Contains(view, "Preview on the right") {
		t.Fatal("preview replaced email")
	}
	if m.attachments.viewport.Width != m.attachmentWidth()-6 {
		t.Fatal("preview width is wrong")
	}
	m, _ = key(m, "a")
	if m.attachments.open || !m.readerFullscreen {
		t.Fatal("a did not return to fullscreen email")
	}
	for _, width := range []int{60, 80, 160} {
		next, _ = m.Update(tea.WindowSizeMsg{Width: width, Height: 26})
		m = next.(Model)
		for _, row := range strings.Split(ansi.Strip(m.View()), "\n") {
			if ansi.StringWidth(row) != width {
				t.Fatal("fullscreen sidebar overflow on resize")
			}
		}
	}
}

func TestAttachmentSidebarClickAndCopyDoNotIncludeEmail(t *testing.T) {
	t.Setenv("POSTE_NO_IMAGES", "1")
	m, dir := actionFixture(t)
	m.letter.HTML = ""
	m.letter.Body = "Email body"
	m.letter.Attachments = []mailbox.Attachment{{Name: "first.txt", Data: []byte("First file")}, {Name: "second.txt", Data: []byte("Second file")}}
	m.updateBody()
	m, _ = key(m, "F")
	next, cmd := m.Update(tea.MouseMsg{X: m.attachmentLeft() + 3, Y: mailTopPadding + 4, Action: tea.MouseActionPress, Button: tea.MouseButtonLeft})
	m = next.(Model)
	if cmd == nil || m.attachments.selected != 1 {
		t.Fatal("sidebar click did not choose second attachment")
	}
	next, _ = m.Update(cmd())
	m = next.(Model)
	p := textPoint(t, m, "Second file")
	m, _ = mouseAt(m, p, tea.MouseActionPress)
	end := screenPoint{p.x + len("Second file") - 1, p.y}
	m, _ = mouseAt(m, end, tea.MouseActionMotion)
	m, cmd = mouseAt(m, end, tea.MouseActionRelease)
	runReadingAction(t, cmd)
	got, err := os.ReadFile(filepath.Join(dir, "clipboard"))
	if err != nil || string(got) != "Second file" {
		t.Fatalf("wrong preview selection: %q", got)
	}
	p = textPoint(t, m, "Email body")
	m, _ = mouseAt(m, p, tea.MouseActionPress)
	if m.attachments.focused || m.selection.right >= m.attachmentLeft() {
		t.Fatal("email selection reaches into attachment sidebar")
	}
}

func TestReplyNavigationClosesPreviousAttachmentPreview(t *testing.T) {
	t.Setenv("POSTE_NO_IMAGES", "1")
	m := fixture(t)
	cmd := m.openThread()
	next, _ := m.Update(cmd())
	m = next.(Model)
	m, _ = key(m, "F")
	_ = m.openAttachments()
	if !m.attachments.open {
		t.Fatal("attachment preview did not open")
	}
	token := m.attachments.token
	_ = m.threadMessage(m.thread.active - 1)
	if m.attachments.open {
		t.Fatal("previous reply's attachment remained open")
	}
	m.acceptAttachment(attachmentResult{token: token, body: "Stale preview"})
	if m.attachments.open {
		t.Fatal("stale attachment response reopened the preview")
	}
}
