package ui

import (
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"
	"poste/internal/account"
	"poste/internal/terminaltext"
	"strings"
	"testing"
)

func TestThemePickerPreviewCancelAndSave(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	old := themeStyles().theme.ID
	defer SetTheme(old)
	_ = SetTheme("poste")
	m := fixture(t)
	m, _ = key(m, "T")
	m, _ = key(m, "j")
	if themeStyles().theme.ID != "tokyo-night" || !strings.Contains(m.View(), "Choose your colors") {
		t.Fatal("live preview missing")
	}
	m, _ = key(m, "esc")
	if themeStyles().theme.ID != "poste" {
		t.Fatal("cancel did not restore theme")
	}
	prefs, _ := account.LoadPreferences()
	if prefs.Theme != "poste" {
		t.Fatal("preview was persisted")
	}
	m, _ = key(m, "T")
	m, _ = key(m, "j")
	m, _ = key(m, "enter")
	prefs, err := account.LoadPreferences()
	if err != nil || prefs.Theme != "tokyo-night" || m.themePicker {
		t.Fatal("theme was not saved")
	}
}

func TestAllThemesPaintFramesAndInvalidateHTML(t *testing.T) {
	old := themeStyles().theme.ID
	defer SetTheme(old)
	profile := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.TrueColor)
	defer lipgloss.SetColorProfile(profile)
	m := fixture(t)
	for _, theme := range Themes() {
		if err := SetTheme(theme.ID); err != nil {
			t.Fatal(err)
		}
		m.html.styledContent = "stale theme cache"
		m.refreshTheme()
		if m.html.styledContent == "stale theme cache" {
			t.Fatal("HTML retained previous theme colors")
		}
		for _, width := range []int{70, 120} {
			m.width = width
			m.updateBody()
			bg := "\x1b[" + lipgloss.ColorProfile().Color(theme.Colors[0]).Sequence(true) + "m"
			for _, row := range strings.Split(m.View(), "\n") {
				if !strings.HasPrefix(row, bg) || ansi.StringWidth(row) != width {
					t.Fatalf("unpainted frame in %s", theme.ID)
				}
			}
		}
	}
	if SetTheme("not-a-theme") == nil {
		t.Fatal("accepted unknown theme")
	}
}

func TestShapedHindiLayoutSelectionAndLinks(t *testing.T) {
	terminaltext.Enable(true)
	defer terminaltext.Enable(false)
	m := fixture(t)
	m.width = 140
	m.height = 35
	m.imageContent = ""
	m.imageProtocol = ""
	source := "कृपया अपना अनुभव साझा करें हमारी सेवाओं को बेहतर बनाने में हमारी सहायता करें।"
	m.letter.HTML = "<p>" + source + `</p><p>कृपया <a href="https://example.com/">Helpful link</a></p>`
	for _, width := range []int{70, 100, 140} {
		m.width = width
		m.updateBody()
		frame := m.viewContent()
		foundLink := false
		for y, row := range strings.Split(frame, "\n") {
			// All reserved widths remain within the panel after the normal layout pass.
			if terminaltext.Width(row) > width {
				t.Fatalf("Hindi exceeds %d columns", width)
			}
			x := 0
			for rest := row; len(rest) > 0; {
				seq, w, n, plain := terminaltext.Decode(rest)
				if n == 0 {
					break
				}
				if plain == "H" {
					if got := m.html.styledDestinations.target(linkAt(frame, screenPoint{x, y})); got == "https://example.com/" {
						foundLink = true
						selection := readerSelection{start: screenPoint{x, y}, end: screenPoint{x + 11, y}, left: x, right: x + 12, rows: strings.Split(frame, "\n")}
						if got := selection.text(); got != "Helpful link" {
							t.Fatalf("selection after Hindi: %q", got)
						}
					}
				}
				_ = seq
				x += w
				rest = rest[n:]
			}
		}
		body := terminaltext.Plain(m.html.styledContent)
		if !foundLink {
			t.Fatal("link after shaped Hindi not found")
		}
		if strings.Contains(body, "\u00a0") || !strings.Contains(strings.ReplaceAll(body, "\n", " "), "कृपया अपना अनुभव") {
			t.Fatal("display padding leaked into copied Hindi")
		}
	}
}

func TestPartialHindiSelectionKeepsHighlightWidth(t *testing.T) {
	terminaltext.Enable(true)
	defer terminaltext.Enable(false)
	row := "prefix " + terminaltext.Prepare("कृपया अपना") + " suffix"
	m := Model{selection: readerSelection{active: true, dragged: true, start: screenPoint{8, 0}, end: screenPoint{9, 0}, left: 7, right: 30, rows: []string{row}}}
	if got := m.selection.text(); got != "कृपया" {
		t.Fatalf("partial word copies %q", got)
	}
	highlight := m.selectionView(row)
	if terminaltext.Plain(highlight) != terminaltext.Plain(row) || terminaltext.Width(highlight) != terminaltext.Width(row) {
		t.Fatal("partial selection duplicated a shaped group")
	}
}

func TestFooterRetainsContextAndWholeShortcuts(t *testing.T) {
	m := fixture(t)
	for _, width := range []int{60, 70, 100, 140, 200} {
		m.width = width
		for _, mode := range []string{"inbox", "reader", "thread", "files", "search", "trash", "sync"} {
			m.focus = paneList
			if mode == "reader" {
				m.focus = paneReader
			}
			m.thread.open = mode == "thread"
			m.attachments.open = mode == "files"
			m.searching = mode == "search"
			m.syncing = mode == "sync"
			m.confirm = confirmNone
			if mode == "trash" {
				m.confirm = confirmTrash
			}
			footer := ansi.Strip(m.footerView())
			for _, row := range strings.Split(footer, "\n") {
				if ansi.StringWidth(row) > width {
					t.Fatalf("%s footer overflow at %d: %s", mode, width, row)
				}
			}
			if mode != "search" && mode != "trash" && mode != "files" && (!strings.Contains(footer, "^K commands") || strings.Contains(footer, "… commands")) {
				t.Fatal("lost complete settings shortcuts")
			}
			if width >= 80 && mode != "search" && mode != "trash" && mode != "files" && !strings.Contains(footer, ", settings") {
				t.Fatal("lost settings shortcut")
			}
			if mode == "trash" && (!strings.Contains(footer, "y/Enter move") || !strings.Contains(footer, "Esc cancel")) {
				t.Fatal("confirmation actions missing")
			}
			if mode == "sync" && (!strings.Contains(footer, "↻") || strings.Contains(footer, "━━━")) {
				t.Fatalf("refresh state is not quiet: %s", footer)
			}
			if mode == "inbox" && !strings.Contains(footer, "R refresh") {
				t.Fatalf("manual refresh is not discoverable at width %d: %s", width, footer)
			}
		}
	}
}

func TestHindiLongWordWrapping(t *testing.T) {
	terminaltext.Enable(true)
	defer terminaltext.Enable(false)
	source := strings.Repeat("अंतरराष्ट्रीय", 5)
	for _, width := range []int{10, 17, 25} {
		text := wrap(source, width)
		if strings.ReplaceAll(terminaltext.Plain(text), "\n", "") != source {
			t.Fatalf("wrapping changed text at %d", width)
		}
		for _, row := range strings.Split(text, "\n") {
			if terminaltext.Width(row) > width {
				t.Fatalf("shaped wrap exceeds %d", width)
			}
		}
	}
}
