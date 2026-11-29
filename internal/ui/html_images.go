package ui

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"strings"
	"sync"

	"github.com/disintegration/imaging"

	"github.com/hacke-rc/poste/internal/account"
	"github.com/hacke-rc/poste/internal/htmlmail"
	"github.com/hacke-rc/poste/internal/mailbox"
	"golang.org/x/net/html"
)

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

// htmlRemoteImagesAllowed follows the Remote images setting: Always, a
// trusted sender, or images the reader already loaded on request with i.
func (m *Model) htmlRemoteImagesAllowed(l *mailbox.Letter) bool {
	if m.prefs.HideEmailAddresses || !m.prefs.RenderImages {
		return false
	}
	switch m.prefs.RemoteImages {
	case account.RemoteImagesAlways:
		return true
	case account.RemoteImagesTrusted:
		if m.trustedImageSender(l) {
			return true
		}
	case account.RemoteImagesNever:
		return false
	}
	return remoteMessageKey(l) == m.remoteImages.messageKey && len(m.remoteImages.rendered) > 0
}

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
		if n.Type == html.ElementNode && n.Data == "img" {
			src := mailbox.Clean(strings.TrimSpace(htmlmail.Attr(n, "src")))
			if remoteImageURL(src) && (seen[src] || len(urls) < maxHTMLRemoteImages) {
				images = append(images, n)
				if !seen[src] {
					seen[src] = true
					urls = append(urls, src)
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
	client := remoteImageClient()
	defer client.CloseIdleConnections()
	var mu sync.Mutex
	var wg sync.WaitGroup
	slots := make(chan struct{}, 6)
	for _, raw := range urls {
		if _, ok := assets[raw]; ok {
			continue
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			slots <- struct{}{}
			defer func() { <-slots }()
			if asset, err := fetchRemoteImage(ctx, client, raw); err == nil {
				mu.Lock()
				assets[raw] = asset
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	if store != nil && len(assets) > fetched {
		saved := make([]mailbox.RemoteImage, 0, len(assets))
		for _, asset := range assets {
			saved = append(saved, asset)
		}
		store.SaveRemoteImages(folder, letter.Message, saved)
	}

	missing := 0
	for _, raw := range urls {
		if _, ok := assets[raw]; !ok {
			missing++
		}
	}
	parts := make(map[string]string)
	budget := htmlImageBudget
	for i, raw := range urls {
		asset, ok := assets[raw]
		if !ok {
			continue
		}
		data, err := previewImage(asset.Data)
		if err != nil || len(data) > budget {
			missing++
			continue
		}
		budget -= len(data)
		id := fmt.Sprintf("poste-remote-%d", i)
		parts[raw] = id
		letter.Attachments = append(letter.Attachments[:len(letter.Attachments):len(letter.Attachments)],
			mailbox.Attachment{ContentID: id, ContentType: "image/" + imageKind(data), Data: data})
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
// it has no transparency.
func previewImage(data []byte) ([]byte, error) {
	decoded, err := imaging.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	decoded = imaging.Fit(decoded, htmlImagePixels, 2*htmlImagePixels, imaging.Lanczos)
	format := imaging.PNG
	if opaque, ok := decoded.(interface{ Opaque() bool }); ok && opaque.Opaque() {
		format = imaging.JPEG
	}
	var out bytes.Buffer
	if err := imaging.Encode(&out, decoded, format, imaging.JPEGQuality(85)); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

func imageKind(data []byte) string {
	_, kind, _ := image.DecodeConfig(bytes.NewReader(data))
	return kind
}
