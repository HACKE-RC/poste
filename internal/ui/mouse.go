package ui

import (
	"unicode/utf8"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"github.com/hacke-rc/poste/internal/account"
)

// Width of the mailbox panel when it is shown.
const mailboxRailWidth = 22

type mouseAction int

const (
	mousePress mouseAction = iota
	mouseRelease
	mouseMotion
)

// mouseMsg is one mouse event in a single shape: Bubble Tea delivers clicks,
// releases, wheel turns and motion as separate types. A wheel turn is a press
// of a wheel button.
type mouseMsg struct {
	X, Y   int
	Action mouseAction
	Button tea.MouseButton
}

// asMouse converts a Bubble Tea mouse message. ok is false for other messages.
func asMouse(msg tea.Msg) (mouseMsg, bool) {
	var action mouseAction
	switch msg.(type) {
	case tea.MouseClickMsg, tea.MouseWheelMsg:
		action = mousePress
	case tea.MouseReleaseMsg:
		action = mouseRelease
	case tea.MouseMotionMsg:
		action = mouseMotion
	default:
		return mouseMsg{}, false
	}
	mouse := msg.(tea.MouseMsg).Mouse()
	if _, wheel := msg.(tea.MouseWheelMsg); wheel && mouse.Mod.Contains(tea.ModShift) {
		// Shift turns the wheel sideways, as in browsers.
		switch mouse.Button {
		case tea.MouseWheelUp:
			mouse.Button = tea.MouseWheelLeft
		case tea.MouseWheelDown:
			mouse.Button = tea.MouseWheelRight
		}
	}
	return mouseMsg{X: mouse.X, Y: mouse.Y, Action: action, Button: mouse.Button}, true
}

// textKey is the key press that types s.
func textKey(s string) tea.KeyPressMsg {
	r, size := utf8.DecodeRuneInString(s)
	switch {
	case s == " ":
		return tea.KeyPressMsg{Code: tea.KeySpace, Text: s}
	case size == len(s):
		return tea.KeyPressMsg{Code: r, Text: s}
	}
	return tea.KeyPressMsg{Code: tea.KeyExtended, Text: s}
}

// mouseEvent routes a mouse event to what is drawn under the pointer. It
// reports false when nothing on screen takes mouse input.
func (m *Model) mouseEvent(v mouseMsg) (tea.Cmd, bool) {
	if m.spaceHold != nil || m.dictation != nil {
		return nil, true
	}
	if m.resizing {
		return m.dragDivider(v), true
	}
	if v.Action == mouseMotion && v.Button == tea.MouseNone && !m.selection.active {
		m.pointer, m.pointerIn = screenPoint{v.X, v.Y}, true
		return tea.Batch(m.pointerMoved(), m.updatePointer()), true
	}
	// Anything but a rest of the pointer puts the preview away.
	m.hidePeek()
	if v.Action != mousePress {
		// Motion and release only drag a text selection, cell by cell.
		if m.selection.active {
			cmd, _ := m.readerMouse(v)
			return cmd, true
		}
		return nil, m.menu.kind != menuNone || m.mode == modeOnboarding || m.themePicker || m.folderPicker || m.hasConfirmPopup() || m.mode == modeMail && m.searching || m.mailScreen() || m.attachments.open
	}
	t := m.targetAt(v.X, v.Y)
	left := v.Button == tea.MouseLeft
	switch {
	case m.menu.kind != menuNone:
		return m.menuMouse(v, t), true
	case m.mode == modeOnboarding:
		return m.onboardingMouse(v, t), true
	case m.themePicker:
		return m.themeMouse(v, t), true
	case m.folderPicker:
		return m.folderMouse(v, t), true
	case m.hasConfirmPopup():
		return m.confirmMouse(v, t), true
	case m.mode == modeMail && left && t.kind == "key":
		return m.click(t)
	case m.mode == modeMail && m.searching:
		if left {
			return m.spotlightClick(t), true
		}
		return nil, true
	case m.mailScreen() && t.pane == "attachments" && !m.attachments.open:
		m.attachments.focused = true
		if left && t.kind == "attachment" {
			cmd := m.openAttachments()
			if m.attachments.open && t.index != 0 {
				return m.selectAttachment(t.index), true
			}
			return cmd, true
		}
		return nil, true
	case m.attachments.open:
		if m.attachmentSidebarWidth() > 0 {
			m.attachments.focused = t.pane == "attachments"
		}
		return m.attachmentMouse(v, t), true
	case m.mailScreen() && left && t.kind == "divider":
		m.resizing = true
		return nil, true
	case m.mailScreen():
		return m.mouse(v, t), true
	case m.mode == modeCompose && left && t.kind == "composeFrom" && m.confirm == confirmNone:
		if err := m.persistDraft(account.DraftStateDraft); err != nil {
			m.setStatus(err.Error(), true)
			return nil, true
		}
		m.openMenu(menuAccounts)
		return nil, true
	case m.mode == modeCompose && left && t.kind == "composeChoice" && m.confirm == confirmNone:
		if t.index >= 0 && t.index < len(m.composeChoices) {
			m.composeChoice = t.index
			if m.acceptComposeCompletion() {
				return tea.Batch(textinput.Blink, m.autosaveTimer()), true
			}
		}
		return nil, true
	case m.mode == modeCompose && left && t.kind == "composeFiles" && m.confirm == confirmNone:
		m.openMenu(menuComposeFiles)
		return nil, true
	case m.mode == modeCompose && left && t.kind == "composeQuote" && m.confirm == confirmNone:
		return m.toggleQuote(), true
	case m.mode == modeCompose && left && t.kind == "composeCopies" && m.confirm == confirmNone:
		return m.showComposeCopies(), true
	case m.mode == modeCompose && left && t.kind == "composeClose" && m.confirm == confirmNone:
		return m.composeKey(tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl}), true
	case m.mode == modeCompose && left && t.kind == "composeSend" && m.confirm == confirmNone:
		return m.composeKey(tea.KeyPressMsg{Code: 'x', Mod: tea.ModCtrl}), true
	case m.mode == modeSetup:
		return m.setupMouse(v, t), true
	}
	return nil, false
}

