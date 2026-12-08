package ui

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/hacke-rc/poste/internal/mailbox"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
)

// Search opens as a spotlight: a card over the dimmed mail screen with the
// query, its filters as chips, the mailbox to search as tabs, suggestions on
// the left and the cached messages that already match on the right. Enter
// asks the provider and shows every match in the list, as before.

type spotlightState struct {
	token        int
	query, scope string // what the shown matches were asked for
	page         mailbox.Page
	err          error
	pending      bool
}

type spotlightDue struct{ token int }

type spotlightResult struct {
	token int
	page  mailbox.Page
	err   error
}

const (
	spotlightDelay   = 120 * time.Millisecond
	spotlightMatches = 20
)

var errNoPreview = errors.New("no cached preview for this account")

// requestSpotlight asks for cached matches, after a short pause in typing,
// whenever the query or the mailbox changed since the last request.
func (m *Model) requestSpotlight() tea.Cmd {
	if !m.searching || m.mode != modeMail || !m.prefs.LiveSearch {
		return nil
	}
	query, scope := strings.TrimSpace(m.search.Value()), m.searchScopePath()
	if m.spot.query == query && m.spot.scope == scope {
		return nil
	}
	m.spot.token++
	m.spot.query, m.spot.scope = query, scope
	if query == "" {
		m.spot.page, m.spot.err, m.spot.pending = mailbox.Page{}, nil, false
		return nil
	}
	m.spot.pending = true
	token := m.spot.token
	return tea.Tick(spotlightDelay, func(time.Time) tea.Msg { return spotlightDue{token} })
}

// acceptSpotlightDue searches the local cache only: the spotlight never
// contacts a provider while you type.
func (m *Model) acceptSpotlightDue(v spotlightDue) tea.Cmd {
	if !m.searching || v.token != m.spot.token {
		return nil
	}
	query, folder, token := m.spot.query, m.spot.scope, v.token
	if searcher, ok := mailbox.As[mailbox.SearchPreviewer](m.service); ok {
		return func() tea.Msg {
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			page, err := searcher.SearchPreview(ctx, folder, query, spotlightMatches)
			return spotlightResult{token, page, err}
		}
	}
	if m.demo && m.service != nil {
		service := m.service
		return func() tea.Msg {
			page, err := service.List(folder, query, spotlightMatches)
			return spotlightResult{token, page, err}
		}
	}
	m.spot.pending, m.spot.err = false, errNoPreview
	return nil
}

func (m *Model) acceptSpotlightResult(v spotlightResult) {
	if !m.searching || v.token != m.spot.token {
		return
	}
	m.spot.page, m.spot.err, m.spot.pending = v.page, v.err, false
}

// spotlightRows is how many suggestions and matches the card lists.
func (m Model) spotlightRows() int {
	return max(3, min(8, m.height-16))
}

// spotlightFrame floats the card over the dimmed mail screen, in its upper
// third. A click outside the card closes it.
func (m Model) spotlightFrame() (string, zones) {
	under := m
	under.searching = false
	card, cardZones := m.collect(Model.spotlightCard)
	x := max(0, (m.width-lipgloss.Width(card))/2)
	y := max(1, (m.height-lipgloss.Height(card))/3)
	var all zones
	all.add("searchBackdrop", 0, 0, m.width, m.height, zPane)
	all.add("spotlight", x, y, lipgloss.Width(card), lipgloss.Height(card), zPopup)
	all.place(x, y, cardZones)
	return lipgloss.NewCanvas(m.width, m.height).Compose(lipgloss.NewCompositor(
		lipgloss.NewLayer(dimmed(under.viewContent())),
		lipgloss.NewLayer(card).X(x).Y(y).Z(1),
	)).Render(), all
}

