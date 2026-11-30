package ui

import (
	"context"
	"fmt"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/hacke-rc/poste/internal/htmlmail"
	"github.com/hacke-rc/poste/internal/mailbox"
)

// Fast or cached images join the first picture. A slow host must not hold the
// entire HTML reader behind its download deadline; show the local document
// first, then replace it once with the completed images.
const htmlImageGrace = 100 * time.Millisecond

type htmlImages struct {
	letter  mailbox.Letter
	missing int
}

type htmlRender struct {
	token    int
	letter   mailbox.Letter
	cells    htmlmail.Cells
	folded   bool
	colors   htmlmail.Colors
	key      [32]byte
	renderer *htmlmail.Renderer
}

func (r htmlRender) start(ctx context.Context, cancel context.CancelFunc, store *mailbox.Store, folder string) htmlResult {
	images := make(chan htmlImages, 1)
	go func() {
		fetchCtx, stop := context.WithTimeout(ctx, 12*time.Second)
		defer stop()
		letter, missing := inlineRemoteImages(fetchCtx, r.letter, store, folder)
		// Buffered so abandoning the reader never leaves a sender waiting.
		images <- htmlImages{letter, missing}
	}()
	return r.awaitImages(ctx, cancel, images, store, folder)
}

func (r htmlRender) awaitImages(ctx context.Context, cancel context.CancelFunc, images <-chan htmlImages, store *mailbox.Store, folder string) htmlResult {
	grace := time.NewTimer(htmlImageGrace)
	defer grace.Stop()
	select {
	case ready := <-images:
		defer cancel()
		return r.complete(ctx, ready)
	case <-ctx.Done():
		cancel()
		return htmlResult{token: r.token, err: ctx.Err()}
	case <-grace.C:
	}

	// A cancelled fetch context admits only images already on disk. The
	// browser still receives only embedded data, never a live remote URL.
	cached, stop := context.WithCancel(ctx)
	stop()
	letter, missing := inlineRemoteImages(cached, r.letter, store, folder)
	select {
	case ready := <-images:
		defer cancel()
		return r.complete(ctx, ready)
	default:
	}
	if missing == 0 {
		defer cancel()
		return r.complete(ctx, htmlImages{letter, 0})
	}
	first := r.draw(ctx, htmlImages{letter, missing})
	if first.err != nil {
		cancel()
		return first
	}
	first.next = func() tea.Msg {
		defer cancel()
		select {
		case ready := <-images:
			return r.complete(ctx, ready)
		case <-ctx.Done():
			return htmlResult{token: r.token, err: ctx.Err()}
		}
	}
	return first
}

func (r htmlRender) complete(ctx context.Context, images htmlImages) htmlResult {
	res := r.draw(ctx, images)
	if res.err == nil && images.missing == 0 {
		placedHTML.put(r.key, res, htmlResultBytes(res))
	}
	return res
}

func (r htmlRender) draw(ctx context.Context, images htmlImages) htmlResult {
	snap, err := r.renderer.Render(ctx, images.letter, r.cells, r.folded, r.colors)
	if err != nil {
		return htmlResult{token: r.token, err: err}
	}
	img := placeSnapshot(snap, r.token)
	if img.err == nil && snap.Truncated {
		img.content += "\n\n" + themeStyles().quiet.Render("Long HTML preview shortened · H returns to text")
	}
	rows := 0
	for _, tile := range snap.Tiles {
		rows += tile.Rows
	}
	snap.Tiles = nil
	status := "images shown"
	if images.missing > 0 {
		status = fmt.Sprintf("%d image%s not loaded", images.missing, plural(images.missing))
	}
	return htmlResult{token: r.token, content: img.content, protocol: img.protocol, images: status, picture: snap, pictureRows: rows, err: img.err}
}
