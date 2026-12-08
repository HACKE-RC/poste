package htmlmail

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/dom"
	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/cdproto/target"
	"github.com/chromedp/chromedp"
	"github.com/hacke-rc/poste/internal/mailbox"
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
// whose every row says in its colour how far down the image it is. It states
// its size, so it is not shrunk as an unsized image would be.
func ruler(height int) mailbox.Letter {
	strip := image.NewNRGBA(image.Rect(0, 0, 10, height))
	for y := range height {
		for x := range 10 {
			strip.SetNRGBA(x, y, rowColor(y))
		}
	}
	var encoded bytes.Buffer
	_ = png.Encode(&encoded, strip)
	return mailbox.Letter{HTML: fmt.Sprintf(`<body><img width="10" height="%d" style="image-rendering:pixelated" src="data:image/png;base64,%s"></body>`, height, base64.StdEncoding.EncodeToString(encoded.Bytes()))}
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
	// A cell of 9 by 20 pixels in an ordinary pane, one of 10 by 23 in a
	// pane wider than the page is laid out, and one of a screen that draws
	// each pixel of the page with two of its own.
	for _, cells := range []Cells{{Columns: 60, Aspect: 20.0 / 9}, {Columns: 150, Aspect: 2.3}, {Columns: 60, Aspect: 2, Scale: 2}} {
		snap, err := r.Render(ctx, ruler(7000), cells, false, previewColors)
		if err != nil {
			t.Fatal(err)
		}
		// Ten pixels to a column, in a page at least 300 and at most 1200 wide.
		wantWidth := max(300, min(1200, cells.Columns*10))
		wantColumns := min(cells.Columns, wantWidth/10)
		scale := cells.scale()
		if snap.Width != wantWidth*scale || snap.Columns != wantColumns || len(snap.Tiles) < 2 || snap.Truncated {
			t.Fatalf("%+v: %d px wide over %d columns in %d tiles, truncated=%v", cells, snap.Width, snap.Columns, len(snap.Tiles), snap.Truncated)
		}
		row := float64(snap.Width) / float64(snap.Columns) * cells.Aspect
		var lines []color.NRGBA
		for i, tile := range snap.Tiles {
			picture, err := png.Decode(bytes.NewReader(tile.PNG))
			if err != nil {
				t.Fatal(err)
			}
			if tile.Rows < 1 || tile.Rows > 296 || (i < len(snap.Tiles)-1 && tile.Rows != cells.grid(wantWidth, 0).tile) {
				t.Fatalf("%+v: tile %d covers %d rows", cells, i, tile.Rows)
			}
			// Within a pixel, which is a thousandth of a row's height over a tile.
			if high := float64(picture.Bounds().Dy()); picture.Bounds().Dx() != snap.Width || math.Abs(high-float64(tile.Rows)*row) > 1 {
				t.Fatalf("%+v: tile %d is %v for %d rows of %.2f px", cells, i, picture.Bounds(), tile.Rows, row)
			}
			for y := range picture.Bounds().Dy() {
				lines = append(lines, color.NRGBAModel.Convert(picture.At(20*scale, y)).(color.NRGBA))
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
			if got := lines[top+y*scale]; got != rowColor(y) {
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
		{Cells{60, 2, 1}, 600, 9032, 60, 20, 452},
		{Cells{60, 2, 1}, 600, 9040, 60, 20, 452},
		{Cells{60, 20.0 / 9, 1}, 600, 9032, 60, 200.0 / 9, 407},
		{Cells{150, 2.3, 1}, 1200, 9032, 120, 23, 393},
		{Cells{20, 1.9, 1}, 300, 9032, 20, 28.5, 317},
		{Cells{90, 2, 1}, 1600, 400, 90, 1600.0 / 90 * 2, 12},
		{Cells{29, 2, 1}, 600, 12000, 29, 600.0 / 29 * 2, 290},
		{Cells{90, 3.6, 1}, 900, 12000, 90, 36, 334},
		{Cells{10, 4, 1}, 1600, 9375, 10, 640, 15},
		{Cells{90, 0, 1}, 900, 30, 90, 20, 2},
		{Cells{90, 0.01, 1}, 900, 30, 90, 20, 2},
		{Cells{90, 40, 1}, 900, 30, 90, 20, 2},
		{Cells{90, math.NaN(), 1}, 900, 30, 90, 20, 2},
		{Cells{90, 2, 1}, 900, 0, 90, 20, 1},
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
// when its preview is done. Only an unused blank page may be kept ready. The
// browser itself goes when nothing has needed it for a while, taking what it
// kept on disk with it, and comes back for the next preview.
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
	if pages, contexts := openPages(t, r); pages > 2 || contexts > 1 {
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
	var names []string
	for deadline := time.Now().Add(2 * time.Second); ; time.Sleep(20 * time.Millisecond) {
		entries, _ := os.ReadDir(temporary)
		names = names[:0]
		for _, entry := range entries {
			names = append(names, entry.Name())
		}
		if len(names) == 0 || time.Now().After(deadline) {
			break
		}
	}
	if started != 1 || browser != nil || len(names) != 0 {
		t.Fatalf("closing during a preview: %d browsers started, one running: %v, %q left in the temporary directory", started, browser != nil, names)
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
	if pages, contexts := openPages(t, r); pages > 2 || contexts > 1 {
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

func readySpare(t *testing.T, r *Renderer) *previewPage {
	t.Helper()
	r.mu.Lock()
	spare := r.spare
	r.mu.Unlock()
	if spare == nil {
		t.Fatal("no unused page was prepared")
	}
	select {
	case <-spare.ready:
	case <-time.After(25 * time.Second):
		t.Fatal("preparing an unused page did not finish")
	}
	if spare.err != nil {
		t.Fatal(spare.err)
	}
	return spare.page
}

func TestPreparedPageIsBlankAndConsumedOnlyOnce(t *testing.T) {
	requireChromium(t)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	r := &Renderer{}
	defer r.Close()
	first := mailbox.Letter{HTML: "<p>Only the first preview may contain this.</p>"}
	if _, err := r.Render(ctx, first, sixty, false, previewColors); err != nil {
		t.Fatal(err)
	}
	spare := readySpare(t, r)
	inspect, stop := context.WithTimeout(spare.ctx, 5*time.Second)
	defer stop()
	var document string
	err := chromedp.Run(inspect, chromedp.ActionFunc(func(ctx context.Context) error {
		root, err := dom.GetDocument().Do(ctx)
		if err != nil {
			return err
		}
		document, err = dom.GetOuterHTML().WithNodeID(root.NodeID).Do(ctx)
		return err
	}))
	if err != nil {
		t.Fatal(err)
	}
	if document != "<html><head></head><body></body></html>" {
		t.Fatalf("the prepared page was not blank: %q", document)
	}
	second := mailbox.Letter{HTML: "<p>A different preview.</p>"}
	if _, err := r.Render(ctx, second, sixty, false, previewColors); err != nil {
		t.Fatal(err)
	}
	next := readySpare(t, r)
	if next == spare || next.private == spare.private {
		t.Fatal("a page or private context that held mail was reused")
	}
	browser := running(r)
	ids, _, err := target.GetBrowserContexts().Do(cdp.WithExecutor(browser, chromedp.FromContext(browser).Browser))
	if err != nil {
		t.Fatal(err)
	}
	if len(ids) != 1 || ids[0] != next.private {
		t.Fatalf("used mail contexts survived rendering: %v", ids)
	}
	r.Close()
	if spare.ctx.Err() == nil || next.ctx.Err() == nil {
		t.Fatal("a consumed or unused page survived closing")
	}
	// A cached picture must not restart Chromium, even after Close.
	if _, err := r.Render(ctx, second, sixty, false, previewColors); err != nil {
		t.Fatal(err)
	}
	if running(r) != nil {
		t.Fatal("a cache hit restarted the browser")
	}
}

func TestConcurrentPreviewsCannotShareAPreparedContext(t *testing.T) {
	requireChromium(t)
	r := &Renderer{}
	defer r.Close()
	browser, err := r.acquire()
	if err != nil {
		t.Fatal(err)
	}
	defer r.release()
	r.preparePage(browser)
	spare := readySpare(t, r)
	type result struct {
		page *previewPage
		err  error
	}
	results := make(chan result, 2)
	start := make(chan struct{})
	deadline := time.Now().Add(20 * time.Second)
	for range 2 {
		go func() {
			<-start
			page, err := r.takePage(browser, deadline)
			results <- result{page, err}
		}()
	}
	close(start)
	var pages []*previewPage
	for range 2 {
		got := <-results
		if got.err != nil {
			t.Fatal(got.err)
		}
		defer got.page.close()
		pages = append(pages, got.page)
	}
	if pages[0] == pages[1] || pages[0].private == pages[1].private {
		t.Fatal("concurrent previews shared a page or private context")
	}
	if pages[0] != spare && pages[1] != spare {
		t.Fatal("neither preview consumed the prepared page")
	}
	const origin = "https://preview.invalid/"
	first, stopFirst := context.WithDeadline(pages[0].ctx, deadline)
	defer stopFirst()
	if err := chromedp.Run(first, network.SetCookie("previous-preview", "private").WithURL(origin)); err != nil {
		t.Fatal(err)
	}
	second, stopSecond := context.WithDeadline(pages[1].ctx, deadline)
	defer stopSecond()
	err = chromedp.Run(second, chromedp.ActionFunc(func(ctx context.Context) error {
		cookies, err := network.GetCookies().WithURLs([]string{origin}).Do(ctx)
		if err == nil && len(cookies) != 0 {
			return fmt.Errorf("another preview's cookies reached this page")
		}
		return err
	}))
	if err != nil {
		t.Fatal(err)
	}
}

func TestClosingWhilePreparingDiscardsTheUnusedPage(t *testing.T) {
	requireChromium(t)
	r := &Renderer{}
	defer r.Close()
	browser, err := r.acquire()
	if err != nil {
		t.Fatal(err)
	}
	defer r.release()
	r.preparePage(browser)
	r.mu.Lock()
	spare := r.spare
	r.mu.Unlock()
	r.Close()
	select {
	case <-spare.ready:
	default:
		t.Fatal("page preparation outlived Close")
	}
	if spare.page != nil && spare.page.ctx.Err() == nil {
		t.Fatal("an unused page survived Close")
	}
	r.preparePage(browser)
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.spare != nil || r.browser != nil {
		t.Fatal("preparation restarted after Close")
	}
}

func TestCancellingOneConcurrentRenderLeavesTheOtherIsolated(t *testing.T) {
	requireChromium(t)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	r := &Renderer{}
	defer r.Close()
	if _, err := r.Render(ctx, mailbox.Letter{HTML: "<p>Warmup</p>"}, sixty, false, previewColors); err != nil {
		t.Fatal(err)
	}
	browser := running(r)
	// Hold each target's document-open event before its command response can
	// be delivered. This is deliberately a test-only blocking listener: it
	// issues no CDP commands, and either disposal or the test deadline frees
	// it. Both Render calls can then be kept active without timing sleeps.
	holdDocument := func(tab *previewPage) (<-chan struct{}, context.CancelFunc) {
		gate, release := context.WithCancel(ctx)
		opened := make(chan struct{})
		seen := false
		chromedp.ListenTarget(tab.ctx, func(event any) {
			if _, ok := event.(*page.EventDocumentOpened); !ok || seen {
				return
			}
			seen = true
			close(opened)
			select {
			case <-gate.Done():
			case <-tab.ctx.Done():
			}
		})
		return opened, release
	}
	await := func(ready <-chan struct{}) {
		t.Helper()
		select {
		case <-ready:
		case <-ctx.Done():
			t.Fatal("a concurrent render never opened its document")
		}
	}
	type result struct {
		snap Snapshot
		err  error
	}
	abandoned, abandon := context.WithCancel(ctx)
	defer abandon()
	first := readySpare(t, r)
	firstOpened, releaseFirst := holdDocument(first)
	defer releaseFirst()
	cancelled := make(chan result, 1)
	go func() {
		snap, err := r.Render(abandoned, mailbox.Letter{HTML: "<p>This preview is abandoned.</p>"}, sixty, false, previewColors)
		cancelled <- result{snap, err}
	}()
	await(firstOpened)

	// Prepare the second page while the first is held before layout. Normal
	// preparation happens later, but this lets the test arm both listeners
	// before either page receives mail, without a production testing hook.
	r.preparePage(browser)
	second := readySpare(t, r)
	secondOpened, releaseSecond := holdDocument(second)
	defer releaseSecond()
	wanted := make(chan result, 1)
	const height = 1000
	letter := ruler(height)
	go func() {
		snap, err := r.Render(ctx, letter, sixty, false, previewColors)
		wanted <- result{snap, err}
	}()
	await(secondOpened)
	r.mu.Lock()
	active := r.previews
	r.mu.Unlock()
	if active != 2 {
		t.Fatalf("expected two active Render calls, got %d", active)
	}
	abandon()
	select {
	case got := <-cancelled:
		if !errors.Is(got.err, context.Canceled) || len(got.snap.Tiles) != 0 {
			t.Fatalf("cancelled render returned %d tiles and %v", len(got.snap.Tiles), got.err)
		}
	case <-ctx.Done():
		t.Fatal("the cancelled render did not stop")
	}
	if second.ctx.Err() != nil {
		t.Fatal("cancelling one render stopped the other's page")
	}
	releaseSecond()
	var snap Snapshot
	select {
	case got := <-wanted:
		if got.err != nil {
			t.Fatal(got.err)
		}
		snap = got.snap
	case <-ctx.Done():
		t.Fatal("the surviving render did not finish")
	}
	if snap.Width != 600 || len(snap.Tiles) != 1 || snap.Truncated {
		t.Fatalf("surviving render: width %d, %d tiles, truncated=%v", snap.Width, len(snap.Tiles), snap.Truncated)
	}
	picture, err := png.Decode(bytes.NewReader(snap.Tiles[0].PNG))
	if err != nil {
		t.Fatal(err)
	}
	top := -1
	for y := range picture.Bounds().Dy() {
		if color.NRGBAModel.Convert(picture.At(20, y)).(color.NRGBA) == rowColor(0) {
			top = y
			break
		}
	}
	if top < 0 || top+height > picture.Bounds().Dy() {
		t.Fatal("the surviving render lost its synthetic image")
	}
	for y := range height {
		if got := color.NRGBAModel.Convert(picture.At(20, top+y)).(color.NRGBA); got != rowColor(y) {
			t.Fatalf("surviving image row %d = %v, want %v", y, got, rowColor(y))
		}
	}
	spare := readySpare(t, r)
	if pages, contexts := openPages(t, r); pages != 2 || contexts != 1 {
		t.Fatalf("completed renders left %d pages and %d private contexts", pages, contexts)
	}
	inspect, stop := context.WithTimeout(spare.ctx, 5*time.Second)
	defer stop()
	err = chromedp.Run(inspect, chromedp.ActionFunc(func(ctx context.Context) error {
		root, err := dom.GetDocument().Do(ctx)
		if err != nil {
			return err
		}
		document, err := dom.GetOuterHTML().WithNodeID(root.NodeID).Do(ctx)
		if err == nil && document != "<html><head></head><body></body></html>" {
			return fmt.Errorf("the only unused page retained mail: %q", document)
		}
		return err
	}))
	if err != nil {
		t.Fatal(err)
	}
}

// A click on the picture opens the link drawn there, and a drag copies the
// text drawn in the dragged cells. Sixty columns of a 600 pixel page with
// cells twice as tall as wide make each cell 10 by 20 pixels.
func TestPictureKnowsItsLinksAndText(t *testing.T) {
	requireChromium(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	r := &Renderer{}
	defer r.Close()
	at := func(left, top int) string {
		return fmt.Sprintf("position:absolute;margin:0;left:%dpx;top:%dpx;font:16px/20px monospace", left, top)
	}
	letter := mailbox.Letter{HTML: `<body>` +
		`<a href="https://example.com/inline" style="` + at(100, 40) + `">Open</a>` +
		`<a href="https://example.com/button" style="` + at(0, 200) + `;display:block;width:200px;height:60px"></a>` +
		`<a href="javascript:alert(1)" style="` + at(400, 40) + `">Script</a>` +
		`<p style="` + at(300, 100) + `">first line<br>second line</p>` +
		`<p style="` + at(0, 400) + `">x</p></body>`}
	snap, err := r.Render(ctx, letter, Cells{Columns: 60, Aspect: 2, Scale: 2}, false, previewColors)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		cell Cell
		want string
	}{
		{Cell{2, 11}, "https://example.com/inline"}, // y 40-60, x 110-120
		{Cell{2, 9}, ""},  // left of the link
		{Cell{3, 11}, ""}, // below it
		{Cell{11, 5}, "https://example.com/button"}, // inside the empty block
		{Cell{13, 5}, ""}, // under the block, which ends at 260
		{Cell{2, 41}, ""}, // a script is not a link
	} {
		if got := snap.LinkAt(c.cell); got != c.want {
			t.Errorf("link at %+v = %q, want %q", c.cell, got, c.want)
		}
	}
	for _, c := range []struct {
		from, to Cell
		want     string
	}{
		{Cell{5, 0}, Cell{6, 59}, "first line\nsecond line"},
		{Cell{6, 59}, Cell{5, 0}, "first line\nsecond line"}, // dragged upwards
		{Cell{5, 0}, Cell{5, 59}, "first line"},
		{Cell{5, 30}, Cell{6, 29}, "first line"}, // second line starts at column 30
		{Cell{0, 0}, Cell{4, 59}, "Open Script"}, // one line; a script link is still text
		{Cell{7, 0}, Cell{19, 59}, ""},           // nothing drawn there
	} {
		if got := snap.Text(c.from, c.to); got != c.want {
			t.Errorf("text from %+v to %+v = %q, want %q", c.from, c.to, got, c.want)
		}
	}
}

func TestPictureSelectsCenteredTallHeadingWithoutMarginBars(t *testing.T) {
	requireChromium(t)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	r := &Renderer{}
	defer r.Close()
	letter := mailbox.Letter{HTML: `<body style="margin:0;background:#1e1e2e;color:#cdd6f4">` +
		`<div style="margin-top:80px;text-align:center;font:36px/44px sans-serif">See what's new<br>on Instagram</div>` +
		`</body>`}
	snap, err := r.Render(ctx, letter, Cells{Columns: 60, Aspect: 2, Scale: 2}, false, previewColors)
	if err != nil {
		t.Fatal(err)
	}
	if len(snap.Runs) < 2 {
		t.Fatalf("expected 2 heading runs, got %+v", snap.Runs)
	}
	first := snap.Runs[0]
	cw := snap.PageWidth / float64(snap.Columns)
	startRow := int((first.Y + first.H*0.2) / snap.Row)
	endRow := int((first.Y + first.H*0.75) / snap.Row)
	if endRow <= startRow {
		t.Fatalf("expected tall heading to span multiple rows, got %d..%d (run=%+v, row=%v)", startRow, endRow, first.Box, snap.Row)
	}
	startCol := int(first.X / cw)
	midCol := int((first.X + first.W*0.65) / cw)

	// Diagonal drag from top half to bottom half of the tall heading stays on line 1.
	sel := snap.Select(Cell{Row: startRow, Col: startCol}, Cell{Row: endRow, Col: midCol})
	if !strings.HasPrefix(sel.Text, "See what") || strings.Contains(sel.Text, "\n") {
		t.Fatalf("diagonal drag inside tall heading = %q", sel.Text)
	}
	if len(sel.Boxes) != 1 {
		t.Fatalf("expected 1 tight box, got %d: %+v", len(sel.Boxes), sel.Boxes)
	}
	if sel.Boxes[0].X < first.X-2 || sel.Boxes[0].X+sel.Boxes[0].W > first.X+first.W+2 {
		t.Fatalf("highlight bled outside centered heading: box=%+v run=%+v", sel.Boxes[0], first.Box)
	}

	// Double-click word & triple-click line work on the tall heading.
	lineSel := snap.SelectLine(Cell{Row: endRow, Col: startCol})
	if lineSel.Text != "See what's new" {
		t.Fatalf("SelectLine on bottom half of heading = %q", lineSel.Text)
	}
	wordSel := snap.SelectWord(Cell{Row: startRow, Col: startCol + 1})
	if wordSel.Text != "See" {
		t.Fatalf("SelectWord on first word = %q", wordSel.Text)
	}
}

func TestRemoveSingletonHandlesSymlinkedTempDir(t *testing.T) {
	realTmp := t.TempDir()
	linkParent := t.TempDir()
	linkTmp := filepath.Join(linkParent, "var-folders-link")
	if err := os.Symlink(realTmp, linkTmp); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TMPDIR", linkTmp)

	singletonDir := filepath.Join(realTmp, "org.chromium.Chromium.abc")
	if err := os.Mkdir(singletonDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(singletonDir, "SingletonSocket"), nil, 0o600); err != nil {
		t.Fatal(err)
	}

	removeSingleton(singletonDir)
	if _, err := os.Stat(singletonDir); !os.IsNotExist(err) {
		t.Fatalf("expected symlinked temp dir singleton %q to be removed, stat err = %v", singletonDir, err)
	}

	// A directory containing non-Singleton files must not be removed.
	otherDir := filepath.Join(realTmp, "keep-me")
	if err := os.Mkdir(otherDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(otherDir, "notes.txt"), []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	removeSingleton(otherDir)
	if _, err := os.Stat(otherDir); err != nil {
		t.Fatalf("expected non-singleton directory to remain, stat err = %v", err)
	}
}
