package htmlmail

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/emulation"
	"github.com/chromedp/cdproto/fetch"
	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/cdproto/target"
	"github.com/chromedp/chromedp"
	"poste/internal/mailbox"
)

// Cells says how a preview meets the terminal: how many columns of cells it
// may span, and how many times taller than wide a cell is. A cell of no
// believable shape is taken to be twice as tall as wide, which is what
// kitten is told for every other image.
type Cells struct {
	Columns int
	Aspect  float64
}

// Snapshot is a picture of a rendered document, cut into tiles from top to
// bottom. Kitty places an image through Unicode placeholders in a box of
// cells, at most 297 a side, and fits the image to the box keeping its
// proportions. So a long mail is several images, and each must be exactly as
// many pixels high as its rows of cells are, or bands of nothing show between
// one and the next.
type Snapshot struct {
	Tiles         []Tile
	Columns       int // of cells the picture spans
	Width, Height int // in pixels
	Truncated     bool
}

type Tile struct {
	PNG  []byte
	Rows int // of cells it covers
}

func (s Snapshot) bytes() int {
	total := 0
	for _, tile := range s.Tiles {
		total += len(tile.PNG)
	}
	return total
}

// Kitty takes no image of more than tileRows rows of cells, short of its 297,
// or of more than tilePixels pixels a side. It says nothing when it refuses.
const (
	tileRows   = 290
	tilePixels = 10000
)

// grid is how a picture meets the terminal's cells.
type grid struct {
	columns int     // the picture spans
	row     float64 // pixels of the picture's height that one row of cells shows
	rows    int     // the picture covers; the last is filled out with background
	tile    int     // rows in a tile, at most
}

// grid lays a picture width pixels wide, of a document height pixels high, on
// the cells. Ten pixels make a column unless the pane has fewer columns than
// that, and a picture narrower than the pane is not enlarged to fill it.
func (c Cells) grid(width int, height float64) grid {
	aspect := c.Aspect
	if !(aspect >= 1 && aspect <= 4) {
		aspect = 2
	}
	columns := max(1, min(c.Columns, (width+9)/10))
	row := float64(width) / float64(columns) * aspect
	// A page wider than its pane has tall rows: fewer of them fit a tile. A
	// tile's edges are rounded, each by less than a pixel.
	tile := max(1, min(tileRows, int((tilePixels-1)/row)))
	return grid{columns, row, max(1, int(math.Ceil(height/row))), tile}
}

// edge is the pixel at which the given row of cells begins.
func (g grid) edge(row int) int { return int(math.Round(float64(row) * g.row)) }

// Renderer draws previews with a local headless Chromium and caches this
// process's recent ones: no extra mail files persist.
//
// The browser is started for the first preview and kept for those that
// follow. Starting one took 0.3 to 0.8 s of the 0.7 to 1.3 s a preview took.
// It runs on a temporary profile, apart from the user's own browsing, which
// is removed when it stops: after idleBrowser without a preview, or on Close.
// Every preview gets a private browser context of its own, disposed of with
// its page, so nothing one mail leaves behind can reach the next.
type Renderer struct {
	// remembered guards the cache alone, so that a preview already drawn is
	// never kept waiting by a browser that is slow to start.
	remembered sync.Mutex
	cache      map[[32]byte]Snapshot
	order      [][32]byte
	bytes      int

	mu sync.Mutex // guards the rest

	browser   context.Context // nil while none runs
	stop      func()          // ends the browser and removes its profile
	previews  int             // being rendered now
	idle      *time.Timer     // stops a browser nothing has needed for a while
	idleAfter time.Duration   // idleBrowser when zero
	started   int             // browsers started so far
	closed    bool            // Close was called: no browser is started again
}

const (
	maxCachedSnapshots = 8
	maxCachedBytes     = 32 << 20
	idleBrowser        = 2 * time.Minute
)

func (r *Renderer) Render(ctx context.Context, l mailbox.Letter, cells Cells, folded bool, colors Colors) (Snapshot, error) {
	doc, err := Document(l, folded, colors)
	if err != nil {
		return Snapshot{}, err
	}
	key := sha256.Sum256([]byte(fmt.Sprintf("%d\x00%g\x00%s", cells.Columns, cells.Aspect, doc)))
	if cached, ok := r.cached(key); ok {
		return cached, nil
	}
	if err := ctx.Err(); err != nil {
		return Snapshot{}, err
	}
	snap, err := r.screenshot(ctx, doc, cells)
	if err != nil {
		return Snapshot{}, fmt.Errorf("Original HTML preview unavailable; use the styled reader (Chromium is required): %w", err)
	}
	r.remember(key, snap)
	return snap, nil
}

func (r *Renderer) cached(key [32]byte) (Snapshot, bool) {
	r.remembered.Lock()
	defer r.remembered.Unlock()
	snap, ok := r.cache[key]
	return snap, ok
}

