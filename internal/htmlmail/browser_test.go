package htmlmail

import (
	"bytes"
	"context"
	"encoding/base64"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"os/exec"
	"testing"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/target"
	"github.com/chromedp/chromedp"
	"poste/internal/mailbox"
)

func requireChromium(t *testing.T) {
	t.Helper()
	if _, err := exec.LookPath("chromium"); err != nil {
		t.Skip("Chromium unavailable")
	}
}

var previewColors = Colors{"#242738", "#eeeeee"}

// sixty columns of cells twice as tall as wide: a picture 600 pixels wide in
// which twenty pixels of height are one row.
var sixty = Cells{Columns: 60, Aspect: 2}

// ruler is a mail holding one image, ten pixels wide and height pixels high,
// whose every row says in its colour how far down the image it is.
func ruler(height int) mailbox.Letter {
	strip := image.NewNRGBA(image.Rect(0, 0, 10, height))
	for y := range height {
		for x := range 10 {
			strip.SetNRGBA(x, y, rowColor(y))
		}
	}
	var encoded bytes.Buffer
	_ = png.Encode(&encoded, strip)
	return mailbox.Letter{HTML: `<body><img src="data:image/png;base64,` + base64.StdEncoding.EncodeToString(encoded.Bytes()) + `"></body>`}
}

func rowColor(y int) color.NRGBA { return color.NRGBA{uint8(y % 251), uint8(y / 251), 200, 255} }

// Kitty places an image through Unicode placeholders in a box of at most 297
// rows of cells, and kitten prints nothing for a taller one: a long mail used
// to show as an empty pane. Its picture comes in tiles. They must follow one
// another without a line of it lost or shown twice, and each must be as high
// as its rows of cells are, whatever the shape of a cell: Kitty fits a
// picture to its box, and a box of another shape shows bands between tiles.
func TestLongDocumentComesAsTilesOfWholeRows(t *testing.T) {
	requireChromium(t)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	r := &Renderer{}
	defer r.Close()
	// A cell of 9 by 20 pixels in an ordinary pane, and one of 10 by 23 in a
	// pane wider than the page is laid out.
	for _, cells := range []Cells{{Columns: 60, Aspect: 20.0 / 9}, {Columns: 150, Aspect: 2.3}} {
		snap, err := r.Render(ctx, ruler(7000), cells, false, previewColors)
		if err != nil {
			t.Fatal(err)
		}
		// Ten pixels to a column, in a page at least 300 and at most 1200 wide.
		wantWidth := max(300, min(1200, cells.Columns*10))
		wantColumns := min(cells.Columns, wantWidth/10)
		if snap.Width != wantWidth || snap.Columns != wantColumns || len(snap.Tiles) < 2 || snap.Truncated {
			t.Fatalf("%+v: %d px wide over %d columns in %d tiles, truncated=%v", cells, snap.Width, snap.Columns, len(snap.Tiles), snap.Truncated)
		}
		row := float64(snap.Width) / float64(snap.Columns) * cells.Aspect
		var lines []color.NRGBA
		for i, tile := range snap.Tiles {
			picture, err := png.Decode(bytes.NewReader(tile.PNG))
			if err != nil {
				t.Fatal(err)
			}
			if tile.Rows < 1 || tile.Rows > 296 || (i < len(snap.Tiles)-1 && tile.Rows != tileRows) {
				t.Fatalf("%+v: tile %d covers %d rows", cells, i, tile.Rows)
			}
			// Within a pixel, which is a thousandth of a row's height over a tile.
			if high := float64(picture.Bounds().Dy()); picture.Bounds().Dx() != snap.Width || math.Abs(high-float64(tile.Rows)*row) > 1 {
				t.Fatalf("%+v: tile %d is %v for %d rows of %.2f px", cells, i, picture.Bounds(), tile.Rows, row)
			}
			for y := range picture.Bounds().Dy() {
				lines = append(lines, color.NRGBAModel.Convert(picture.At(20, y)).(color.NRGBA))
			}
		}
		if len(lines) != snap.Height {
			t.Fatalf("%+v: tiles hold %d lines of a picture %d high", cells, len(lines), snap.Height)
		}
		// The image starts where the picture first shows its first line.
		top := -1
		for y, line := range lines {
			if line == rowColor(0) {
				top = y
				break
			}
		}
		if top < 0 {
			t.Fatalf("%+v: the image is not in the picture", cells)
		}
		for y := range 7000 {
			if got := lines[top+y]; got != rowColor(y) {
				t.Fatalf("%+v: line %d of the image shows %v, want %v: the tiles do not join", cells, y, got, rowColor(y))
			}
		}
		// The last row of cells is filled out with the page, not left short.
		if last := lines[len(lines)-1]; last != (color.NRGBA{0x24, 0x27, 0x38, 255}) {
			t.Fatalf("%+v: the picture ends in %v, not in the page's background", cells, last)
		}
	}
}

