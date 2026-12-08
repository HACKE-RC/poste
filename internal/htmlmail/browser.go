package htmlmail

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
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
	"github.com/hacke-rc/poste/internal/mailbox"
)

// Cells says how a preview meets the terminal: how many columns of cells it
// may span, and how many times taller than wide a cell is. A cell of no
// believable shape is taken to be twice as tall as wide, which is what
// kitten is told for every other image. Scale is how many of the screen's
// pixels draw one pixel of the page: a cell is laid out ten page pixels wide
// but may be twenty or more screen pixels, and a picture drawn at one pixel
// each would be stretched to fit and look blurred.
type Cells struct {
	Columns int
	Aspect  float64
	Scale   int
}

// scale is Scale within what a preview can afford: between one and three.
func (c Cells) scale() int { return max(1, min(3, c.Scale)) }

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
	// The page as it was laid out, in its own pixels: how wide it is, how
	// much of its height a row of cells shows, and where it drew its links
	// and text.
	PageWidth, Row float64
	Links          []Link
	Runs           []TextRun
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
	// A page wider than its pane has tall rows: fewer of them fit a tile, as
	// do rows drawn at a larger scale. A tile's edges are rounded, each by
	// less than a pixel of the page.
	tile := max(1, min(tileRows, int((tilePixels-1)/(row*float64(c.scale())))))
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
// its page. At most one unused, isolated blank page is prepared ahead of time;
// a page that has held mail is never reused or kept for the next preview.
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
	spare     *preparedPage   // at most one unused private page, possibly still starting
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

// A prepared page is transferred to exactly one preview under Renderer.mu.
// Closing ready publishes the result without needing that lock, so stopping
// the browser can wait for preparation without blocking its completion.
type preparedPage struct {
	ready chan struct{}
	page  *previewPage
	err   error
}

type previewPage struct {
	browser  context.Context
	ctx      context.Context
	private  cdp.BrowserContextID
	cancel   context.CancelFunc
	closeTab context.CancelFunc
}

func (r *Renderer) Render(ctx context.Context, l mailbox.Letter, cells Cells, folded bool, colors Colors) (Snapshot, error) {
	doc, err := Document(l, folded, colors)
	if err != nil {
		return Snapshot{}, err
	}
	h := sha256.New()
	fmt.Fprintf(h, "%d\x00%g\x00%d\x00", cells.Columns, cells.Aspect, cells.scale())
	_, _ = io.WriteString(h, doc)
	var key [32]byte
	h.Sum(key[:0])
	if cached, ok := r.cached(key); ok {
		return cached, nil
	}
	if err := ctx.Err(); err != nil {
		return Snapshot{}, err
	}
	snap, err := r.screenshot(ctx, doc, cells)
	if err != nil {
		return Snapshot{}, fmt.Errorf("Original HTML preview unavailable; use the styled reader (Chrome or Chromium is required): %w", err)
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
	// Explicit hardened Chromium flags: keep OS sandbox and Site Isolation
	// enabled, keep NetworkService out-of-process, and disable network/WebRTC.
	opts := []chromedp.ExecAllocatorOption{
		chromedp.NoFirstRun,
		chromedp.NoDefaultBrowserCheck,
		chromedp.Headless,
		chromedp.UserDataDir(profile),
		chromedp.Flag("no-sandbox", false),
		chromedp.Flag("disable-gpu", true),
		chromedp.Flag("disable-extensions", true),
		chromedp.Flag("disable-background-networking", true),
		chromedp.Flag("disable-default-apps", true),
		chromedp.Flag("disable-sync", true),
		chromedp.Flag("disable-translate", true),
		chromedp.Flag("disable-component-update", true),
		chromedp.Flag("disable-background-timer-throttling", true),
		chromedp.Flag("disable-backgrounding-occluded-windows", true),
		chromedp.Flag("disable-renderer-backgrounding", true),
		chromedp.Flag("disable-client-side-phishing-detection", true),
		chromedp.Flag("disable-hang-monitor", true),
		chromedp.Flag("disable-prompt-on-repost", true),
		chromedp.Flag("metrics-recording-only", true),
		chromedp.Flag("safebrowsing-disable-auto-update", true),
		chromedp.Flag("password-store", "basic"),
		chromedp.Flag("use-mock-keychain", true),
		chromedp.Flag("mute-audio", true),
		chromedp.Flag("host-resolver-rules", "MAP * ~NOTFOUND"),
		chromedp.Flag("force-webrtc-ip-handling-policy", "disable_non_proxied_udp"),
	}
	if execPath := chromeExecPath(); execPath != "" {
		opts = append(opts, chromedp.ExecPath(execPath))
	}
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
		for range 50 {
			if os.RemoveAll(profile) == nil {
				break
			}
			time.Sleep(20 * time.Millisecond)
		}
		removeSingleton(filepath.Dir(socket))
	}
	// Bound startup without wrapping browser in a timeout context (which would
	// terminate the allocated Chromium process as soon as startBrowser returns).
	timer := time.AfterFunc(30*time.Second, func() {
		cancelBrowser()
		cancelAllocator()
	})
	err = chromedp.Run(browser)
	if !timer.Stop() {
		stop()
		if err == nil {
			err = context.DeadlineExceeded
		}
		return nil, nil, fmt.Errorf("start Chromium: %w", err)
	}
	if err != nil {
		stop()
		return nil, nil, err
	}
	return browser, stop, nil
}

