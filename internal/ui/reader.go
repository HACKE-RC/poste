package ui

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/hacke-rc/poste/internal/mailbox"
)

type previewTick int

const previewDelay = 60 * time.Millisecond

type readResult struct {
	token  int
	letter mailbox.Letter
	err    error
}

func readLetter(ctx context.Context, service mailbox.Service, folder string, message mailbox.Message, token int) tea.Cmd {
	return func() tea.Msg {
		letter, err := service.Read(ctx, folder, message)
		return readResult{token: token, letter: letter, err: err}
	}
}

// preview shows the selected message in the reader. A cached copy appears at
// once; otherwise the read starts after previewDelay so holding j or k does
// not fetch every message the cursor passes.
func (m *Model) preview() tea.Cmd {
	m.clearReaderFind()
	m.resetThread()
	selected, ok := m.selected()
	same := ok && m.letter != nil && m.letter.UID == selected.UID && m.letter.Validity == selected.Validity
	if !same {
		m.viewport.GotoTop()
		m.viewport.SetXOffset(0)
	}
	m.previewToken++
	m.letter = nil
	m.readerAtEndHint = false
	m.readerFind.source = ""
	m.setReaderContent("")
	m.resetImages()
	m.reading = false
	if !ok {
		return nil
	}
	if cached, ok := m.cachedLetter(selected); ok {
		return tea.Batch(m.showLetter(cached), m.prefetchMessages())
	}
	m.reading = true
	t := m.previewToken
	return tea.Tick(previewDelay, func(time.Time) tea.Msg { return previewTick(t) })
}

// openSelectedNow ensures the selected message is displayed or actively being
// fetched immediately (skipping previewDelay), reconnecting when offline.
func (m *Model) openSelectedNow() tea.Cmd {
	selected, ok := m.selected()
	if !ok {
		return nil
	}
	if m.letter != nil && m.letter.UID == selected.UID && m.letter.Validity == selected.Validity {
		return nil
	}
	if cached, ok := m.cachedLetter(selected); ok {
		m.reading = false
		m.previewToken++
		return tea.Batch(m.showLetter(cached), m.prefetchMessages())
	}
	if !m.online && !m.demo {
		if !m.restoring {
			return m.load()
		}
		return nil
	}
	// A live read for this exact message is already in flight; let it finish.
	if m.reading && m.previewRead.key == m.readTarget(selected) {
		return nil
	}
	m.reading = true
	m.previewToken++
	return tea.Batch(readLetter(m.previewContext(selected), m.service, m.folderPath(), selected, m.previewToken), m.prefetchMessages())
}

// scrollReaderDown scrolls the reader viewport down by lines (or a half page
// when lines <= 0) and shows a quiet end-of-message cue if already at the end.
func (m *Model) scrollReaderDown(lines int) {
	before := m.viewport.YOffset()
	wasAtBottom := m.viewport.AtBottom()
	if lines <= 0 {
		m.viewport.HalfPageDown()
	} else {
		m.viewport.ScrollDown(lines)
	}
	if m.visibleLetter() != nil && (wasAtBottom || (m.viewport.AtBottom() && m.viewport.YOffset() == before)) {
		m.readerAtEndHint = true
		m.setStatus("End of message", false)
		return
	}
	m.clearReaderEndHint()
}

// scrollReaderUp scrolls the reader viewport up by lines (or a half page when
// lines <= 0) and clears any end-of-message cue.
func (m *Model) scrollReaderUp(lines int) {
	if lines <= 0 {
		m.viewport.HalfPageUp()
	} else {
		m.viewport.ScrollUp(lines)
	}
	m.clearReaderEndHint()
}

func (m *Model) clearReaderEndHint() {
	m.readerAtEndHint = false
	if !m.failure && m.status == "End of message" {
		m.setStatus("", false)
	}
}

// cachedLetter returns a complete copy of the message that needs no network.
func (m Model) cachedLetter(selected mailbox.Message) (mailbox.Letter, bool) {
	if service, ok := m.service.(*mailbox.Unified); ok && !selected.IsDraft {
		if cached, err := service.CachedLetter(selected); err == nil && cached.HTMLKnown {
			return cached, true
		}
	}
	if m.store != nil && (!m.online || !selected.IsDraft && !m.draftsMailbox()) {
		if cached, err := m.store.Letter(m.folderPath(), selected); err == nil && cached.HTMLKnown {
			return cached, true
		}
	}
	if m.demo {
		if letter, err := m.service.Read(context.Background(), m.folderPath(), selected); err == nil {
			return letter, true
		}
	}
	return mailbox.Letter{}, false
}

func (m *Model) acceptPreviewTick(v previewTick) tea.Cmd {
	if int(v) != m.previewToken {
		return nil
	}
	selected, ok := m.selected()
	if !ok {
		return nil
	}
	return tea.Batch(readLetter(m.previewContext(selected), m.service, m.folderPath(), selected, m.previewToken), m.prefetchMessages())
}

