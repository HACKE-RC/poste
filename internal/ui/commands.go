package ui

import (
	tea "github.com/charmbracelet/bubbletea"
	"poste/internal/account"
	"poste/internal/mailbox"
	"slices"
	"sort"
	"strings"
)

func (m Model) commandItems() []menuItem {
	if m.mode == modeCompose {
		items := []menuItem{
			{"compose-send", "COMPOSER", "Review and send", "Validate the message, then ask for confirmation", "Ctrl+X"},
			{"compose-save", "COMPOSER", "Save and close", "Save this account's local draft and return to mail", "Ctrl+S"},
			{"compose-attach", "COMPOSER", "Attach a file", "Open the local file picker", "Ctrl+O"},
			{"compose-dictate", "COMPOSER", "Voice dictation", "Hold Space to record in the focused field; release to transcribe; Alt+D toggles, Esc cancels", "Hold Space / Alt+D"},
			{"compose-remove", "COMPOSER", "Remove an attachment", "Choose a file already attached to this draft", "Ctrl+D"},
			{"compose-recipients", "COMPOSER", "Suggest recipients", "Search contacts learned from this account's cached mail", "Ctrl+N"},
			{"compose-account", "COMPOSER", "Switch sending account", "Save this draft before changing accounts", "Ctrl+A"},
			{"compose-close", "COMPOSER", "Close composer", "Choose whether to save, discard, or keep writing", "Esc"},
		}
		return append(items, m.settingCommands()...)
	}
	sidebarTitle := "Hide mailbox panel"
	if m.mailboxRailHidden {
		sidebarTitle = "Show mailbox panel"
	}
	unreadTitle := "Show unread only"
	if m.unreadFilter {
		unreadTitle = "Show all mail"
	}
	starTitle, readTitle := "Star mail", "Mark mail read"
	if item, ok := m.selected(); ok && len(m.batchSelection) == 0 {
		if item.Starred {
			starTitle = "Remove star"
		}
		if !item.Unread {
			readTitle = "Mark mail unread"
		}
	}
	fullscreenTitle := "Open fullscreen reader"
	if m.readerFullscreen {
		fullscreenTitle = "Return to split view"
	}
	conversationTitle := "Open conversation"
	if m.thread.open {
		conversationTitle = "Close conversation"
	}
	attachmentsTitle := "Browse attachments"
	if m.attachments.open {
		attachmentsTitle = "Close attachment viewer"
	}
	items := []menuItem{
		{"all-accounts", "NAVIGATE", "All accounts", "Combined inboxes, newest first", ""},
		{"accounts", "NAVIGATE", "Switch account", "Independent mailbox and reading position", "Ctrl+A"},
		{"sidebar", "NAVIGATE", sidebarTitle, "Hide or show the left mailbox list", "Ctrl+B"},
		{"b", "NAVIGATE", "Choose mailbox", "Inbox, sent, drafts and Gmail labels", "b"},
		{"focus", "NAVIGATE", "Switch pane", "Folders, list, reading pane", "Tab"},
		{"U", "NAVIGATE", unreadTitle, "Toggle the unread filter in the current mailbox", "U"},
		{"S", "NAVIGATE", "Save current search", "Keep a reusable search for this account", "S"},
		{"B", "NAVIGATE", "Saved searches", "Open a saved Gmail query", "B"},
		{"help", "NAVIGATE", "Shortcut reference", "Browse every key without running an action", "?"},
		{"O", "WRITE", "Outbox", "Review queued or failed messages", "O"},
		{"alt+R", "WRITE", "Reply all", "Reply to sender and other recipients", "Alt+Shift+R"},
		{"f", "WRITE", "Forward", "Forward body and attachments", "f"},
		{"z", "MAIL", "Undo last action", "Restore the prior state of the last change", "z"},
		{"Z", "MAIL", "Recent actions", "Review actions and undo a batch", "Z"},
		{"m", "MAIL", "Move to mailbox", "Apply to the selection or current message", "m"},
		{"l", "MAIL", "Apply label", "Apply a Gmail label", "l"},
		{"*", "MAIL", "Select page", "Space selects one message; * selects the page", "*"},
		{"V", "MAIL", "Select email range", "j/k extends; V keeps; Enter opens actions; Esc clears", "Shift+V"},
		{"search-mail", "NAVIGATE", "Search mail", "Gmail operators: from:, subject:, has:attachment", "/"},
		{"next-page", "NAVIGATE", "Next page", "20 messages per page; three pages prefetched", "Ctrl+N"},
		{"previous-page", "NAVIGATE", "Previous page", "Return to the previous page", "Ctrl+P"},
		{"refresh", "MAIL", "Refresh", "Keep cached messages visible while loading", "R"},
		{"e", "MAIL", "Archive", "Remove from Inbox", "e"},
		{"#", "MAIL", "Move to Trash", "Confirmation before moving", "#"},
		{"s", "MAIL", starTitle, "Stars a selection; toggles the current message", "s"},
		{"u", "MAIL", readTitle, "Marks a selection read; toggles the current message", "u"},
		{"enter", "READ", "Open message", "Focus reader and mark read", "Enter"},
		{"fullscreen", "READ", fullscreenTitle, "Expand the email; F or Esc returns to the split view", "Shift+F"},
		{"find-message", "READ", "Find in open email", "Search the selected message; n and N move through matches", "/"},
		{"next-match", "READ", "Next search match", "Jump within the open email using mailbox search or find-in-message", "n"},
		{"previous-match", "READ", "Previous search match", "Jump backward through matches in the open email", "N"},
		{"conversation", "READ", conversationTitle, "Full Gmail conversation with reply relationships", "t"},
		{"P", "READ", "Go to parent reply", "Open the email that this reply answers", "P"},
		{"v", "READ", "Toggle quoted history", "Expand or fold older quoted text", "v"},
		{"H", "READ", "Toggle original HTML", "Kitty original design or selectable styled text", "H"},
		{"load-images", "READ", "Load remote images", "Fetch image assets for this email once", "i"},
		{"trust-images", "READ", "Trust remote images from sender", "Future messages from this address load automatically", "Shift+I"},
		{"y", "READ", "Copy entire email", "Drag to copy a selection; click to open links", "y"},
		{"attachments", "FILES", attachmentsTitle, "Text, PDF and image previews; fullscreen keeps files on the right", "a"},
		{"D", "FILES", "Save attachments", "Save to Downloads/poste", "D"},
		{"c", "WRITE", "New message", "Use your default sender, or the current account if unset", "c"},
		{"r", "WRITE", "Reply", "Reply to the opened message", "r"},
		{"snooze", "MAIL", "Snooze on this device", "Hide in Poste until a local deadline; provider mailbox stays unchanged", ""},
		{"follow-up", "MAIL", "Remind me about this email", "Local follow-up reminder; message stays visible", ""},
		{"reminders", "NAVIGATE", "Reminders", "Review due mail, reschedule or unsnooze on this device", ""},
		{"d", "WRITE", "Drafts", "Resume local and provider-synchronized drafts", "d"},
		{"settings", "PERSONALIZE", "Settings", "Accounts, appearance, reading, sync and composing", ","},
		{"T", "PERSONALIZE", "Choose theme", "Preview colors; Enter saves; Esc cancels", "T"},
	}
	if m.canEditDraft() {
		for i := range items {
			if items[i].id == "enter" {
				items[i] = menuItem{"edit-draft", "WRITE", "Edit selected draft", "Resume the saved draft with its subject, recipients, body and attachments", "Enter"}
			}
			if items[i].id == "#" {
				items[i] = menuItem{"#", "WRITE", "Delete selected draft", "Removes it from Poste and from your mail provider, after confirmation", "x"}
			}
		}
	}
	if m.isMicrosoft() {
		items = slices.DeleteFunc(items, func(item menuItem) bool { return item.id == "l" })
		for i := range items {
			items[i].detail = strings.ReplaceAll(items[i].detail, "Gmail", "Outlook")
			if items[i].id == "b" {
				items[i].detail = "Inbox, sent, drafts and Outlook folders"
			}
		}
	}
	items = append(items, m.settingCommands()...)
	m.sortCommands(items)
	return items
}