// chromeExecPath finds an explicit Chrome or Chromium binary when configured
// via environment variables or installed in standard macOS application bundles.
func chromeExecPath() string {
	for _, env := range []string{"POSTE_CHROME", "CHROME_BIN"} {
		if v := strings.TrimSpace(os.Getenv(env)); v != "" {
			return v
		}
	}
	if runtime.GOOS != "darwin" {
		return ""
	}
	bases := []string{"/Applications"}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		bases = append(bases, filepath.Join(home, "Applications"))
	}
	bundles := []struct {
		app, bin string
	}{
		{"Google Chrome.app", "Google Chrome"},
		{"Chromium.app", "Chromium"},
		{"Google Chrome Canary.app", "Google Chrome Canary"},
		{"Brave Browser.app", "Brave Browser"},
		{"Microsoft Edge.app", "Microsoft Edge"},
		{"Vivaldi.app", "Vivaldi"},
	}
	for _, base := range bases {
		for _, b := range bundles {
			candidate := filepath.Join(base, b.app, "Contents", "MacOS", b.bin)
			if info, err := os.Stat(candidate); err == nil && !info.IsDir() && info.Mode()&0o111 != 0 {
				return candidate
			}
		}
	}
	for _, name := range []string{"chromium", "google-chrome"} {
		if path, err := exec.LookPath(name); err == nil {
			return path
		}
	}
	return ""
}

func canonicalDir(path string) string {
	if resolved, err := filepath.EvalSymlinks(path); err == nil {
		return filepath.Clean(resolved)
	}
	return filepath.Clean(path)
}

