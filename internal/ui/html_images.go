package ui

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"runtime"
	"strconv"
	"strings"
	"sync"

	"github.com/disintegration/imaging"

	"github.com/hacke-rc/poste/internal/htmlmail"
	"github.com/hacke-rc/poste/internal/mailbox"
	"golang.org/x/net/html"
)

// blockedTrackerURLs remembers remote URLs confirmed to be <= 2x2 tracking
// pixels during this session so reopening or toggling HTML never re-fetches them.
var (
	blockedTrackerMu   sync.Mutex
	blockedTrackerURLs = make(map[string]struct{})
)

func isBlockedTracker(rawURL string) bool {
	blockedTrackerMu.Lock()
	_, ok := blockedTrackerURLs[rawURL]
	blockedTrackerMu.Unlock()
	return ok
}

func markBlockedTracker(rawURL string) {
	blockedTrackerMu.Lock()
	if len(blockedTrackerURLs) >= 1024 {
		clear(blockedTrackerURLs)
	}
	blockedTrackerURLs[rawURL] = struct{}{}
	blockedTrackerMu.Unlock()
}

// likelyTrackingPixel detects 0x0, 1x1, and 2x2 tracking-pixel <img> elements
// from their HTML attributes and inline CSS before any network request is made.
func likelyTrackingPixel(img *html.Node) bool {
	w, hasW := parsePixelDim(htmlmail.Attr(img, "width"))
	h, hasH := parsePixelDim(htmlmail.Attr(img, "height"))
	style := strings.ToLower(htmlmail.Attr(img, "style"))
	if style != "" {
		if sw, ok := parseStylePixelDim(style, "width"); ok {
			w, hasW = sw, true
		}
		if sh, ok := parseStylePixelDim(style, "height"); ok {
			h, hasH = sh, true
		}
		compact := strings.ReplaceAll(style, " ", "")
		if strings.Contains(compact, "opacity:0;") || strings.HasSuffix(compact, "opacity:0") {
			return true
		}
	}
	if hasW && hasH && w <= 2 && h <= 2 {
		return true
	}
	if (hasW && w <= 1) || (hasH && h <= 1) {
		return true
	}
	return false
}

func parsePixelDim(val string) (float64, bool) {
	s := strings.ToLower(strings.TrimSpace(val))
	if s == "" || strings.HasSuffix(s, "%") {
		return 0, false
	}
	s = strings.TrimSuffix(s, "px")
	s = strings.TrimSpace(s)
	v, err := strconv.ParseFloat(s, 64)
	if err != nil || v < 0 {
		return 0, false
	}
	return v, true
}

func parseStylePixelDim(style, prop string) (float64, bool) {
	for decl := range strings.SplitSeq(style, ";") {
		name, val, ok := strings.Cut(decl, ":")
		if !ok || strings.TrimSpace(name) != prop {
			continue
		}
		val = strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(val), "!important"))
		if v, ok := parsePixelDim(val); ok {
			return v, true
		}
	}
	return 0, false
}

// The original HTML preview's browser never touches the network. Remote
// images it may show are fetched here, through the same guarded client as
// the styled reader's, and handed to it as embedded (cid:) parts.
const (
	maxHTMLRemoteImages = 24
	// The preview is about a thousand CSS pixels wide, and a document holds
	// at most 16 MB once its parts are inlined.
	htmlImagePixels = 1200
	htmlImageBudget = 9 << 20
)

