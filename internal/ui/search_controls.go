package ui

import (
	"fmt"
	"strings"
	"unicode"

	tea "github.com/charmbracelet/bubbletea"
	"poste/internal/account"
	"poste/internal/mailbox"
)

// Folder paths, not list indices, survive a background folder refresh. Editing
// never changes the applied folder/query or the identity of displayed messages.
type searchUIState struct {
	account, homePath, scopePath string
	filterFocus                  bool
	filter                       int
}

func (m *Model) beginSearchControls() {
	path := m.folderPath()
	if m.searchUI.account != m.email || m.searchUI.scopePath != path {
		m.searchUI = searchUIState{account: m.email, homePath: path, scopePath: path}
	}
	m.searchUI.filterFocus = false
}

func (m Model) searchScopePath() string {
	if m.searching && m.searchUI.account == m.email && m.searchUI.scopePath != "" {
		return m.searchUI.scopePath
	}
	return m.folderPath()
}

func (m Model) searchScopeName() string {
	path := m.searchScopePath()
	for _, folder := range m.folders {
		if folder.Path == path {
			return folder.Name
		}
	}
	return path
}

func (m Model) broadSearchFolder() (mailbox.Folder, bool) {
	// Outlook's Archive is FolderAll, but only FolderAggregate searches all
	// folders. Unified exposes its existing All mail as FolderAll.
	role := mailbox.FolderAll
	if m.isMicrosoft() {
		role = mailbox.FolderAggregate
	}
	for _, folder := range m.folders {
		if folder.Role == role {
			return folder, true
		}
	}
	return mailbox.Folder{}, false
}

func (m *Model) toggleSearchScope() {
	broad, ok := m.broadSearchFolder()
	if !ok {
		m.setStatus("No wider mailbox is available for this account", false)
		return
	}
	if m.searchUI.scopePath == broad.Path {
		m.searchUI.scopePath = m.searchUI.homePath
	} else {
		m.searchUI.scopePath = broad.Path
	}
	m.ensureVisible()
}

// searchTerms keeps quoted values and balanced groups intact. These are raw
// rune spans, not a rewritten provider query: unknown syntax remains untouched.
type searchTerm struct{ start, end int }

func searchTerms(query string) []searchTerm {
	runes := []rune(query)
	var terms []searchTerm
	start, depth := -1, 0
	quoted, escaped := false, false
	for i, r := range runes {
		if start < 0 {
			if unicode.IsSpace(r) {
				continue
			}
			start = i
		}
		if escaped {
			escaped = false
			continue
		}
		if quoted && r == '\\' {
			escaped = true
			continue
		}
		if r == '"' {
			quoted = !quoted
			continue
		}
		if quoted {
			continue
		}
		switch r {
		case '(', '{':
			depth++
		case ')', '}':
			if depth > 0 {
				depth--
			}
		}
		if unicode.IsSpace(r) && depth == 0 {
			terms = append(terms, searchTerm{start, i})
			start = -1
		}
	}
	if start >= 0 {
		terms = append(terms, searchTerm{start, len(runes)})
	}
	return terms
}

func searchFilterTerms(query string) []searchTerm {
	runes := []rune(query)
	var filters []searchTerm
	for _, term := range searchTerms(query) {
		text := string(runes[term.start:term.end])
		// A quoted free-text phrase containing a colon is not an operator.
		if colon := strings.IndexByte(text, ':'); colon > 0 && !strings.Contains(text[:colon], "\"") {
			filters = append(filters, term)
		}
	}
	return filters
}

func (m Model) searchControlQuery() string {
	if m.searching {
		return m.search.Value()
	}
	return m.effectiveQuery()
}

func (m *Model) focusSearchFilter() {
	filters := searchFilterTerms(m.search.Value())
	if len(filters) == 0 {
		return
	}
	m.searchUI.filter = min(max(0, m.searchUI.filter), len(filters)-1)
	m.searchUI.filterFocus = true
	m.searchChoiceMoved = false
	m.search.Blur()
	m.ensureVisible()
}

