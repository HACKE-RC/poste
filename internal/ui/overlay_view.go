package ui

import (
	"fmt"
	"strings"
	"unicode"

	"github.com/charmbracelet/x/ansi"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
)

// menuLayout sizes a popup from its unfiltered contents, so typing a filter
// never resizes it. The view, mouse hit testing and row capacity share it.
type menuLayout struct {
	x, y, w, h int
	capacity   int      // list rows between the filter and the rule
	details    int      // lines reserved for the selected item's description
	keys       []string // rendered shortcut lines
}

func (m Model) menuLayout() menuLayout {
	layout, _ := m.menuLayoutAndItems()
	return layout
}

func (m Model) menuLayoutAndItems() (menuLayout, []menuItem) {
	spec := m.menu.kind.spec()
	w, maxH := min(88, m.width-8), min(30, m.height-4)
	if spec.width > 0 {
		w = min(spec.width, m.width-8)
	}
	var allItems, filtered []menuItem
	if m.menu.filter.Value() == "" {
		allItems = m.menuItems()
		filtered = allItems
	} else {
		all := m
		all.menu.filter.SetValue("")
		allItems = all.menuItems()
		filtered = m.menuItems()
	}
	details, rows := 0, len(allItems)
	groups := map[string]bool{}
	for _, item := range allItems {
		if item.detail != "" {
			details = max(details, min(2, strings.Count(m.wrap(item.detail, w), "\n")+1))
		}
		groups[item.group] = true
	}
	if spec.catalog {
		rows += len(groups)
	}
	// One quiet row separates the last item from the rule; short lists keep
	// room for "No matching items" while filtering.
	rows = max(4, rows+1)
	if spec.save != nil {
		rows = 0
	}
	keys := m.menuKeyLines(w)
	chrome := 4 + 1 + details + len(keys)
	if m.menuShowsStatus() {
		chrome++
	}
	h := min(maxH, chrome+rows)
	capacity := h - chrome
	if rows > 0 {
		capacity = max(2, capacity)
	}
	return menuLayout{(m.width - w - 4) / 2, (m.height - h - 2) / 2, w, h, capacity, details, keys}, filtered
}

type menuRow struct {
	item    int
	heading string
}

// View and mouse hit testing share the same visible row map.
func (m Model) menuRows(items []menuItem, capacity int) []menuRow {
	if len(items) == 0 || capacity <= 0 {
		return nil
	}
	cursor := min(m.menu.cursor, len(items)-1)
	grouped := m.menu.kind.spec().catalog
	// Find the earliest start <= cursor such that items[start..cursor] fit in
	// capacity rows (including group headings when grouped).
	used := 1
	if grouped {
		used = 2
	}
	if used > capacity {
		return nil
	}
	start := cursor
	for i := cursor - 1; i >= 0; i-- {
		cost := 1
		if grouped && items[i].group != items[i+1].group {
			cost = 2
		}
		if used+cost > capacity {
			break
		}
		used += cost
		start = i
	}
	rows := make([]menuRow, 0, capacity)
	group := ""
	for i := start; i < len(items); i++ {
		cost := 1
		if grouped && group != items[i].group {
			cost = 2
		}
		if len(rows)+cost > capacity {
			break
		}
		if cost == 2 {
			group = items[i].group
			rows = append(rows, menuRow{item: -1, heading: group})
		}
		rows = append(rows, menuRow{item: i})
	}
	return rows
}

// menuKeys lists a popup's shortcuts: its own actions first, then
// navigation, then Esc. A hint without a key is a quiet note.
func (m Model) menuKeys() []keyHint {
	spec := m.menu.kind.spec()
	switch {
	case spec.hints != nil:
		return spec.hints(m)
	case spec.save != nil:
		return []keyHint{{"Enter", "save"}, {"Esc", "cancel"}}
	}
	return []keyHint{{"Enter", "select"}, {"↑/↓", "choose"}, {"/", "filter"}, {"Esc", "back"}}
}

func (m Model) menuKeyLines(w int) []string { return m.keyLines(m.menuKeys(), w) }

// A catalog normally needs no status row, but dictation must remain visible
// while its filter owns the input.
func (m Model) menuShowsStatus() bool {
	return m.dictation != nil || m.spaceHold != nil || !m.menu.kind.spec().catalog
}