// remember evicts the oldest previews until snap fits. A preview too large to
// ever fit is not cached, and a concurrent render of the same key keeps its entry.
func (r *Renderer) remember(key [32]byte, snap Snapshot) {
	r.remembered.Lock()
	defer r.remembered.Unlock()
	size := snap.bytes()
	if _, ok := r.cache[key]; ok || size > maxCachedBytes {
		return
	}
	if r.cache == nil {
		r.cache = make(map[[32]byte]Snapshot)
	}
	for len(r.order) > 0 && (len(r.order) >= maxCachedSnapshots || r.bytes+size > maxCachedBytes) {
		old := r.order[0]
		r.order = r.order[1:]
		r.bytes -= r.cache[old].bytes()
		delete(r.cache, old)
	}
	r.cache[key] = snap
	r.order = append(r.order, key)
	r.bytes += size
}

// acquire returns the running browser, starting one if none runs, and counts
// the caller as a preview in progress until release.
func (r *Renderer) acquire() (context.Context, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed {
		return nil, errors.New("the preview browser is closed")
	}
	if r.browser != nil && r.browser.Err() != nil {
		r.stopLocked()
	}
	if r.browser == nil {
		browser, stop, err := startBrowser()
		if err != nil {
			return nil, err
		}
		r.browser, r.stop = browser, stop
		r.started++
	}
	if r.idle != nil {
		r.idle.Stop()
		r.idle = nil
	}
	r.previews++
	return r.browser, nil
}

// startBrowser starts a headless Chromium on a temporary profile. stop ends
// it and removes what it kept on disk.
func startBrowser() (context.Context, func(), error) {
	profile, err := os.MkdirTemp("", "poste-preview")
	if err != nil {
		return nil, nil, err
	}
	opts := append(chromedp.DefaultExecAllocatorOptions[:],
		chromedp.UserDataDir(profile),
		chromedp.Flag("no-sandbox", false),
		chromedp.Flag("host-resolver-rules", "MAP * ~NOTFOUND"),
	)
	allocator, cancelAllocator := chromedp.NewExecAllocator(context.Background(), opts...)
	// Browser diagnostics must never write into Bubble Tea's terminal canvas.
	silent := func(string, ...any) {}
	browser, cancelBrowser := chromedp.NewContext(allocator, chromedp.WithErrorf(silent), chromedp.WithLogf(silent))
	stop := func() {
		// The profile holds nothing worth a graceful exit, which took 0.3 s
		// of quitting Poste, so the process is killed. That leaves behind the
		// directory Chromium keeps its singleton socket in, beside the profile.
		socket, _ := os.Readlink(filepath.Join(profile, "SingletonSocket"))
		cancelBrowser()
		chromedp.FromContext(browser).Allocator.Wait()
		cancelAllocator()
		// Its other processes can still be writing for a moment.
		for range 20 {
			if os.RemoveAll(profile) == nil {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		removeSingleton(filepath.Dir(socket))
	}
	if err := chromedp.Run(browser); err != nil {
		stop()
		return nil, nil, err
	}
	return browser, stop, nil
}

// removeSingleton removes dir if it is what a killed Chromium leaves of its
// singleton: a directory of the temporary directory holding nothing else.
func removeSingleton(dir string) {
	if filepath.Dir(dir) != filepath.Clean(os.TempDir()) {
		return
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, entry := range entries {
		if !strings.HasPrefix(entry.Name(), "Singleton") {
			return
		}
	}
	for _, entry := range entries {
		_ = os.Remove(filepath.Join(dir, entry.Name()))
	}
	_ = os.Remove(dir)
}

func (r *Renderer) release() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.previews--
	if r.previews > 0 || r.browser == nil {
		return
	}
	after := r.idleAfter
	if after == 0 {
		after = idleBrowser
	}
	var timer *time.Timer
	timer = time.AfterFunc(after, func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		// A preview since then has replaced or dropped this timer.
		if r.idle == timer {
			r.stopLocked()
		}
	})
	r.idle = timer
}

func (r *Renderer) stopLocked() {
	if r.idle != nil {
		r.idle.Stop()
		r.idle = nil
	}
	if r.stop != nil {
		r.stop()
	}
	r.browser, r.stop = nil, nil
}

// Close stops the browser for good, if one runs, and removes its temporary
// profile. A preview still being drawn fails, and none starts a browser
// again: Poste is quitting, and a browser started now would outlive it.
func (r *Renderer) Close() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.closed = true
	r.stopLocked()
}

// screenshot renders doc in a page of its own. A browser that has gone away
// since the last preview, as one does when it crashes, is replaced once.
func (r *Renderer) screenshot(parent context.Context, doc string, cells Cells) (Snapshot, error) {
	var snap Snapshot
	var err error
	for attempt := 0; attempt < 2; attempt++ {
		var browser context.Context
		if browser, err = r.acquire(); err != nil {
			return Snapshot{}, err
		}
		snap, err = preview(parent, browser, doc, cells)
		r.release()
		if err == nil || parent.Err() != nil || browser.Err() == nil {
			break
		}
	}
	return snap, err
}

