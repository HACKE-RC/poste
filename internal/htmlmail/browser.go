package htmlmail

import (
	"context"
	"crypto/sha256"
	"fmt"
	"math"
	"sync"
	"time"

	"github.com/chromedp/cdproto/cdp"
	"github.com/chromedp/cdproto/emulation"
	"github.com/chromedp/cdproto/fetch"
	"github.com/chromedp/cdproto/network"
	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/chromedp"
	"poste/internal/mailbox"
)

type Snapshot struct {
	PNG           []byte
	Width, Height int
	Truncated     bool
}

// Renderer caches only this process's recent previews: no extra mail files or
// browser profile persist. Each uncached render gets an isolated browser.
type Renderer struct {
	mu    sync.Mutex
	cache map[[32]byte]Snapshot
	order [][32]byte
	bytes int
}

func (r *Renderer) Render(ctx context.Context, l mailbox.Letter, width int, folded bool, colors Colors) (Snapshot, error) {
	doc, err := Document(l, folded, colors)
	if err != nil {
		return Snapshot{}, err
	}
	width = max(300, min(1200, width))
	key := sha256.Sum256([]byte(fmt.Sprintf("%d\x00%s", width, doc)))
	r.mu.Lock()
	if cached, ok := r.cache[key]; ok {
		r.mu.Unlock()
		return cached, nil
	}
	r.mu.Unlock()
	snap, err := screenshot(ctx, doc, width)
	if err != nil {
		return Snapshot{}, err
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.cache == nil {
		r.cache = make(map[[32]byte]Snapshot)
	}
	if _, ok := r.cache[key]; !ok && len(snap.PNG) <= 32<<20 {
		for len(r.order) > 0 && (len(r.order) >= 8 || r.bytes+len(snap.PNG) > 32<<20) {
			old := r.order[0]
			r.order = r.order[1:]
			r.bytes -= len(r.cache[old].PNG)
			delete(r.cache, old)
		}
		r.cache[key] = snap
		r.order = append(r.order, key)
		r.bytes += len(snap.PNG)
	}
	return snap, nil
}

func screenshot(parent context.Context, doc string, width int) (Snapshot, error) {
	ctx, timeout := context.WithTimeout(parent, 20*time.Second)
	defer timeout()
	opts := append(chromedp.DefaultExecAllocatorOptions[:], chromedp.Flag("no-sandbox", false), chromedp.Flag("host-resolver-rules", "MAP * ~NOTFOUND"))
	allocator, stop := chromedp.NewExecAllocator(ctx, opts...)
	defer stop()
	// Browser diagnostics must never write into Bubble Tea's terminal canvas.
	ctx, closeBrowser := chromedp.NewContext(allocator, chromedp.WithErrorf(func(string, ...any) {}), chromedp.WithLogf(func(string, ...any) {}))
	defer closeBrowser()
	// Deny all fetches as a second boundary behind the restrictive document CSP.
	chromedp.ListenTarget(ctx, func(event any) {
		if request, ok := event.(*fetch.EventRequestPaused); ok {
			go func() {
				target := chromedp.FromContext(ctx).Target
				if target != nil {
					_ = fetch.FailRequest(request.RequestID, network.ErrorReasonBlockedByClient).Do(cdp.WithExecutor(ctx, target))
				}
			}()
		}
	})
	var snap Snapshot
	err := chromedp.Run(ctx,
		emulation.SetScriptExecutionDisabled(true),
		fetch.Enable().WithPatterns([]*fetch.RequestPattern{{URLPattern: "*"}}),
		chromedp.EmulateViewport(int64(width), 600),
		chromedp.Navigate("about:blank"),
		chromedp.ActionFunc(func(ctx context.Context) error {
			tree, err := page.GetFrameTree().Do(ctx)
			if err != nil {
				return err
			}
			return page.SetDocumentContent(tree.Frame.ID, doc).Do(ctx)
		}),
		chromedp.ActionFunc(func(ctx context.Context) error {
			_, _, _, _, _, size, err := page.GetLayoutMetrics().Do(ctx)
			if err != nil {
				return err
			}
			snap.Width = max(width, min(1600, int(math.Ceil(size.Width))))
			maxHeight := min(12000, 15_000_000/snap.Width)
			snap.Height = max(1, min(maxHeight, int(math.Ceil(size.Height))))
			snap.Truncated = size.Height > float64(maxHeight) || size.Width > float64(snap.Width)
			snap.PNG, err = page.CaptureScreenshot().WithFormat(page.CaptureScreenshotFormatPng).WithCaptureBeyondViewport(true).WithClip(&page.Viewport{Width: float64(snap.Width), Height: float64(snap.Height), Scale: 1}).Do(ctx)
			return err
		}),
	)
	if err != nil {
		return Snapshot{}, fmt.Errorf("Original HTML preview unavailable; use the styled reader (Chromium is required): %w", err)
	}
	return snap, nil
}
