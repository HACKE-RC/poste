package ui

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/atotto/clipboard"
	"github.com/charmbracelet/x/ansi"
)

func actionFixture(t *testing.T) (Model, string) {
	t.Helper()
	unsupported := clipboard.Unsupported
	clipboard.Unsupported = false
	t.Cleanup(func() { clipboard.Unsupported = unsupported })
	dir := t.TempDir()
	t.Setenv("POSTE_TEST_ACTION_DIR", dir)
	t.Setenv("PATH", dir+string(os.PathListSeparator)+os.Getenv("PATH"))
	for _, name := range []string{"wl-copy", "xclip", "xsel", "clip.exe", "pbcopy"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\ncat > \"$POSTE_TEST_ACTION_DIR/clipboard\"\n"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"xdg-open", "open"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\nprintf '%s\\n' \"$@\" > \"$POSTE_TEST_ACTION_DIR/opened\"\n"), 0700); err != nil {
			t.Fatal(err)
		}
	}
	m := fixture(t)
	m.width, m.height = 140, 35
	m.imageContent, m.imageProtocol = "", ""
	m.letter.HTML = `<p>कृपया <a href="https://example.com/?v=$(printf+oops)&amp;x=1"><strong>Helpful link</strong></a></p>`
	m.updateBody()
	return m, dir
}

func textPoint(t *testing.T, m Model, text string) screenPoint {
	t.Helper()
	for y, line := range strings.Split(m.viewContent(), "\n") {
		plain := ansi.Strip(line)
		if pos := strings.Index(plain, text); pos >= 0 {
			return screenPoint{ansi.StringWidthWc(plain[:pos]), y}
		}
	}
	t.Fatalf("text %q not visible", text)
	return screenPoint{}
}

func mouseAt(m Model, p screenPoint, action mouseAction) (Model, tea.Cmd) {
	next, cmd := m.Update(mouseMsg{X: p.x, Y: p.y, Action: action, Button: tea.MouseLeft})
	return next.(Model), cmd
}

func runReadingAction(t *testing.T, cmd tea.Cmd) {
	t.Helper()
	if cmd == nil {
		t.Fatal("no action dispatched")
	}
	r, ok := cmd().(readingActionResult)
	if !ok || r.err != nil {
		t.Fatalf("action failed: %v", r.err)
	}
}

func TestCutCellsKeepsMarksWithTheirVisibleCharacter(t *testing.T) {
	text := "\x1b[1ma\u0301X\u0323Y\x1b[0m"
	var joined strings.Builder
	for i, want := range []string{"a\u0301", "X\u0323", "Y"} {
		part := cutCells(text, i, i+1)
		if got := ansi.Strip(part); got != want {
			t.Fatalf("slice %d = %q, want %q", i, got, want)
		}
		if !strings.HasPrefix(part, "\x1b[1m") || !strings.HasSuffix(part, "\x1b[0m") {
			t.Fatalf("slice %d lost formatting controls: %q", i, part)
		}
		joined.WriteString(ansi.Strip(part))
	}
	if got := joined.String(); got != ansi.Strip(text) {
		t.Fatalf("adjacent slices changed source: %q", got)
	}
	if got := ansi.Strip(cutCells("\u0301aX", 0, 1)); got != "\u0301a" {
		t.Fatalf("leading mark lost: %q", got)
	}
	if got := ansi.Strip(cutCells("\u0301aX", 1, 2)); got != "X" {
		t.Fatalf("leading mark leaked into later slice: %q", got)
	}
}

func TestReaderDragCopiesWithoutOpeningLink(t *testing.T) {
	m, dir := actionFixture(t)
	start := textPoint(t, m, "Helpful link")
	end := screenPoint{start.x + len("Helpful link") - 1, start.y}
	m, cmd := mouseAt(m, start, mousePress)
	if cmd != nil {
		t.Fatal("press must wait for release")
	}
	m, _ = mouseAt(m, end, mouseMotion)
	if !m.selection.dragged || m.selectionView(m.viewContent()) == m.viewContent() {
		t.Fatal("selection has no visible highlight")
	}
	m, cmd = mouseAt(m, end, mouseRelease)
	runReadingAction(t, cmd)
	got, err := os.ReadFile(filepath.Join(dir, "clipboard"))
	if err != nil || string(got) != "Helpful link" {
		t.Fatalf("copied %q, error %v", got, err)
	}
	if _, err := os.Stat(filepath.Join(dir, "opened")); !os.IsNotExist(err) {
		t.Fatal("drag opened a link")
	}
	if m.selection.active {
		t.Fatal("selection still active after release")
	}
}