// spotlightCard is the bordered card. Zones are recorded in its content's
// cells, inside the border and the one-cell padding.
func (m Model) spotlightCard() string {
	p := themeStyles()
	w := min(96, m.width-8)
	var rows []string
	zone := func(id string, x, width int) {
		m.zone(id, 2+x, 1+len(rows), width, 1, zPopupRow)
	}

	// Title on the left, the mailboxes to search as tabs on the right, with
	// the key that switches them in front.
	scopes := m.spotlightScopes()
	labels := make([]string, len(scopes))
	tabsWidth := 0
	for i, f := range scopes {
		labels[i] = " " + m.clip(f.Name, 18) + " "
		tabsWidth += lipgloss.Width(labels[i]) + 1
	}
	key := ""
	if len(scopes) > 1 {
		key = p.quiet.Render("^S") + " "
	}
	title := p.accent.Bold(true).Render("Search")
	gap := max(1, w-lipgloss.Width(title)-lipgloss.Width(key)-tabsWidth)
	line, x := title+strings.Repeat(" ", gap)+key, lipgloss.Width(title)+gap+lipgloss.Width(key)
	for i, f := range scopes {
		style := p.quiet
		if f.Path == m.searchScopePath() {
			style = lipgloss.NewStyle().Background(p.selectedBG).Foreground(p.sage).Bold(true)
		}
		width := lipgloss.Width(labels[i])
		zone("searchScope:"+f.Path, x, width)
		line += style.Render(labels[i]) + " "
		x += width + 1
	}
	rows = append(rows, line, "")

	// The query.
	input := m.search
	input.SetWidth(max(1, w-4))
	view, cursor := m.inputView(input, false)
	m.cursorZone(cursor, 2, 1+len(rows))
	rows = append(rows, view)
	rule := p.line
	if m.spot.pending {
		rule = p.sage
	}
	rows = append(rows, lipgloss.NewStyle().Foreground(rule).Render(strings.Repeat("─", w)))

	// Filters as chips: a click edits one, × removes it.
	if chips := m.spotlightChips(w, zone); chips != "" {
		rows = append(rows, chips, "")
	} else {
		rows = append(rows, "")
	}

	// Suggestions and matches, side by side.
	left := max(20, (w-3)*2/5)
	right := w - left - 3
	count := ""
	switch {
	case m.spot.query == "":
	case m.spot.pending:
		count = "looking…"
	case m.spot.err == nil:
		count = fmt.Sprintf("%d cached", m.spot.page.Total)
	}
	heading := p.label.Bold(true)
	rows = append(rows, heading.Render(pad("SUGGESTIONS", left))+"   "+heading.Render("MATCHES")+" "+p.quiet.Render(count))
	suggestions := m.spotlightSuggestions(left, len(rows))
	matches := m.spotlightMatchRows(right, len(rows))
	divider := p.quiet.Render(" │ ")
	for i := range m.spotlightRows() {
		rows = append(rows, pad(suggestions[i], left)+divider+matches[i])
	}

	rows = append(rows, "", lipgloss.NewStyle().Foreground(p.line).Render(strings.Repeat("─", w)))
	notice, style := "Enter shows every match in "+m.searchScopeName(), p.quiet
	if feedback, _ := m.searchProviderFeedback(m.search.Value(), m.searchScopePath()); feedback != "" {
		notice, style = feedback, p.warning
	}
	rows = append(rows, style.Render(m.clip(notice, w)))
	hints := []keyHint{{"Enter", "search"}, {"Tab", "complete"}, {"^F", "filters"}, {"Esc", "close"}}
	if m.searchUI.filterFocus {
		hints = []keyHint{{"←/→", "choose filter"}, {"Enter", "edit"}, {"Del", "remove"}, {"Esc", "back to query"}}
	}
	if keys := m.keyLines(hints, w); len(keys) > 0 {
		rows = append(rows, keys[0])
	}
	return lipgloss.NewStyle().Width(w+4).Padding(0, 1).Border(lipgloss.RoundedBorder()).
		BorderForeground(p.accent.GetForeground()).Render(strings.Join(rows, "\n"))
}