// removeSingleton removes dir if it is what a killed Chromium leaves of its
// singleton: a directory of the temporary directory holding nothing else.
func removeSingleton(dir string) {
	if dir == "" || dir == "." {
		return
	}
	if canonicalDir(filepath.Dir(dir)) != canonicalDir(os.TempDir()) {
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
	spare := r.spare
	r.spare = nil
	if r.stop != nil {
		r.stop()
	}
	if spare != nil {
		<-spare.ready
		if spare.page != nil {
			spare.page.close()
		}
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
		deadline := time.Now().Add(20 * time.Second)
		var tab *previewPage
		tab, err = r.takePage(browser, deadline)
		if err == nil {
			snap, err = r.preview(parent, tab, deadline, doc, cells)
			tab.close()
		}
		err = abandoned(parent, err)
		r.release()
		if err == nil || parent.Err() != nil || browser.Err() == nil {
			break
		}
	}
	return snap, err
}

// takePage consumes a spare exactly once. Preparation is allowed to finish
// even if the request has gone away, so the context and target IDs are known
// and can be disposed of; neither can survive a stopped browser.
func (r *Renderer) takePage(browser context.Context, deadline time.Time) (*previewPage, error) {
	r.mu.Lock()
	if r.browser != browser || r.closed {
		r.mu.Unlock()
		return nil, context.Canceled
	}
	spare := r.spare
	r.spare = nil
	r.mu.Unlock()
	if spare != nil {
		<-spare.ready
		if spare.err == nil {
			return spare.page, nil
		}
		// Speculative setup errors must not fail an otherwise usable preview.
	}
	return newPreviewPage(browser, deadline)
}

// preparePage overlaps the next isolated page's setup with this preview.
// It does not count as activity or reset the idle timer, and never starts a
// browser. Only a cache miss that has acquired a page calls it.
func (r *Renderer) preparePage(browser context.Context) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.closed || r.browser != browser || browser.Err() != nil || r.spare != nil {
		return
	}
	spare := &preparedPage{ready: make(chan struct{})}
	r.spare = spare
	deadline := time.Now().Add(20 * time.Second)
	go func() {
		spare.page, spare.err = newPreviewPage(browser, deadline)
		close(spare.ready)
	}()
}

// newPreviewPage creates a blank page, attaches to it, and installs the
// network and script boundaries before any mail can be loaded.
func newPreviewPage(browser context.Context, deadline time.Time) (_ *previewPage, err error) {
	tab := &previewPage{browser: browser}
	commands := chromedp.FromContext(browser).Browser
	limited, giveUp := context.WithDeadline(browser, deadline)
	defer giveUp()
	tab.private, err = target.CreateBrowserContext().WithDisposeOnDetach(true).Do(cdp.WithExecutor(limited, commands))
	if err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			tab.close()
		}
	}()
	// A context has no window of its own to open a tab in.
	id, err := target.CreateTarget("about:blank").WithBrowserContextID(tab.private).WithNewWindow(true).Do(cdp.WithExecutor(limited, commands))
	if err != nil {
		return nil, err
	}
	lifetime, cancel := context.WithCancel(browser)
	tab.cancel = cancel
	tab.ctx, tab.closeTab = chromedp.NewContext(lifetime, chromedp.WithTargetID(id))
	// The first Run also starts the target's event loop. Its context must
	// last until disposal, not expire when preparation finishes.
	stopDeadline := context.AfterFunc(limited, cancel)
	err = chromedp.Run(tab.ctx,
		emulation.SetScriptExecutionDisabled(true),
		chromedp.ActionFunc(func(context.Context) error {
			tab.blockRequests()
			return nil
		}),
		fetch.Enable().WithPatterns([]*fetch.RequestPattern{{URLPattern: "*"}}),
	)
	if !stopDeadline() && err == nil {
		err = limited.Err()
	}
	if err != nil {
		return nil, err
	}
	return tab, nil
}

// Deny fetches behind the document CSP with one worker per page, not a
// goroutine per resource. If the queue fills, excess requests stay paused
// (never allowed onto the network) until the page is disposed of.
func (p *previewPage) blockRequests() {
	requests := make(chan fetch.RequestID, 32)
	chromedp.ListenTarget(p.ctx, func(event any) {
		if request, ok := event.(*fetch.EventRequestPaused); ok {
			select {
			case requests <- request.RequestID:
			default:
			}
		}
	})
	executor := cdp.WithExecutor(p.ctx, chromedp.FromContext(p.ctx).Target)
	go func() {
		for {
			select {
			case <-p.ctx.Done():
				return
			case request := <-requests:
				_ = fetch.FailRequest(request, network.ErrorReasonBlockedByClient).Do(executor)
			}
		}
	}()
}

