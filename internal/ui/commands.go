package ui

import (
	tea "github.com/charmbracelet/bubbletea"
	"sort"
)

func (m Model) commandItems() []menuItem {
	items := []menuItem{
		{"accounts", "NAVIGATE", "Switch account", "Independent mailbox and reading position", "Ctrl+A"},
		{"sidebar", "NAVIGATE", "Toggle mailbox panel", "Hide or show the left mailbox list", "Ctrl+B"},
		{"b", "NAVIGATE", "Choose mailbox", "Inbox, sent, drafts and Gmail labels", "b"},
		{"focus", "NAVIGATE", "Switch pane", "Folders, list, reading pane", "Tab"},
		{"U", "NAVIGATE", "Unread only", "Toggle unread filter in the current mailbox", "U"},
		{"S", "NAVIGATE", "Save current search", "Keep a reusable search for this account", "S"},
		{"B", "NAVIGATE", "Saved searches", "Open a saved Gmail query", "B"},
		{"O", "WRITE", "Outbox", "Review queued or failed messages", "O"},
		{"alt+r", "WRITE", "Reply all", "Reply to sender and other recipients", "Alt+R"},
		{"f", "WRITE", "Forward", "Forward body and attachments", "f"},
		{"z", "MAIL", "Undo last action", "Restore the prior state of the last change", "z"},
		{"Z", "MAIL", "Recent actions", "Review actions and undo a batch", "Z"},
		{"m", "MAIL", "Move to mailbox", "Apply to the selection or current message", "m"},
		{"l", "MAIL", "Apply label", "Apply a Gmail label", "l"},
		{"*", "MAIL", "Select page", "Space selects one message; * selects the page", "*"},
		{"V", "MAIL", "Select email range", "j/k extends; V keeps; Enter opens actions; Esc clears", "Shift+V"},
		{"/", "NAVIGATE", "Search mail", "Gmail operators: from:, subject:, has:attachment", "/"},
		{"n", "NAVIGATE", "Next page", "20 messages per page; three pages prefetched", "n"},
		{"p", "NAVIGATE", "Previous page", "Return to the previous page", "p"},
		{"R", "MAIL", "Refresh", "Keep cached messages visible while loading", "R"},
		{"e", "MAIL", "Archive", "Remove from Inbox", "e"},
		{"#", "MAIL", "Move to Trash", "Confirmation before moving", "#"},
		{"s", "MAIL", "Star mail", "Stars a selection; toggles the current message", "s"},
		{"u", "MAIL", "Mark mail read", "Marks a selection read; toggles the current message", "u"},
		{"enter", "READ", "Open message", "Focus reader and mark read", "Enter"},
		{"F", "READ", "Toggle fullscreen reader", "Expand the email; F or Esc returns to the split view", "Shift+F"},
		{"/", "READ", "Find in open email", "Search the selected message; n and N move through matches", "/"},
		{"t", "READ", "Open conversation", "Full Gmail conversation with reply relationships", "t"},
		{"P", "READ", "Go to parent reply", "Open the email that this reply answers", "P"},
		{"v", "READ", "Toggle quoted history", "Expand or fold older quoted text", "v"},
		{"H", "READ", "Toggle original HTML", "Kitty original design or selectable styled text", "H"},
		{"y", "READ", "Copy entire email", "Drag to copy a selection; click to open links", "y"},
		{"a", "FILES", "Browse attachments", "Text, PDF and image previews; fullscreen keeps files on the right", "a"},
		{"D", "FILES", "Save attachments", "Save to Downloads/poste", "D"},
		{"c", "WRITE", "New message", "Use your default sender, or the current account if unset", "c"},
		{"r", "WRITE", "Reply", "Reply to the opened message", "r"},
		{"d", "WRITE", "Local drafts", "Resume unfinished writing", "d"},
		{"settings", "PERSONALIZE", "Settings", "Accounts, appearance, reading, sync and composing", ","},
		{"T", "PERSONALIZE", "Choose theme", "Preview colors; Enter saves; Esc cancels", "T"},
	}
	sortCommands(items)
	return items
}

func sortCommands(items []menuItem) {
	groups := map[string]int{"NAVIGATE": 0, "MAIL": 1, "READ": 2, "FILES": 3, "WRITE": 4, "COMPOSER": 5, "PERSONALIZE": 6}
	sort.SliceStable(items, func(i, j int) bool { return groups[items[i].group] < groups[items[j].group] })
}

func helpOnlyItems() []menuItem {
	return []menuItem{
		{"", "NAVIGATE", "Move within a pane", "Use arrows or j/k in folders, messages, and the reader", "↑/↓ · j/k"},
		{"", "NAVIGATE", "Command palette", "Find an action, then Enter runs it", "Ctrl+P"},
		{"", "NAVIGATE", "First / last message", "Jump within the loaded list or conversation", "g / G"},
		{"", "NAVIGATE", "Quit", "Pending sends require review on next launch", "q"},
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
		{"", "COMPOSER", "Review and send", "Confirm, then z cancels during the configured send delay", "Ctrl+X"},
		{"", "COMPOSER", "Save and close", "Drafts also autosave after a pause in typing", "Ctrl+S"},
		{"", "COMPOSER", "Attach a file", "Local file picker; up to 18 MiB of attachments combined", "Ctrl+O"},
		{"", "COMPOSER", "Remove attachment", "Choose an attached file, then Enter removes it", "Ctrl+D"},
		{"", "COMPOSER", "Suggest recipients", "Contacts come only from mail cached for this account", "Ctrl+N"},
		{"", "COMPOSER", "Switch sending account", "Saves this account's draft before switching; return to resume it", "Ctrl+A"},
		{"", "COMPOSER", "Close composer", "Choose save, discard, or continue editing", "Esc"},
	}
}
func (m *Model) executeCommand(id string) tea.Cmd {
	switch id {
	case "settings", "accounts":
		m.openMenu(id)
		return nil
	case "focus":
		next, cmd := m.Update(tea.KeyMsg{Type: tea.KeyTab})
		*m = next.(Model)
		return cmd
	case "sidebar":
		return m.toggleMailboxRail()
	case "enter":
		next, cmd := m.Update(tea.KeyMsg{Type: tea.KeyEnter})
		*m = next.(Model)
		return cmd
	}
	next, cmd := m.Update(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune(id)})
	*m = next.(Model)
	return cmd
}
