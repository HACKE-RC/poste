package ui

import (
	tea "charm.land/bubbletea/v2"
	"fmt"
	"github.com/hacke-rc/poste/internal/account"
	"github.com/hacke-rc/poste/internal/mailbox"
	"github.com/hacke-rc/poste/internal/terminaltext"
	"io"
	"net/mail"
	"os"
	"path/filepath"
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

// closeComposerMenu returns to the composer after a popup changed the draft.
func (m *Model) closeComposerMenu() tea.Cmd {
	m.menu = overlay{}
	return m.autosaveTimer()
}

// The file picker browses the folder held in the popup's target.

func (m *Model) openFilePicker() {
	m.openMenu(menuFiles)
	home, _ := os.UserHomeDir()
	dir := filepath.Join(home, "Downloads")
	if _, err := os.Stat(dir); err != nil {
		dir = home
	}
	m.menu.target = dir
}

func filesMenu() menuSpec {
	return menuSpec{
		title:    "Attach a file",
		hints:    hints(keyHint{"Enter/→", "open"}, keyHint{"←", "parent"}, keyHint{"↑/↓", "browse"}, keyHint{"/", "filter"}, keyHint{"Esc", "back"}),
		items:    Model.fileItems,
		choose:   func(m *Model, item menuItem) tea.Cmd { return m.attachFile(item.id) },
		sideways: (*Model).browseFiles,
	}
}

func (m Model) fileItems() []menuItem {
	items := []menuItem{{filepath.Dir(m.menu.target), "FOLDER", "..", m.menu.target, ""}}
	entries, err := os.ReadDir(m.menu.target)
	if err != nil {
		return []menuItem{{"", "ERROR", "Cannot read folder", err.Error(), ""}}
	}
	// Folders first, as file managers list them.
	sort.SliceStable(entries, func(i, j int) bool { return entries[i].IsDir() && !entries[j].IsDir() })
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".") {
			continue
		}
		kind := "FILE"
		if entry.IsDir() {
			kind = "FOLDER"
		}
		path := filepath.Join(m.menu.target, entry.Name())
		value := "›"
		if !entry.IsDir() {
			value = ""
			if info, err := entry.Info(); err == nil {
				value = sizeText(int(info.Size()))
			}
		}
		items = append(items, menuItem{path, kind, oneLine(entry.Name()), oneLine(path), value})
	}
	return items
}

func (m *Model) browseTo(path string) {
	m.menu.target = path
	m.menu.cursor = 0
	m.menu.filter.Reset()
}

// browseFiles is ←/→ in the file picker: up to the parent folder, or into
// the selected row.
func (m *Model) browseFiles(key string) tea.Cmd {
	if _, ok := m.menuSelection(); !ok {
		return nil
	}
	if key == "left" || key == "h" {
		m.browseTo(filepath.Dir(m.menu.target))
		return nil
	}
	return m.chooseMenu()
}

// attachFile opens a folder row, or reads a file row into the draft when it
// fits the provider's attachment limits.
func (m *Model) attachFile(path string) tea.Cmd {
	info, err := os.Stat(path)
	if err != nil {
		m.setStatus(err.Error(), true)
		return nil
	}
	if info.IsDir() {
		m.browseTo(path)
		return nil
	}
	limits := mailbox.AttachmentLimitsFor(m.service)
	if !info.Mode().IsRegular() || info.Size() > limits.FileBytes {
		m.setStatus(fmt.Sprintf("Choose a regular file at most %d MiB for %s", limits.FileBytes>>20, limits.Provider), true)
		return nil
	}
	file, err := os.Open(path)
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
	m.draftFiles = append(m.draftFiles, mailbox.Attachment{Name: filepath.Base(path), Data: data})
	m.setStatus("Attached "+filepath.Base(path)+" · "+sizeText(len(data)), false)
	return m.closeComposerMenu()
}

func composeFilesMenu() menuSpec {
	return menuSpec{
		title: "Attachments",
		context: func(m Model, width int) string {
			p := themeStyles()
			if len(m.draftFiles) == 0 {
				return p.quiet.Render(m.clip("No files yet. ^O attaches one, or drop files on the terminal.", width))
			}
			total := 0
			for _, a := range m.draftFiles {
				total += len(a.Data)
			}
			limits := mailbox.AttachmentLimitsFor(m.service)
			return p.quiet.Render(m.clip(fmt.Sprintf("%d file%s · %s of %s %s allows", len(m.draftFiles), plural(len(m.draftFiles)), sizeText(total), sizeText(int(limits.TotalBytes)), limits.Provider), width))
		},
		hints: hints(keyHint{"Enter/x", "remove"}, keyHint{"^O", "attach another"}, keyHint{"↑/↓", "choose"}, keyHint{"Esc", "back"}),
		items: func(m Model) []menuItem {
			var items []menuItem
			for i, a := range m.draftFiles {
				items = append(items, menuItem{strconv.Itoa(i), "FILE", a.Name, "Enter or x removes it from this message", sizeText(len(a.Data))})
			}
			return items
		},
		choose: (*Model).removeDraftFile,
		key: func(m *Model, key string) tea.Cmd {
			switch key {
			case "x", "d", "delete", "backspace":
				if item, ok := m.menuSelection(); ok {
					return m.removeDraftFile(item)
				}
			case "ctrl+o":
				m.openFilePicker()
			}
			return nil
		},
	}
}

// removeDraftFile drops one file from the draft and keeps the list open
// while files remain.
func (m *Model) removeDraftFile(item menuItem) tea.Cmd {
	i, err := strconv.Atoi(item.id)
	if err != nil || i < 0 || i >= len(m.draftFiles) {
		return nil
	}
	name := m.draftFiles[i].Name
	m.draftFiles = append(m.draftFiles[:i:i], m.draftFiles[i+1:]...)
	m.setStatus("Removed "+name, false)
	if len(m.draftFiles) == 0 {
		return m.closeComposerMenu()
	}
	m.menu.cursor = min(m.menu.cursor, len(m.draftFiles)-1)
	return m.autosaveTimer()
}

func recipientsMenu() menuSpec {
	return menuSpec{
		title: "Recipients",
		hints: hints(keyHint{"Enter", "add"}, keyHint{"↑/↓", "choose"}, keyHint{"/", "filter"}, keyHint{"Esc", "back"}),
		items: func(m Model) []menuItem {
			var items []menuItem
			for _, a := range m.recipientCandidates() {
				items = append(items, menuItem{a, "CONTACT", a, "From mail cached for this account", ""})
			}
			return items
		},
		choose: func(m *Model, item menuItem) tea.Cmd {
			m.addRecipient(item.id)
			return m.closeComposerMenu()
		},
	}
}

// addRecipient completes the address being typed in the focused recipient
// field; from any other field it goes to To.
func (m *Model) addRecipient(address string) {
	index := 0
	if m.composeField == 3 || m.composeField == 4 {
		index = m.composeInputIndex()
	}
	value := m.compose[index].Value()
	prefix := ""
	if at := strings.LastIndex(value, ","); at >= 0 {
		prefix = value[:at+1] + " "
	}
	m.compose[index].SetValue(prefix + address)
}
