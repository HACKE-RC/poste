package ui

import (
	tea "charm.land/bubbletea/v2"
	"github.com/hacke-rc/poste/internal/mailbox"
)

// modalKind identifies the active modal layer that owns input and sits above
// the underlying screen. Precedence matches input and render dispatch:
// overlay menu > theme picker > folder picker > confirmation popup.
type modalKind uint8

const (
	modalNone modalKind = iota
	modalOverlay
	modalThemePicker
	modalFolderPicker
	modalConfirm
)

func (m Model) activeModal() modalKind {
	switch {
	case m.menu.kind != menuNone:
		return modalOverlay
	case m.themePicker:
		return modalThemePicker
	case m.folderPicker:
		return modalFolderPicker
	case m.confirm != confirmNone:
		return modalConfirm
	default:
		return modalNone
	}
}

func (m Model) hasModal() bool {
	return m.activeModal() != modalNone
}

// keyPressed routes a key to the innermost surface that owns the keyboard:
// an active dictation, then an open popup, then the current screen.
func (m *Model) keyPressed(v tea.KeyPressMsg) tea.Cmd {
	key := v.String()
	// A key press is the answer to a failure on screen: it goes.
	m.statusSeen = m.statusSeq
	m.hidePeek()
	if key == "ctrl+c" && m.mode == modeCompose {
		m.closeComposerDuringDictation()
	}
	if cmd, handled := m.dictationKeyPressed(v); handled {
		return cmd
	}
	if key != "esc" {
		m.searchClearArmed = false
	}
	modal := m.activeModal()
	if key == "ctrl+k" && (m.mode == modeMail || m.mode == modeCompose) && (modal == modalNone || modal == modalOverlay) {
		return m.toggleCommandPalette()
	}
	if modal == modalOverlay {
		return m.menuKey(v)
	}
	m.selection = readerSelection{}
	if modal == modalThemePicker {
		return m.themeKey(v)
	}
	if key == "ctrl+a" && m.mode != modeCompose && m.mode != modeSetup && !m.searching && !m.readerFind.editing && !m.hasModal() && len(m.identities) > 0 {
		m.openMenu(menuAccounts)
		return nil
	}
	switch m.mode {
	case modeOnboarding:
		return m.onboardingKey(v)
	case modeConnecting:
		return m.connectingKey(v)
	case modeSetup:
		return m.setupKey(v)
	case modeCompose:
		cmd := m.composeKey(v)
		m.vimScroll()
		return tea.Batch(cmd, m.autosaveTimer())
	}
	return m.mailScreenKey(v)
}

// mailScreenKey handles a key on the mail screen. The checks run from the
// most modal state to the least: an input being typed into or a question
// being asked takes the key before shortcuts and pane navigation see it.
func (m *Model) mailScreenKey(v tea.KeyPressMsg) tea.Cmd {
	key := v.String()
	attachmentsModal := m.attachments.open && (m.attachmentSidebarWidth() == 0 || m.attachments.focused)
	if m.mode == modeMail && !m.readerFind.editing && !m.searching && !m.hasModal() && !attachmentsModal {
		if cmd, handled := m.readerContentKey(v); handled {
			return cmd
		}
	}
	if m.readerFind.editing {
		return m.readerFindKey(v)
	}
	if m.readerFind.query != "" && key == "esc" {
		m.clearReaderFind()
		m.updateBody()
		m.setStatus("Find cleared", false)
		return nil
	}
	if m.mode == modeMail && !m.searching && !m.hasModal() {
		switch key {
		case "F":
			return m.toggleReaderFullscreen()
		case "V":
			return m.toggleMailRange()
		}
	}
	if attachmentsModal {
		return m.attachmentKey(v)
	}
	switch m.activeModal() {
	case modalFolderPicker:
		return m.folderKey(v)
	case modalConfirm:
		return m.confirmKey(key)
	}
	if m.searching {
		return m.searchKey(v)
	}
	if m.searchControlsActive() && (key == "ctrl+s" || key == "ctrl+f") {
		cmd := m.startSearch()
		if key == "ctrl+s" {
			m.toggleSearchScope()
		} else {
			m.focusSearchFilter()
		}
		return cmd
	}
	if cmd, handled := m.mailShortcut(key); handled {
		return cmd
	}
	if key == "q" || key == "ctrl+c" {
		m.resetHTML()
	}
	if m.thread.open {
		return m.threadKey(v)
	}
	return m.mailKey(v)
}

