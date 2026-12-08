package ui

import (
	"github.com/hacke-rc/poste/internal/mailbox"
	"slices"
	"sort"
	"strings"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"github.com/hacke-rc/poste/internal/account"
)

// command is one palette action: what the palette lists and what running it
// does. A command with a bind is also a mail-screen shortcut, so the key and
// the palette entry cannot drift apart.
type command struct {
	id, group, title, detail string
	key                      string // shortcut as shown to the user
	bind                     string // Bubble Tea key that runs it on the mail screen, whichever pane has focus
	run                      func(*Model) tea.Cmd
}

func (c command) item() menuItem {
	return menuItem{c.id, c.group, c.title, c.detail, c.key}
}

// do adapts an action that starts no command.
func do(action func(*Model)) func(*Model) tea.Cmd {
	return func(m *Model) tea.Cmd {
		action(m)
		return nil
	}
}

func opens(kind menuKind) func(*Model) tea.Cmd {
	return do(func(m *Model) { m.openMenu(kind) })
}

// press runs a command as its keystroke. The composer's palette entries are
// its shortcuts by another name, so they stay subject to the composer's own
// rules about when a key applies.
func press(key tea.KeyPressMsg) func(*Model) tea.Cmd {
	return func(m *Model) tea.Cmd { return m.keyPressed(key) }
}

func runes(s string) tea.KeyPressMsg {
	return textKey(s)
}

var (
	// staticMailCommands is the canonical table of mail-screen palette actions,
	// populated in init() to avoid package-var initialization cycles with
	// command handlers that reference mailCommands().
	staticMailCommands []command

	// mailBoundCommands maps each non-empty .bind in staticMailCommands to its
	// runner for zero-alloc key dispatch on the mail screen.
	mailBoundCommands map[string]func(*Model) tea.Cmd

	// staticMailCommandKeys maps each static mail-screen command ID to its
	// footer key label, derived from staticMailCommands.
	staticMailCommandKeys map[string]string
)