// menuCount is the position readout at the right of the title.
func (m Model) menuCount(spec menuSpec, items []menuItem, cursor int) string {
	switch {
	case spec.save != nil:
		return ""
	case !spec.palette:
		return fmt.Sprintf("%d / %d", min(cursor+1, len(items)), len(items))
	}
	one, many := "action", "actions"
	if m.menu.filter.Value() != "" {
		one, many = "match", "matches"
	}
	if len(items) == 1 {
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", len(items), many)
}

// menuView is the open popup, centered on an empty screen.
func (m Model) menuView() string {
	return lipgloss.Place(m.width, m.height, lipgloss.Center, lipgloss.Center, m.menuCard())
}

// menuFrame floats the open popup over the screen it was opened from, which
// stays in view but dimmed.
func (m Model) menuFrame() (string, zones) {
	under := m
	under.menu = overlay{}
	layout, items := m.menuLayoutAndItems()
	card, cardZones := m.collect(func(m Model) string { return m.menuCardFor(layout, items) })
	var all zones
	all.place(layout.x, layout.y, cardZones)
	return lipgloss.NewCanvas(m.width, m.height).Compose(lipgloss.NewCompositor(
		lipgloss.NewLayer(dimmed(under.viewContent())),
		lipgloss.NewLayer(card).X(layout.x).Y(layout.y).Z(1),
	)).Render(), all
}

// stripPlaceholderCells replaces Kitty picture placeholder cells (\U0010EEEE
// followed by combining marks) with a single space in one linear pass.
func stripPlaceholderCells(s string) string {
	if !strings.ContainsRune(s, '\U0010EEEE') {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	skipMarks := false
	for _, r := range s {
		if r == '\U0010EEEE' {
			b.WriteByte(' ')
			skipMarks = true
			continue
		}
		if skipMarks && unicode.Is(unicode.Mn, r) {
			continue
		}
		skipMarks = false
		b.WriteRune(r)
	}
	return b.String()
}

// dimmed is a screen drawn faintly behind a popup: its text in the theme's
// line colour, without pictures, links or other styling.
func dimmed(screen string) string {
	plain := stripPlaceholderCells(ansi.Strip(screen))
	return lipgloss.NewStyle().Foreground(themeStyles().line).Render(plain)
}

// menuCard is the open popup's bordered card.
func (m Model) menuCard() string {
	layout, items := m.menuLayoutAndItems()
	return m.menuCardFor(layout, items)
}

func (m Model) menuCardFor(layout menuLayout, items []menuItem) string {
	p := themeStyles()
	spec := m.menu.kind.spec()
	w := layout.w
	cursor := min(m.menu.cursor, max(0, len(items)-1))

	title := spec.title
	if spec.heading != nil {
		title = spec.heading(m)
	}
	count := m.menuCount(spec, items, cursor)
	header := p.accent.Bold(true).Render(m.clip(title, w-12))
	header += strings.Repeat(" ", max(1, w-lipgloss.Width(header)-len(count))) + p.quiet.Render(count)
	context := ""
	if spec.context != nil {
		context = spec.context(m, w)
	}
	input := m.menu.filter
	input.SetWidth(w - 2)
	filter, filterCursor := m.inputView(input, false)
	// Inside the border and the left padding.
	m.cursorZone(filterCursor, 2, 3)
	rows := []string{header, context, filter, ""}

	values := make([]string, len(items))
	valueWidth := 10
	for i, item := range items {
		values[i] = item.key
		if spec.value != nil {
			if value, ok := spec.value(m, item); ok {
				values[i] = value
			}
		}
		valueWidth = max(valueWidth, lipgloss.Width(values[i]))
	}
	valueWidth = min(valueWidth, max(10, w/2))
	for _, r := range m.menuRows(items, layout.capacity) {
		if r.item < 0 {
			rows = append(rows, p.label.Bold(true).Render(r.heading))
			continue
		}
		// Inside the border, a row spans the padding on both sides.
		m.zone(fmt.Sprintf("menuItem:%d", r.item), 1, 1+len(rows), w+2, 1, zPopupRow)
		rows = append(rows, m.menuRowView(items[r.item], values[r.item], r.item == cursor, w, valueWidth))
	}
	if len(items) == 0 && spec.save == nil {
		rows = append(rows, p.quiet.Render("No matching items"))
	}
	for len(rows) < 4+layout.capacity {
		rows = append(rows, "")
	}
	rows = append(rows, p.quiet.Render(strings.Repeat("─", w)))

	// Below the rule, each line has one job: what the highlighted row does,
	// what the last action in this popup did, and which keys apply.
	detail := ""
	if len(items) > 0 {
		detail = items[cursor].detail
	}
	var details []string
	if detail != "" {
		details = strings.Split(m.wrap(detail, w), "\n")
	}
	for i := range layout.details {
		line := ""
		if i < len(details) {
			line = details[i]
			if i == layout.details-1 {
				line = strings.Join(details[i:], " ")
			}
		}
		rows = append(rows, p.normal.Render(m.clip(line, w)))
	}
	if m.menuShowsStatus() {
		status, statusStyle := "", p.accent
		if indicator := m.dictationIndicator(); indicator != "" {
			status = indicator
		} else if m.statusSeq != m.menu.statusSeq {
			status = m.status
		}
		if m.failure {
			statusStyle = p.warning
		}
		rows = append(rows, statusStyle.Render(m.clip(status, w)))
	}
	rows = append(rows, layout.keys...)
	return lipgloss.NewStyle().Width(w+4).Height(layout.h+2).Padding(0, 1).Border(lipgloss.RoundedBorder()).BorderForeground(p.accent.GetForeground()).Render(strings.Join(rows, "\n"))
}

// menuRowView is one row: its title on the left, its value or shortcut on
// the right.
func (m Model) menuRowView(item menuItem, value string, selected bool, w, valueWidth int) string {
	p := themeStyles()
	prefix, titleStyle := "  ", p.normal
	if selected {
		prefix, titleStyle = "› ", p.strong
	}
	label := titleStyle.Render(m.clip(item.title, w-valueWidth-4))
	value = m.clip(value, valueWidth)
	value += strings.Repeat(" ", max(0, valueWidth-lipgloss.Width(value)))
	line := prefix + label + strings.Repeat(" ", max(1, w-valueWidth-lipgloss.Width(prefix+label))) + p.accent.Render(value)
	if selected {
		line = fillSurface(line, p.selectedBG, w)
	}
	return line
}

func (m *Model) menuMouse(v mouseMsg, t target) tea.Cmd {
	switch {
	case v.Button == tea.MouseWheelDown:
		return m.menuKey(tea.KeyPressMsg{Code: tea.KeyDown})
	case v.Button == tea.MouseWheelUp:
		return m.menuKey(tea.KeyPressMsg{Code: tea.KeyUp})
	case v.Button == tea.MouseLeft && t.kind == "menuItem":
		m.menu.cursor = t.index
		return m.chooseMenu()
	}
	return nil
}
