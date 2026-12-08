package ui

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/hacke-rc/poste/internal/mailbox"

	"charm.land/bubbles/v2/viewport"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
)

type attachmentView struct {
	focused                      bool
	open, reading, previewFocus  bool
	textOnly                     bool
	token, selected, page, pages int
	parts                        []mailbox.Attachment
	viewport                     viewport.Model
	cancel                       context.CancelFunc
}

func (m *Model) resetAttachments() {
	if m.attachments.cancel != nil {
		m.attachments.cancel()
	}
	m.attachments = attachmentView{token: m.attachments.token + 1}
}

func (m *Model) openAttachments() tea.Cmd {
	l := m.visibleLetter()
	if l == nil || m.reading || m.thread.reading {
		return nil
	}
	if len(l.Attachments) == 0 {
		m.setStatus("No attachments in this message", false)
		return nil
	}
	m.resetAttachments()
	if m.html.cancel != nil {
		m.html.cancel()
	}
	m.html.token++
	m.imageToken++ // Discard an inline image still rendering behind the picker.
	m.attachments.open = true
	m.attachments.focused = true
	m.attachments.parts = append([]mailbox.Attachment(nil), l.Attachments...)
	m.attachments.page = 1
	m.attachments.viewport = viewport.New(viewport.WithWidth(1), viewport.WithHeight(1))
	if m.attachmentSidebarWidth() > 0 {
		m.resetHTML()
		m.imageContent = ""
		m.updateBody()
	}
	return m.loadAttachment()
}

func (m Model) attachmentRange() (int, int) {
	count := min(len(m.attachments.parts), max(1, min(5, m.height-20)))
	start := max(0, min(m.attachments.selected-count/2, len(m.attachments.parts)-count))
	return start, start + count
}

func (m *Model) loadAttachment() tea.Cmd {
	m.selection = readerSelection{}
	a := &m.attachments
	if a.cancel != nil {
		a.cancel()
	}
	a.token++
	a.reading = true
	a.viewport.SetWidth(max(1, m.attachmentWidth()-6))
	start, end := m.attachmentRange()
	a.viewport.SetHeight(max(3, m.contentHeight()-5-(end-start)))
	a.viewport.SetContent("")
	a.viewport.GotoTop()
	m.imageProtocol = ClearImages()
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	a.cancel = cancel
	part, token, page, width, height, kitty := a.parts[a.selected], a.token, a.page, a.viewport.Width(), a.viewport.Height(), m.imagesEnabled()
	if a.textOnly && attachmentIsPDF(part) {
		kitty = false
	}
	return func() tea.Msg {
		defer cancel()
		return previewAttachment(ctx, part, token, page, width, height, kitty)
	}
}

func (m *Model) acceptAttachment(r attachmentResult) {
	a := &m.attachments
	if !a.open || r.token != a.token {
		return
	}
	a.reading = false
	a.pages = max(1, r.pages)
	a.page = min(a.page, a.pages)
	protocol := r.protocol
	body := r.body
	if r.err != nil {
		body = mailbox.Clean(r.err.Error())
	}
	if m.prefs.HideEmailAddresses && protocol != "" && protocol != ClearImages() {
		protocol = ClearImages()
		body = "Image previews are hidden while Hide email addresses is enabled."
	}
	m.imageProtocol = protocol
	body = m.privateText(body)
	// Image placeholders carry their own positioning and must not be word-wrapped.
	if !strings.Contains(body, "\x1b[") {
		body = wrap(body, a.viewport.Width())
	}
	a.viewport.SetContent(body)
}

