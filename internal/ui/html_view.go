package ui

import (
	"context"
	"fmt"
	"strings"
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
	styledImages                []remoteImageRef
	styledWidth                 int
	styledFolded                bool
	styledPrivate               bool
	styledIcons                 bool
	// The last plain body read as Markdown, and its HTML ("" for none).
	markdownSource, markdownHTML string
}

type htmlResult struct {
	token                     int
	content, protocol, images string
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
		icons := remoteMessageKey(l) == m.remoteImages.messageKey && (m.remoteImages.loading || len(m.remoteImages.rendered) > 0)
		if m.html.styledSource != source || m.html.styledWidth != width || m.html.styledFolded != folded || m.html.styledPrivate != m.prefs.HideEmailAddresses || m.html.styledIcons != icons {
			m.html.styledSource, m.html.styledWidth, m.html.styledFolded = source, width, folded
			m.html.styledPrivate, m.html.styledIcons = m.prefs.HideEmailAddresses, icons
			doc := renderStyledHTMLIcons(source, width, folded, m.prefs.HideEmailAddresses, icons)
			m.html.styledContent, m.html.styledLinks, m.html.styledImages = doc.text, doc.links, doc.images
			m.html.styledDestinations = doc.destinations
		}
		if strings.TrimSpace(m.html.styledContent) != "" {
			m.readerLinks = append([]string(nil), m.html.styledLinks...)
			m.prepareRemoteImages(l, width, m.html.styledImages)
			if m.prefs.HideEmailAddresses {
				return resolveRemoteImageTokens(m.html.styledContent, m.html.styledImages, nil)
			}
			return resolveRemoteImageTokens(m.html.styledContent, m.html.styledImages, m.remoteImages.rendered)
		}
	}
	m.prepareRemoteImages(l, width, nil)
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
		return tea.Batch(m.renderImages(), m.loadRemoteImages(false))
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
	cells := htmlmail.Cells{Columns: max(10, m.readerWidth()-6), Aspect: cellAspect()}
	colors := htmlmail.Colors{Background: themeStyles().theme.Colors[0], Foreground: themeStyles().theme.Colors[1]}
	remote, store, folder := m.htmlRemoteImagesAllowed(l), m.store, m.folderPath()
	if remote {
		m.setStatus("Rendering original HTML locally · loading images", false)
	} else {
		m.setStatus("Rendering original HTML locally · remote images blocked", false)
	}
	return func() tea.Msg {
		defer cancel()
		images := "remote images blocked"
		if remote {
			fetchCtx, stop := context.WithTimeout(ctx, 12*time.Second)
			var missing int
			letter, missing = inlineRemoteImages(fetchCtx, letter, store, folder)
			stop()
			images = "images shown"
			if missing > 0 {
				images = fmt.Sprintf("%d image%s blocked", missing, plural(missing))
			}
		}
		snap, err := originalHTML.Render(ctx, letter, cells, folded, colors)
		if err != nil {
			return htmlResult{token: token, err: err}
		}
		img := placeSnapshot(snap, token)
		if img.err == nil && snap.Truncated {
			img.content += "\n\n" + themeStyles().quiet.Render("Long HTML preview shortened · H returns to text")
		}
		return htmlResult{token: token, content: img.content, protocol: img.protocol, images: images, err: img.err}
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
	m.imageProtocol = v.protocol
	m.updateBody()
	m.viewport.SetYOffset(max(0, m.thread.activeRow-4))
	m.setStatus("Original HTML · "+v.images+" · j/k scroll · H styled reader", false)
	return nil
}

// originalHTML renders every account's previews with one browser.
var originalHTML = &htmlmail.Renderer{}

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