func (m *Model) acceptRead(v readResult) tea.Cmd {
	if v.token != m.previewToken {
		return nil
	}
	if errors.Is(v.err, context.Canceled) {
		// The listing changed under the selection and took this read with it,
		// yet the reader still waits for the message: read it as it is now.
		if selected, ok := m.selected(); ok {
			return readLetter(m.previewContext(selected), m.service, m.folderPath(), selected, m.previewToken)
		}
		m.reading = false
		return nil
	}
	m.reading = false
	if v.err != nil {
		m.setStatus(v.err.Error(), true)
		return nil
	}
	return m.showLetter(v.letter)
}

func (m *Model) showLetter(letter mailbox.Letter) tea.Cmd {
	m.letter = &letter
	m.readerAtEndHint = false
	// A flag mutation may still be syncing while navigation reads the same
	// message. Keep the already-visible optimistic state authoritative until
	// that mutation either succeeds or rolls back.
	m.applyPendingFlags(m.letter)
	m.updateBody()
	var render tea.Cmd
	if m.prefs.OriginalHTML && !m.prefs.HideEmailAddresses && m.letter.HTML != "" && kittyEnabled() {
		render = m.toggleHTML()
	} else {
		render = m.renderImages()
	}
	if m.prefs.MarkRead && !m.mailRange.active && len(m.batchSelection) == 0 && m.letter.Unread && m.online {
		return tea.Batch(render, m.flag(mailbox.FlagSeen, true))
	}
	return render
}

// updateBody rebuilds the reader's scrollable content for the visible letter:
// conversation rows, the styled body, the attachment list and inline images.
func (m *Model) updateBody() {
	m.selection = readerSelection{}
	m.readerWide = false
	l := m.visibleLetter()
	if l == nil {
		return
	}
	m.viewport.SetWidth(m.readerWidth() - 6)
	m.viewport.SetHeight(m.readerBodyHeight())
	body := m.styledBody(l)
	if !m.prefs.HideEmailAddresses && m.html.original && m.html.content != "" {
		body = m.html.content
	}
	text := ""
	if m.thread.open {
		rows := m.threadRows(m.viewport.Width(), false)
		text = threadRowsText(rows) + "\n\n"
		m.thread.hitRows = make(map[int]int)
		for i, row := range rows {
			if row.target >= 0 {
				m.thread.hitRows[i] = row.target
			}
			if row.active {
				m.thread.activeRow = i
			}
		}
	}
	// Browser image placeholders have exact cell positions; wrapping them would
	// corrupt the image. Styled text and thread rows are already width-limited.
	// The picture follows the two blank lines its content starts with.
	m.html.pictureLine = strings.Count(text, "\n") + 2
	text += body
	if len(l.Attachments) > 0 && m.attachmentSidebarWidth() == 0 {
		text += m.attachmentSummary(l.Attachments)
	}
	offset := m.viewport.YOffset()
	if !m.prefs.HideEmailAddresses {
		text += m.imageContent
	}
	if m.thread.open {
		start := strings.Count(text, "\n") + 2
		rows := m.threadRows(m.viewport.Width(), true)
		for i, row := range rows {
			if row.target >= 0 {
				m.thread.hitRows[start+i] = row.target
			}
		}
		text += "\n\n" + threadRowsText(rows)
	}
	m.readerFind.source = text
	m.readerWide = widest(text) > m.viewport.Width()
	m.rebuildReaderFind()
	m.viewport.SetYOffset(offset)
	m.viewport.SetXOffset(m.viewport.XOffset()) // the new content may be narrower
}

// attachmentSummary lists a letter's files beneath its body, with the keys
// that open and save them at the right of the heading.
func (m Model) attachmentSummary(attachments []mailbox.Attachment) string {
	styles := themeStyles()
	width := m.viewport.Width()
	heading, keys := styles.strong.Render("Attachments"), styles.quiet.Render("a open · D save all")
	text := "\n\n" + readerDivider(width) + "\n" + heading + strings.Repeat(" ", max(2, width-cellWidth(heading)-cellWidth(keys))) + keys + "\n"
	for _, a := range attachments {
		name := styles.strong.Render(m.privateText(oneLine(a.Name)))
		size := styles.quiet.Render(fmt.Sprintf("  ·  %d KB", max(1, len(a.Data)/1024)))
		text += m.wrap("  ↳ "+name+size, width) + "\n"
	}
	return text
}

// scrollSideways moves the reader a third of its width towards the code or
// table lines too wide for it. Mail that fits does not move.
func (m *Model) scrollSideways(direction int) {
	m.viewport.ScrollRight(direction * max(4, m.viewport.Width()/3))
}