// inlineRemoteImages returns letter with its remote <img> sources replaced
// by the fetched pixels, and how many it could not load. Images it cannot
// load keep their URL, which the preview then blocks.
func inlineRemoteImages(ctx context.Context, letter mailbox.Letter, store *mailbox.Store, folder string) (mailbox.Letter, int) {
	root, err := htmlmail.Parse(letter.HTML)
	if err != nil {
		return letter, 0
	}
	var images []*html.Node
	var urls []string
	seen := make(map[string]bool)
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode {
			switch n.Data {
			case "head", "script", "style", "svg", "noscript", "template", "iframe", "object":
				return
			}
			if htmlmail.Hidden(n) {
				return
			}
			if n.Data == "img" && !likelyTrackingPixel(n) {
				src := mailbox.Clean(strings.TrimSpace(htmlmail.Attr(n, "src")))
				if remoteImageURL(src) && !isBlockedTracker(src) && (seen[src] || len(urls) < maxHTMLRemoteImages) {
					images = append(images, n)
					if !seen[src] {
						seen[src] = true
						urls = append(urls, src)
					}
				}
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(root)
	if len(urls) == 0 {
		return letter, 0
	}

	assets := make(map[string]mailbox.RemoteImage)
	if store != nil {
		if cached, err := store.RemoteImages(folder, letter.Message); err == nil {
			for _, asset := range cached {
				if remoteImageURL(asset.URL) && len(asset.Data) <= maxRemoteImageBytes {
					assets[asset.URL] = asset
				}
			}
		}
	}
	fetched := len(assets)
	blocked := make(map[string]bool)
	client := remoteImageClient()
	defer client.CloseIdleConnections()
	var mu sync.Mutex
	var wg sync.WaitGroup
	slots := make(chan struct{}, 8)
	for _, raw := range urls {
		if _, ok := assets[raw]; ok {
			continue
		}
		wg.Add(1)
		go func(rawURL string) {
			defer wg.Done()
			slots <- struct{}{}
			defer func() { <-slots }()
			asset, err := fetchRemoteImage(ctx, client, rawURL)
			if err == nil {
				mu.Lock()
				assets[rawURL] = asset
				mu.Unlock()
			} else if errors.Is(err, errTrackingPixelBlocked) {
				markBlockedTracker(rawURL)
				mu.Lock()
				blocked[rawURL] = true
				mu.Unlock()
			}
		}(raw)
	}
	wg.Wait()
	if store != nil && len(assets) > fetched {
		saved := make([]mailbox.RemoteImage, 0, len(assets))
		for _, asset := range assets {
			saved = append(saved, asset)
		}
		store.SaveRemoteImages(folder, letter.Message, saved)
	}

	type preparedImage struct {
		data []byte
		kind string
		ok   bool
	}
	prepared := make([]preparedImage, len(urls))
	missing := 0
	var prepWG sync.WaitGroup
	workers := make(chan struct{}, max(1, min(len(urls), runtime.GOMAXPROCS(0))))
	for i, raw := range urls {
		asset, ok := assets[raw]
		if !ok {
			if !blocked[raw] {
				missing++
			}
			continue
		}
		prepWG.Add(1)
		go func(idx int, rawData []byte) {
			defer prepWG.Done()
			workers <- struct{}{}
			defer func() { <-workers }()
			data, kind, err := previewImage(rawData)
			if err == nil && kind != "" {
				prepared[idx] = preparedImage{data: data, kind: kind, ok: true}
			}
		}(i, asset.Data)
	}
	prepWG.Wait()

	parts := make(map[string]string, len(urls))
	budget := htmlImageBudget
	for i, raw := range urls {
		if _, hasAsset := assets[raw]; !hasAsset {
			continue
		}
		p := prepared[i]
		if !p.ok || len(p.data) > budget {
			missing++
			continue
		}
		budget -= len(p.data)
		id := fmt.Sprintf("poste-remote-%d", i)
		parts[raw] = id
		letter.Attachments = append(letter.Attachments[:len(letter.Attachments):len(letter.Attachments)],
			mailbox.Attachment{ContentID: id, ContentType: "image/" + p.kind, Data: p.data})
	}
	for _, img := range images {
		src := mailbox.Clean(strings.TrimSpace(htmlmail.Attr(img, "src")))
		id, ok := parts[src]
		if !ok {
			continue
		}
		for i := range img.Attr {
			if img.Attr[i].Key == "src" {
				img.Attr[i].Val = "cid:" + id
			}
		}
	}
	var out strings.Builder
	if err := html.Render(&out, root); err != nil {
		return letter, len(urls)
	}
	letter.HTML = out.String()
	return letter, missing
}

// previewImage shrinks a fetched image to the preview's width, as JPEG when
// it has no transparency. Already-fitting compact images pass straight through
// without re-decoding or re-encoding.
func previewImage(data []byte) ([]byte, string, error) {
	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 || int64(cfg.Width)*int64(cfg.Height) > 16_000_000 {
		return nil, "", fmt.Errorf("unsupported image")
	}
	fits := cfg.Width <= htmlImagePixels && cfg.Height <= 2*htmlImagePixels
	if fits && (format == "jpeg" || (format == "png" && len(data) <= 512<<10)) {
		return data, format, nil
	}
	decoded, err := imaging.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, "", err
	}
	if !fits {
		decoded = fastFitImage(decoded, htmlImagePixels, 2*htmlImagePixels)
	}
	opaque := false
	if op, ok := decoded.(interface{ Opaque() bool }); ok && op.Opaque() {
		opaque = true
	}
	var out bytes.Buffer
	if opaque {
		if err := jpeg.Encode(&out, decoded, &jpeg.Options{Quality: 85}); err != nil {
			return nil, "", err
		}
		return out.Bytes(), "jpeg", nil
	}
	if fits && format == "png" {
		return data, "png", nil
	}
	if err := encodeFastPNG(&out, decoded); err != nil {
		return nil, "", err
	}
	return out.Bytes(), "png", nil
}
