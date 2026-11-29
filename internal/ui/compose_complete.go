package ui

import (
	"net/mail"
	"sort"
	"strconv"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/hacke-rc/poste/internal/account"
	"github.com/hacke-rc/poste/internal/mailbox"
)

const maxComposeCompletions = 5

type recipientChoice struct {
	name      string
	address   string
	formatted string
}

func (m Model) isRecipientField() bool {
	return m.mode == modeCompose && (m.composeField == 0 || m.composeField == 3 || m.composeField == 4)
}

// buildRecipientChoices collects people the current account has communicated
// with (names + addresses) from open messages, cached Inbox/Sent pages, and
// persisted contacts — strictly isolated to m.email.
func (m Model) buildRecipientChoices() []recipientChoice {
	self := strings.ToLower(m.mailAddress())
	byAddr := map[string]mail.Address{}
	addAddr := func(name, addr string) {
		addr = strings.TrimSpace(oneLine(addr))
		if addr == "" {
			return
		}
		parsed, err := mail.ParseAddress(addr)
		if err != nil {
			return
		}
		key := strings.ToLower(parsed.Address)
		if key == "" || key == self {
			return
		}
		cleanName := strings.TrimSpace(oneLine(name))
		if cleanName == "" {
			cleanName = strings.TrimSpace(oneLine(parsed.Name))
		}
		if strings.EqualFold(cleanName, parsed.Address) {
			cleanName = ""
		}
		if existing, ok := byAddr[key]; ok {
			if existing.Name == "" && cleanName != "" {
				existing.Name = cleanName
				byAddr[key] = existing
			}
			return
		}
		byAddr[key] = mail.Address{Name: cleanName, Address: parsed.Address}
	}
	addList := func(raw string) {
		if strings.TrimSpace(raw) == "" {
			return
		}
		if addresses, err := mail.ParseAddressList(raw); err == nil {
			for _, a := range addresses {
				addAddr(a.Name, a.Address)
			}
			return
		}
		addAddr("", raw)
	}
	addMessage := func(msg mailbox.Message) {
		addAddr(msg.From, msg.Address)
		addList(msg.To)
		addList(msg.CC)
		addList(msg.ReplyTo)
	}

	for _, item := range m.messages {
		addMessage(item)
	}
	if m.letter != nil {
		addMessage(m.letter.Message)
	}
	if !m.demo && m.store != nil {
		for _, f := range m.folders {
			if f.Role != mailbox.FolderInbox && f.Role != mailbox.FolderSent {
				continue
			}
			if page, _, err := m.store.Page(f.Path, "", 0); err == nil {
				for _, item := range page.Messages {
					addMessage(item)
				}
			}
		}
	}
	if !m.demo {
		for _, v := range account.Contacts(m.email) {
			addList(v)
		}
	}

	choices := make([]recipientChoice, 0, len(byAddr))
	for _, a := range byAddr {
		formatted := a.Address
		if a.Name != "" {
			formatted = a.String()
		}
		choices = append(choices, recipientChoice{
			name:      a.Name,
			address:   a.Address,
			formatted: formatted,
		})
	}
	sort.Slice(choices, func(i, j int) bool {
		return strings.ToLower(choices[i].formatted) < strings.ToLower(choices[j].formatted)
	})
	return choices
}

// rememberSentContacts saves outgoing To/Cc/Bcc recipients into the current
// account's persisted contact list so they appear in future autocompletions.
func (m Model) rememberSentContacts(d mailbox.Draft) {
	if m.demo || m.email == "" {
		return
	}
	existing := m.recipientCandidates()
	seen := make(map[string]int, len(existing))
	for i, raw := range existing {
		if a, err := mail.ParseAddress(raw); err == nil {
			seen[strings.ToLower(a.Address)] = i
		}
	}
	self := strings.ToLower(m.mailAddress())
	added := false
	for _, field := range []string{d.To, d.CC, d.BCC} {
		addresses, err := mail.ParseAddressList(field)
		if err != nil {
			continue
		}
		for _, a := range addresses {
			key := strings.ToLower(a.Address)
			if key == "" || key == self {
				continue
			}
			formatted := a.Address
			if name := strings.TrimSpace(oneLine(a.Name)); name != "" && !strings.EqualFold(name, a.Address) {
				formatted = (&mail.Address{Name: name, Address: a.Address}).String()
			}
			if idx, ok := seen[key]; ok {
				if existing[idx] == a.Address && formatted != a.Address {
					existing[idx] = formatted
					added = true
				}
				continue
			}
			seen[key] = len(existing)
			existing = append(existing, formatted)
			added = true
		}
	}
	if added {
		sort.Strings(existing)
		_ = account.SaveContacts(m.email, existing)
	}
}

// recipientToken returns the rune range [start, end) and trimmed query of the
// comma-separated recipient segment containing cursor.
func recipientToken(value string, cursor int) (start, end int, query string) {
	runes := []rune(value)
	cursor = max(0, min(cursor, len(runes)))
	start = 0
	quoted := false
	escaped := false
	for i, r := range runes {
		if escaped {
			escaped = false
			continue
		}
		if r == '\\' && quoted {
			escaped = true
			continue
		}
		if r == '"' {
			quoted = !quoted
			continue
		}
		if r == ',' && !quoted {
			if i >= cursor {
				return start, i, strings.TrimSpace(string(runes[start:cursor]))
			}
			start = i + 1
		}
	}
	return start, len(runes), strings.TrimSpace(string(runes[start:cursor]))
}

