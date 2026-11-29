package ui

import (
	"bytes"
	"context"
	"crypto/tls"
	"fmt"
	"image"
	"io"
	"math"
	"net"
	"net/http"
	"net/url"
	"slices"
	"sort"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/disintegration/imaging"
	"github.com/hacke-rc/poste/internal/account"
	"github.com/hacke-rc/poste/internal/mailbox"
	_ "golang.org/x/image/webp"
)

const (
	maxRemoteImages     = 6
	maxRemoteImageBytes = 5 << 20
	remoteImageMarker   = "\x1b]777;poste-remote-image;"
)

type remoteImageRef struct {
	URL, Alt string
	// Width and Height are the CSS pixels the sender declared, 0 when unset.
	Width, Height int
	// Inline is an icon drawn within a line of text, Cols cells wide and one
	// row high; see iconCells.
	Inline bool
	Cols   int
}

// maxIconPixels is the largest declared size drawn as an icon in the line.
const maxIconPixels = 32

// iconCells reports whether an image the sender declared is an icon, a
// picture small enough to sit within a line of text, and how many cells wide
// it is there. A cell is about twice as high as it is wide.
func iconCells(width, height int) (int, bool) {
	if width == 0 && height == 0 || width > maxIconPixels || height > maxIconPixels {
		return 0, false
	}
	if width == 0 || height == 0 {
		return 2, true // A lone dimension: most icons are square.
	}
	return min(4, max(1, int(math.Round(2*float64(width)/float64(height))))), true
}

// A terminal cell is roughly this many CSS pixels at an ordinary font size,
// and an image the sender gave no size is drawn at most unsizedImagePixels.
const (
	cellCSSWidth       = 9
	cellCSSHeight      = 18
	unsizedImagePixels = 120
	maxRemoteImageRows = 10
)

// remoteImageCells is the box, in cells, for an image of cfg's pixels: the
// size the sender declared when there is one, else small. Mail images are
// often drawn at two or three times the size they are meant to show.
func remoteImageCells(ref remoteImageRef, cfg image.Config, maxCols int) (cols, rows int) {
	w, h := float64(cfg.Width), float64(cfg.Height)
	switch {
	case ref.Width > 0 && ref.Height > 0:
		w, h = float64(ref.Width), float64(ref.Height)
	case ref.Width > 0:
		w, h = float64(ref.Width), h*float64(ref.Width)/w
	case ref.Height > 0:
		w, h = w*float64(ref.Height)/h, float64(ref.Height)
	default:
		if scale := unsizedImagePixels / max(w, h); scale < 1 {
			w, h = w*scale, h*scale
		}
	}
	cols = min(max(2, int(math.Ceil(w/cellCSSWidth))), max(2, maxCols))
	rows = min(max(1, int(math.Ceil(h/cellCSSHeight))), maxRemoteImageRows)
	return cols, rows
}

type remoteImageView struct {
	token, width        int
	messageKey, source  string
	refs                []remoteImageRef
	rendered            map[string]string
	protocol            string
	loading, loadedOnce bool
	cancel              context.CancelFunc
}

type remoteImageResult struct {
	token            int
	rendered         map[string]string
	protocol, notice string
	assets           []mailbox.RemoteImage
	loaded, blocked  int
	err              error
}

func remoteImageToken(index int) string {
	// A private-use cell keeps otherwise empty image-only nodes alive through
	// HTML whitespace compaction. It is always replaced before the reader draws.
	return fmt.Sprintf("%s%d\a\ue000", remoteImageMarker, index)
}

// inlineImageToken holds an icon's place in a line: as many private-use
// cells as the icon takes, so text wraps around it at its real width.
func inlineImageToken(index, cols int) string {
	return fmt.Sprintf("%s%d\a%s", remoteImageMarker, index, strings.Repeat("\ue000", cols))
}

func (ref remoteImageRef) token(index int) string {
	if ref.Inline {
		return inlineImageToken(index, ref.Cols)
	}
	return remoteImageToken(index)
}

func remoteImageURL(raw string) bool {
	if len(raw) == 0 || len(raw) > 2048 {
		return false
	}
	u, err := url.Parse(raw)
	return err == nil && u.Scheme == "https" && u.Host != "" && u.User == nil
}

func resolveRemoteImageTokens(text string, refs []remoteImageRef, rendered map[string]string) string {
	for i, ref := range refs {
		picture, ok := rendered[ref.URL]
		if ref.Inline && !ok {
			// Until it loads, the icon's cells stay blank, so the text
			// beside it keeps its place.
			picture = strings.Repeat(" ", ref.Cols)
		}
		text = strings.ReplaceAll(text, ref.token(i), picture)
		// Laid out without icons, an icon stands as a block of its own.
		text = strings.ReplaceAll(text, remoteImageToken(i), rendered[ref.URL])
	}
	// Hidden images should not leave tall blank gaps in the message.
	return compactHTML(text)
}