// mailScreen reports whether the panes take the mouse: no picker, search or
// question covers them.
func (m Model) mailScreen() bool {
	return m.mode == modeMail && !m.folderPicker && !m.searching && m.confirm == confirmNone
}

// listLeft is the first column of the message list.
func (m Model) listLeft() int {
	if m.mailboxRailVisible() {
		return mailboxRailWidth
	}
	return 0
}

// mouse handles a press on the mail screen: a click on a target, then text
// selection in the reader, then scrolling and focus.
func (m *Model) mouse(v mouseMsg, t target) tea.Cmd {
	if v.Button == tea.MouseLeft {
		if cmd, handled := m.click(t); handled {
			return cmd
		}
	}
	if cmd, handled := m.readerMouse(v); handled {
		return cmd
	}
	switch v.Button {
	case tea.MouseWheelUp:
		return m.wheel(t.pane, -1)
	case tea.MouseWheelDown:
		return m.wheel(t.pane, 1)
	case tea.MouseWheelLeft:
		if t.pane == "reader" {
			m.focus = paneReader
			m.scrollSideways(-1)
		}
	case tea.MouseWheelRight:
		if t.pane == "reader" {
			m.focus = paneReader
			m.scrollSideways(1)
		}
	case tea.MouseLeft:
		if t.pane == "reader" {
			m.focus = paneReader
		}
	}
	return nil
}

// click runs the target of a left click. It reports false for a pane with
// nothing clickable under the pointer.
func (m *Model) click(t target) (tea.Cmd, bool) {
	switch t.kind {
	case "key":
		key, _ := hintKey(t.value)
		return m.keyPressed(key), true
	case "accounts":
		m.openMenu(menuAccounts)
		return nil, true
	case "search":
		return m.startSearch(), true
	case "selection":
		return m.selectionAction(t.value), true
	case "toast":
		return m.clickToast(t.index), true
	case "sendNow":
		return m.sendPendingNow(), true
	case "readerFind":
		return m.startReaderFind(), true
	case "threadMessage":
		return m.threadMessage(t.index), true
	case "folder":
		if m.busy || t.index == m.folder {
			return nil, true
		}
		return m.openFolder(t.index), true
	case "nextPage":
		m.focus = paneList
		return m.turnPage(1), true
	case "message":
		m.focus = paneList
		// A normal click moves the reading cursor, not the range endpoint.
		m.mailRange = mailRange{}
		if m.thread.open && t.index == m.cursor {
			return m.closeThread(), true
		}
		return m.selectMessage(t.index), true
	case "completion":
		m.searchChoice = t.index
		m.completeSearch()
		return nil, true
	}
	return nil, false
}

// wheel scrolls the reader, or moves the message cursor when over the list.
func (m *Model) wheel(column string, delta int) tea.Cmd {
	switch column {
	case "reader":
		m.focus = paneReader
		if delta > 0 {
			m.viewport.ScrollDown(3)
		} else {
			m.viewport.ScrollUp(3)
		}
	case "list":
		next := max(0, min(len(m.messages)-1, m.cursor+delta))
		if !m.busy && next != m.cursor {
			m.focus = paneList
			return m.selectMessage(next)
		}
	}
	return nil
}