func (m *Model) editSearchFilter() tea.Cmd {
	filters := searchFilterTerms(m.search.Value())
	if len(filters) > 0 {
		term := filters[min(m.searchUI.filter, len(filters)-1)]
		m.search.SetCursor(term.end)
	}
	m.searchUI.filterFocus = false
	m.refreshSearchCompletions()
	m.ensureVisible()
	return m.search.Focus()
}

func (m *Model) removeSearchFilter() {
	query := m.search.Value()
	filters := searchFilterTerms(query)
	if len(filters) == 0 {
		return
	}
	index := min(m.searchUI.filter, len(filters)-1)
	target := filters[index]
	runes := []rune(query)
	terms := searchTerms(query)
	boolean := func(term searchTerm) bool {
		text := string(runes[term.start:term.end])
		return text == "AND" || text == "OR"
	}
	for i, term := range terms {
		if term != target {
			continue
		}
		// Keep a unary NOT with its operand, and remove an adjacent
		// conjunction rather than leaving a dangling OR/AND.
		previous := i - 1
		for previous >= 0 && string(runes[terms[previous].start:terms[previous].end]) == "NOT" {
			target.start = terms[previous].start
			previous--
		}
		if i+1 < len(terms) && boolean(terms[i+1]) {
			target.end = terms[i+1].end
		} else if previous >= 0 && boolean(terms[previous]) {
			target.start = terms[previous].start
		}
		break
	}
	if target.end < len(runes) && unicode.IsSpace(runes[target.end]) {
		for target.end < len(runes) && unicode.IsSpace(runes[target.end]) {
			target.end++
		}
	} else {
		for target.start > 0 && unicode.IsSpace(runes[target.start-1]) {
			target.start--
		}
	}
	m.search.SetValue(string(runes[:target.start]) + string(runes[target.end:]))
	m.search.SetCursor(target.start)
	m.searchUI.filter = max(0, min(index, len(filters)-2))
	if len(filters) == 1 {
		m.searchUI.filterFocus = false
		m.search.Focus()
	}
	m.refreshSearchCompletions()
	m.ensureVisible()
}

func (m *Model) searchFilterKey(v tea.KeyMsg) (tea.Cmd, bool) {
	if !m.searchUI.filterFocus {
		return nil, false
	}
	filters := searchFilterTerms(m.search.Value())
	switch v.String() {
	case "left", "up", "right", "down", "ctrl+f":
		if len(filters) > 0 {
			delta := 1
			if v.String() == "left" || v.String() == "up" {
				delta = -1
			}
			m.searchUI.filter = (m.searchUI.filter + delta + len(filters)) % len(filters)
		}
		return nil, true
	case "backspace", "delete":
		m.removeSearchFilter()
		return nil, true
	case "enter", "tab", "esc":
		return m.editSearchFilter(), true
	}
	return nil, false
}

// Match the backend's supported Outlook subset, without imposing that subset on
// Gmail. In All accounts this is advisory: other providers can still answer.
func (m Model) searchProviderFeedback(query, path string) (string, bool) {
	outlook := m.isMicrosoft()
	if m.email == allAccountsKey {
		for _, identity := range m.identities {
			outlook = outlook || identity.Provider == account.MicrosoftProvider
		}
	}
	if !outlook {
		return "", false
	}
	validationPath := path
	if m.email == allAccountsKey {
		if path == "starred" {
			validationPath = "graph:starred"
		} else {
			validationPath = "graph:all"
		}
	}
	if err := mailbox.ValidateMicrosoftSearch(validationPath, query); err != nil {
		return err.Error(), m.email != allAccountsKey
	}
	return "", false
}

func (m Model) searchControlsActive() bool {
	return m.searching || m.query != "" || m.unreadFilter
}

