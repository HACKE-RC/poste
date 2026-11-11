package ui

import (
	tea "github.com/charmbracelet/bubbletea"
	"poste/internal/mailbox"
	"strings"
)

type labelsResult struct {
	folders  []mailbox.Folder
	op, name string
	err      error
}

func (r labelsResult) notice() string {
	switch r.op {
	case "create":
		return "Label created"
	case "rename":
		return "Label renamed"
	case "delete":
		return "Label deleted"
	}
	return "Labels updated"
}

func (m *Model) acceptLabels(v labelsResult) tea.Cmd {
	m.busy = false
	if v.err != nil {
		m.setStatus(v.err.Error(), true)
		return nil
	}
	m.folders = v.folders
	m.folder = min(m.folder, max(0, len(m.folders)-1))
	m.menu = overlay{}
	if v.op == "create" && len(m.batchSelection) > 0 {
		return m.applyBatch(mailbox.Mutation{Kind: "label", Label: v.name, Value: true})
	}
	m.setStatus(v.notice(), false)
	return nil
}

func (m *Model) manageLabel(op, name, destination string) tea.Cmd {
	if m.busy || !m.online || m.syncing {
		m.setStatus("Wait for Gmail before changing labels", true)
		return nil
	}
	m.busy = true
	s := m.service
	return func() tea.Msg {
		err := mailbox.ManageLabel(s, op, name, destination)
		if err != nil {
			return labelsResult{op: op, name: name, err: err}
		}
		folders, err := s.Folders()
		return labelsResult{folders: folders, op: op, name: name, err: err}
	}
}
func (m *Model) labelKey(key string) tea.Cmd {
	if key == "+" {
		m.openMenu("edit-label")
		m.menu.filter.Focus()
		return nil
	}
	items := m.menuItems()
	if len(items) == 0 {
		return nil
	}
	name := items[min(m.menu.cursor, len(items)-1)].id
	switch key {
	case "-":
		m.menu = overlay{}
		return m.applyBatch(mailbox.Mutation{Kind: "label", Label: name, Value: false})
	case "r":
		m.openMenu("edit-label")
		m.menu.target = name
		m.menu.filter.SetValue(name)
		m.menu.filter.Focus()
	case "x":
		m.openMenu("delete-label")
		m.menu.target = name
	}
	return nil
}
func (m *Model) saveLabel() tea.Cmd {
	name := strings.TrimSpace(m.menu.filter.Value())
	old := m.menu.target
	m.openMenu("labels")
	if old != "" {
		return m.manageLabel("rename", old, name)
	}
	return m.manageLabel("create", name, "")
}
