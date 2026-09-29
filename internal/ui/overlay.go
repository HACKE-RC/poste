package ui

import (
	"fmt"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"path/filepath"
	"poste/internal/account"
	"poste/internal/mailbox"
	"sort"
	"strconv"
	"strings"
)

type overlay struct {
	kind          string
	cursor        int
	filter        textinput.Model
	numberInput   textinput.Model
	editing       bool
	editingNumber bool
	target        string
	fromMailbox   bool // delete-draft opened from a Drafts-mailbox row, not the draft list
	// statusSeq is Model.statusSeq when the popup opened. Only statuses set
	// after that belong to the popup; earlier ones (e.g. a mail refresh) don't.
	statusSeq int
}
type menuItem struct{ id, group, title, detail, key string }

func (m *Model) openMenu(kind string) {
	if kind == "labels" && m.isMicrosoft() {
		kind = "move"
	}
	input := textinput.New()
	input.Prompt = "/ "
	input.Placeholder = "Filter…"
	input.CharLimit = 200
	styles := themeStyles()
	input.TextStyle, input.PromptStyle, input.PlaceholderStyle = styles.normal, styles.accent, styles.quiet
	m.menu = overlay{kind: kind, filter: input, statusSeq: m.statusSeq}
	if strings.HasPrefix(kind, "edit-") {
		m.menu.filter.Focus()
	}
	if kind == "commands" {
		m.menu.filter.Prompt = "› "
		m.menu.filter.Placeholder = "Search actions or shortcuts…"
		m.menu.filter.Focus()
		m.menu.editing = true
	}
	if kind == "accounts" {
		for i, identity := range m.identities {
			if strings.EqualFold(identity.Key(), m.email) {
				m.menu.cursor = i
				break
			}
		}
	}
	m.help = false
	m.imageProtocol = ClearImages()
}
func (m Model) menuItems() []menuItem {
	if settingsSection(m.menu.kind) {
		return m.settingItems()
	}
	var items []menuItem
	switch m.menu.kind {
	case "selection":
		items = m.selectionActions()
	case "searches":
		items = m.searchItems()
	case "delete-draft":
		items = []menuItem{{"cancel", "DRAFT", "Keep draft", "Return without deleting", ""}, {"delete", "DRAFT", "Delete draft", "Removes it from Poste and from your mail provider", ""}}
	case "delete-label":
		items = []menuItem{{"cancel", "LABEL", "Keep label", "Return without changing the label", ""}, {"delete", "LABEL", "Delete label", m.menu.target + " · messages remain in Gmail", ""}}
	case "drafts", "outbox":
		items = m.draftItems()
	case "files", "composefiles", "recipients":
		items = m.composeMenuItems()
	case "history":
		items = m.historyItems()
	case "move", "labels":
		for _, f := range m.folders {
			canMove := moveDestination(f, m.folderPath()) || m.isMicrosoft() && f.Role == "all" && f.Path != m.folderPath()
			if m.menu.kind == "move" && canMove || m.menu.kind == "labels" && f.Role == "label" {
				items = append(items, menuItem{f.Path, "MAILBOX", f.Name, "", ""})
			}
		}
	case "accounts":
		registry, _ := account.Accounts()
		marker := ""
		if m.email == allAccountsKey {
			marker = "●"
		}
		for _, a := range m.identities {
			detail := a.Email
			key := ""
			if strings.EqualFold(a.Key(), m.email) {
				key = "●"
			}
			if m.sharedAddress(a) {
				key = fmt.Sprintf("%-2s%s", key, a.ProviderLabel())
			}
			if strings.EqualFold(a.Key(), registry.Default) {
				detail += " · default sender"
			}
			if m.prefs.ShowUnreadCounts {
				badge := m.accountUnreadBadge(a.Key())
				detail += " · Inbox unread " + badge
				key = strings.TrimSpace(key + " " + badge)
			}
			items = append(items, menuItem{a.Key(), "ACCOUNTS", a.Label(), detail, key})
		}
		if m.mode != "compose" {
			if m.prefs.ShowUnreadCounts {
				marker = strings.TrimSpace(marker + " " + m.accountUnreadBadge(allAccountsKey))
			}
			items = append(items, menuItem{allAccountsKey, "ACCOUNTS", "All accounts", "Combined inboxes", marker})
		}
		items = append(items, menuItem{"add", "ACCOUNTS", "Add account", "Gmail or Microsoft Outlook", "+"})
	case "providers":
		items = []menuItem{
			{"gmail", "PROVIDER", "Gmail", "Gmail or Google Workspace · Sign in with an app password", ""},
			{account.MicrosoftProvider, "PROVIDER", "Microsoft Outlook", "Outlook, Hotmail or Microsoft 365 · Sign in in your browser", ""},
		}
	case "settings":
		for _, s := range settingsSections {
			items = append(items, menuItem{s.id, "SETTINGS", s.title, s.detail, ""})
		}
	case "reminders", "reminder-times", "edit-reminder-time", "reminder-actions":
		items = m.reminderMenuItems()
	case "remove":
		items = []menuItem{{"cancel", "ACCOUNT", "Keep account", "Return without changes", "Esc"}, {"remove", "ACCOUNT", "Remove this account", "Credentials removed; local mail and drafts remain", ""}}
	case "help", "commands":
		items = m.commandItems()
		if m.menu.kind == "help" {
			items = append(items, helpOnlyItems()...)
			sortCommands(items)
		}
	}
	query := strings.ToLower(strings.TrimSpace(m.menu.filter.Value()))
	if query == "" {
		return items
	}
	var found []menuItem
	if m.menu.kind == "commands" {
		type match struct {
			item  menuItem
			score int
		}
		var matches []match
		for _, item := range items {
			if score := commandMatchScore(item, query); score >= 0 {
				matches = append(matches, match{item: item, score: score})
			}
		}
		sort.SliceStable(matches, func(i, j int) bool { return matches[i].score < matches[j].score })
		for _, result := range matches {
			found = append(found, result.item)
		}
		return found
	}
	for _, item := range items {
		if strings.Contains(strings.ToLower(item.title+" "+item.group+" "+item.detail+" "+item.key), query) {
			found = append(found, item)
		}
	}
	return found
}