func remoteMessageKey(l *mailbox.Letter) string {
	if l == nil {
		return ""
	}
	return fmt.Sprintf("%d:%d:%s", l.Validity, l.UID, l.MessageID)
}

func (m *Model) prepareRemoteImages(l *mailbox.Letter, width int, refs []remoteImageRef) {
	key := remoteMessageKey(l)
	if m.remoteImages.messageKey == key && m.remoteImages.source == l.HTML && m.remoteImages.width == width {
		m.remoteImages.refs = append([]remoteImageRef(nil), refs...)
		return
	}
	if m.remoteImages.cancel != nil {
		m.remoteImages.cancel()
	}
	token := m.remoteImages.token + 1
	m.remoteImages = remoteImageView{
		token:      token,
		width:      width,
		messageKey: key,
		source:     l.HTML,
		refs:       append([]remoteImageRef(nil), refs...),
	}
}

func (m *Model) resetRemoteImages() {
	if m.remoteImages.cancel != nil {
		m.remoteImages.cancel()
	}
	token := m.remoteImages.token + 1
	m.remoteImages = remoteImageView{token: token}
}

func (m Model) trustedImageSender(l *mailbox.Letter) bool {
	if l == nil {
		return false
	}
	sender := strings.ToLower(strings.TrimSpace(l.Address))
	for _, trusted := range m.prefs.TrustedImageSenders[strings.ToLower(m.email)] {
		if strings.EqualFold(trusted, sender) {
			return true
		}
	}
	return false
}

func (m *Model) loadRemoteImages(manual bool) tea.Cmd {
	return m.startRemoteImageLoad(manual, false)
}

func (m *Model) reloadRemoteImages(loadedBeforeResize bool) tea.Cmd {
	return m.startRemoteImageLoad(false, loadedBeforeResize)
}

// remoteImageLoadTarget keeps eligibility checks separate from starting work.
// An empty notice is a silent denial, including already-loaded/loading images.
func (m *Model) remoteImageLoadTarget(manual, force bool) (letter *mailbox.Letter, notice string, failure bool) {
	if m.prefs.HideEmailAddresses {
		return nil, "Images are hidden while Hide email addresses is enabled in Settings → Appearance", false
	}
	if !m.prefs.RenderImages {
		return nil, "Enable Image rendering in Settings → Reading first", false
	}
	l := m.visibleLetter()
	if l == nil || len(m.remoteImages.refs) == 0 || m.html.original {
		return nil, "This email has no remote images", false
	}
	if !kittyEnabled() {
		return nil, "Remote image preview needs a direct Kitty terminal", true
	}
	if m.prefs.RemoteImages == account.RemoteImagesNever {
		return nil, "Remote images are disabled in Settings → Reading", false
	}
	// The text reader loads remote images only when asked with i; the
	// original HTML view (H) loads them by the Remote images setting.
	if !manual && !force {
		return nil, "", false
	}
	if m.remoteImages.loading || len(m.remoteImages.rendered) > 0 {
		return nil, "", false
	}
	return l, "", false
}

func (m *Model) startRemoteImageLoad(manual, force bool) tea.Cmd {
	l, notice, failure := m.remoteImageLoadTarget(manual, force)
	if l == nil {
		if manual && notice != "" {
			m.setStatus(notice, failure)
		}
		return nil
	}
	m.remoteImages.token++
	m.remoteImages.loading = true
	token := m.remoteImages.token
	refs := append([]remoteImageRef(nil), m.remoteImages.refs...)
	store, folder, letter, width := m.store, m.folderPath(), *l, m.remoteImages.width
	if manual {
		m.setStatus(fmt.Sprintf("Loading %d remote image%s…", len(refs), plural(len(refs))), false)
	}
	ctx, cancel := context.WithCancel(context.Background())
	m.remoteImages.cancel = cancel
	return func() tea.Msg {
		defer cancel()
		return loadRemoteImageResult(ctx, token, refs, store, folder, letter, width)
	}
}

func (m *Model) acceptRemoteImages(v remoteImageResult) tea.Cmd {
	if m.prefs.HideEmailAddresses || !m.prefs.RenderImages || v.token != m.remoteImages.token {
		return nil
	}
	m.remoteImages.loading = false
	m.remoteImages.loadedOnce = v.loaded > 0
	m.remoteImages.rendered = v.rendered
	m.remoteImages.protocol = v.protocol
	m.updateBody()
	if v.err != nil {
		m.setStatus(v.notice+" · "+v.err.Error(), true)
	} else {
		m.setStatus(v.notice, false)
	}
	return nil
}