// readerContentKey handles the keys that act on what the open email contains:
// its numbered links.
func (m *Model) readerContentKey(v tea.KeyPressMsg) (tea.Cmd, bool) {
	href, label, matched := m.readerLinkForKey(v)
	if !matched {
		return nil, false
	}
	if href == "" {
		m.setStatus("No link ["+label+"] in this email", false)
		return nil, true
	}
	m.setStatus("Opening link ["+label+"]", false)
	return openLink(href), true
}

func (m *Model) confirmKey(key string) tea.Cmd {
	switch m.confirm {
	case confirmTrash:
		return m.confirmTrashKey(key)
	case confirmQuit:
		return m.confirmQuitKey(key)
	}
	m.confirm = confirmNone
	m.confirmChoice = 0
	return nil
}

// mailShortcut handles the keys that mean the same thing whichever pane has
// focus. Keys bound to a palette command run exactly what the palette runs.
func (m *Model) mailShortcut(key string) (tea.Cmd, bool) {
	selecting := len(m.batchSelection) > 0
	switch key {
	case "n", "N":
		if m.query != "" || m.readerFind.query != "" && (m.focus == paneReader || m.readerFullscreen) {
			delta := 1
			if key == "N" {
				delta = -1
			}
			return m.navigateReaderMatch(delta), true
		}
	case "esc":
		if m.readerFullscreen {
			return m.toggleReaderFullscreen(), true
		}
		if selecting {
			m.mailRange = mailRange{}
			m.batchSelection = nil
			m.setStatus("Selection cleared", false)
			return nil, true
		}
	case "tab", "shift+tab":
		if m.readerFullscreen {
			return m.toggleReaderFullscreen(), true
		}
		if m.mailRange.active {
			m.mailRange = mailRange{}
			return nil, true
		}
	case "enter":
		if m.selectionToolbarVisible() {
			return m.selectionAction("actions"), true
		}
	case "u":
		if selecting {
			return m.selectionAction("read"), true
		}
	case "s":
		if selecting {
			return m.selectionAction("star"), true
		}
	case "ctrl+x":
		return m.sendPendingNow(), true
	case "space":
		m.toggleSelection(false)
		return nil, true
	case "A", "a":
		if m.attachments.open {
			m.attachments.focused = true
			return nil, true
		}
		return m.openAttachments(), true
	}
	if key == "alt+R" || key == "alt+shift+R" {
		key = "alt+shift+r"
	}
	if run, ok := mailBoundCommands[key]; ok {
		return run(m), true
	}
	return nil, false
}

// isMailBoundKey reports whether key matches any non-empty .bind in
// staticMailCommands, using the init()-populated lookup table.
func isMailBoundKey(key string) bool {
	_, ok := mailBoundCommands[key]
	return ok
}