func TestReaderClickOpensFullLinkAfterHindiAndScroll(t *testing.T) {
	for _, width := range []int{80, 140} {
		t.Run(strconv.Itoa(width), func(t *testing.T) {
			m, dir := actionFixture(t)
			m.width = width
			m.letter.HTML = strings.Repeat("<p>Earlier paragraph</p>", 10) + m.letter.HTML
			m.updateBody()
			m.viewport.GotoBottom()
			p := textPoint(t, m, "Helpful link")
			m, cmd := mouseAt(m, p, mousePress)
			if cmd != nil {
				t.Fatal("link opened before release")
			}
			_, cmd = mouseAt(m, p, mouseRelease)
			runReadingAction(t, cmd)
			got, err := os.ReadFile(filepath.Join(dir, "opened"))
			if err != nil || string(got) != "https://example.com/?v=$(printf+oops)&x=1\n" {
				t.Fatalf("wrong destination or shell interpretation: %q, %v", got, err)
			}
		})
	}
}

func TestReverseMultilineSelectionKeepsHindiAndExcludesOtherPane(t *testing.T) {
	s := readerSelection{start: screenPoint{14, 1}, end: screenPoint{6, 0}, left: 6, right: 25,
		rows: []string{"Inbox कृपया hello", "Other next line"}}
	if got := s.text(); got != "कृपया hello\nnext line" {
		t.Fatalf("copied %q", got)
	}
}

func TestCopyMessageAndRejectedLink(t *testing.T) {
	m, dir := actionFixture(t)
	_, cmd := key(m, "y")
	runReadingAction(t, cmd)
	got, err := os.ReadFile(filepath.Join(dir, "clipboard"))
	if err != nil || !strings.Contains(string(got), "कृपया Helpful link") || strings.Contains(string(got), "\x1b") {
		t.Fatalf("copy message failed: %v", err)
	}
	for _, href := range []string{"file:///etc/passwd", "javascript:alert(1)", "--help"} {
		if r := openLink(href)().(readingActionResult); r.err == nil {
			t.Fatalf("accepted unsafe destination %q", href)
		}
	}
	if _, err := os.Stat(filepath.Join(dir, "opened")); !os.IsNotExist(err) {
		t.Fatal("invalid link launched opener")
	}
}

func TestWrappedHyperlinkHitTesting(t *testing.T) {
	text := terminalLink("https://example.com/full", "first\nsecond") + " plain"
	if got := linkAt(text, screenPoint{3, 1}); got != "https://example.com/full" {
		t.Fatalf("wrapped link lost destination: %q", got)
	}
	if got := linkAt(text, screenPoint{9, 1}); got != "" {
		t.Fatalf("link leaked beyond label: %q", got)
	}
}

func TestPlainURLWrappingPreservesDestination(t *testing.T) {
	href := "https://example.com/a/long/path?one=two&three=four"
	text := renderReply("Read ("+href+").", 20, false)
	if !strings.Contains(text, "\n") {
		t.Fatal("expected wrapped URL")
	}
	for y, row := range strings.Split(text, "\n") {
		if strings.Contains(ansi.Strip(row), "long") {
			p := screenPoint{strings.Index(ansi.Strip(row), "long"), y}
			if got := linkAt(text, p); got != href {
				t.Fatalf("wrapped plain-text destination: %q", got)
			}
			return
		}
	}
	t.Fatal("URL was lost")
}

func TestAttachmentPreviewDragAndResizeCancellation(t *testing.T) {
	m, dir := actionFixture(t)
	m, cmd := key(m, "A")
	if cmd == nil {
		t.Fatal("attachment setup failed")
	}
	m.attachments.reading = false
	m.attachments.viewport.SetContent("Copy this preview")
	p := textPoint(t, m, "Copy this preview")
	m, _ = mouseAt(m, p, mousePress)
	end := screenPoint{p.x + len("Copy this preview") - 1, p.y}
	m, _ = mouseAt(m, end, mouseMotion)
	_, cmd = mouseAt(m, end, mouseRelease)
	runReadingAction(t, cmd)
	got, err := os.ReadFile(filepath.Join(dir, "clipboard"))
	if err != nil || string(got) != "Copy this preview" {
		t.Fatalf("attachment selection: %q, %v", got, err)
	}
	next, _ := m.Update(tea.WindowSizeMsg{Width: 80, Height: 30})
	if next.(Model).selection.active {
		t.Fatal("resizing retained stale selection coordinates")
	}
}