func moveDestination(f mailbox.Folder, current string) bool {
	if f.Path == current {
		return false
	}
	switch f.Role {
	case "inbox", "label", "folder", "archive", "trash", "spam":
		return true
	}
	return false
}

func (m *Model) menuKey(k tea.KeyMsg) tea.Cmd {
	key := k.String()
	if key == "ctrl+c" {
		return tea.Quit
	}
	if cmd, handled := m.workflowMenuKey(k); handled {
		return cmd
	}
	if m.menu.editingNumber {
		switch key {
		case "esc":
			m.menu.editingNumber = false
			m.menu.numberInput.Blur()
			m.menu.target = ""
			return nil
		case "enter":
			return m.saveNumberSetting()
		}
		var cmd tea.Cmd
		m.menu.numberInput, cmd = m.menu.numberInput.Update(k)
		return cmd
	}
	if m.menu.kind == "commands" && m.menu.editing {
		switch key {
		case "esc":
			m.menu = overlay{}
			return m.renderImages()
		case "enter":
			return m.chooseMenu()
		case "down", "ctrl+n", "tab":
			m.menu.cursor = min(max(0, len(m.menuItems())-1), m.menu.cursor+1)
			return nil
		case "up", "ctrl+p", "shift+tab":
			m.menu.cursor = max(0, m.menu.cursor-1)
			return nil
		}
		var cmd tea.Cmd
		m.menu.filter, cmd = m.menu.filter.Update(k)
		m.menu.cursor = 0
		return cmd
	}
	if strings.HasPrefix(m.menu.kind, "edit-") {
		if key == "esc" {
			parent := "accounts"
			if m.menu.kind == "edit-search" {
				parent = "searches"
			}
			if m.menu.kind == "edit-label" {
				parent = "labels"
			}
			if m.menu.kind == "edit-dictation-model" {
				parent = "dictation"
			}
			m.openMenu(parent)
			return nil
		}
		if key == "enter" {
			if m.menu.kind == "edit-search" {
				return m.saveSearch()
			}
			if m.menu.kind == "edit-label" {
				return m.saveLabel()
			}
			if m.menu.kind == "edit-dictation-model" {
				return m.saveDictationModel()
			}
			return m.saveIdentityEdit()
		}
		var cmd tea.Cmd
		m.menu.filter, cmd = m.menu.filter.Update(k)
		return cmd
	}
	if m.menu.editing {
		if key == "esc" || key == "enter" {
			m.menu.editing = false
			m.menu.filter.Blur()
			return nil
		}
		var cmd tea.Cmd
		m.menu.filter, cmd = m.menu.filter.Update(k)
		m.menu.cursor = 0
		return cmd
	}
	if m.menu.kind == "selection" {
		for i, item := range m.menuItems() {
			if item.key != "" && key == item.key {
				m.menu.cursor = i
				return m.chooseMenu()
			}
		}
	}
	switch key {
	case "esc":
		if m.menu.kind == "providers" {
			m.openMenu("accounts")
		} else if settingsSection(m.menu.kind) {
			m.openMenu("settings")
		} else {
			m.menu = overlay{}
			return m.renderImages()
		}
		return nil
	case "/":
		m.menu.editing = true
		m.menu.filter.Focus()
		return textinput.Blink
	case "j", "down":
		m.menu.cursor = min(max(0, len(m.menuItems())-1), m.menu.cursor+1)
		return nil
	case "k", "up":
		m.menu.cursor = max(0, m.menu.cursor-1)
		return nil
	case "g", "home":
		m.menu.cursor = 0
		return nil
	case "G", "end":
		m.menu.cursor = max(0, len(m.menuItems())-1)
		return nil
	case "left", "right", "h", "l":
		if m.menu.kind == "files" {
			items := m.menuItems()
			if len(items) == 0 {
				return nil
			}
			if key == "left" || key == "h" {
				// Go to parent directory (always the first row).
				m.menu.target = filepath.Dir(m.menu.target)
				m.menu.cursor = 0
				m.menu.filter.Reset()
				return nil
			}
			// right / l opens the selected item.
			return m.chooseMenu()
		}
		if settingsSection(m.menu.kind) {
			items := m.menuItems()
			if len(items) > 0 {
				item := items[min(m.menu.cursor, len(items)-1)]
				if isCycleSetting(item.id) {
					return m.changeSetting(item.id)
				}
			}
		}
		return nil
	case "enter":
		return m.chooseMenu()
	}
	if (m.menu.kind == "drafts" || m.menu.kind == "outbox") && key == "x" {
		items := m.menuItems()
		if len(items) > 0 {
			id := items[min(m.menu.cursor, len(items)-1)].id
			m.openMenu("delete-draft")
			m.menu.target = id
		}
		return nil
	}
	if m.menu.kind == "labels" {
		return m.labelKey(key)
	}
	if m.menu.kind == "accounts" {
		return m.accountMenuKey(key)
	}
	return nil
}
func (m *Model) chooseMenu() tea.Cmd {
	items := m.menuItems()
	if len(items) == 0 {
		return nil
	}
	item := items[min(m.menu.cursor, len(items)-1)]
	if settingsSection(m.menu.kind) {
		return m.changeSetting(item.id)
	}
	switch m.menu.kind {
	case "reminders", "reminder-times", "edit-reminder-time", "reminder-actions":
		return m.chooseReminderItem(item.id)
	case "selection":
		m.menu = overlay{}
		return m.selectionAction(item.id)
	case "delete-draft":
		id, fromMailbox := m.menu.target, m.menu.fromMailbox
		if item.id == "delete" {
			return m.deleteSavedDraft(id, fromMailbox)
		}
		if fromMailbox {
			m.menu = overlay{}
			return nil
		}
		m.openDraftList(false)
		return m.refreshDraftsCmd()
	case "searches":
		return m.chooseSearch(item.id)
	case "delete-label":
		name := m.menu.target
		m.openMenu("labels")
		if item.id == "delete" {
			return m.manageLabel("delete", name, "")
		}
		return nil
	case "drafts", "outbox":
		return m.resumeDraft(item.id)
	case "files", "composefiles", "recipients":
		return m.chooseComposeItem(item.id)
	case "history":
		if strings.HasPrefix(item.id, "operation:") {
			m.menu = overlay{}
			return m.undoJournalOperation(item.id)
		}
		index, _ := strconv.Atoi(item.id)
		m.menu = overlay{}
		return m.undoAction(index)
	case "move":
		m.menu = overlay{}
		return m.applyBatch(mailbox.Mutation{Kind: "move", Destination: item.id})
	case "labels":
		m.menu = overlay{}
		return m.applyBatch(mailbox.Mutation{Kind: "label", Label: item.id, Value: true})
	case "settings":
		m.openMenu(item.id)
	case "accounts":
		if item.id == "add" {
			return m.addAccount()
		}
		return m.switchAccount(item.id)
	case "providers":
		return m.startAccountSetup(item.id)
	case "remove":
		if item.id == "cancel" {
			m.openMenu("accounts")
			return nil
		}
		email := m.menu.target
		target := m.accountViews[strings.ToLower(email)]
		pending := 0
		if strings.EqualFold(email, m.email) {
			pending = len(m.outbox)
		} else if target != nil {
			pending = len(target.outbox)
		}
		if pending > 0 {
			m.setStatus("Cancel pending sends in this account before removing it", true)
			return nil
		}
		if m.busy {
			m.setStatus("Wait for the current operation to finish", true)
			return nil
		}
		if err := account.Remove(email); err != nil {
			m.setStatus(err.Error(), true)
			return nil
		}
		delete(m.accountViews, strings.ToLower(email))
		r, _ := account.Accounts()
		m.identities = r.Accounts
		if strings.EqualFold(email, m.email) {
			m.email = ""
			m.busy = false
			if len(r.Accounts) > 0 {
				return m.switchAccount(r.Active)
			}
			w, h := m.width, m.height
			*m = New(false)
			m.width, m.height = w, h
			return m.Init()
		}
		m.openMenu("accounts")
	case "help":
		return nil
	case "commands":
		m.menu = overlay{}
		return m.executeCommand(item.id)
	}
	return nil
}