// mailKey handles pane navigation and the actions on the message under the
// cursor. Everything below the busy check waits for a blocking operation,
// such as a label change, to finish.
func (m *Model) mailKey(v tea.KeyPressMsg) tea.Cmd {
	key := v.String()
	switch key {
	case "q", "ctrl+c":
		return m.requestQuit()
	case "ctrl+b":
		return m.toggleMailboxRail()
	case "b":
		m.openFolderPicker()
		return nil
	case "tab":
		m.cycleFocus(1)
		return nil
	case "shift+tab":
		m.cycleFocus(-1)
		return nil
	case "esc":
		return m.leaveSearchResults()
	case "j", "down":
		return m.moveInPane(1)
	case "k", "up":
		return m.moveInPane(-1)
	case "pgdown":
		if m.focus == paneList {
			return m.turnPage(1)
		}
		m.viewport.HalfPageDown()
		return nil
	case "ctrl+f":
		m.viewport.HalfPageDown()
		return nil
	case "<":
		m.scrollSideways(-1)
		return nil
	case ">":
		m.scrollSideways(1)
		return nil
	case "pgup":
		if m.focus == paneList {
			return m.turnPage(-1)
		}
		m.viewport.HalfPageUp()
		return nil
	}
	if m.busy {
		return nil
	}
	switch key {
	case "[":
		return m.selectMessage(m.cursor - 1)
	case "]":
		return m.selectMessage(m.cursor + 1)
	case "g":
		return m.jumpToMessage(0)
	case "G":
		return m.jumpToMessage(len(m.messages) - 1)
	case "t":
		return m.openThread()
	case "/":
		if m.focus == paneReader && m.visibleLetter() != nil {
			return m.startReaderFind()
		}
		return m.startSearch()
	case "R":
		return m.load()
	case "ctrl+n", "right", "L":
		return m.turnPage(1)
	case "ctrl+p", "left":
		return m.turnPage(-1)
	case "i":
		return m.signInAgain()
	case "c":
		return m.startCompose(false)
	case "r":
		return m.startCompose(true)
	case "enter":
		return m.openSelected()
	case "s":
		return m.toggleStar()
	case "u":
		return m.toggleRead()
	case "e":
		if m.folder >= 0 && m.folder < len(m.folders) && m.folders[m.folder].Role != mailbox.FolderInbox {
			m.setStatus("Archive is available in Inbox", false)
			return nil
		}
		return m.move(mailbox.FolderAll)
	case "#", "delete":
		return m.trashSelected()
	case "x":
		if m.canEditDraft() {
			return m.deleteSelectedDraft()
		}
	case "D":
		return m.saveLetterAttachments()
	}
	return nil
}

// cycleFocus moves keyboard focus one pane forward (step 1) or back (step -1).
// A mailbox panel the user has hidden is not a stop.
func (m *Model) cycleFocus(step int) {
	next := pane((int(m.focus) + step + 3) % 3)
	if next == paneFolders && m.mailboxRailHidden {
		next = pane((int(next) + step + 3) % 3)
	}
	m.focus = next
}

// leaveSearchResults handles Esc on the mail screen: applied search results
// take two presses to clear, so one stray Esc cannot discard them.
func (m *Model) leaveSearchResults() tea.Cmd {
	if m.query == "" || m.busy {
		m.focus = paneList
		return nil
	}
	if !m.searchClearArmed {
		m.searchClearArmed = true
		m.focus = paneList
		m.setStatus("Press Esc again to clear the search", false)
		return nil
	}
	m.searchClearArmed = false
	m.query = ""
	m.search.SetValue("")
	m.resetPages()
	return m.load()
}

// moveInPane moves by one row in the focused pane: the next mailbox, the next
// message, or one line of the open email.
func (m *Model) moveInPane(delta int) tea.Cmd {
	switch m.focus {
	case paneFolders:
		if m.busy {
			return nil
		}
		next := max(0, min(len(m.folders)-1, m.folder+delta))
		if next != m.folder {
			return m.openFolder(next)
		}
	case paneList:
		return m.selectMessage(m.cursor + delta)
	case paneReader:
		if delta > 0 {
			m.viewport.ScrollDown(1)
		} else {
			m.viewport.ScrollUp(1)
		}
	}
	return nil
}

// openSelected is Enter on a message: in the mailbox rail it moves focus to
// the message list; a draft opens in the composer; any other mail takes reader
// focus, loads immediately without waiting for the debounce timer, and is
// marked read.
func (m *Model) openSelected() tea.Cmd {
	if m.focus == paneFolders {
		m.focus = paneList
		return m.openSelectedNow()
	}
	if m.canEditDraft() {
		return m.editSelectedDraft()
	}
	m.focus = paneReader
	read := m.openSelectedNow()
	if item, ok := m.selected(); ok && item.Unread {
		return tea.Batch(read, m.flag(mailbox.FlagSeen, true))
	}
	return read
}