func init() {
	staticMailCommands = []command{
		{"all-accounts", "NAVIGATE", "All accounts", "Combined inboxes, newest first", "", "", (*Model).openAllAccounts},
		{"accounts", "NAVIGATE", "Switch account", "Independent mailbox and reading position", "Ctrl+A", "ctrl+a", opens(menuAccounts)},
		{"sidebar", "NAVIGATE", "Hide mailbox panel", "Hide or show the left mailbox list", "Ctrl+B", "", (*Model).toggleMailboxRail},
		{"b", "NAVIGATE", "Choose mailbox", "Inbox, sent, drafts and Gmail labels", "b", "", do((*Model).openFolderPicker)},
		{"focus", "NAVIGATE", "Switch pane", "Folders, list, reading pane", "Tab", "", press(tea.KeyPressMsg{Code: tea.KeyTab})},
		{"U", "NAVIGATE", "Show unread only", "Toggle the unread filter in the current mailbox", "U", "U", (*Model).toggleUnreadFilter},
		{"S", "NAVIGATE", "Save current search", "Keep a reusable search for this account", "S", "S", do((*Model).saveSearchPrompt)},
		{"B", "NAVIGATE", "Saved searches", "Open a saved Gmail query", "B", "B", opens(menuSearches)},
		{"help", "NAVIGATE", "Shortcut reference", "Browse every key without running an action", "?", "?", opens(menuHelp)},
		{"O", "WRITE", "Outbox", "Review queued or failed messages", "O", "O", do(func(m *Model) { m.openDraftList(true) })},
		{"alt+R", "WRITE", "Reply all", "Reply to sender and other recipients", "Alt+Shift+R", "alt+shift+r", (*Model).replyAll},
		{"f", "WRITE", "Forward", "Forward body and attachments", "f", "f", (*Model).startForward},
		{"z", "MAIL", "Undo last action", "Restore the prior state of the last change", "z", "z", (*Model).undoLast},
		{"Z", "MAIL", "Recent actions", "Review actions and undo a batch", "Z", "Z", opens(menuHistory)},
		{"m", "MAIL", "Move to mailbox", "Apply to the selection or current message", "m", "m", opens(menuMove)},
		{"l", "MAIL", "Apply label", "Apply a Gmail label", "l", "l", opens(menuLabels)},
		{"*", "MAIL", "Select page", "Space selects one message; * selects the page", "*", "*", do(func(m *Model) { m.toggleSelection(true) })},
		{"V", "MAIL", "Select email range", "j/k extends; V keeps; Enter opens actions; Esc clears", "Shift+V", "", (*Model).toggleMailRange},
		{"search-mail", "NAVIGATE", "Search mail", "Gmail operators: from:, subject:, has:attachment", "/", "", (*Model).startSearch},
		{"next-page", "NAVIGATE", "Next page", "20 messages per page; three pages prefetched", "Ctrl+N", "", func(m *Model) tea.Cmd { return m.turnPage(1) }},
		{"previous-page", "NAVIGATE", "Previous page", "Return to the previous page", "Ctrl+P", "", func(m *Model) tea.Cmd { return m.turnPage(-1) }},
		{"refresh", "MAIL", "Refresh", "Keep cached messages visible while loading", "R", "", (*Model).load},
		{"e", "MAIL", "Archive", "Remove from Inbox", "e", "", func(m *Model) tea.Cmd { return m.move(mailbox.FolderAll) }},
		{"#", "MAIL", "Move to Trash", "Confirmation before moving", "#", "", (*Model).trashSelected},
		{"s", "MAIL", "Star mail", "Stars a selection; toggles the current message", "s", "", (*Model).starSelection},
		{"u", "MAIL", "Mark mail read", "Marks a selection read; toggles the current message", "u", "", (*Model).readSelection},
		{"enter", "READ", "Open message", "Focus reader and mark read", "Enter", "", func(m *Model) tea.Cmd { return m.mailKey(tea.KeyPressMsg{Code: tea.KeyEnter}) }},
		{"fullscreen", "READ", "Open fullscreen reader", "Expand the email; F or Esc returns to the split view", "Shift+F", "", (*Model).toggleReaderFullscreen},
		{"find-message", "READ", "Find in open email", "Search the selected message; n and N move through matches", "/", "", (*Model).startReaderFind},
		{"next-match", "READ", "Next search match", "Jump within the open email using mailbox search or find-in-message", "n", "", func(m *Model) tea.Cmd { return m.navigateReaderMatch(1) }},
		{"previous-match", "READ", "Previous search match", "Jump backward through matches in the open email", "N", "", func(m *Model) tea.Cmd { return m.navigateReaderMatch(-1) }},
		{"conversation", "READ", "Open conversation", "Full Gmail conversation with reply relationships", "t", "", (*Model).toggleThread},
		{"P", "READ", "Go to parent reply", "Open the email that this reply answers", "P", "", inConversation("P")},
		{"v", "READ", "Toggle quoted history", "Expand or fold older quoted text", "v", "", inConversation("v")},
		{"H", "READ", "Toggle original HTML", "Kitty original design or selectable styled text", "H", "H", (*Model).toggleHTML},
		{"scroll-left", "READ", "Scroll left", "Wide code and tables; Shift+wheel also scrolls sideways", "<", "", func(m *Model) tea.Cmd { m.scrollSideways(-1); return nil }},
		{"scroll-right", "READ", "Scroll right", "Show the rest of lines too wide for the reader", ">", "", func(m *Model) tea.Cmd { m.scrollSideways(1); return nil }},
		{"y", "READ", "Copy entire email", "Drag to copy a selection; click to open links", "y", "y", (*Model).copyMessage},
		{"attachments", "FILES", "Browse attachments", "Text, PDF and image previews; fullscreen keeps files on the right", "a", "", (*Model).toggleAttachments},
		{"D", "FILES", "Save attachments", "Save to Downloads/poste", "D", "", (*Model).saveLetterAttachments},
		{"c", "WRITE", "New message", "Use your default sender, or the current account if unset", "c", "", func(m *Model) tea.Cmd { return m.startCompose(false) }},
		{"r", "WRITE", "Reply", "Reply to the opened message", "r", "", func(m *Model) tea.Cmd { return m.startCompose(true) }},
		{"snooze", "MAIL", "Snooze on this device", "Hide in Poste until a local deadline; provider mailbox stays unchanged", "", "", do(func(m *Model) { m.openReminderPicker(account.ReminderSnooze) })},
		{"follow-up", "MAIL", "Remind me about this email", "Local follow-up reminder; message stays visible", "", "", do(func(m *Model) { m.openReminderPicker(account.ReminderFollowUp) })},
		{"reminders", "NAVIGATE", "Reminders", "Review due mail, reschedule or unsnooze on this device", "", "", do((*Model).openReminderList)},
		{"d", "WRITE", "Drafts", "Resume local and provider-synchronized drafts", "d", "d", (*Model).openDrafts},
		{"settings", "PERSONALIZE", "Settings", "Accounts, appearance, reading, sync and composing", ",", ",", opens(menuSettings)},
		{"T", "PERSONALIZE", "Choose theme", "Preview colors; Enter saves; Esc cancels", "T", "T", do((*Model).openThemes)},
		{"onboarding", "PERSONALIZE", "Setup walkthrough", "Pick your colors, composer keys and mail account", "", "", do((*Model).OpenOnboarding)},
	}
	mailBoundCommands = make(map[string]func(*Model) tea.Cmd, len(staticMailCommands))
	staticMailCommandKeys = make(map[string]string, len(staticMailCommands))
	for _, cmd := range staticMailCommands {
		if cmd.bind != "" {
			mailBoundCommands[cmd.bind] = cmd.run
		}
		if cmd.key != "" {
			staticMailCommandKeys[cmd.id] = footerKey(cmd.key)
		}
	}
}