// spotlightScopes are the mailboxes a search can cover: the one it started
// from and the account's widest one.
func (m Model) spotlightScopes() []mailbox.Folder {
	var scopes []mailbox.Folder
	for _, f := range m.folders {
		if f.Path == m.searchUI.homePath {
			scopes = append(scopes, f)
		}
	}
	if broad, ok := m.broadSearchFolder(); ok && broad.Path != m.searchUI.homePath {
		scopes = append(scopes, broad)
	}
	return scopes
}

func (m Model) spotlightChips(w int, zone func(string, int, int)) string {
	query := m.search.Value()
	filters := searchFilterTerms(query)
	if len(filters) == 0 {
		return ""
	}
	p := themeStyles()
	runes := []rune(query)
	line, x := "", 0
	for i, term := range filters {
		text := " " + m.clip(oneLine(string(runes[term.start:term.end])), 28) + " "
		style := lipgloss.NewStyle().Background(p.selectedBG).Foreground(p.sage)
		if m.searchUI.filterFocus && i == min(m.searchUI.filter, len(filters)-1) {
			style = lipgloss.NewStyle().Background(p.accent.GetForeground()).Foreground(p.ink).Bold(true)
		}
		width := lipgloss.Width(text) + 2
		if x+width+8 > w && i < len(filters)-1 {
			line += p.quiet.Render(fmt.Sprintf("+%d more", len(filters)-i))
			break
		}
		zone(fmt.Sprintf("filter:chip:%d", i), x, width-2)
		zone(fmt.Sprintf("filter:remove:%d", i), x+width-2, 2)
		line += style.Render(text) + style.Render("× ") + " "
		x += width + 1
	}
	return line
}

func (m Model) spotlightSuggestions(width, top int) []string {
	p := themeStyles()
	rows := make([]string, m.spotlightRows())
	start, end := m.searchChoiceRange()
	for i := start; i < end; i++ {
		item := m.searchChoices[i]
		tag := item.description
		if tag == "Recent search" {
			tag = "recent"
		}
		marker, text := "  ", p.normal
		if i == m.searchChoice {
			marker, text = "› ", p.strong
		}
		value := m.clip(oneLine(item.value), max(1, width-4-min(14, lipgloss.Width(tag))))
		row := marker + text.Render(value)
		if room := width - lipgloss.Width(row) - 2; room > 3 {
			row += strings.Repeat(" ", max(1, room-min(room, lipgloss.Width(tag)))) + p.quiet.Render(m.clip(tag, room))
		}
		if i == m.searchChoice {
			row = fillSurface(row, p.selectedBG, width)
		}
		m.zone(fmt.Sprintf("completion:%d", i), 2, 1+top+i-start, width, 1, zPopupRow)
		rows[i-start] = row
	}
	if start == end && m.search.Value() == "" {
		rows[0] = p.quiet.Render("Type words, a name, or from: is:unread")
	}
	return rows
}

func (m Model) spotlightMatchRows(width, top int) []string {
	p := themeStyles()
	rows := make([]string, m.spotlightRows())
	switch {
	case !m.prefs.LiveSearch:
		rows[0] = p.quiet.Render(m.clip("Live matches are off · Settings › Reading", width))
		return rows
	case m.spot.query == "":
		rows[0] = p.quiet.Render(m.clip("Matches from cached mail appear here", width))
		return rows
	case m.spot.err != nil:
		rows[0] = p.quiet.Render(m.clip("No cached preview for this query", width))
		rows[1] = p.quiet.Render(m.clip("Enter asks the server", width))
		return rows
	case len(m.spot.page.Messages) == 0:
		if !m.spot.pending {
			rows[0] = p.quiet.Render(m.clip("No cached matches", width))
			rows[1] = p.quiet.Render(m.clip("Enter asks the server", width))
		}
		return rows
	}
	var highlights *searchHighlights
	if !m.spot.pending {
		highlights = searchHighlightsFor(m.spot.query)
	}
	now := time.Now()
	for i, msg := range m.spot.page.Messages {
		if i >= len(rows) {
			break
		}
		date := localListDate(msg.Date, now)
		sender := lipgloss.NewStyle().Foreground(p.secondary)
		dot := "  "
		if msg.Unread {
			sender, dot = p.sender.Bold(true), lipgloss.NewStyle().Foreground(p.labelColor).Render("●")+" "
		}
		room := max(4, width-lipgloss.Width(date)-3)
		who := m.clip(oneLine(msg.From), min(18, room/2))
		subject := m.clip(oneLine(msg.Subject), max(1, room-lipgloss.Width(who)-3))
		whoText, subjectText := sender.Render(who), p.normal.Render(subject)
		if highlights != nil {
			whoText, subjectText = highlightSearch(whoText, highlights.sender), highlightSearch(subjectText, highlights.subject)
		}
		row := dot + whoText + p.quiet.Render(" · ") + subjectText
		row += strings.Repeat(" ", max(1, width-lipgloss.Width(row)-lipgloss.Width(date))) + p.quiet.Render(date)
		m.zone(fmt.Sprintf("spotMatch:%d", i), 2+m.spotlightLeft()+3, 1+top+i, width, 1, zPopupRow)
		rows[i] = row
	}
	return rows
}

