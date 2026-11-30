package ui

import (
	"image"
	"image/color"
	"strings"

	"charm.land/lipgloss/v2"

	tea "charm.land/bubbletea/v2"
)

// Hover feedback: whatever a click would act on lights up under the
// pointer, so the screen shows what is clickable before you click. The
// terminal reports every pointer move; the frame tints the zone under it.

// hoverable are the zones a click acts on. Panes, the cursor and plain text
// are not.
var hoverable = map[string]bool{
	"message": true, "folder": true, "threadMessage": true, "attachment": true,
	"key": true, "toast": true, "sendNow": true, "readerFind": true,
	"search": true, "searchScope": true, "filter": true, "completion": true,
	"accounts": true, "nextPage": true, "menuItem": true, "theme": true,
	"composeFiles": true, "composeQuote": true, "composeFrom": true, "composeChoice": true,
	"composeCopies": true, "composeClose": true, "composeSend": true,
	"confirmOption": true, "folderChoice": true,
	"onboardSkip": true, "onboardBack": true, "onboardNext": true, "onboardStep": true,
	"onboardWelcome": true, "onboardLook": true, "onboardThemePrev": true, "onboardThemeNext": true,
	"onboardHands": true, "onboardDelay": true, "onboardSandbox": true,
	"onboardSandboxStar": true, "onboardSandboxRead": true, "onboardSandboxArchive": true, "onboardSandboxUndo": true, "onboardSandboxReset": true,
	"onboardProvider": true, "onboardFinishMail": true,
	"setupProvider": true, "setupBack": true, "setupAction": true, "setupLink": true, "setupSwitch": true, "setupRemember": true,
	"selection": true, "divider": true,
}

// hovered is the clickable zone under the pointer, if any.
func (m Model) hovered(all zones) (target, bool) {
	if !m.prefs.HoverHighlight || !m.pointerIn || m.selection.active {
		return target{}, false
	}
	t := all.hit(m.pointer.x, m.pointer.y)
	return t, hoverable[t.kind]
}

// alreadyLit reports a zone the screen already highlights, such as the
// selected message, which a hover tint would only dim.
func (m Model) alreadyLit(t target) bool {
	switch t.kind {
	case "message":
		return t.index == m.cursor || t.index < len(m.messages) && m.batchSelection[m.messages[t.index].UID]
	case "folder":
		return t.index == m.folder
	case "menuItem":
		return t.index == m.menu.cursor
	case "theme":
		return t.index == m.themeChoice
	case "composeChoice":
		return t.index == m.composeChoice
	case "confirmOption":
		return t.index == m.confirmChoice
	case "folderChoice":
		return t.index == m.folderChoice
	case "onboardWelcome":
		return t.index == m.onboarding.welcomeChoice
	case "onboardLook", "onboardHands", "onboardFinishMail":
		return t.index == m.onboarding.row
	case "onboardSandbox":
		return t.index == m.onboarding.sandboxCursor
	case "onboardProvider":
		return t.index == m.onboarding.providerRow
	case "setupProvider":
		return t.index == m.setupChoice
	}
	return false
}

// hoverView tints the cells of the zone under the pointer.
func (m Model) hoverView(content string, all zones) string {
	t, ok := m.hovered(all)
	if !ok || m.alreadyLit(t) {
		return content
	}
	p := themeStyles()
	tint := lipgloss.Blend1D(5, p.ink, p.selectedBG)[3]
	// Spans that paint the canvas colour themselves, as list rows do, take
	// the tint instead; other surfaces, such as a badge, keep theirs.
	canvas, tinted := sgrColor(p.ink), sgrColor(tint)
	rows := strings.Split(content, "\n")
	left, right := t.bounds.Min.X, t.bounds.Max.X
	for y := max(0, t.bounds.Min.Y); y < min(len(rows), t.bounds.Max.Y); y++ {
		row := rows[y]
		cells := strings.ReplaceAll(cutCells(row, left, right), canvas, tinted)
		rows[y] = cutCells(row, 0, left) + fillSurface(cells, tint, right-left) + cutCells(row, right, max(right, cellWidth(row)))
	}
	return strings.Join(rows, "\n")
}

// hoverTarget names the zone under a point in the last drawn frame: two points
// with the same hoverTarget look the same.
type hoverTarget struct {
	kind   string
	value  string
	bounds image.Rectangle
}

func hoverKey(all zones, x, y int) hoverTarget {
	t := all.hit(x, y)
	if !hoverable[t.kind] {
		return hoverTarget{}
	}
	return hoverTarget{t.kind, t.value, t.bounds}
}

// FilterMotion drops a pointer move that stays on the same zone, so moving
// the mouse redraws the screen only when the highlight changes.
func FilterMotion(model tea.Model, msg tea.Msg) tea.Msg {
	motion, ok := msg.(tea.MouseMotionMsg)
	if !ok {
		return msg
	}
	var m Model
	switch v := model.(type) {
	case App:
		m = v.Model
	case Model:
		m = v
	default:
		return msg
	}
	mouse := motion.Mouse()
	if m.drawn == nil || mouse.Button != tea.MouseNone || m.selection.active || !m.pointerIn {
		return msg
	}
	snap := m.drawn.snap.Load()
	if snap == nil {
		return msg
	}
	// Links in the original HTML picture are no zones, but turn the pointer.
	if hoverKey(snap.zones, mouse.X, mouse.Y) == hoverKey(snap.zones, m.pointer.x, m.pointer.y) &&
		m.pictureLinkAt(mouse.X, mouse.Y) == m.pictureLinkAt(m.pointer.x, m.pointer.y) {
		return nil
	}
	return msg
}

// sgrColor is the parameters that set c as a background, such as
// "48;2;24;27;32".
func sgrColor(c color.Color) string {
	return strings.TrimSuffix(strings.TrimPrefix(surfacePrefix(c), "\x1b["), "m")
}
