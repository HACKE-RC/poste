package ui

import (
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/hacke-rc/poste/internal/mailbox"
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
		return m.applyBatch(mailbox.Mutation{Kind: mailbox.MutationLabel, Label: v.name, Value: true})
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

func labelsMenu() menuSpec {
	return menuSpec{
		title: "Labels",
		hints: hints(
			keyHint{"Enter", "apply"}, keyHint{"-", "remove"}, keyHint{"+", "create"}, keyHint{"r", "rename"},
			keyHint{"x", "delete"}, keyHint{"/", "filter"}, keyHint{"Esc", "back"},
		),
		items: func(m Model) []menuItem {
			return m.folderItems(func(f mailbox.Folder) bool { return f.Role == mailbox.FolderLabel })
		},
		choose: func(m *Model, item menuItem) tea.Cmd {
			m.menu = overlay{}
			return m.applyBatch(mailbox.Mutation{Kind: mailbox.MutationLabel, Label: item.id, Value: true})
		},
		key: (*Model).labelKey,
	}
}

func moveMenu() menuSpec {
	return menuSpec{
		title: "Move to mailbox",
		items: func(m Model) []menuItem {
			current := m.folderPath()
			return m.folderItems(func(f mailbox.Folder) bool {
				return moveDestination(f, current) || m.isMicrosoft() && f.Role == mailbox.FolderAll && f.Path != current
			})
		},
		choose: func(m *Model, item menuItem) tea.Cmd {
			m.menu = overlay{}
			return m.applyBatch(mailbox.Mutation{Kind: mailbox.MutationMove, Destination: item.id})
		},
	}
}

func (m Model) folderItems(include func(mailbox.Folder) bool) []menuItem {
	var items []menuItem
	for _, f := range m.folders {
		if include(f) {
			items = append(items, menuItem{f.Path, "MAILBOX", f.Name, "", ""})
		}
	}
	return items
}

// moveDestination reports a mailbox that mail can be filed into from current.
func moveDestination(f mailbox.Folder, current string) bool {
	if f.Path == current {
		return false
	}
	switch f.Role {
	case mailbox.FolderInbox, mailbox.FolderLabel, mailbox.FolderRegular, mailbox.FolderArchive, mailbox.FolderTrash, mailbox.FolderSpam:
		return true
	}
	return false
}

func (m *Model) labelKey(key string) tea.Cmd {
	if key == "+" {
		m.openPrompt(menuEditLabel, "", "")
		return nil
	}
	item, ok := m.menuSelection()
	if !ok {
		return nil
	}
	name := item.id
	switch key {
	case "-":
		m.menu = overlay{}
		return m.applyBatch(mailbox.Mutation{Kind: mailbox.MutationLabel, Label: name, Value: false})
	case "r":
		m.openPrompt(menuEditLabel, name, name)
	case "x":
		m.openMenu(menuDeleteLabel)
		m.menu.target = name
	}
	return nil
}

// labelPrompt names a new label, or renames the one in the popup's target.
func labelPrompt() menuSpec {
	return menuSpec{title: "Label name", parent: menuLabels, save: (*Model).saveLabel}
}

func (m *Model) saveLabel() tea.Cmd {
	name := strings.TrimSpace(m.menu.filter.Value())
	old := m.menu.target
	m.openMenu(menuLabels)
	if old != "" {
		return m.manageLabel("rename", old, name)
	}
	return m.manageLabel("create", name, "")
}

func deleteLabelMenu() menuSpec {
	return menuSpec{
		title: "Delete label",
		items: func(m Model) []menuItem {
			return []menuItem{
				{"cancel", "LABEL", "Keep label", "Return without changing the label", ""},
				{"delete", "LABEL", "Delete label", oneLine(m.menu.target) + " · messages remain in Gmail", ""},
			}
		},
		choose: func(m *Model, item menuItem) tea.Cmd {
			name := m.menu.target
			m.openMenu(menuLabels)
			if item.id == "delete" {
				return m.manageLabel("delete", name, "")
			}
			return nil
		},
	}
}