// preview draws doc in a new page in a new private context of browser, and
// disposes of both. The page belongs to the browser, not to the request, so
// drawing is given up when the request is, and every step after 20 s.
func preview(parent, browser context.Context, doc string, cells Cells) (Snapshot, error) {
	// The page is laid out ten pixels to a column, within limits.
	width := max(300, min(1200, cells.Columns*10))
	deadline := time.Now().Add(20 * time.Second)
	commands := chromedp.FromContext(browser).Browser
	// Making the context and its page is not given up with the request: the
	// browser makes them all the same, and nothing would know to dispose of
	// what it made.
	limited, giveUp := context.WithDeadline(browser, deadline)
	defer giveUp()
	private, err := target.CreateBrowserContext().WithDisposeOnDetach(true).Do(cdp.WithExecutor(limited, commands))
	if err != nil {
		return Snapshot{}, abandoned(parent, err)
	}
	defer func() {
		// Disposing of the context closes its page with it.
		tidy, done := context.WithTimeout(browser, 5*time.Second)
		defer done()
		_ = target.DisposeBrowserContext(private).Do(cdp.WithExecutor(tidy, commands))
	}()
	// A context has no window of its own to open a tab in.
	id, err := target.CreateTarget("about:blank").WithBrowserContextID(private).WithNewWindow(true).Do(cdp.WithExecutor(limited, commands))
	if err != nil {
		return Snapshot{}, abandoned(parent, err)
	}
	tab, closeTab := chromedp.NewContext(browser, chromedp.WithTargetID(id))
	defer closeTab()
	ctx, timeout := context.WithDeadline(tab, deadline)
	defer timeout()
	defer context.AfterFunc(parent, timeout)()
	// Deny all fetches as a second boundary behind the restrictive document CSP.
	chromedp.ListenTarget(ctx, func(event any) {
		if request, ok := event.(*fetch.EventRequestPaused); ok {
			go func() {
				session := chromedp.FromContext(ctx).Target
				if session != nil {
					_ = fetch.FailRequest(request.RequestID, network.ErrorReasonBlockedByClient).Do(cdp.WithExecutor(ctx, session))
				}
			}()
		}
	})
	var snap Snapshot
	err = chromedp.Run(ctx,
		emulation.SetScriptExecutionDisabled(true),
		fetch.Enable().WithPatterns([]*fetch.RequestPattern{{URLPattern: "*"}}),
		chromedp.EmulateViewport(int64(width), 600),
		chromedp.ActionFunc(func(ctx context.Context) error {
			tree, err := page.GetFrameTree().Do(ctx)
			if err != nil {
				return err
			}
			return page.SetDocumentContent(tree.Frame.ID, doc).Do(ctx)
		}),
		chromedp.ActionFunc(func(ctx context.Context) error {
			var err error
			snap, err = capture(ctx, width, cells)
			return err
		}),
	)
	return snap, abandoned(parent, err)
}

// abandoned reports a failure as the request's own when the request is over.
func abandoned(parent context.Context, err error) error {
	if err != nil && parent.Err() != nil {
		return parent.Err()
	}
	return err
}

// capture screenshots the whole laid-out document up to fixed size limits,
// one tile at a time, and flags a document that exceeds them.
func capture(ctx context.Context, width int, cells Cells) (Snapshot, error) {
	_, _, _, _, _, size, err := page.GetLayoutMetrics().Do(ctx)
	if err != nil {
		return Snapshot{}, err
	}
	var snap Snapshot
	snap.Width = max(width, min(1600, int(math.Ceil(size.Width))))
	maxHeight := float64(min(12000, 15_000_000/snap.Width))
	snap.Truncated = size.Height > maxHeight || size.Width > float64(snap.Width)
	grid := cells.grid(snap.Width, math.Min(size.Height, maxHeight))
	snap.Columns, snap.Height = grid.columns, grid.edge(grid.rows)
	for first := 0; first < grid.rows; first += grid.tile {
		rows := min(grid.tile, grid.rows-first)
		top := grid.edge(first)
		// Encoding for speed makes a larger file, which nothing here keeps
		// for long, in a fraction of the time.
		picture, err := page.CaptureScreenshot().
			WithFormat(page.CaptureScreenshotFormatPng).
			WithOptimizeForSpeed(true).
			WithCaptureBeyondViewport(true).
			WithClip(&page.Viewport{Y: float64(top), Width: float64(snap.Width), Height: float64(grid.edge(first+rows) - top), Scale: 1}).
			Do(ctx)
		if err != nil {
			return Snapshot{}, err
		}
		snap.Tiles = append(snap.Tiles, Tile{picture, rows})
	}
	return snap, nil
}