// A picture is laid on whole rows of the terminal's cells: ten pixels to a
// column, unless the pane is narrower than the page can be, and never
// enlarged to fill a pane wider than it.
func TestPictureMeetsTheCellsOfTheTerminal(t *testing.T) {
	for _, c := range []struct {
		cells   Cells
		width   int
		height  float64
		columns int
		row     float64
		rows    int
	}{
		{Cells{60, 2}, 600, 9032, 60, 20, 452},
		{Cells{60, 2}, 600, 9040, 60, 20, 452},
		{Cells{60, 20.0 / 9}, 600, 9032, 60, 200.0 / 9, 407},
		{Cells{150, 2.3}, 1200, 9032, 120, 23, 393},
		{Cells{20, 1.9}, 300, 9032, 20, 28.5, 317},
		{Cells{90, 2}, 1600, 400, 90, 1600.0 / 90 * 2, 12},
		{Cells{29, 2}, 600, 12000, 29, 600.0 / 29 * 2, 290},
		{Cells{90, 3.6}, 900, 12000, 90, 36, 334},
		{Cells{10, 4}, 1600, 9375, 10, 640, 15},
		{Cells{90, 0}, 900, 30, 90, 20, 2},
		{Cells{90, 0.01}, 900, 30, 90, 20, 2},
		{Cells{90, 40}, 900, 30, 90, 20, 2},
		{Cells{90, math.NaN()}, 900, 30, 90, 20, 2},
		{Cells{90, 2}, 900, 0, 90, 20, 1},
	} {
		got := c.cells.grid(c.width, c.height)
		if got.columns != c.columns || math.Abs(got.row-c.row) > 1e-9 || got.rows != c.rows {
			t.Fatalf("%+v at %d by %v px: %d columns, rows of %v px, %d rows; want %d, %v, %d", c.cells, c.width, c.height, got.columns, got.row, got.rows, c.columns, c.row, c.rows)
		}
		// Tiles are cut where rows begin: each edge follows the one before,
		// and the last is at or past the end of the document.
		for row := 1; row <= got.rows; row++ {
			if got.edge(row) <= got.edge(row-1) {
				t.Fatalf("%+v: row %d begins at %d, the one before at %d", c.cells, row, got.edge(row), got.edge(row-1))
			}
		}
		if float64(got.edge(got.rows)) < c.height-0.5 {
			t.Fatalf("%+v: %d rows end at %d px of %v", c.cells, got.rows, got.edge(got.rows), c.height)
		}
		// Kitty shows nothing of an image over 297 rows of cells or 10000
		// pixels high, and does not say so: a page wider than its pane has
		// rows tall enough for 290 of them to be more pixels than that.
		tiles := 0
		for first := 0; first < got.rows; first += got.tile {
			rows := min(got.tile, got.rows-first)
			if high := got.edge(first+rows) - got.edge(first); rows < 1 || rows > 296 || high < 1 || high > 10000 {
				t.Fatalf("%+v at %d px: a tile of %d rows and %d px", c.cells, c.width, rows, high)
			}
			tiles++
		}
		// Images are numbered within the two dozen that are cleared together.
		if tiles > 24 {
			t.Fatalf("%+v at %d px: %d tiles", c.cells, c.width, tiles)
		}
	}
}

func openPages(t *testing.T, r *Renderer) (pages, contexts int) {
	t.Helper()
	r.mu.Lock()
	browser := r.browser
	r.mu.Unlock()
	if browser == nil {
		return 0, 0
	}
	executor := cdp.WithExecutor(browser, chromedp.FromContext(browser).Browser)
	targets, err := target.GetTargets().Do(executor)
	if err != nil {
		t.Fatal(err)
	}
	for _, info := range targets {
		if info.Type == "page" {
			pages++
		}
	}
	ids, _, err := target.GetBrowserContexts().Do(executor)
	if err != nil {
		t.Fatal(err)
	}
	return pages, len(ids)
}

func running(r *Renderer) context.Context {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.browser
}

