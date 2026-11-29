package ui

import (
	"context"
	"crypto/sha256"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/hacke-rc/poste/internal/htmlmail"
	"github.com/hacke-rc/poste/internal/mailbox"
)

type htmlView struct {
	original, loading           bool
	token, textOffset           int
	content                     string
	cancel                      context.CancelFunc
	styledSource, styledContent string
	styledLinks                 []string
	styledDestinations          linkDestinations
	styledWidth                 int
	styledFolded                bool
	styledPrivate               bool
	// The last plain body read as Markdown, and its HTML ("" for none).
	markdownSource, markdownHTML string
	// The shown picture's links and text, without its tiles; how many rows
	// of cells it covers, and the line of the reader's content it starts on.
	picture                  htmlmail.Snapshot
	pictureRows, pictureLine int
}

type htmlResult struct {
	token                     int
	content, protocol, images string
	picture                   htmlmail.Snapshot
	pictureRows               int
	err                       error
}

func (m *Model) resetHTML() {
	if m.html.cancel != nil {
		m.html.cancel()
	}
	m.html = htmlView{token: m.html.token + 1}
}

func (m *Model) styledBody(l *mailbox.Letter) string {
	width, folded := m.viewport.Width(), m.thread.open && !m.showQuotes
	m.readerLinks = nil
	source := l.HTML
	if source == "" && l.Body != "" && m.prefs.RenderMarkdown {
		if m.html.markdownSource != l.Body {
			m.html.markdownSource, m.html.markdownHTML = l.Body, markdownHTML(l.Body)
		}
		source = m.html.markdownHTML
	}
	if source != "" {
		if m.html.styledSource != source || m.html.styledWidth != width || m.html.styledFolded != folded || m.html.styledPrivate != m.prefs.HideEmailAddresses {
			m.html.styledSource, m.html.styledWidth, m.html.styledFolded = source, width, folded
			m.html.styledPrivate = m.prefs.HideEmailAddresses
			doc := renderStyledHTML(source, width, folded, m.prefs.HideEmailAddresses)
			m.html.styledContent, m.html.styledLinks = doc.text, doc.links
			m.html.styledDestinations = doc.destinations
		}
		if strings.TrimSpace(m.html.styledContent) != "" {
			m.readerLinks = append([]string(nil), m.html.styledLinks...)
			return m.html.styledContent
		}
	}
	return renderReply(m.privateText(l.Body), width, folded)
}

func (m *Model) toggleHTML() tea.Cmd {
	if m.prefs.HideEmailAddresses {
		m.setStatus("Original HTML is hidden while Hide email addresses is on", false)
		return nil
	}
	if m.html.original {
		offset := m.html.textOffset
		m.resetHTML()
		m.updateBody()
		m.viewport.SetYOffset(offset)
		m.setStatus("Styled reader · H original design", false)
		return m.renderImages()
	}
	l := m.visibleLetter()
	if l == nil || m.reading || m.thread.reading {
		return nil
	}
	if l.HTML == "" {
		status := "This message has no HTML version"
		if !l.HTMLKnown {
			status = "Cached text only · R reconnects and loads the HTML version"
		}
		m.setStatus(status, false)
		return nil
	}
	if !kittyEnabled() {
		m.setStatus("Original HTML needs a direct Kitty terminal · the styled reader works here", false)
		return nil
	}
	m.clearReaderFind()
	m.html.original = true
	m.html.textOffset = m.viewport.YOffset()
	m.focus = paneReader
	return m.renderHTML()
}

func (m *Model) renderHTML() tea.Cmd {
	l := m.visibleLetter()
	if m.prefs.HideEmailAddresses || !kittyEnabled() || l == nil || !m.html.original || m.attachments.open {
		return nil
	}
	if m.html.cancel != nil {
		m.html.cancel()
	}
	m.html.token++
	m.html.loading = true
	m.html.content = ""
	m.resetImages()
	m.updateBody() // Keep styled text on screen while Chromium renders.
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	m.html.cancel = cancel
	letter, token, folded := *l, m.html.token, m.thread.open && !m.showQuotes
	cells := htmlmail.Cells{Columns: max(10, m.readerWidth()-6), Aspect: cellAspect(), Scale: cellScale()}
	colors := htmlmail.Colors{Background: themeStyles().theme.Colors[0], Foreground: themeStyles().theme.Colors[1]}
	store, folder := m.store, m.folderPath()
	cacheKey := htmlPreviewKey(letter, cells, folded, colors)
	if cached, ok := placedHTML.get(cacheKey); ok {
		return func() tea.Msg {
			defer cancel()
			cached.token = token
			return cached
		}
	}
	m.setStatus("Rendering original HTML locally · loading images", false)
	return func() tea.Msg {
		defer cancel()
		fetchCtx, stop := context.WithTimeout(ctx, 12*time.Second)
		letter, missing := inlineRemoteImages(fetchCtx, letter, store, folder)
		stop()
		images := "images shown"
		if missing > 0 {
			images = fmt.Sprintf("%d image%s not loaded", missing, plural(missing))
		}
		snap, err := originalHTML.Render(ctx, letter, cells, folded, colors)
		if err != nil {
			return htmlResult{token: token, err: err}
		}
		img := placeSnapshot(snap, token)
		if img.err == nil && snap.Truncated {
			img.content += "\n\n" + themeStyles().quiet.Render("Long HTML preview shortened · H returns to text")
		}
		rows := 0
		for _, tile := range snap.Tiles {
			rows += tile.Rows
		}
		snap.Tiles = nil
		res := htmlResult{token: token, content: img.content, protocol: img.protocol, images: images, picture: snap, pictureRows: rows, err: img.err}
		if res.err == nil && missing == 0 {
			placedHTML.put(cacheKey, res)
		}
		return res
	}
}

