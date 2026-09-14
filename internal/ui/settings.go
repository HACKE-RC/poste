package ui

import (
	"fmt"
	tea "github.com/charmbracelet/bubbletea"
	"poste/internal/account"
	"strings"
	"time"
)

func onOff(v bool) string {
	if v {
		return "On"
	}
	return "Off"
}
func (m Model) settingItems() []menuItem {
	p := m.prefs
	item := func(id, title, value string) menuItem {
		key := value
		if len(key) > 18 {
			key = "Enter"
		}
		return menuItem{id, "", title, value, key}
	}
	switch m.menu.kind {
	case "appearance":
		return []menuItem{item("theme", "Theme", themeStyles().theme.Name), item("width", "Message list width", fmt.Sprintf("%d%% (0 = automatic)", p.ListWidth)), item("density", "Compact message rows", onOff(p.Compact))}
	case "reading":
		return []menuItem{item("mark", "Mark read when previewed", onOff(p.MarkRead)), item("quotes", "Expand quoted history", onOff(p.ExpandQuotes)), item("html", "Prefer original HTML in Kitty", onOff(p.OriginalHTML))}
	case "sync":
		return []menuItem{item("refresh", "Background refresh", fmt.Sprintf("%ds (0 = manual)", p.RefreshSeconds)), item("startup", "Startup account", p.Startup), item("cache", "Cache budget per account", fmt.Sprintf("%d MiB", p.CacheMB)), item("clear", "Clear this account's disk cache", "Keeps credentials, drafts and current view")}
	case "composing":
		return []menuItem{item("delay", "Undo-send delay", fmt.Sprintf("%d seconds", p.SendDelay)), item("identities", "Sending accounts & signatures", "Account selection and individual signatures")}
	}
	return nil
}
func cycleInt(current int, values ...int) int {
	for i, v := range values {
		if v == current {
			return values[(i+1)%len(values)]
		}
	}
	return values[0]
}
func (m *Model) changeSetting(id string) tea.Cmd {
	before := m.prefs
	switch id {
	case "theme":
		m.menu = overlay{}
		m.openThemes()
		return nil
	case "width":
		m.prefs.ListWidth = cycleInt(m.prefs.ListWidth, 0, 25, 30, 35, 40, 45, 50)
	case "density":
		m.prefs.Compact = !m.prefs.Compact
	case "mark":
		m.prefs.MarkRead = !m.prefs.MarkRead
	case "quotes":
		m.prefs.ExpandQuotes = !m.prefs.ExpandQuotes
	case "html":
		m.prefs.OriginalHTML = !m.prefs.OriginalHTML
	case "refresh":
		m.prefs.RefreshSeconds = cycleInt(m.prefs.RefreshSeconds, 0, 60, 120, 300, 600)
	case "startup":
		if m.prefs.Startup == "last" {
			m.prefs.Startup = "default"
		} else {
			m.prefs.Startup = "last"
		}
	case "cache":
		m.prefs.CacheMB = cycleInt(m.prefs.CacheMB, 32, 64, 128, 256, 512, 1024)
	case "delay":
		m.prefs.SendDelay = cycleInt(m.prefs.SendDelay, 0, 5, 10, 20, 30)
	case "identities":
		m.openMenu("accounts")
		return nil
	case "clear":
		if m.store != nil {
			if err := m.store.Clear(); err != nil {
				m.setStatus(err.Error(), true)
				return nil
			}
		}
		m.setStatus("Disk cache removed; open mail remains in memory", false)
		return nil
	}
	m.prefs.Theme = themeStyles().theme.ID
	if err := account.SavePreferences(m.prefs); err != nil {
		m.prefs = before
		m.setStatus("Could not save settings: "+err.Error(), true)
		return nil
	}
	if m.store != nil {
		m.store.SetBudget(m.prefs.CacheMB)
	}
	if id == "quotes" {
		m.showQuotes = m.prefs.ExpandQuotes
	}
	m.ensureVisible()
	m.updateBody()
	m.setStatus("Saved", false)
	if id == "refresh" {
		m.refreshEpoch++
		return m.refreshTimer()
	}
	return nil
}
func (m *Model) accountMenuKey(key string) tea.Cmd {
	if m.demo && key != "+" {
		m.setStatus("Demo accounts are synthetic; connect Gmail to manage identities", false)
		return nil
	}
	if key == "+" {
		return m.addAccount()
	}
	items := m.menuItems()
	if len(items) == 0 {
		return nil
	}
	email := items[min(m.menu.cursor, len(items)-1)].id
	if email == "add" {
		return nil
	}
	var identity account.Identity
	for _, a := range m.identities {
		if a.Email == email {
			identity = a
		}
	}
	switch key {
	case "r", "s":
		kind, value := "edit-name", identity.Name
		if key == "s" {
			kind, value = "edit-signature", identity.Signature
		}
		m.openMenu(kind)
		m.menu.target = email
		m.menu.filter.SetValue(value)
		m.menu.filter.CharLimit = 2000
		m.menu.filter.Focus()
	case "x":
		m.openMenu("remove")
		m.menu.target = email
	case "d":
		r, err := account.Accounts()
		if err == nil {
			r.Default = email
			err = account.SaveAccounts(r)
		}
		if err != nil {
			m.setStatus(err.Error(), true)
		} else {
			m.setStatus("Default sender/startup account: "+identity.Label(), false)
		}
	case "R":
		if !strings.EqualFold(email, m.email) {
			return m.switchAccount(email)
		}
		m.menu = overlay{}
		m.restoring = true
		m.syncing = true
		return restoreAccount(email)
	}
	return nil
}
func (m *Model) saveIdentityEdit() tea.Cmd {
	for _, a := range m.identities {
		if a.Email == m.menu.target {
			if m.menu.kind == "edit-name" {
				a.Name = strings.TrimSpace(m.menu.filter.Value())
			} else {
				a.Signature = m.menu.filter.Value()
			}
			if err := account.UpdateIdentity(a); err != nil {
				m.setStatus(err.Error(), true)
				return nil
			}
			r, _ := account.Accounts()
			m.identities = r.Accounts
			m.openMenu("accounts")
			m.setStatus("Account updated", false)
			return nil
		}
	}
	return nil
}

type refreshDue int

func (m Model) refreshTimer() tea.Cmd {
	if m.prefs.RefreshSeconds <= 0 {
		return nil
	}
	epoch := m.refreshEpoch
	return tea.Tick(time.Duration(m.prefs.RefreshSeconds)*time.Second, func(time.Time) tea.Msg { return refreshDue(epoch) })
}