func (m Model) searchControlNotice() string {
	if m.searching {
		if feedback, _ := m.searchProviderFeedback(m.search.Value(), m.searchScopePath()); feedback != "" {
			return feedback
		}
		if m.searchUI.scopePath != m.folderPath() || m.search.Value() != m.effectiveQuery() {
			return "Not applied · Enter searches"
		}
		return "Enter searches · Esc cancels"
	}
	if notice := m.searchPreviewNotice(); notice != "" {
		return notice
	}
	if m.busy || m.syncing {
		if len(m.messages) > 0 {
			return "Checking · cached results"
		}
		return "Searching…"
	}
	if m.failure {
		return "Search unavailable · R retries"
	}
	if len(m.messages) == 0 {
		return "No matches · ^S scope · ^F filters"
	}
	return fmt.Sprintf("%d results · / edits", m.total)
}

// Row offsets are shared by painting and mouse hit testing. The account and
// actual folder each get a line so narrow panes never hide one behind the other.
func (m Model) searchControlLines() []string {
	if !m.searchControlsActive() {
		return nil
	}
	lines := []string{m.accountAddressLabel() + " ▾", m.searchScopeName() + " · ^S scope"}
	query := m.searchControlQuery()
	filters := searchFilterTerms(query)
	if len(filters) > 0 {
		index := min(m.searchUI.filter, len(filters)-1)
		term := filters[index]
		prefix := fmt.Sprintf("^F %d/%d ", index+1, len(filters))
		if m.searching && m.searchUI.filterFocus {
			prefix = fmt.Sprintf("‹ %d/%d ", index+1, len(filters))
		}
		lines = append(lines, prefix+string([]rune(query)[term.start:term.end]))
	}
	lines = append(lines, m.searchControlNotice())
	return lines
}

func (m Model) searchControlRows(width int) []string {
	lines := m.searchControlLines()
	for i, line := range lines {
		style := themeStyles().quiet
		if i == 1 {
			style = themeStyles().label
		}
		if i == 2 && m.searchUI.filterFocus && m.searching {
			style = themeStyles().accent.Background(themeStyles().selectedBG)
		}
		if i == 2 && len(searchFilterTerms(m.searchControlQuery())) > 0 {
			lines[i] = "  " + style.Width(max(0, width-8)).Render(m.clip(oneLine(line), max(0, width-8))) + style.Render(" › ×")
			continue
		}
		lines[i] = "  " + style.Render(m.clip(oneLine(line), max(0, width-4)))
	}
	return lines
}

func (m *Model) searchControlsMouse(v tea.MouseMsg) (tea.Cmd, bool) {
	if !m.searchControlsActive() || v.X < m.listLeft() || v.X >= m.listLeft()+m.listWidth()-1 {
		return nil, false
	}
	row := v.Y - mailTopPadding - 1
	if row < 0 || row >= len(m.searchControlLines()) {
		return nil, false
	}
	if v.Button != tea.MouseButtonLeft || v.Action != tea.MouseActionPress {
		return nil, true
	}
	if row == 0 {
		m.openMenu(menuAccounts)
		return nil, true
	}
	var cmd tea.Cmd
	if !m.searching {
		cmd = m.startSearch()
	}
	switch row {
	case 1:
		m.toggleSearchScope()
	case 2:
		if len(searchFilterTerms(m.search.Value())) > 0 {
			count := len(searchFilterTerms(m.search.Value()))
			x := v.X - m.listLeft()
			wasFocused := m.searchUI.filterFocus
			m.focusSearchFilter()
			switch {
			case x >= m.listWidth()-3:
				m.removeSearchFilter()
			case x >= m.listWidth()-5:
				m.searchUI.filter = (m.searchUI.filter + 1) % count
			case x < 6 && wasFocused:
				m.searchUI.filter = (m.searchUI.filter + count - 1) % count
			case wasFocused:
				cmd = m.editSearchFilter()
			}
		}
	}
	return cmd, true
}
