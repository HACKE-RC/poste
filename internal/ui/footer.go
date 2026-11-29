package ui

import (
	"fmt"
	"github.com/hacke-rc/poste/internal/mailbox"
	"image/color"
	"slices"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

type keyHint struct{ key, action string }
type hintGroup struct {
	name string
	keys []keyHint
}

// footer is what the bottom rows of the mail screen say: a badge naming the
// current context, a status line, and the shortcuts worth advertising.
type footer struct {
	badge  string
	status string
	color  color.Color // the badge's color, and the status's when it is an alert
	groups []hintGroup
}

func (f *footer) prepend(group hintGroup) {
	f.groups = append([]hintGroup{group}, f.groups...)
}

func (f *footer) dropHints(drop func(keyHint) bool) {
	for i := range f.groups {
		f.groups[i].keys = slices.DeleteFunc(f.groups[i].keys, drop)
	}
}

// footerState starts from the focused pane's shortcuts and lets each context
// adjust them in turn. A later context is more specific and overrides an
// earlier one, so the order of the calls is the order of precedence.
func (m Model) footerState() footer {
	f := footer{color: themeStyles().sage, groups: m.paneHints()}
	if m.statusShown() {
		f.status = m.status
	}
	f.reading(&m)
	f.selecting(&m)
	f.working(&m)
	f.browsingFiles(&m)
	if m.selection.active && m.selection.dragged {
		f.status = "Release to copy selected text"
	}
	f.sizingReader(&m)
	f.onDraftRow(&m)
	f.searching(&m)
	f.confirmingTrash(&m)
	if pending := m.pendingNotice(); pending != "" && m.confirm == confirmNone {
		f.status = pending
	}
	f.dictating(&m)
	for i := range f.groups {
		f.groups[i].keys = m.resolveHints(f.groups[i].keys)
	}
	return f
}

// c names a palette command in a footer hint, in place of its key. The
// footer shows the key the command table gives it, so the footer, palette
// and keyboard guide never disagree, and a hint whose command does not apply
// here, such as labels on Outlook, is left out.
func c(id string) string { return "cmd:" + id }

// staticMailCommandKeys maps each static mail-screen command ID to its footer
// key label. Kept in sync with mailCommands() (verified by unit tests).
var staticMailCommandKeys = map[string]string{
	"accounts":       "^A",
	"sidebar":        "^B",
	"b":              "b",
	"focus":          "Tab",
	"U":              "U",
	"S":              "S",
	"B":              "B",
	"help":           "?",
	"O":              "O",
	"alt+R":          "Alt+Shift+R",
	"f":              "f",
	"z":              "z",
	"Z":              "Z",
	"m":              "m",
	"l":              "l",
	"*":              "*",
	"V":              "V",
	"search-mail":    "/",
	"next-page":      "^N",
	"previous-page":  "^P",
	"refresh":        "R",
	"e":              "e",
	"#":              "#",
	"s":              "s",
	"u":              "u",
	"enter":          "Enter",
	"fullscreen":     "F",
	"find-message":   "/",
	"next-match":     "n",
	"previous-match": "N",
	"conversation":   "t",
	"P":              "P",
	"v":              "v",
	"H":              "H",
	"scroll-left":    "<",
	"scroll-right":   ">",
	"y":              "y",
	"attachments":    "a",
	"D":              "D",
	"c":              "c",
	"r":              "r",
	"d":              "d",
	"settings":       ",",
	"T":              "T",
}

// commandKey returns the footer key label for command id in the current mail
// context without constructing the full palette or probing background services.
func (m Model) commandKey(id string) (string, bool) {
	if id == "l" && !m.hasLabels() {
		return "", false
	}
	if m.canEditDraft() {
		switch id {
		case "enter":
			return "", false
		case "edit-draft":
			return "Enter", true
		case "#":
			return "x", true
		}
	}
	key, ok := staticMailCommandKeys[id]
	return key, ok
}

func (m Model) resolveHints(hints []keyHint) []keyHint {
	out := hints[:0:0]
	for _, hint := range hints {
		if id, ok := strings.CutPrefix(hint.key, "cmd:"); ok {
			if hint.key, ok = m.commandKey(id); !ok {
				continue
			}
		}
		out = append(out, hint)
	}
	return out
}

// footerKey is a palette key label in the footer's shorter spelling.
func footerKey(label string) string {
	if letter, ok := strings.CutPrefix(label, "Ctrl+"); ok {
		return "^" + letter
	}
	return strings.TrimPrefix(label, "Shift+")
}

func (m Model) paneHints() []hintGroup {
	groups := []hintGroup{
		{"MOVE", []keyHint{{"j/k", "move"}, {c("V"), "select"}, {"^N/^P", "page"}}},
		{"MAIL", []keyHint{{c("#"), "trash"}, {c("e"), "archive"}, {c("r"), "reply"}, {c("attachments"), "files"}, {c("conversation"), "thread"}}},
		{"FIND", []keyHint{{c("search-mail"), "search"}, {c("b"), "folders"}, {c("sidebar"), "panel"}}},
	}
	if m.focus == paneReader {
		groups[0] = hintGroup{"READ", []keyHint{{"j/k", "scroll"}, {"[/]", "message"}}}
		groups[2] = hintGroup{"TEXT", []keyHint{{c("find-message"), "find"}, {"drag", "copy"}, {"click", "link"}}}
	}
	return groups
}

// reading fits the hints to what is open in the reader.
func (f *footer) reading(m *Model) {
	if m.thread.open {
		f.badge = "THREAD"
		f.groups[0] = hintGroup{"READ", []keyHint{{"{/}", "reply"}, {c("P"), "parent"}}}
		f.groups[1] = hintGroup{"MAIL", []keyHint{{c("r"), "reply"}, {c("attachments"), "files"}, {c("conversation"), "close"}}}
		f.groups[2] = hintGroup{"HISTORY", []keyHint{{c("v"), "quotes"}, {"o", "older"}}}
	}
	if l := m.visibleLetter(); l != nil && l.HTML != "" {
		f.groups[1].keys = append(f.groups[1].keys, keyHint{c("H"), "HTML"})
	}
	if m.folder < len(m.folders) && m.folders[m.folder].Role != mailbox.FolderInbox && !m.thread.open {
		// Archive only works in Inbox; don't advertise it elsewhere.
		f.dropHints(func(h keyHint) bool { return h.key == c("e") })
	}
	if m.focus == paneReader && !m.html.original && m.readerWide {
		f.groups[0].keys = append(f.groups[0].keys, keyHint{"</>", "sideways"})
	}
	if m.html.original {
		f.badge = "HTML"
		f.groups[0] = hintGroup{"READ", []keyHint{{"j/k", "scroll"}, {c("H"), "text"}}}
	}
}

func (f *footer) selecting(m *Model) {
	n := len(m.batchSelection)
	if n == 0 {
		return
	}
	f.badge, f.status = "SELECT", fmt.Sprintf("%d messages selected", n)
	if m.failure && m.statusShown() {
		f.status = m.status
	}
	f.groups = []hintGroup{
		{"SELECT", []keyHint{{"Space", "toggle"}, {c("*"), "page"}, {"Esc", "clear"}}},
		{"MAIL", []keyHint{{c("e"), "archive"}, {c("u"), "read"}, {c("#"), "trash"}}},
		{"ORGANIZE", []keyHint{{c("m"), "move"}, {c("l"), "label"}, {c("z"), "undo"}}},
	}
	if m.mailRange.active {
		f.badge = "RANGE"
		f.groups[0] = hintGroup{"RANGE", []keyHint{{"j/k", "extend"}, {c("V"), "keep"}, {"Esc", "clear"}}}
	}
}

// quietSync is a refresh behind mail that is already on screen: it shows a
// small mark instead of taking over the status line.
func (m Model) quietSync() bool {
	return m.syncing && !m.restoring && len(m.messages) > 0
}

// working reports work in progress and failures in the status line.
func (f *footer) working(m *Model) {
	spinner := m.spin.View()
	if m.busy {
		f.status = spinner + " " + f.status
	}
	switch {
	case m.syncing && m.restoring && m.isMicrosoft():
		f.status = spinner + " Connecting to Outlook"
	case m.syncing && m.restoring:
		f.status = spinner + " Connecting to " + m.currentIdentity().ProviderLabel()
	case m.syncing && !m.quietSync():
		f.status = fmt.Sprintf("Loading page %d…", m.pageIndex+1)
	}
	if m.thread.loading {
		f.status = spinner + " Loading conversation…"
	}
	if m.html.loading && !m.attachments.open {
		f.status = spinner + " Rendering HTML"
	}
	if m.failure {
		f.color = lipgloss.Color(themeStyles().theme.Colors[8])
	}
}

func (f *footer) browsingFiles(m *Model) {
	if !m.attachments.open || m.attachmentSidebarWidth() > 0 && !m.attachments.focused {
		return
	}
	f.badge = "FILES"
	list, preview := "select", "scroll"
	if m.attachments.previewFocus {
		list, preview = preview, list
	}
	f.groups = []hintGroup{
		{"FILE", []keyHint{{"j/k", list}, {"[/]", "file"}}},
		{"VIEW", []keyHint{{"Tab", preview}, {"n/p", "PDF page"}}},
		{"SAVE", []keyHint{{c("D"), "save"}, {"Esc", "back"}}},
	}
}

// sizingReader advertises the fullscreen toggle and, where a list is behind
// the reader, refresh.
func (f *footer) sizingReader(m *Model) {
	switch {
	case m.readerFullscreen:
		f.badge = "FULL"
		keys := []keyHint{{c("fullscreen"), "split"}, {"Esc", "back"}}
		if !m.attachments.open {
			keys = append(keys, keyHint{c("refresh"), "refresh"})
		}
		f.prepend(hintGroup{"VIEW", keys})
	case !m.attachments.open:
		// Expanding the reader matters less than the mail keys; it goes last.
		f.groups[0].keys = append(f.groups[0].keys, keyHint{c("refresh"), "refresh"})
		f.groups = append(f.groups, hintGroup{"VIEW", []keyHint{{c("fullscreen"), "expand"}}})
	}
}

func (f *footer) onDraftRow(m *Model) {
	if !m.canEditDraft() || m.attachments.open {
		return
	}
	f.badge = "DRAFT"
	// Draft rows are deleted as drafts; the DRAFT group owns that key.
	f.dropHints(func(h keyHint) bool { return h.key == c("#") })
	f.prepend(hintGroup{"DRAFT", []keyHint{{c("edit-draft"), "edit draft"}, {c("#"), "delete"}, {c("d"), "all drafts"}}})
}

// searching covers the mailbox search and find-in-message.
func (f *footer) searching(m *Model) {
	if (m.query != "" || m.unreadFilter) && !m.attachments.open && !m.searching {
		keys := []keyHint{{"/", "edit"}, {"^S", "scope"}, {"^F", "filters"}}
		if m.query != "" && m.visibleLetter() != nil {
			keys = append(keys, keyHint{"n/N", "matches"})
		}
		f.prepend(hintGroup{"SEARCH", keys})
	}
	switch {
	case m.readerFind.editing:
		f.badge, f.status = "FIND", m.readerFindNotice()
		f.groups = []hintGroup{{"FIND", []keyHint{{"Enter", "done"}, {"Esc", "clear"}}}}
	case m.readerFind.query != "":
		f.badge, f.status = "FIND", m.readerFindNotice()
		f.groups = []hintGroup{{"FIND", []keyHint{{"n/N", "matches"}, {"/", "edit"}, {"Esc", "clear"}, {"^N/^P", "page"}}}}
	}
}

func (f *footer) confirmingTrash(m *Model) {
	if m.confirm != confirmTrash {
		return
	}
	f.badge, f.status = "TRASH", "Trash this message?"
	if n := len(m.batchSelection); n > 0 {
		f.status = fmt.Sprintf("Move %d selected messages to Trash?", n)
	}
	f.color = lipgloss.Color(themeStyles().theme.Colors[8])
	f.groups = []hintGroup{{"CONFIRM", []keyHint{{"y/Enter", "move"}, {"Esc", "cancel"}}}}
}

func (f *footer) dictating(m *Model) {
	indicator := m.dictationIndicator()
	if indicator == "" {
		return
	}
	f.status, f.color = indicator, themeStyles().sage
	if m.dictation == nil {
		return
	}
	f.badge = "DICTATION"
	keys := []keyHint{{"Esc", "cancel"}}
	if m.dictationPhase == dictationRecording {
		keys = append([]keyHint{{"Alt+D", "transcribe"}}, keys...)
	}
	f.groups = []hintGroup{{"DICTATION", keys}}
}

// footerView draws the footer. Groups are shown in priority order. The first
// group that does not fit keeps its leading hints that do, so each group's
// most important keys (such as delete) stay visible; keys are never cut in
// half. The status, current context, and action row keep their own positions.
func (m Model) footerView() string {
	if m.selectionToolbarVisible() {
		return m.selectionFooter()
	}
	p := themeStyles()
	f := m.footerState()
	bar := lipgloss.NewStyle().Background(p.barBG).Foreground(p.secondary)
	settings, settingsZones := m.footerSettingsHints()
	right := m.footerContext(bar)
	held := ""
	if m.heldChanges > 0 {
		held = p.warning.Bold(true).Render(fmt.Sprintf("⚠ %d", m.heldChanges)) + "  "
		right = held + right
	}
	if settings != "" {
		right = settings + "    " + right
	}
	rightWidth := cellWidth(right)
	room := max(0, m.width-rightWidth-3)

	// A context with a badge, such as FIND or TRASH, keeps its keys beside
	// its status; any other status takes the keys' place until it clears.
	left, x := " ", 1
	leftWidth := 1
	if f.badge != "" {
		badge := lipgloss.NewStyle().Background(f.color).Foreground(p.ink).Bold(true).Render(" " + f.badge + " ")
		bw := cellWidth(badge)
		left, x, leftWidth = badge+" ", bw+1, bw+1
	}
	if f.status != "" {
		statusStyle := p.normal
		if m.failure || m.confirm == confirmTrash {
			statusStyle = lipgloss.NewStyle().Foreground(f.color)
		}
		status := m.clip(f.status, max(0, room-x))
		if strings.Contains(status, sendNowLabel) {
			plain := ansi.Strip(status)
			if at := strings.Index(plain, sendNowLabel); at >= 0 {
				m.zone("sendNow", x+ansi.StringWidth(plain[:at]), 0, ansi.StringWidth(sendNowLabel), 1, zButton)
			}
		}
		rendered := statusStyle.Render(status)
		left += rendered
		leftWidth += cellWidth(rendered)
		x = leftWidth + 2
	}
	if f.status == "" || f.badge != "" {
		groups := f.groups
		if f.badge != "" {
			// The badge already names the context; its keys need no label.
			groups = make([]hintGroup, len(f.groups))
			for i, g := range f.groups {
				groups[i] = hintGroup{keys: g.keys}
			}
		}
		if f.status != "" {
			left += "  "
			leftWidth += 2
		}
		actions, actionsWidth, actionZones := m.fitHints(groups, max(0, room-x))
		m.placeZones(x, 0, actionZones)
		left += actions
		leftWidth += actionsWidth
	}
	gap := max(1, m.width-leftWidth-rightWidth)
	at := leftWidth + gap
	if settings != "" {
		m.placeZones(at, 0, settingsZones)
		at += cellWidth(settings) + 4
	}
	if held != "" {
		// A click opens Recent actions, where a held change is resolved.
		m.zone("key:Z", at, 0, cellWidth(held)-2, 1, zButton)
	}
	return fillSurface(left+spaces(gap)+right, p.barBG, m.width)
}

// footerContext is the right end of the status row: where the user is,
// when mail was last checked, and marks for work saving in the background.
func (m Model) footerContext(bar lipgloss.Style) string {
	p := themeStyles()
	// Narrow screens keep the page; the list header already names the place.
	context := fmt.Sprintf("%d/%d", m.pageIndex+1, max(1, (m.total+pageSize-1)/pageSize))
	if m.width >= 100 {
		context = m.footerPlace() + " · " + context
		if m.demo {
			context = "Demo · " + context
		}
	}
	if summary := m.reminderSummary(); summary != "" && m.width >= 100 {
		context = summary + " · " + context
	}
	right := bar.Foreground(p.secondary).Render(" " + context + " ")
	if !m.refreshedAt.IsZero() || m.quietSync() {
		sync := bar.Foreground(p.secondary)
		if m.quietSync() {
			sync = bar.Foreground(p.sage)
		}
		when := ""
		if !m.refreshedAt.IsZero() && m.width >= 100 {
			when = " " + m.refreshedAt.Format("15:04")
		}
		right += sync.Render("· ↻" + when + " ")
	}
	if m.savingMail() {
		right = bar.Foreground(p.sage).Render(" "+m.saveProgressBar()+" ") + right
	}
	return right
}

// footerSettingsHints are the always-available keys at the right of the
// shortcut row, as many as the width allows.
func (m Model) footerSettingsHints() (string, zones) {
	if m.searching || m.confirm != confirmNone || m.attachments.open {
		return "", nil
	}
	// The mail keys come first on the one footer row; these get what is
	// left on wide screens.
	keys := []keyHint{{"^K", "commands"}}
	if m.width >= 140 {
		keys = append([]keyHint{{c("settings"), "settings"}}, keys...)
	}
	if m.width >= 160 {
		keys = append(keys, keyHint{"q", "quit"})
	}
	rendered, _, zs := m.renderHints(hintGroup{"", m.resolveHints(keys)})
	return rendered, zs
}

// fitHints renders as many groups as fit in room, trimming the first group
// that does not: it gives up its label before its first keys.
func (m Model) fitHints(groups []hintGroup, room int) (string, int, zones) {
	const separator = "    "
	var actions strings.Builder
	actionsWidth := 0
	var placed zones
	add := func(piece string, pieceWidth int, pieceZones zones) bool {
		nextWidth := pieceWidth
		if actions.Len() > 0 {
			nextWidth = actionsWidth + len(separator) + pieceWidth
		}
		if nextWidth > room {
			return false
		}
		offset := 0
		if actions.Len() > 0 {
			actions.WriteString(separator)
			offset = actionsWidth + len(separator)
		}
		placed.place(offset, 0, pieceZones)
		actions.WriteString(piece)
		actionsWidth = nextWidth
		return true
	}
	for _, group := range groups {
		if add(m.renderHints(group)) {
			continue
		}
		for n := len(group.keys) - 1; n > 0; n-- {
			if add(m.renderHints(hintGroup{group.name, group.keys[:n]})) || add(m.renderHints(hintGroup{"", group.keys[:n]})) {
				break
			}
		}
		break
	}
	return actions.String(), actionsWidth, placed
}

// footerPlace names the list on screen: its mailbox, or Search.
func (m Model) footerPlace() string {
	if m.query != "" {
		return "Search"
	}
	if m.folder < len(m.folders) {
		return m.clip(m.folders[m.folder].Name, 24)
	}
	return "Inbox"
}

func (m Model) savingMail() bool {
	return len(m.pendingFlagValues) > 0 || len(m.pendingMoves) > 0
}

func (m Model) saveProgressBar() string {
	position := m.saveProgressFrame
	if position > 7 {
		position = 14 - position
	}
	return strings.Repeat("─", position) + "━━━" + strings.Repeat("─", 7-position)
}

// renderHints draws a group of hints. Each hint that names one key is a
// button that presses it.
func (m Model) renderHints(group hintGroup) (string, int, zones) {
	p := themeStyles()
	secondary := lipgloss.NewStyle().Foreground(p.secondary)
	var out strings.Builder
	var buttons zones
	gap := "  "
	if m.width < 80 {
		gap = " "
	}
	x := 0
	for _, hint := range group.keys {
		if m.width < 80 && group.name == "MOVE" && hint.key == "^N/^P" {
			continue
		}
		if m.width < 80 && hint.action == "message" {
			hint.action = "msg"
		}
		if out.Len() > 0 {
			out.WriteString(gap)
			x += len(gap)
		}
		part := p.strong.Render(hint.key) + " " + secondary.Render(hint.action)
		pw := cellWidth(part)
		if _, ok := hintKey(hint.key); ok {
			buttons.add("key:"+hint.key, x, 0, pw, 1, zButton)
		}
		out.WriteString(part)
		x += pw
	}
	return out.String(), x, buttons
}

// keyLines renders shortcuts for popups and the composer like the main
// footer. Lines break between hints, never inside one, and are balanced so no
// hint is left on its own.
func (m Model) keyLines(hints []keyHint, w int) []string {
	p := themeStyles()
	accentBold := p.accent.Bold(true)
	parts := make([]string, len(hints))
	widths := make([]int, len(hints))
	total := 0
	for i, hint := range hints {
		part := p.quiet.Render(hint.action)
		if hint.key != "" {
			part = accentBold.Render(hint.key) + " " + part
		}
		parts[i] = part
		pw := cellWidth(part)
		widths[i] = pw
		total += pw + 2
	}
	flowCount := func(limit int) int {
		lines, lw := 0, 0
		for _, pw := range widths {
			if lw > 0 && lw+2+pw > limit {
				lines++
				lw = 0
			}
			if lw > 0 {
				lw += 2
			}
			lw += pw
		}
		if lw > 0 {
			lines++
		}
		return lines
	}
	flow := func(limit int) []string {
		var lines []string
		var b strings.Builder
		lw := 0
		for i, part := range parts {
			pw := widths[i]
			if lw > 0 && lw+2+pw > limit {
				lines = append(lines, b.String())
				b.Reset()
				lw = 0
			}
			if lw > 0 {
				b.WriteString("  ")
				lw += 2
			}
			b.WriteString(part)
			lw += pw
		}
		if b.Len() > 0 {
			lines = append(lines, b.String())
		}
		return lines
	}
	targetLines := flowCount(w)
	lo, hi := total/max(1, targetLines), w
	for lo < hi {
		mid := lo + (hi-lo)/2
		if flowCount(mid) <= targetLines {
			hi = mid
		} else {
			lo = mid + 1
		}
	}
	return flow(lo)
}

// spinnerShown reports whether any surface draws the spinner or the save
// progress bar, which advance on spinner ticks.
func (m Model) spinnerShown() bool {
	return m.busy || m.syncing || m.reading || m.thread.reading || m.thread.loading || m.html.loading ||
		m.attachments.reading || m.dictation != nil || m.spaceHold != nil || m.mode == modeConnecting || m.savingMail()
}