func (m *Model) acceptHTML(v htmlResult) tea.Cmd {
	if m.prefs.HideEmailAddresses || !kittyEnabled() || !m.html.original || v.token != m.html.token || m.attachments.open {
		return nil
	}
	m.html.loading = false
	if v.err != nil {
		m.html.original = false
		m.html.content = ""
		m.setStatus(fmt.Sprintf("%s · showing styled text", v.err), true)
		m.updateBody()
		return m.renderImages()
	}
	m.html.content = v.content
	m.html.picture, m.html.pictureRows = v.picture, v.pictureRows
	m.imageProtocol = v.protocol
	m.updateBody()
	m.viewport.SetYOffset(max(0, m.thread.activeRow-4))
	m.setStatus("Original HTML · "+v.images+" · click links · drag to copy · H styled reader", false)
	return nil
}

// originalHTML renders every account's previews with one browser.
var originalHTML = &htmlmail.Renderer{}

// placedHTML remembers recent placed Original HTML previews (both their Kitty
// transmission payload and placeholder grid) so reopening a message, toggling
// H, or closing a popup skips remote-image processing, Chromium rendering, and
// base64 encoding completely.
var placedHTML = &htmlResultCache{maxEntries: 8, maxBytes: 48 << 20}

type htmlResultCache struct {
	mu         sync.Mutex
	maxEntries int
	maxBytes   int
	bytes      int
	order      [][32]byte
	entries    map[[32]byte]htmlResult
}

func htmlPreviewKey(letter mailbox.Letter, cells htmlmail.Cells, folded bool, colors htmlmail.Colors) [32]byte {
	h := sha256.New()
	fmt.Fprintf(h, "%d\x00%g\x00%d\x00%v\x00%s\x00%s\x00", cells.Columns, cells.Aspect, cells.Scale, folded, colors.Background, colors.Foreground)
	_, _ = io.WriteString(h, letter.HTML)
	for _, a := range letter.Attachments {
		if a.ContentID != "" {
			fmt.Fprintf(h, "\x00%s\x00%d\x00", a.ContentID, len(a.Data))
			_, _ = h.Write(a.Data)
		}
	}
	var key [32]byte
	h.Sum(key[:0])
	return key
}

func (c *htmlResultCache) get(key [32]byte) (htmlResult, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	res, ok := c.entries[key]
	if !ok {
		return htmlResult{}, false
	}
	// Move to MRU end.
	for i, k := range c.order {
		if k == key {
			c.order = append(append(c.order[:i], c.order[i+1:]...), key)
			break
		}
	}
	return res, true
}

func (c *htmlResultCache) put(key [32]byte, res htmlResult) {
	size := len(res.content) + len(res.protocol)
	if size > c.maxBytes {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries == nil {
		c.entries = make(map[[32]byte]htmlResult, c.maxEntries)
	}
	if _, exists := c.entries[key]; exists {
		return
	}
	for len(c.order) > 0 && (len(c.order) >= c.maxEntries || c.bytes+size > c.maxBytes) {
		old := c.order[0]
		c.order = c.order[1:]
		if prev, ok := c.entries[old]; ok {
			c.bytes -= len(prev.content) + len(prev.protocol)
			delete(c.entries, old)
		}
	}
	c.entries[key] = res
	c.order = append(c.order, key)
	c.bytes += size
}

// CloseOriginalHTML stops the preview browser, if one is running, and removes
// its temporary profile. Quitting does not wait long for it: a browser that
// hangs while starting holds the renderer for up to 20 s. That one leaves its
// profile behind, and outlives Poste where the system does not end a child
// with its parent, as Linux does.
func CloseOriginalHTML() {
	closed := make(chan struct{})
	go func() {
		originalHTML.Close()
		close(closed)
	}()
	select {
	case <-closed:
	case <-time.After(2 * time.Second):
	}
}