// count writes n with its noun, or nothing when n is zero, so a status
// never lists things that did not happen.
func count(n int, one, many string) string {
	switch n {
	case 0:
		return ""
	case 1:
		return "1 " + one
	}
	return fmt.Sprintf("%d %s", n, many)
}

// statusCounts joins the parts of a status that have something to say.
func statusCounts(parts ...string) string {
	return strings.Join(slices.DeleteFunc(parts, func(s string) bool { return s == "" }), " · ")
}

func plural(n int) string {
	if n == 1 {
		return ""
	}
	return "s"
}

func loadRemoteImageResult(parent context.Context, token int, refs []remoteImageRef, store *mailbox.Store, folder string, letter mailbox.Letter, width int) remoteImageResult {
	ctx, cancel := context.WithTimeout(parent, 35*time.Second)
	defer cancel()
	result := remoteImageResult{token: token, rendered: make(map[string]string)}
	assetsByURL := make(map[string]mailbox.RemoteImage)
	if store != nil {
		if cached, err := store.RemoteImages(folder, letter.Message); err == nil {
			for _, asset := range cached {
				if remoteImageURL(asset.URL) && len(asset.Data) <= maxRemoteImageBytes {
					assetsByURL[asset.URL] = asset
				}
			}
		}
	}
	client := remoteImageClient()
	defer client.CloseIdleConnections()
	for _, ref := range refs {
		if _, ok := assetsByURL[ref.URL]; ok {
			continue
		}
		asset, err := fetchRemoteImage(ctx, client, ref.URL)
		if err != nil {
			result.blocked++
			continue
		}
		assetsByURL[ref.URL] = asset
	}
	for index, ref := range refs {
		asset, ok := assetsByURL[ref.URL]
		if !ok {
			continue
		}
		cfg, _, err := image.DecodeConfig(bytes.NewReader(asset.Data))
		if err != nil {
			result.blocked++
			continue
		}
		imageWidth, imageHeight := remoteImageCells(ref, cfg, width)
		if ref.Inline {
			imageWidth, imageHeight = ref.Cols, 1
		}
		part := renderImagePart(ctx, mailbox.Attachment{Data: asset.Data, ContentType: asset.ContentType}, graphicsID+8+uint32(index), imageWidth, imageHeight)
		if part.err != nil {
			result.err = part.err
			result.blocked++
			continue
		}
		result.protocol += part.protocol
		if ref.Inline {
			// One row, padded to the cells the text left for it.
			line, _, _ := strings.Cut(part.content, "\n")
			part.content = line + strings.Repeat(" ", max(0, ref.Cols-ansi.StringWidth(line)))
		}
		result.rendered[ref.URL] = part.content
		result.assets = append(result.assets, asset)
		result.loaded++
	}
	if store != nil && len(result.assets) > 0 {
		store.SaveRemoteImages(folder, letter.Message, result.assets)
	}
	result.notice = fmt.Sprintf("Loaded %d remote image%s", result.loaded, plural(result.loaded))
	if result.blocked > 0 {
		result.notice += fmt.Sprintf(" · %d blocked", result.blocked)
	}
	return result
}

func fetchRemoteImage(ctx context.Context, client *http.Client, raw string) (mailbox.RemoteImage, error) {
	if !remoteImageURL(raw) {
		return mailbox.RemoteImage{}, fmt.Errorf("unsupported image URL")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, raw, nil)
	if err != nil {
		return mailbox.RemoteImage{}, err
	}
	req.Header.Set("Accept", "image/avif,image/webp,image/png,image/jpeg,image/gif")
	req.Header.Set("User-Agent", "Poste/remote-image")
	response, err := client.Do(req)
	if err != nil {
		return mailbox.RemoteImage{}, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return mailbox.RemoteImage{}, fmt.Errorf("image returned %s", response.Status)
	}
	if response.ContentLength > maxRemoteImageBytes {
		return mailbox.RemoteImage{}, fmt.Errorf("image exceeds 5 MiB")
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, maxRemoteImageBytes+1))
	if err != nil {
		return mailbox.RemoteImage{}, err
	}
	if len(data) == 0 || len(data) > maxRemoteImageBytes {
		return mailbox.RemoteImage{}, fmt.Errorf("image exceeds 5 MiB")
	}
	normalized, err := normalizeRemoteImage(data)
	if err != nil {
		return mailbox.RemoteImage{}, err
	}
	return mailbox.RemoteImage{URL: raw, ContentType: "image/png", Data: normalized, Saved: time.Now()}, nil
}