func TestReaderSelectionAllowsBottomRows(t *testing.T) {
	m, dir := actionFixture(t)
	var body strings.Builder
	for i := 1; i <= 40; i++ {
		body.WriteString("Line ")
		body.WriteString(strconv.Itoa(i))
		body.WriteString(" unique text\n")
	}
	m.letter.HTML = ""
	m.letter.Attachments = nil
	m.letter.Body = strings.TrimSuffix(body.String(), "\n")
	m.updateBody()
	m.viewport.GotoBottom()

	// Both m.height-2 (last content row) and m.height-3 were previously blocked by m.height-4.
	bottomY := mailTopPadding + m.contentHeight() - 1
	rows := strings.Split(m.viewContent(), "\n")
	if bottomY >= len(rows) {
		t.Fatalf("bottomY %d out of range %d", bottomY, len(rows))
	}
	if !strings.Contains(ansi.Strip(rows[bottomY]), "unique") {
		bottomY--
	}
	if bottomY <= m.height-4 {
		t.Fatalf("expected selectable row below old m.height-4=%d clamp, got %d", m.height-4, bottomY)
	}
	plain := ansi.Strip(rows[bottomY])
	pos := strings.Index(plain, "unique")
	if pos < 0 {
		t.Fatalf("bottom row %d did not contain expected body text: %q", bottomY, plain)
	}
	col := ansi.StringWidthWc(plain[:pos])
	start := screenPoint{col, bottomY}
	end := screenPoint{col + len("unique") - 1, bottomY}
	m, _ = mouseAt(m, start, mousePress)
	m, _ = mouseAt(m, end, mouseMotion)
	_, cmd := mouseAt(m, end, mouseRelease)
	runReadingAction(t, cmd)
	got, err := os.ReadFile(filepath.Join(dir, "clipboard"))
	if err != nil || string(got) != "unique" {
		t.Fatalf("bottom row selection copied %q, err %v", got, err)
	}
}

func TestStyledSelectionSkipsEmptyMarginsAndBlankLines(t *testing.T) {
	rows := []string{
		"   Hello world                    ",
		"                                  ",
		"         Centered line            ",
	}
	m := Model{selection: readerSelection{
		active:  true,
		dragged: true,
		start:   screenPoint{3, 0},
		end:     screenPoint{25, 2},
		left:    3,
		right:   34,
		rows:    rows,
	}}
	out := strings.Split(m.selectionView(strings.Join(rows, "\n")), "\n")
	// Blank spacer row 1 must not receive any ANSI highlight styling.
	if out[1] != rows[1] {
		t.Fatalf("blank spacer line was highlighted: %q", out[1])
	}
	// Row 0 must preserve its trailing unhighlighted spaces.
	if !strings.HasSuffix(out[0], strings.Repeat(" ", 20)) {
		t.Fatalf("trailing empty margin on row 0 was highlighted: %q", out[0])
	}
	// Row 2 must preserve its leading unhighlighted spaces before "Centered".
	if !strings.HasPrefix(out[2], strings.Repeat(" ", 9)) {
		t.Fatalf("leading empty margin on row 2 was highlighted: %q", out[2])
	}
}

func TestStyledDoubleAndTripleClickSelectWordAndLine(t *testing.T) {
	m, dir := actionFixture(t)
	m.letter.HTML = ""
	m.letter.Body = "Alpha beta gamma delta"
	m.updateBody()
	p := textPoint(t, m, "beta")
	// Single click + release (not a link, no copy)
	m, _ = mouseAt(m, p, mousePress)
	m, _ = mouseAt(m, p, mouseRelease)
	// Double click -> selects and copies "beta"
	m, _ = mouseAt(m, p, mousePress)
	if !m.selection.active || !m.selection.dragged || m.selection.text() != "beta" {
		t.Fatalf("double-click selected %q", m.selection.text())
	}
	m, cmd := mouseAt(m, p, mouseRelease)
	runReadingAction(t, cmd)
	got, err := os.ReadFile(filepath.Join(dir, "clipboard"))
	if err != nil || string(got) != "beta" {
		t.Fatalf("double-click copied %q, err %v", got, err)
	}
	// Triple click -> selects and copies full line
	m, _ = mouseAt(m, p, mousePress)
	if !m.selection.active || !m.selection.dragged || m.selection.text() != "Alpha beta gamma delta" {
		t.Fatalf("triple-click selected %q", m.selection.text())
	}
	_, cmd = mouseAt(m, p, mouseRelease)
	runReadingAction(t, cmd)
	got, err = os.ReadFile(filepath.Join(dir, "clipboard"))
	if err != nil || string(got) != "Alpha beta gamma delta" {
		t.Fatalf("triple-click copied %q, err %v", got, err)
	}
}

func TestURLOpenerCommand(t *testing.T) {
	if got := urlOpenerCommand("darwin"); got != "open" {
		t.Fatalf("darwin opener = %q, want %q", got, "open")
	}
	if got := urlOpenerCommand("linux"); got != "xdg-open" {
		t.Fatalf("linux opener = %q, want %q", got, "xdg-open")
	}
}