// mailCommands is every action of the mail screen, in palette order.
func (m Model) mailCommands() []command {
	list := slices.Clone(staticMailCommands)
	item, hasSelected := m.selected()
	single := hasSelected && len(m.batchSelection) == 0
	for i := range list {
		switch list[i].id {
		case "sidebar":
			if m.mailboxRailHidden {
				list[i].title = "Show mailbox panel"
			}
		case "U":
			if m.unreadFilter {
				list[i].title = "Show all mail"
			}
		case "s":
			if single && item.Starred {
				list[i].title = "Remove star"
			}
		case "u":
			if single && !item.Unread {
				list[i].title = "Mark mail unread"
			}
		case "fullscreen":
			if m.readerFullscreen {
				list[i].title = "Return to split view"
			}
		case "conversation":
			if m.thread.open {
				list[i].title = "Close conversation"
			}
		case "attachments":
			if m.attachments.open {
				list[i].title = "Close attachment viewer"
			}
		}
	}
	return list
}

// inConversation runs a conversation key for the palette, which can be opened
// when no conversation is.
func inConversation(key string) func(*Model) tea.Cmd {
	return func(m *Model) tea.Cmd {
		if !m.thread.open {
			m.setStatus("Open the conversation first", false)
			return nil
		}
		return m.threadKey(runes(key))
	}
}

