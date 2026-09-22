package ui

import (
	"fmt"
	tea "github.com/charmbracelet/bubbletea"
	"io"
	"net/mail"
	"os"
	"path/filepath"
	"poste/internal/account"
	"poste/internal/mailbox"
	"poste/internal/terminaltext"
	"sort"
	"strconv"
	"strings"
)

func plainHTMLBody(raw string) string { return terminaltext.Plain(styledHTML(raw, 10000, false)) }
func (m *Model) replyAll() tea.Cmd {
	l := m.visibleLetter()
	if l == nil {
		return nil
	}
	to, cc := l.To, l.CC
	cmd := m.startCompose(true)
	seen := map[string]bool{strings.ToLower(m.mailAddress()): true}
	if a, err := mail.ParseAddressList(m.compose[0].Value()); err == nil {
		for _, v := range a {
			seen[strings.ToLower(v.Address)] = true
		}
	}
	var extra []string
	for _, source := range []string{to, cc} {
		if addresses, err := mail.ParseAddressList(source); err == nil {
			for _, a := range addresses {
				key := strings.ToLower(a.Address)
				if !seen[key] {
					seen[key] = true
					extra = append(extra, a.String())
				}
			}
		}
	}
	m.compose[2].SetValue(strings.Join(extra, ", "))
	return cmd
}
func (m Model) recipientCandidates() []string {
	seen := map[string]bool{}
	var values []string
	add := func(raw string) {
		if addresses, err := mail.ParseAddressList(raw); err == nil {
			for _, a := range addresses {
				key := strings.ToLower(a.Address)
				if key != strings.ToLower(m.mailAddress()) && !seen[key] {
					seen[key] = true
					values = append(values, a.String())
				}
			}
		}
	}
	for _, item := range m.messages {
		add(item.Address)
		add(item.To)
		add(item.CC)
	}
	if !m.demo {
		for _, v := range account.Contacts(m.email) {
			add(v)
		}
	}
	sort.Strings(values)
	return values
}
func (m *Model) openFilePicker() {
	m.openMenu("files")
	home, _ := os.UserHomeDir()
	dir := filepath.Join(home, "Downloads")
	if _, err := os.Stat(dir); err != nil {
		dir = home
	}
	m.menu.target = dir
}
func (m Model) composeMenuItems() []menuItem {
	var items []menuItem
	switch m.menu.kind {
	case "files":
		items = append(items, menuItem{filepath.Dir(m.menu.target), "FOLDER", "..", m.menu.target, ""})
		entries, err := os.ReadDir(m.menu.target)
		if err != nil {
			return []menuItem{{"", "ERROR", "Cannot read folder", err.Error(), ""}}
		}
		for _, entry := range entries {
			if strings.HasPrefix(entry.Name(), ".") {
				continue
			}
			kind := "FILE"
			if entry.IsDir() {
				kind = "FOLDER"
			}
			items = append(items, menuItem{filepath.Join(m.menu.target, entry.Name()), kind, entry.Name(), "Enter to open", ""})
		}
	case "composefiles":
		for i, a := range m.draftFiles {
			items = append(items, menuItem{strconv.Itoa(i), "FILE", a.Name, fmt.Sprintf("%d KiB · Enter removes", len(a.Data)/1024), ""})
		}
	case "recipients":
		for _, a := range m.recipientCandidates() {
			items = append(items, menuItem{a, "CONTACT", a, "From mail cached for this account", ""})
		}
	}
	return items
}
func (m *Model) chooseComposeItem(id string) tea.Cmd {
	switch m.menu.kind {
	case "files":
		info, err := os.Stat(id)
		if err != nil {
			m.setStatus(err.Error(), true)
			return nil
		}
		if info.IsDir() {
			m.menu.target = id
			m.menu.cursor = 0
			m.menu.filter.Reset()
			return nil
		}
		limits := mailbox.AttachmentLimitsFor(m.service)
		if !info.Mode().IsRegular() || info.Size() > limits.FileBytes {
			m.setStatus(fmt.Sprintf("Choose a regular file at most %d MiB for %s", limits.FileBytes>>20, limits.Provider), true)
			return nil
		}
		file, err := os.Open(id)
		if err != nil {
			m.setStatus(err.Error(), true)
			return nil
		}
		data, err := io.ReadAll(io.LimitReader(file, limits.FileBytes+1))
		file.Close()
		if err != nil {
			m.setStatus(err.Error(), true)
			return nil
		}
		size := int64(len(data))
		for _, a := range m.draftFiles {
			size += int64(len(a.Data))
		}
		if int64(len(data)) > limits.FileBytes || size > limits.TotalBytes {
			m.setStatus(fmt.Sprintf("%s attachments together must be at most %d MiB; reduce files or send a link", limits.Provider, limits.TotalBytes>>20), true)
			return nil
		}
		m.draftFiles = append(m.draftFiles, mailbox.Attachment{Name: filepath.Base(id), Data: data})
	case "composefiles":
		i, err := strconv.Atoi(id)
		if err == nil && i >= 0 && i < len(m.draftFiles) {
			m.draftFiles = append(m.draftFiles[:i], m.draftFiles[i+1:]...)
		}
	case "recipients":
		index := 0
		if m.composeField == 3 || m.composeField == 4 {
			index = m.composeInputIndex()
		}
		value := m.compose[index].Value()
		prefix := ""
		if at := strings.LastIndex(value, ","); at >= 0 {
			prefix = value[:at+1] + " "
		}
		m.compose[index].SetValue(prefix + id)
	}
	m.menu = overlay{}
	return m.autosaveTimer()
}
