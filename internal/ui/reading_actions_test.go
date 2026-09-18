package ui

import (
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/atotto/clipboard"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
	"github.com/muesli/termenv"
)

func actionFixture(t *testing.T) (Model, string) {
	t.Helper()
	previous := lipgloss.ColorProfile()
	lipgloss.SetColorProfile(termenv.TrueColor)
	t.Cleanup(func() { lipgloss.SetColorProfile(previous) })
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
	if err := os.WriteFile(filepath.Join(dir, "xdg-open"), []byte("#!/bin/sh\nprintf '%s\\n' \"$@\" > \"$POSTE_TEST_ACTION_DIR/opened\"\n"), 0700); err != nil {
		t.Fatal(err)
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

func mouseAt(m Model, p screenPoint, action tea.MouseAction) (Model, tea.Cmd) {
	next, cmd := m.Update(tea.MouseMsg{X: p.x, Y: p.y, Action: action, Button: tea.MouseButtonLeft})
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
	m, cmd := mouseAt(m, start, tea.MouseActionPress)
	if cmd != nil {
		t.Fatal("press must wait for release")
	}
	m, _ = mouseAt(m, end, tea.MouseActionMotion)
	if !m.selection.dragged || m.selectionView(m.viewContent()) == m.viewContent() {
		t.Fatal("selection has no visible highlight")
	}
	m, cmd = mouseAt(m, end, tea.MouseActionRelease)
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
			m, cmd := mouseAt(m, p, tea.MouseActionPress)
			if cmd != nil {
				t.Fatal("link opened before release")
			}
			_, cmd = mouseAt(m, p, tea.MouseActionRelease)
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
	m, _ = mouseAt(m, p, tea.MouseActionPress)
	end := screenPoint{p.x + len("Copy this preview") - 1, p.y}
	m, _ = mouseAt(m, end, tea.MouseActionMotion)
	_, cmd = mouseAt(m, end, tea.MouseActionRelease)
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