func composeCommands() []command {
	return []command{
		{"compose-send", "COMPOSER", "Review and send", "Validate the message, then ask for confirmation; Shift+Enter or Ctrl+Enter too, in terminals that report them", "Ctrl+X", "", press(tea.KeyPressMsg{Code: 'x', Mod: tea.ModCtrl})},
		{"compose-save", "COMPOSER", "Save and close", "Save this account's local draft and return to mail", "Ctrl+S", "", press(tea.KeyPressMsg{Code: 's', Mod: tea.ModCtrl})},
		{"compose-attach", "COMPOSER", "Attach a file", "Open the local file picker; files dropped on the terminal attach too", "Ctrl+O", "", press(tea.KeyPressMsg{Code: 'o', Mod: tea.ModCtrl})},
		{"compose-editor", "COMPOSER", "Write in your editor", "Open the message body in your own editor; it comes back here when you quit", "Alt+E", "", press(tea.KeyPressMsg{Code: 'e', Mod: tea.ModAlt})},
		{"compose-dictate", "COMPOSER", "Voice dictation", "Hold Space to record in the focused field; release to transcribe; Alt+D toggles, Esc cancels", "Hold Space / Alt+D", "", press(tea.KeyPressMsg{Code: 'd', Mod: tea.ModAlt})},
		{"compose-remove", "COMPOSER", "Remove an attachment", "Choose a file already attached to this draft", "Ctrl+D", "", press(tea.KeyPressMsg{Code: 'd', Mod: tea.ModCtrl})},
		{"compose-recipients", "COMPOSER", "Suggest recipients", "Search contacts learned from this account's cached mail", "Ctrl+N", "", press(tea.KeyPressMsg{Code: 'n', Mod: tea.ModCtrl})},
		{"compose-copies", "COMPOSER", "Add Cc and Bcc", "Show the Cc and Bcc fields and move to Cc", "Alt+C", "", press(tea.KeyPressMsg{Code: 'c', Mod: tea.ModAlt})},
		{"compose-account", "COMPOSER", "Switch sending account", "Save this draft before changing accounts", "Ctrl+A", "", press(tea.KeyPressMsg{Code: 'a', Mod: tea.ModCtrl})},
		// Ctrl+C, not Esc: Vim bindings give Esc to the editor.
		{"compose-close", "COMPOSER", "Close composer", "Choose whether to save, discard, or keep writing", "Esc", "", press(tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl})},
	}
}

// commands is what the palette offers right now, most relevant group first.
func (m Model) commands() []command {
	if m.mode == modeCompose {
		return append(composeCommands(), m.settingCommands()...)
	}
	list := m.mailCommands()
	if m.canEditDraft() {
		for i := range list {
			switch list[i].id {
			case "enter":
				list[i] = command{"edit-draft", "WRITE", "Edit selected draft", "Resume the saved draft with its subject, recipients, body and attachments", "Enter", "", (*Model).editSelectedDraft}
			case "#":
				list[i].group, list[i].title, list[i].key = "WRITE", "Delete selected draft", "x"
				list[i].detail = "Removes it from Poste and from your mail provider, after confirmation"
			}
		}
	}
	if !m.hasLabels() {
		list = slices.DeleteFunc(list, func(c command) bool { return c.id == "l" })
	}
	if name := m.currentIdentity().ProviderLabel(); !m.hasLabels() && !m.isMicrosoft() {
		for i := range list {
			list[i].detail = strings.ReplaceAll(list[i].detail, "Gmail operators: from:, subject:, has:attachment", "Searches subjects, senders and text")
			list[i].detail = strings.ReplaceAll(list[i].detail, "Gmail", name)
		}
	}
	if m.isMicrosoft() {
		for i := range list {
			list[i].detail = strings.ReplaceAll(list[i].detail, "Gmail", "Outlook")
			if list[i].id == "b" {
				list[i].detail = "Inbox, sent, drafts and Outlook folders"
			}
		}
	}
	list = append(list, m.settingCommands()...)
	preferred := m.preferredCommandGroup()
	sort.SliceStable(list, func(i, j int) bool {
		return commandGroupRank(list[i].group, preferred) < commandGroupRank(list[j].group, preferred)
	})
	return list
}

func (m Model) commandItems() []menuItem {
	list := m.commands()
	items := make([]menuItem, len(list))
	for i, c := range list {
		items[i] = c.item()
	}
	return items
}

func (m *Model) executeCommand(id string) tea.Cmd {
	for _, c := range m.commands() {
		if c.id == id {
			return c.run(m)
		}
	}
	return nil
}