func (m *Model) refreshComposeCompletions() {
	m.composeChoices = nil
	m.composeChoice = 0
	if !m.isRecipientField() {
		return
	}
	if len(m.composeContacts) == 0 {
		m.composeContacts = m.buildRecipientChoices()
	}
	in := m.compose[m.composeInputIndex()]
	start, end, query := recipientToken(in.Value(), in.Position())
	if query == "" {
		return
	}
	// Exclude addresses already entered in other segments of this field.
	runes := []rune(in.Value())
	used := map[string]bool{}
	for _, raw := range []string{string(runes[:start]), string(runes[end:])} {
		raw = strings.Trim(strings.TrimSpace(raw), ",")
		if raw == "" {
			continue
		}
		if parsed, err := mail.ParseAddressList(raw); err == nil {
			for _, a := range parsed {
				used[strings.ToLower(a.Address)] = true
			}
		}
	}

	q := strings.ToLower(query)
	type scored struct {
		choice recipientChoice
		rank   int
	}
	var matches []scored
	for _, c := range m.composeContacts {
		addrLower := strings.ToLower(c.address)
		if used[addrLower] {
			continue
		}
		// Once the user has finished typing the exact address/formatted value, hide the popup.
		if q == addrLower || q == strings.ToLower(c.formatted) {
			continue
		}
		nameLower := strings.ToLower(c.name)
		rank := -1
		switch {
		case strings.HasPrefix(nameLower, q) || strings.HasPrefix(addrLower, q):
			rank = 0
		case hasWordPrefix(nameLower, q):
			rank = 1
		case strings.Contains(nameLower, q) || strings.Contains(addrLower, q):
			rank = 2
		}
		if rank >= 0 {
			matches = append(matches, scored{choice: c, rank: rank})
		}
	}
	sort.Slice(matches, func(i, j int) bool {
		if matches[i].rank != matches[j].rank {
			return matches[i].rank < matches[j].rank
		}
		return strings.ToLower(matches[i].choice.formatted) < strings.ToLower(matches[j].choice.formatted)
	})
	if len(matches) > maxComposeCompletions {
		matches = matches[:maxComposeCompletions]
	}
	m.composeChoices = make([]recipientChoice, len(matches))
	for i, match := range matches {
		m.composeChoices[i] = match.choice
	}
}

func hasWordPrefix(text, prefix string) bool {
	for word := range strings.FieldsSeq(text) {
		if strings.HasPrefix(word, prefix) {
			return true
		}
	}
	return false
}

func (m *Model) acceptComposeCompletion() bool {
	if !m.isRecipientField() || len(m.composeChoices) == 0 {
		return false
	}
	idx := max(0, min(m.composeChoice, len(m.composeChoices)-1))
	choice := m.composeChoices[idx]
	inputIdx := m.composeInputIndex()
	in := m.compose[inputIdx]
	runes := []rune(in.Value())
	start, end, _ := recipientToken(in.Value(), in.Position())
	before := string(runes[:start])
	after := string(runes[end:])
	lead := ""
	if start > 0 {
		lead = " "
	}
	inserted := lead + choice.formatted
	nextValue := before + inserted + after
	m.compose[inputIdx].SetValue(nextValue)
	m.compose[inputIdx].SetCursor(len([]rune(before + inserted)))
	m.composeChoices = nil
	m.composeChoice = 0
	return true
}

func (m Model) composeSuggestionRows() int {
	if !m.isRecipientField() || len(m.composeChoices) == 0 {
		return 0
	}
	return len(m.composeChoices) + 1 // choices + closing rule
}

func (m Model) composeSuggestionsView(width int, startRow int, cursors *zones) string {
	if !m.isRecipientField() || len(m.composeChoices) == 0 {
		return ""
	}
	styles := themeStyles()
	ruleStyle := lipgloss.NewStyle().Foreground(styles.line)
	var rows []string
	for i, c := range m.composeChoices {
		selected := i == m.composeChoice
		prefix := "  "
		nameStyle := styles.normal
		addrStyle := styles.quiet
		hint := ""
		if selected {
			prefix = styles.accent.Render("› ")
			nameStyle = styles.accent.Bold(true)
			addrStyle = styles.normal
			hint = styles.quiet.Render("  Tab/Enter")
		}
		name := m.privateText(c.name)
		addr := m.privateText(c.address)
		hintW := lipgloss.Width(hint)
		avail := max(1, width-2-hintW)
		var content string
		if name != "" {
			nameCol := min(24, avail/2)
			shownName := m.clip(name, nameCol)
			pad := strings.Repeat(" ", max(2, nameCol-lipgloss.Width(shownName)+2))
			shownAddr := m.clip(addr, max(1, avail-lipgloss.Width(shownName)-len(pad)))
			content = nameStyle.Render(shownName) + pad + addrStyle.Render(shownAddr)
		} else {
			content = nameStyle.Render(m.clip(addr, avail))
		}
		if hint != "" {
			gap := strings.Repeat(" ", max(1, width-2-lipgloss.Width(content)-hintW))
			content += gap + hint
		}
		if cursors != nil {
			cursors.add("composeChoice:"+strconv.Itoa(i), 0, startRow+i, width, 1, zButton)
		}
		rows = append(rows, prefix+content)
	}
	rows = append(rows, ruleStyle.Render(strings.Repeat("─", max(1, width))))
	return strings.Join(rows, "\n") + "\n"
}