func (p *previewPage) close() {
	if p.cancel != nil {
		p.cancel()
		p.closeTab()
	}
	// Disposing of the context closes any page whose attachment failed too.
	tidy, done := context.WithTimeout(p.browser, 5*time.Second)
	defer done()
	_ = target.DisposeBrowserContext(p.private).Do(cdp.WithExecutor(tidy, chromedp.FromContext(p.browser).Browser))
}

// preview consumes a prepared, unused page. Mail never outlives this call:
// the caller disposes of the page and its private context, even on failure.
func (r *Renderer) preview(parent context.Context, tab *previewPage, deadline time.Time, doc string, cells Cells) (Snapshot, error) {
	if err := parent.Err(); err != nil {
		return Snapshot{}, err
	}
	width := max(300, min(1200, cells.Columns*10))
	ctx, timeout := context.WithDeadline(tab.ctx, deadline)
	defer timeout()
	defer context.AfterFunc(parent, timeout)()
	var snap Snapshot
	err := chromedp.Run(ctx,
		chromedp.EmulateViewport(int64(width), 600, chromedp.EmulateScale(float64(cells.scale()))),
		chromedp.ActionFunc(func(ctx context.Context) error {
			tree, err := page.GetFrameTree().Do(ctx)
			if err != nil {
				return err
			}
			return page.SetDocumentContent(tree.Frame.ID, doc).Do(ctx)
		}),
		chromedp.ActionFunc(func(ctx context.Context) error {
			var err error
			snap, err = r.capture(ctx, tab.browser, width, cells)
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
func (r *Renderer) capture(ctx, browser context.Context, width int, cells Cells) (Snapshot, error) {
	_, _, _, _, _, size, err := page.GetLayoutMetrics().Do(ctx)
	if err != nil {
		return Snapshot{}, err
	}
	// Let this page finish its viewport and layout work before competing with
	// the next page's setup. Screenshot encoding still overlaps that setup.
	if ctx.Err() == nil {
		r.preparePage(browser)
	}
	var snap Snapshot
	scale := cells.scale()
	// The page is laid out and clipped in its own pixels; the picture has
	// scale times as many each way. 48 million of them, 192 MB once Kitty
	// has decoded them, stay well inside its 320 MB for images.
	pageWidth := max(width, min(1600, int(math.Ceil(size.Width))))
	maxHeight := float64(min(12000, max(15_000_000/pageWidth, 48_000_000/(pageWidth*scale*scale))))
	snap.Truncated = size.Height > maxHeight || size.Width > float64(pageWidth)
	grid := cells.grid(pageWidth, math.Min(size.Height, maxHeight))
	snap.Columns = grid.columns
	snap.Width, snap.Height = pageWidth*scale, grid.edge(grid.rows)*scale
	snap.PageWidth, snap.Row = float64(pageWidth), grid.row
	// Overlap DOM layout extraction with screenshot capture so we don't pay
	// their latencies sequentially. Without layout the picture is still worth
	// showing; it is only not clickable.
	type layoutResult struct {
		links []Link
		runs  []TextRun
	}
	layoutCh := make(chan layoutResult, 1)
	go func() {
		links, runs, _ := layout(ctx)
		layoutCh <- layoutResult{links, runs}
	}()
	for first := 0; first < grid.rows; first += grid.tile {
		rows := min(grid.tile, grid.rows-first)
		top := grid.edge(first)
		// Encoding for speed makes a larger file, which nothing here keeps
		// for long, in a fraction of the time.
		picture, err := page.CaptureScreenshot().
			WithFormat(page.CaptureScreenshotFormatPng).
			WithOptimizeForSpeed(true).
			WithCaptureBeyondViewport(true).
			WithClip(&page.Viewport{Y: float64(top), Width: float64(pageWidth), Height: float64(grid.edge(first+rows) - top), Scale: 1}).
			Do(ctx)
		if err != nil {
			return Snapshot{}, err
		}
		snap.Tiles = append(snap.Tiles, Tile{picture, rows})
	}
	select {
	case lr := <-layoutCh:
		snap.Links, snap.Runs = lr.links, lr.runs
	case <-ctx.Done():
	}
	return snap, nil
}