var commandGroups = []string{"NAVIGATE", "MAIL", "READ", "FILES", "WRITE", "COMPOSER", "PERSONALIZE"}

// commandGroupRank orders palette groups; the preferred group sorts first.
func commandGroupRank(group, preferred string) int {
	if group == preferred && preferred != "" {
		return -1
	}
	return slices.Index(commandGroups, group)
}

// preferredCommandGroup is the group that matches what the user is doing.
func (m Model) preferredCommandGroup() string {
	switch {
	case m.mode == modeCompose:
		return "COMPOSER"
	case m.attachments.open:
		return "FILES"
	case m.readerFullscreen || m.thread.open || m.focus == paneReader:
		return "READ"
	case m.focus == paneFolders:
		return "NAVIGATE"
	}
	return "MAIL"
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

// helpItems is the keyboard guide: every command plus the keys that are not
// commands, grouped in the fixed reference order.
func (m Model) helpItems() []menuItem {
	items := append(m.commandItems(), []menuItem{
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
		{"", "COMPOSER", "Indent a line", "In the message body, in terminals that tell Ctrl+I from Tab", "Ctrl+I"},
		{"", "COMPOSER", "Review and send", "Confirm, then z cancels or Ctrl+X sends at once during the send delay", "Ctrl+X"},
		{"", "COMPOSER", "Save and close", "Drafts also autosave after a pause in typing", "Ctrl+S"},
		{"", "COMPOSER", "Attach a file", "Local file picker; up to 18 MiB of attachments combined", "Ctrl+O"},
		{"", "COMPOSER", "Quote the original", "On a reply, put the quoted message below your text, or take it out", "Alt+Q"},
		{"", "COMPOSER", "Write in your editor", "Settings › Composing picks it; otherwise $VISUAL, then $EDITOR", "Alt+E"},
		{"", "COMPOSER", "Voice dictation", "Hold Space to record in the focused field; release to transcribe; Alt+D toggles, Esc cancels", "Hold Space / Alt+D"},
		{"", "COMPOSER", "Remove attachment", "Choose an attached file, then Enter removes it", "Ctrl+D"},
		{"", "COMPOSER", "Suggest recipients", "Contacts come only from mail cached for this account", "Ctrl+N"},
		{"", "COMPOSER", "Switch sending account", "Saves this account's draft before switching; return to resume it", "Ctrl+A"},
		{"", "COMPOSER", "Close composer", "Choose save, discard, or continue editing", "Esc"},
	}...)
	// The guide starts with what applies here, most relevant group first; Tab
	// or a search shows every key.
	preferred := ""
	if !m.menu.allKeys && m.menu.filter.Value() == "" {
		items = slices.DeleteFunc(items, func(item menuItem) bool { return !m.guideApplies(item) })
		preferred = m.preferredCommandGroup()
	}
	sort.SliceStable(items, func(i, j int) bool {
		return commandGroupRank(items[i].group, preferred) < commandGroupRank(items[j].group, preferred)
	})
	return items
}

// guideApplies reports whether a guide row's key does something on the mail
// screen as it is now. The guide opens only from the mail screen.
func (m Model) guideApplies(item menuItem) bool {
	switch item.group {
	case "COMPOSER":
		return false
	case "FILES":
		l := m.visibleLetter()
		return m.attachments.open || l != nil && len(l.Attachments) > 0
	}
	switch item.title {
	case "Go to parent reply", "Toggle quoted history", "Previous / next reply", "Load older replies":
		return m.thread.open
	case "Next search match", "Previous search match":
		return m.query != "" || m.readerFind.query != ""
	case "Scroll left", "Scroll right":
		return m.readerWide
	}
	return true
}

func commandsMenu() menuSpec {
	return menuSpec{
		title: "Command palette",
		context: func(m Model, _ int) string {
			return themeStyles().label.Bold(true).Render(m.commandContextLabel())
		},
		hints: hints(keyHint{"Enter", "run"}, keyHint{"Esc", "close"}),
		items: Model.commandItems,
		choose: func(m *Model, item menuItem) tea.Cmd {
			m.menu = overlay{}
			return m.executeCommand(item.id)
		},
		catalog: true,
		palette: true,
	}
}

// helpMenu is the keyboard guide.
func helpMenu() menuSpec {
	return menuSpec{
		heading: func(m Model) string {
			if m.menu.allKeys {
				return "Keyboard guide · all keys"
			}
			return "Keyboard guide · " + strings.ToLower(m.commandContextLabel())
		},
		hints: func(m Model) []keyHint {
			scope := keyHint{"Tab", "all keys"}
			if m.menu.allKeys {
				scope = keyHint{"Tab", "keys here"}
			}
			return []keyHint{{"Enter", "run"}, {"/", "search all"}, scope, {"Esc", "close"}}
		},
		items: Model.helpItems,
		// Enter runs the row: a command as the palette runs it, any other
		// single key as if it were pressed.
		choose: func(m *Model, item menuItem) tea.Cmd {
			m.menu = overlay{}
			if item.id != "" {
				return m.executeCommand(item.id)
			}
			if key, ok := hintKey(item.key); ok {
				return m.keyPressed(key)
			}
			m.setStatus(item.title+": "+item.key, false)
			return m.renderImages()
		},
		key: func(m *Model, key string) tea.Cmd {
			if key == "tab" || key == "shift+tab" {
				m.menu.allKeys = !m.menu.allKeys
				m.menu.cursor = 0
			}
			return nil
		},
		catalog: true,
	}
}

// The named actions below are shared by the palette and the keyboard.

func (m *Model) toggleCommandPalette() tea.Cmd {
	if m.menu.kind == menuCommands {
		m.menu = overlay{}
		return m.renderImages()
	}
	m.openMenu(menuCommands)
	return textinput.Blink
}

func (m *Model) openFolderPicker() {
	m.folderPicker = true
	m.folderChoice = m.folder
}

func (m *Model) toggleUnreadFilter() tea.Cmd {
	m.unreadFilter = !m.unreadFilter
	m.resetPages()
	return m.load()
}

// undoLast is z: it cancels a send still in its undo window, otherwise it
// undoes the most recent mail change.
func (m *Model) undoLast() tea.Cmd {
	if m.cancelPendingSend() {
		return m.endSendBarFlash()
	}
	return m.undoAction(-1)
}

func (m *Model) openDrafts() tea.Cmd {
	m.openDraftList(false)
	return m.refreshDraftsCmd()
}

func (m *Model) toggleStar() tea.Cmd {
	if item, ok := m.selected(); ok {
		return m.flag(mailbox.FlagStarred, !item.Starred)
	}
	return nil
}

func (m *Model) toggleRead() tea.Cmd {
	if item, ok := m.selected(); ok {
		return m.flag(mailbox.FlagSeen, item.Unread)
	}
	return nil
}

// starSelection and readSelection act on a multi-selection when there is one
// and otherwise toggle the message under the cursor.
func (m *Model) starSelection() tea.Cmd {
	if len(m.batchSelection) > 0 {
		return m.selectionAction("star")
	}
	return m.toggleStar()
}

func (m *Model) readSelection() tea.Cmd {
	if len(m.batchSelection) > 0 {
		return m.selectionAction("read")
	}
	return m.toggleRead()
}

// trashSelected asks before moving mail to Trash. A draft row is deleted as
// a draft instead, with its own confirmation.
func (m *Model) trashSelected() tea.Cmd {
	if m.canEditDraft() {
		return m.deleteSelectedDraft()
	}
	if _, ok := m.selected(); ok {
		m.confirm = confirmTrash
		m.confirmChoice = 0
	}
	return nil
}

func (m *Model) toggleThread() tea.Cmd {
	if m.thread.open {
		return m.closeThread()
	}
	return m.openThread()
}

func (m *Model) toggleAttachments() tea.Cmd {
	if m.attachments.open {
		return m.closeAttachments()
	}
	return m.openAttachments()
}