func commandGroupOrder() map[string]int {
	return map[string]int{"NAVIGATE": 0, "MAIL": 1, "READ": 2, "FILES": 3, "WRITE": 4, "COMPOSER": 5, "PERSONALIZE": 6}
}

func sortCommands(items []menuItem) {
	groups := commandGroupOrder()
	sort.SliceStable(items, func(i, j int) bool { return groups[items[i].group] < groups[items[j].group] })
}

func (m Model) sortCommands(items []menuItem) {
	groups := commandGroupOrder()
	preferred := "MAIL"
	switch {
	case m.mode == modeCompose:
		preferred = "COMPOSER"
	case m.attachments.open:
		preferred = "FILES"
	case m.readerFullscreen || m.thread.open || m.focus == paneReader:
		preferred = "READ"
	case m.focus == paneFolders:
		preferred = "NAVIGATE"
	}
	sort.SliceStable(items, func(i, j int) bool {
		left, right := groups[items[i].group], groups[items[j].group]
		if items[i].group == preferred {
			left = -1
		}
		if items[j].group == preferred {
			right = -1
		}
		return left < right
	})
}

func (m Model) commandContextLabel() string {
	switch {
	case m.mode == modeCompose:
		return "COMPOSING"
	case m.attachments.open:
		return "ATTACHMENTS"
	case m.readerFullscreen || m.thread.open || m.focus == paneReader:
		return "READING"
	case m.focus == paneFolders:
		return "MAILBOXES"
	case len(m.batchSelection) > 0:
		return "MESSAGE SELECTION"
	default:
		return "MESSAGE LIST"
	}
}