// normalizeRemoteImage delegates format decoding, EXIF orientation, resizing,
// and PNG encoding to imaging. DecodeConfig is used only as a cheap allocation
// guard before the framework performs a full decode of untrusted bytes.
func normalizeRemoteImage(data []byte) ([]byte, error) {
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 {
		return nil, fmt.Errorf("unsupported image")
	}
	if cfg.Width <= 2 && cfg.Height <= 2 {
		return nil, fmt.Errorf("tracking pixel blocked")
	}
	if int64(cfg.Width)*int64(cfg.Height) > 16_000_000 {
		return nil, fmt.Errorf("image dimensions are too large")
	}
	decoded, err := imaging.Decode(bytes.NewReader(data), imaging.AutoOrientation(true))
	if err != nil {
		return nil, fmt.Errorf("unsupported image")
	}
	decoded = imaging.Fit(decoded, 1600, 1600, imaging.Lanczos)
	var output bytes.Buffer
	if err = imaging.Encode(&output, decoded, imaging.PNG); err != nil {
		return nil, fmt.Errorf("could not normalize image")
	}
	if output.Len() > maxRemoteImageBytes {
		return nil, fmt.Errorf("normalized image exceeds 5 MiB")
	}
	return output.Bytes(), nil
}

func remoteImageClient() *http.Client {
	dialer := &net.Dialer{Timeout: 8 * time.Second, KeepAlive: 15 * time.Second}
	transport := &http.Transport{
		Proxy:               nil,
		ForceAttemptHTTP2:   true,
		TLSHandshakeTimeout: 8 * time.Second,
		TLSClientConfig:     &tls.Config{MinVersion: tls.VersionTLS12},
		DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(address)
			if err != nil {
				return nil, err
			}
			if strings.EqualFold(host, "localhost") {
				return nil, fmt.Errorf("private image host blocked")
			}
			resolved, err := net.DefaultResolver.LookupIPAddr(ctx, host)
			if err != nil || len(resolved) == 0 {
				return nil, fmt.Errorf("image host lookup failed")
			}
			for _, candidate := range resolved {
				if unsafeRemoteIP(candidate.IP) {
					return nil, fmt.Errorf("private image host blocked")
				}
			}
			var lastErr error
			for _, candidate := range resolved {
				connection, dialErr := dialer.DialContext(ctx, network, net.JoinHostPort(candidate.IP.String(), port))
				if dialErr == nil {
					return connection, nil
				}
				lastErr = dialErr
			}
			return nil, lastErr
		},
	}
	return &http.Client{
		Transport: transport,
		Timeout:   12 * time.Second,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			req.Header.Del("Referer")
			if len(via) >= 3 || !remoteImageURL(req.URL.String()) {
				return fmt.Errorf("unsafe image redirect blocked")
			}
			return nil
		},
	}
}

func unsafeRemoteIP(ip net.IP) bool {
	return ip == nil || ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsUnspecified() || ip.IsMulticast()
}

func (m *Model) toggleTrustedImageSender() tea.Cmd {
	if !m.prefs.RenderImages {
		m.setStatus("Enable Image rendering in Settings → Reading first", false)
		return nil
	}
	l := m.visibleLetter()
	if l == nil || len(m.remoteImages.refs) == 0 {
		m.setStatus("This email has no remote images", false)
		return nil
	}
	sender := strings.ToLower(strings.TrimSpace(l.Address))
	if sender == "" {
		m.setStatus("This sender has no usable address", true)
		return nil
	}
	if m.prefs.TrustedImageSenders == nil {
		m.prefs.TrustedImageSenders = make(map[string][]string)
	}
	accountKey := strings.ToLower(m.email)
	trusted := append([]string(nil), m.prefs.TrustedImageSenders[accountKey]...)
	removed := false
	for i, value := range trusted {
		if strings.EqualFold(value, sender) {
			trusted = append(trusted[:i], trusted[i+1:]...)
			removed = true
			break
		}
	}
	if removed {
		m.prefs.TrustedImageSenders[accountKey] = trusted
		m.remoteImages.token++
		m.remoteImages.loading = false
		m.remoteImages.rendered = nil
		m.remoteImages.protocol = ""
		m.remoteImages.loadedOnce = false
		m.updateBody()
		m.setStatus("Remote images no longer trusted for "+sender, false)
	} else {
		trusted = append(trusted, sender)
		sort.Strings(trusted)
		m.prefs.TrustedImageSenders[accountKey] = trusted
		if m.prefs.RemoteImages != account.RemoteImagesAlways {
			m.prefs.RemoteImages = account.RemoteImagesTrusted
		}
		m.setStatus("Trusted remote images from "+sender, false)
	}
	if err := account.SavePreferences(m.prefs); err != nil {
		m.setStatus("Could not save image trust: "+err.Error(), true)
		return nil
	}
	if removed {
		return nil
	}
	return m.loadRemoteImages(true)
}
