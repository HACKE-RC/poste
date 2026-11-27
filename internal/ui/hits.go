package ui

import (
	"image"
	"strconv"
	"strings"
	"unicode/utf8"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
)

// Clickable zones. Each renderer marks where it draws a target with a Lip
// Gloss layer named after it, in cells relative to the block it returns. The
// screen places those blocks where it draws them, so the mouse handlers ask
// the compositor what is under the pointer instead of redoing the layout.

// zones are the clickable layers of one rendered block.
type zones []*lipgloss.Layer

// Stacking: a pane holds its rows, a row may hold buttons, and a popup covers
// the screen.
const (
	zPane = iota
	zRow
	zButton
	zPopup
	zPopupRow
)

// add marks w×h cells at (x, y) as the target id. A zone with no cells is
// left out.
func (zs *zones) add(id string, x, y, w, h, z int) {
	if w <= 0 || h <= 0 {
		return
	}
	line := strings.Repeat(" ", w)
	*zs = append(*zs, lipgloss.NewLayer(strings.TrimSuffix(strings.Repeat(line+"\n", h), "\n")).ID(id).X(x).Y(y).Z(z))
}

// place moves a block's zones by (x, y) and adds them to zs.
func (zs *zones) place(x, y int, block zones) {
	for _, layer := range block {
		*zs = append(*zs, layer.X(layer.GetX()+x).Y(layer.GetY()+y))
	}
}

// zone records a target of the block being drawn, in the block's own cells.
func (m Model) zone(id string, x, y, w, h, z int) {
	if m.hits != nil {
		m.hits.add(id, x, y, w, h, z)
	}
}

// placeZones records a nested block's zones, drawn at (x, y) in this block.
func (m Model) placeZones(x, y int, block zones) {
	if m.hits != nil {
		m.hits.place(x, y, block)
	}
}

// collect draws a block and returns the zones it recorded.
func (m Model) collect(draw func(Model) string) (string, zones) {
	var block zones
	m.hits = &block
	text := draw(m)
	return text, block
}

// cursorZone records where the terminal cursor goes: c is a focused input's
// cursor, relative to the input drawn at (x, y) in this block. Unfocused
// inputs have no cursor.
func (m Model) cursorZone(c *tea.Cursor, x, y int) {
	if m.hits != nil {
		m.hits.cursor(c, x, y)
	}
}

func (zs *zones) cursor(c *tea.Cursor, x, y int) {
	if c != nil {
		zs.add("cursor", x+c.X, y+c.Y, 1, 1, zPane)
	}
}

// terminalCursor is the terminal's own cursor, where the focused input put
// its zone. In the Vim composer its shape shows the mode, as in Neovim: a
// steady block in Normal and Visual, an underline while r waits for the
// replacement, and a bar in Insert, like every other text field.
func (m Model) terminalCursor(all zones) *tea.Cursor {
	for _, z := range all {
		if z.GetID() != "cursor" {
			continue
		}
		c := tea.NewCursor(z.GetX(), z.GetY())
		c.Color, c.Shape, c.Blink = themeStyles().paper, tea.CursorBar, true
		if m.mode == modeCompose && m.prefs.VimBindings && m.menu.kind == menuNone {
			switch {
			case m.vim.pending == "r":
				c.Shape, c.Blink = tea.CursorUnderline, false
			case m.vim.normal || m.vim.visual != "":
				c.Shape, c.Blink = tea.CursorBlock, false
			}
		}
		return c
	}
	return nil
}

// target is what a mouse event landed on: the topmost zone, and the pane
// under it for scrolling and focus.
type target struct {
	kind   string // the zone's name, such as "message" or "key"
	index  int    // the item a numbered zone names, such as a message's row
	value  string // the text after the colon, such as a key hint's key
	pane   string // the pane under the point, such as "list"
	bounds image.Rectangle
}

// targetAt hit-tests the screen as the current state draws it, which is the
// screen on display: Bubble Tea renders after every update.
func (m Model) targetAt(x, y int) target {
	_, all := m.screen()
	return all.hit(x, y)
}

func (all zones) hit(x, y int) target {
	var t target
	var targets zones
	for _, layer := range all {
		if layer.GetID() != "cursor" {
			targets = append(targets, layer)
		}
	}
	if hit := lipgloss.NewCompositor(targets...).Hit(x, y); !hit.Empty() {
		t.kind, t.value, _ = strings.Cut(hit.ID(), ":")
		t.index, _ = strconv.Atoi(t.value)
		t.bounds = hit.Bounds()
	}
	var panes zones
	for _, layer := range all {
		if strings.HasPrefix(layer.GetID(), "pane:") {
			panes = append(panes, layer)
		}
	}
	if hit := lipgloss.NewCompositor(panes...).Hit(x, y); !hit.Empty() {
		t.pane = strings.TrimPrefix(hit.ID(), "pane:")
	}
	return t
}

// hintKey is the key press a footer hint names, such as "^K" or "e". Hints
// that describe a gesture or a pair of keys, such as "drag" or "j/k", are not
// buttons.
func hintKey(hint string) (tea.KeyPressMsg, bool) {
	switch hint {
	case "Esc":
		return tea.KeyPressMsg{Code: tea.KeyEscape}, true
	case "Space":
		return tea.KeyPressMsg{Code: tea.KeySpace, Text: " "}, true
	case "Enter":
		return tea.KeyPressMsg{Code: tea.KeyEnter}, true
	case "Tab":
		return tea.KeyPressMsg{Code: tea.KeyTab}, true
	case "⇧Enter":
		return tea.KeyPressMsg{Code: tea.KeyEnter, Mod: tea.ModShift}, true
	}
	if letter, ok := strings.CutPrefix(hint, "^"); ok && len(letter) == 1 {
		return tea.KeyPressMsg{Code: rune(strings.ToLower(letter)[0]), Mod: tea.ModCtrl}, true
	}
	if utf8.RuneCountInString(hint) == 1 {
		return textKey(hint), true
	}
	return tea.KeyPressMsg{}, false
}