func (m *Model) attachmentKey(k tea.KeyPressMsg) tea.Cmd {
	a := &m.attachments
	switch k.String() {
	case "ctrl+c":
		m.resetAttachments()
		m.resetHTML()
		return m.quit()
	case "esc", "q", "a", "A":
		return m.closeAttachments()
	case "tab", "shift+tab", "enter":
		a.previewFocus = !a.previewFocus
	case "[", "]":
		delta := 1
		if k.String() == "[" {
			delta = -1
		}
		return m.selectAttachment(a.selected + delta)
	case "j", "down", "k", "up":
		delta := 1
		if k.String() == "k" || k.String() == "up" {
			delta = -1
		}
		if !a.previewFocus {
			return m.selectAttachment(a.selected + delta)
		}
		if delta > 0 {
			a.viewport.ScrollDown(1)
		} else {
			a.viewport.ScrollUp(1)
		}
	case "pgdown", "ctrl+d", "space":
		a.viewport.HalfPageDown()
	case "pgup", "ctrl+u":
		a.viewport.HalfPageUp()
	case "g", "home":
		a.viewport.GotoTop()
	case "G", "end":
		a.viewport.GotoBottom()
	case "n", "right", "p", "left":
		if a.reading || !attachmentIsPDF(a.parts[a.selected]) {
			return nil
		}
		delta := 1
		if k.String() == "p" || k.String() == "left" {
			delta = -1
		}
		page := max(1, min(a.pages, a.page+delta))
		if page != a.page {
			a.page = page
			return m.loadAttachment()
		}
	case "D":
		return saveAttachmentsCmd([]mailbox.Attachment{a.parts[a.selected]})
	case "v":
		if attachmentIsPDF(a.parts[a.selected]) && m.prefs.HideEmailAddresses {
			m.setStatus("Image previews are hidden while Hide email addresses is enabled", false)
			return nil
		}
		if attachmentIsPDF(a.parts[a.selected]) && m.imagesEnabled() {
			a.textOnly = !a.textOnly
			return m.loadAttachment()
		}
	}
	return nil
}

func (m *Model) closeAttachments() tea.Cmd {
	m.resetAttachments()
	if m.viewport.Width() != m.readerWidth()-6 {
		m.updateBody()
	}
	return m.renderImages()
}

func (m *Model) selectAttachment(index int) tea.Cmd {
	a := &m.attachments
	index = max(0, min(index, len(a.parts)-1))
	if index == a.selected {
		return nil
	}
	a.selected, a.page, a.pages = index, 1, 0
	return m.loadAttachment()
}

func (m *Model) attachmentMouse(v mouseMsg, t target) tea.Cmd {
	if t.pane != "attachments" {
		return m.mouse(v, t)
	}
	if t.kind == "attachmentText" || m.selection.active {
		if cmd, handled := m.readerMouse(v); handled {
			return cmd
		}
	}
	a := &m.attachments
	switch {
	case v.Button == tea.MouseWheelDown:
		a.viewport.ScrollDown(3)
	case v.Button == tea.MouseWheelUp:
		a.viewport.ScrollUp(3)
	case v.Button != tea.MouseLeft:
	case t.kind == "attachment":
		a.previewFocus = false
		return m.selectAttachment(t.index)
	case t.kind == "attachmentPreview" || t.kind == "attachmentText":
		a.previewFocus = true
	}
	return nil
}

func (m Model) attachmentReader(w, h int) string {
	a := m.attachments
	width := max(1, w-6)
	rows := []string{themeStyles().strong.Render(m.clip("Attachments  "+pageDots(a.selected, len(a.parts)), width)), readerDivider(width)}
	start, end := m.attachmentRange()
	m.zone("pane:attachments", 0, 0, w, h, zPane)
	if len(a.parts) <= maxDots {
		// Each dot in the heading picks its file.
		for i := range a.parts {
			m.zone(fmt.Sprintf("attachment:%d", i), 3+len("Attachments  ")+2*i, 0, 1, 1, zButton)
		}
	}
	// The rule, label and gap above the preview focus it; its text selects.
	top := len(rows)
	m.zone("attachmentPreview", 0, top+end-start, w, 3, zRow)
	m.zone("attachmentText", 0, top+end-start+3, w, h, zRow)
	for i := start; i < end; i++ {
		m.zone(fmt.Sprintf("attachment:%d", i), 0, top+i-start, w, 1, zRow)
		part := a.parts[i]
		label := fmt.Sprintf("  %s  ·  %d KB", m.privateText(oneLine(part.Name)), max(1, len(part.Data)/1024))
		style := themeStyles().quiet
		if i == a.selected {
			label = "›" + label[1:]
			style = themeStyles().accent.Bold(true).Background(themeStyles().selectedBG)
		}
		rows = append(rows, style.Width(width).Render(m.clip(label, width)))
	}
	rows = append(rows, readerDivider(width))
	label := "Preview"
	if a.previewFocus {
		label += " · scrolling"
	}
	if attachmentIsPDF(a.parts[a.selected]) && a.pages > 0 {
		label += " · page " + pageDots(a.page-1, a.pages)
		if m.imagesEnabled() {
			label += " · v text/image"
		}
	}
	rows = append(rows, themeStyles().strong.Render(m.clip(label, width)), "")
	body := a.viewport.View()
	if a.reading {
		body = themeStyles().quiet.Render(m.spin.View() + " Preparing preview…")
	}
	rows = append(rows, themeStyles().normal.Render(body))
	return panel(lipgloss.NewStyle().Padding(0, 3).Render(strings.Join(rows, "\n")), w, h)
}