func commandMatchScore(item menuItem, query string) int {
	title := strings.ToLower(item.title)
	key := strings.ToLower(item.key)
	switch {
	case title == query || key == query:
		return 0
	case slices.Contains(strings.Fields(title), query):
		return 1
	case strings.HasPrefix(title, query):
		return 2
	case strings.Contains(title, query):
		return 3
	case strings.Contains(strings.ToLower(item.group+" "+item.detail+" "+item.key), query):
		return 4
	default:
		return -1
	}
}

func helpOnlyItems() []menuItem {
	return []menuItem{
		{"", "NAVIGATE", "Move within a pane", "Use arrows or j/k in folders, messages, and the reader", "↑/↓ · j/k"},
		{"", "NAVIGATE", "Command palette", "Type an action or shortcut, then Enter runs it", "Ctrl+K"},
		{"", "NAVIGATE", "First / last message", "Jump within the loaded list or conversation", "g / G"},
		{"", "NAVIGATE", "Quit", "Pending sends require review on next launch", "q"},
		{"", "READ", "Open referenced link", "Use the marker printed beside a link", "Alt+1…9,0,a…z"},
		{"", "MAIL", "Select one message", "Press Space; Enter opens selection actions", "Space"},
		{"", "MAIL", "Clear selection", "Clear selected messages before returning to navigation", "Esc"},
		{"", "MAIL", "Manage Gmail labels", "In the label picker: + create, r rename, x delete, - remove from messages", "l"},
		{"", "READ", "Previous / next message", "Change the email while keeping reader focus", "[ / ]"},
		{"", "READ", "Previous / next reply", "Move between replies inside the open conversation", "{ / }"},
		{"", "READ", "Load older replies", "Fetch the next 20 conversation headers", "o"},
		{"", "READ", "Scroll a screen", "Scroll the reader; changes pages when the message list has focus", "PgUp/PgDn"},
		{"", "FILES", "Choose file / scroll preview", "While browsing attachments, Tab switches focus; [ / ] changes file", "Tab"},
		{"", "FILES", "Previous / next PDF page", "Inside the attachment viewer; v switches image and extracted text", "p / n"},
		{"", "COMPOSER", "Next / previous field", "Move through To, CC, BCC, subject and body", "Tab"},
		{"", "COMPOSER", "Review and send", "Confirm, then z cancels or Ctrl+X sends at once during the send delay", "Ctrl+X"},
		{"", "COMPOSER", "Save and close", "Drafts also autosave after a pause in typing", "Ctrl+S"},
		{"", "COMPOSER", "Attach a file", "Local file picker; up to 18 MiB of attachments combined", "Ctrl+O"},
		{"", "COMPOSER", "Voice dictation", "Hold Space to record in the focused field; release to transcribe; Alt+D toggles, Esc cancels", "Hold Space / Alt+D"},
		{"", "COMPOSER", "Remove attachment", "Choose an attached file, then Enter removes it", "Ctrl+D"},
		{"", "COMPOSER", "Suggest recipients", "Contacts come only from mail cached for this account", "Ctrl+N"},
		{"", "COMPOSER", "Switch sending account", "Saves this account's draft before switching; return to resume it", "Ctrl+A"},
		{"", "COMPOSER", "Close composer", "Choose save, discard, or continue editing", "Esc"},
	}
}
func (m *Model) executeCommand(id string) tea.Cmd {
	if strings.HasPrefix(id, "setting:") {
		return m.executeSettingCommand(id)
	}
	switch id {
	case "edit-draft":
		return m.editSelectedDraft()
	case "snooze":
		m.openReminderPicker(account.ReminderSnooze)
		return nil
	case "follow-up":
		m.openReminderPicker(account.ReminderFollowUp)
		return nil
	case "reminders":
		m.openReminderList()
		return nil
	case "all-accounts":
		return m.openAllAccounts()
	case "settings", "accounts":
		m.openMenu(id)
		return nil
	case "help":
		m.openMenu("help")
		return nil
	case "b":
		m.folderPicker = true
		m.folderChoice = m.folder
		return nil
	case "focus":
		next, cmd := m.Update(tea.KeyMsg{Type: tea.KeyTab})
		*m = next.(Model)
		return cmd
	case "sidebar":
		return m.toggleMailboxRail()
	case "U":
		m.unreadFilter = !m.unreadFilter
		m.resetPages()
		return m.load()
	case "S":
		m.saveSearchPrompt()
		return nil
	case "B":
		m.openMenu("searches")
		return nil
	case "O":
		m.openDraftList(true)
		return nil
	case "alt+R":
		return m.replyAll()
	case "f":
		return m.startForward()
	case "z":
		if m.cancelPendingSend() {
			return nil
		}
		return m.undoAction(-1)
	case "Z":
		m.openMenu("history")
		return nil
	case "m", "l":
		kind := "move"
		if id == "l" {
			kind = "labels"
		}
		m.openMenu(kind)
		return nil
	case "*":
		m.toggleSelection(true)
		return nil
	case "V":
		return m.toggleMailRange()
	case "search-mail":
		return m.startSearch()
	case "next-page":
		return m.turnPage(1)
	case "previous-page":
		return m.turnPage(-1)
	case "refresh":
		return m.load()
	case "e":
		return m.move("all")
	case "#":
		if m.canEditDraft() {
			return m.deleteSelectedDraft()
		}
		if _, ok := m.selected(); ok {
			m.confirm = confirmTrash
		}
		return nil
	case "s":
		if len(m.batchSelection) > 0 {
			return m.selectionAction("star")
		}
		if item, ok := m.selected(); ok {
			return m.flag(`\Flagged`, !item.Starred)
		}
		return nil
	case "u":
		if len(m.batchSelection) > 0 {
			return m.selectionAction("read")
		}
		if item, ok := m.selected(); ok {
			return m.flag(`\Seen`, item.Unread)
		}
		return nil
	case "enter":
		return m.mailKey(tea.KeyMsg{Type: tea.KeyEnter})
	case "fullscreen":
		return m.toggleReaderFullscreen()
	case "find-message":
		return m.startReaderFind()
	case "next-match":
		return m.navigateReaderMatch(1)
	case "previous-match":
		return m.navigateReaderMatch(-1)
	case "conversation":
		if m.thread.open {
			return m.closeThread()
		}
		return m.openThread()
	case "P", "v":
		if !m.thread.open {
			m.setStatus("Open the conversation first", false)
			return nil
		}
		return m.threadKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(id)})
	case "H":
		return m.toggleHTML()
	case "load-images":
		return m.loadRemoteImages(true)
	case "trust-images":
		return m.toggleTrustedImageSender()
	case "y":
		return m.copyMessage()
	case "attachments":
		if m.attachments.open {
			return m.attachmentKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'a'}})
		}
		return m.openAttachments()
	case "D":
		if letter := m.visibleLetter(); letter != nil && len(letter.Attachments) > 0 {
			attachments := append([]mailbox.Attachment(nil), letter.Attachments...)
			return func() tea.Msg { return saveAttachments(attachments) }
		}
		return nil
	case "c":
		return m.startCompose(false)
	case "r":
		return m.startCompose(true)
	case "d":
		m.openDraftList(false)
		return m.refreshDraftsCmd()
	case "T":
		m.openThemes()
		return nil
	}
	key := tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(id)}
	switch id {
	case "compose-send":
		key = tea.KeyMsg{Type: tea.KeyCtrlX}
	case "compose-save":
		key = tea.KeyMsg{Type: tea.KeyCtrlS}
	case "compose-attach":
		key = tea.KeyMsg{Type: tea.KeyCtrlO}
	case "compose-dictate":
		key = tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune{'d'}, Alt: true}
	case "compose-remove":
		key = tea.KeyMsg{Type: tea.KeyCtrlD}
	case "compose-recipients":
		key = tea.KeyMsg{Type: tea.KeyCtrlN}
	case "compose-account":
		key = tea.KeyMsg{Type: tea.KeyCtrlA}
	case "compose-close":
		key = tea.KeyMsg{Type: tea.KeyCtrlC}
	}
	next, cmd := m.Update(key)
	*m = next.(Model)
	return cmd
}