// Starting Chromium took 0.3 to 0.8 s of every preview. One browser serves the
// previews that follow one another, each in a private context that is gone
// when its preview is done; the browser itself goes when nothing has needed
// it for a while, taking what it kept on disk with it, and comes back for the
// next preview.
func TestPreviewsShareOneBrowserAndLeaveNothingBehind(t *testing.T) {
	requireChromium(t)
	// The name of a test makes a path too long for the browser's sockets.
	temporary, err := os.MkdirTemp("", "previews")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(temporary) })
	t.Setenv("TMPDIR", temporary)
	left := func() []string {
		var names []string
		entries, _ := os.ReadDir(temporary)
		for _, entry := range entries {
			names = append(names, entry.Name())
		}
		return names
	}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	r := &Renderer{idleAfter: 300 * time.Millisecond}
	defer r.Close()
	for n := range 3 {
		if _, err := r.Render(ctx, mailbox.Letter{HTML: fmt.Sprintf("<p>Message %d</p>", n)}, sixty, false, previewColors); err != nil {
			t.Fatal(err)
		}
	}
	if r.started != 1 {
		t.Fatalf("three previews started %d browsers", r.started)
	}
	if pages, contexts := openPages(t, r); pages > 1 || contexts != 0 {
		t.Fatalf("three previews left %d pages and %d private contexts open", pages, contexts)
	}
	// Left alone, the browser stops.
	for deadline := time.Now().Add(10 * time.Second); running(r) != nil; time.Sleep(20 * time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("an idle browser kept running")
		}
	}
	if names := left(); len(names) != 0 {
		t.Fatalf("a stopped browser left %q in the temporary directory", names)
	}
	if _, err := r.Render(ctx, mailbox.Letter{HTML: "<p>After a pause</p>"}, sixty, false, previewColors); err != nil || r.started != 2 {
		t.Fatalf("preview after the browser stopped: %v, %d browsers started", err, r.started)
	}
	if len(left()) == 0 {
		t.Fatal("the browser keeps its profile somewhere this test does not look")
	}
	r.Close()
	if names := left(); len(names) != 0 || running(r) != nil {
		t.Fatalf("closing left a browser or %q in the temporary directory", names)
	}
	// Poste is quitting when it closes the browser: none may start after it.
	if _, err := r.Render(ctx, mailbox.Letter{HTML: "<p>Too late</p>"}, sixty, false, previewColors); err == nil || r.started != 2 || len(left()) != 0 {
		t.Fatalf("a preview after closing: %v, %d browsers started, %q left", err, r.started, left())
	}
}

// Quitting while a preview is being drawn ends that preview. It must not
// come back for a second try in a browser of its own.
func TestClosingDuringAPreviewStartsNoOtherBrowser(t *testing.T) {
	requireChromium(t)
	temporary, err := os.MkdirTemp("", "previews")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(temporary) })
	t.Setenv("TMPDIR", temporary)
	r := &Renderer{}
	defer r.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	failed := make(chan error, 1)
	go func() {
		_, err := r.Render(ctx, ruler(9000), sixty, false, previewColors)
		failed <- err
	}()
	// The preview holds the browser from the moment one is running.
	for {
		r.mu.Lock()
		drawing := r.previews > 0
		r.mu.Unlock()
		if drawing {
			break
		}
		if ctx.Err() != nil {
			t.Fatal("the preview never started")
		}
		time.Sleep(time.Millisecond)
	}
	r.Close()
	if err := <-failed; err == nil {
		t.Skip("the preview finished before the browser was closed")
	}
	r.mu.Lock()
	started, browser := r.started, r.browser
	r.mu.Unlock()
	entries, _ := os.ReadDir(temporary)
	if started != 1 || browser != nil || len(entries) != 0 {
		t.Fatalf("closing during a preview: %d browsers started, one running: %v, %d entries left in the temporary directory", started, browser != nil, len(entries))
	}
}

// A preview nobody waits for any more must stop, and must not take the
// browser with it. This one is given up while its browser is still starting.
func TestAbandonedPreviewLeavesTheBrowserUsable(t *testing.T) {
	requireChromium(t)
	r := &Renderer{}
	defer r.Close()
	abandoned, abandon := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer abandon()
	if _, err := r.Render(abandoned, mailbox.Letter{HTML: "<p>Never seen</p>"}, sixty, false, previewColors); err == nil {
		t.Fatal("an abandoned preview was rendered")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if _, err := r.Render(ctx, mailbox.Letter{HTML: "<p>Wanted</p>"}, sixty, false, previewColors); err != nil {
		t.Fatal(err)
	}
	if r.started != 1 {
		t.Fatalf("an abandoned preview cost a browser: %d started", r.started)
	}
	if pages, contexts := openPages(t, r); pages > 1 || contexts != 0 {
		t.Fatalf("%d pages and %d private contexts left open", pages, contexts)
	}
}

// A browser kept between previews can die between them.
func TestBrowserThatDiedIsReplaced(t *testing.T) {
	requireChromium(t)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	r := &Renderer{}
	defer r.Close()
	if _, err := r.Render(ctx, mailbox.Letter{HTML: "<p>Before</p>"}, sixty, false, previewColors); err != nil {
		t.Fatal(err)
	}
	browser := running(r)
	if err := chromedp.FromContext(browser).Browser.Process().Kill(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-browser.Done():
	case <-ctx.Done():
		t.Fatal("the killed browser was never noticed")
	}
	if _, err := r.Render(ctx, mailbox.Letter{HTML: "<p>After</p>"}, sixty, false, previewColors); err != nil || r.started != 2 {
		t.Fatalf("preview after the browser died: %v, %d browsers started", err, r.started)
	}
}