// spotlightLeft is the suggestions column's width.
func (m Model) spotlightLeft() int {
	w := min(96, m.width-8)
	return max(20, (w-3)*2/5)
}

// pad fills a styled cell run to width.
func pad(s string, width int) string {
	return s + strings.Repeat(" ", max(0, width-lipgloss.Width(s)))
}

// spotlightClick acts on a click in the spotlight: a tab picks the mailbox,
// a chip edits its filter and its × removes it, a suggestion completes, a
// match searches and opens that message, and a click outside closes it.
func (m *Model) spotlightClick(t target) tea.Cmd {
	switch t.kind {
	case "searchScope":
		m.searchUI.scopePath = t.value
		return m.requestSpotlight()
	case "filter":
		part, index, _ := strings.Cut(t.value, ":")
		filters := searchFilterTerms(m.search.Value())
		i, err := strconv.Atoi(index)
		if err != nil || i >= len(filters) {
			return nil
		}
		m.searchUI.filter = i
		m.focusSearchFilter()
		if part == "remove" {
			m.removeSearchFilter()
			return m.requestSpotlight()
		}
		return m.editSearchFilter()
	case "completion":
		m.searchChoice = t.index
		m.completeSearch()
		return m.requestSpotlight()
	case "spotMatch":
		if t.index < 0 || t.index >= len(m.spot.page.Messages) {
			return nil
		}
		spotPage := m.spot.page
		spotQuery := m.spot.query
		spotScope := m.spot.scope
		picked := spotPage.Messages[t.index]
		m.searchChoiceMoved = false
		cmd := m.searchKey(tea.KeyPressMsg{Code: tea.KeyEnter})
		if m.searching {
			return cmd
		}
		if len(m.messages) == 0 && m.searchPreview.pending && m.query == spotQuery && m.folderPath() == spotScope && len(spotPage.Messages) > 0 {
			m.acceptLocalSearchPreview(localSearchPreviewResult{target: m.localSearchTarget(), page: spotPage})
		}
		if i, ok := findSpotMatch(m.messages, picked); ok {
			m.cursor = i
			m.restoreUID = m.messages[i].UID
			m.ensureVisible()
			if m.localSearchPreviewVisible() {
				m.letter = nil
				if cached, ok := m.cachedLetter(m.messages[i]); ok {
					m.letter = &cached
					m.applyPendingFlags(m.letter)
				}
				m.updateBody()
				return cmd
			}
			return tea.Batch(cmd, m.preview())
		}
		m.restoreUID = picked.UID
		return cmd
	case "searchBackdrop":
		return m.searchKey(tea.KeyPressMsg{Code: tea.KeyEscape})
	}
	return nil
}

func findSpotMatch(messages []mailbox.Message, target mailbox.Message) (int, bool) {
	for i, item := range messages {
		if (target.UID != 0 && item.UID == target.UID) || sameMessage(item, target) {
			return i, true
		}
	}
	return 0, false
}
