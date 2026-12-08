package ui

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	"image/png"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/disintegration/imaging"
	"github.com/hacke-rc/poste/internal/mailbox"
)

type pngEncoderPool struct {
	pool sync.Pool
}

func (p *pngEncoderPool) Get() *png.EncoderBuffer {
	if buf, ok := p.pool.Get().(*png.EncoderBuffer); ok {
		return buf
	}
	return nil
}

func (p *pngEncoderPool) Put(buf *png.EncoderBuffer) {
	p.pool.Put(buf)
}

var fastPNGEncoder = png.Encoder{
	CompressionLevel: png.BestSpeed,
	BufferPool:       &pngEncoderPool{},
}

func encodeFastPNG(w io.Writer, img image.Image) error {
	return fastPNGEncoder.Encode(w, img)
}

var renderedImages = newByteLRU[imageCacheKey, imageResult](16, 12<<20)

type imageCacheKey struct {
	hash          [32]byte
	name          string
	id            uint32
	width, height int
	cw, ch        int
}

var graphicsID = func() uint32 {
	var b [4]byte
	_, _ = rand.Read(b[:])
	return (binary.LittleEndian.Uint32(b[:]) & 0x7fffff) + 1000
}()
var graphicsEscape = regexp.MustCompile("\x1b_G[^\x1b]*\x1b\\\\")
var sgrEscape = regexp.MustCompile("\x1b\\[[0-9;:]*m")

type graphicsState struct {
	sent                string
	hasSelectionOverlay bool
}

type imageResult struct {
	token             int
	protocol, content string
	err               error
}

// activeImageProtocol is the Kitty graphics transmission sequence that matches
// what the current screen shows, or ClearImages() when graphics must not show.
func (m Model) activeImageProtocol() string {
	if !kittyEnabled() {
		return ""
	}
	if m.prefs.HideEmailAddresses ||
		m.hasModal() ||
		m.width < 60 || m.height < 18 ||
		m.mode != modeMail ||
		m.searching {
		return ClearImages()
	}
	return m.imageProtocol
}

// syncGraphics transmits Kitty graphics changes once via tea.Raw instead of
// embedding multi-megabyte graphics commands in every rendered frame.
func (m *Model) syncGraphics() tea.Cmd {
	if !kittyEnabled() || m.graphics == nil {
		return nil
	}
	want := m.activeImageProtocol()
	clearOverlay := m.graphics.hasSelectionOverlay && (!m.selection.active || !m.selection.picture || !m.selection.dragged)
	if want == m.graphics.sent {
		if clearOverlay {
			m.graphics.hasSelectionOverlay = false
			return tea.Raw(clearPictureHighlight())
		}
		return nil
	}
	clear := ClearImages()
	if m.graphics.sent == "" && (want == "" || want == clear) {
		m.graphics.sent = want
		if clearOverlay {
			m.graphics.hasSelectionOverlay = false
			return tea.Raw(clearPictureHighlight())
		}
		return nil
	}
	if want == "" {
		if m.graphics.sent == clear {
			m.graphics.sent = ""
			if clearOverlay {
				m.graphics.hasSelectionOverlay = false
				return tea.Raw(clearPictureHighlight())
			}
			return nil
		}
		m.graphics.sent = clear
		m.graphics.hasSelectionOverlay = false
		return tea.Raw(clear)
	}
	m.graphics.sent = want
	if strings.Contains(want, clearPictureHighlight()) {
		m.graphics.hasSelectionOverlay = false
	} else if clearOverlay {
		m.graphics.hasSelectionOverlay = false
		return tea.Raw(want + clearPictureHighlight())
	}
	return tea.Raw(want)
}

// kittyEnabled reports whether the terminal shows pictures with Kitty's
// graphics protocol and its Unicode placeholders: Kitty itself, or Ghostty,
// which speaks the same protocol. tmux passes neither through.
func kittyEnabled() bool {
	term := os.Getenv("TERM")
	graphics := term == "xterm-kitty" || os.Getenv("KITTY_WINDOW_ID") != "" || term == "xterm-ghostty" || os.Getenv("TERM_PROGRAM") == "ghostty"
	return graphics && os.Getenv("TMUX") == "" && os.Getenv("POSTE_NO_IMAGES") == ""
}

// KittyGraphics reports whether poste shows pictures with Kitty's graphics
// protocol.
func KittyGraphics() bool { return kittyEnabled() }

func lookPathKitty(name string) (string, error) {
	if path, err := exec.LookPath(name); err == nil {
		return path, nil
	}
	if runtime.GOOS == "darwin" {
		bases := []string{"/Applications"}
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			bases = append(bases, filepath.Join(home, "Applications"))
		}
		for _, base := range bases {
			candidate := filepath.Join(base, "kitty.app", "Contents", "MacOS", name)
			if info, err := os.Stat(candidate); err == nil && !info.IsDir() && info.Mode()&0o111 != 0 {
				return candidate, nil
			}
		}
	}
	return "", &exec.Error{Name: name, Err: exec.ErrNotFound}
}

func KittyTextSizingAvailable() bool {
	if !kittyEnabled() || os.Getenv("POSTE_NO_TEXT_SIZING") != "" {
		return false
	}
	// Kitty sets no TERM_PROGRAM. Terminals that do, such as tern, may claim
	// xterm-kitty and inherit KITTY_WINDOW_ID while honoring OSC 66's width
	// but not its scale, which spreads normal-size title text across gaps.
	// Ghostty shows pictures but is not trusted with OSC 66 either, even
	// where sudo has dropped its TERM_PROGRAM.
	if program := os.Getenv("TERM_PROGRAM"); program != "" && program != "kitty" || os.Getenv("TERM") == "xterm-ghostty" {
		return false
	}
	kittyPath, err := lookPathKitty("kitty")
	if err != nil {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	b, err := exec.CommandContext(ctx, kittyPath, "--version").Output()
	var major, minor int
	_, parseErr := fmt.Sscanf(string(b), "kitty %d.%d", &major, &minor)
	return err == nil && parseErr == nil && (major > 0 || minor >= 40)
}
func ClearImages() string {
	if !kittyEnabled() {
		return ""
	}
	var b strings.Builder
	for i := uint32(0); i < 24; i++ {
		fmt.Fprintf(&b, "\x1b_Ga=d,d=I,i=%d,q=2\x1b\\", graphicsID+i)
	}
	return b.String() + clearPictureHighlight()
}
func (m Model) imagesEnabled() bool {
	return !m.prefs.HideEmailAddresses && m.prefs.RenderImages && kittyEnabled()
}

// resetImages invalidates inline renders and clears their terminal graphics.
// Callers that retain an HTML/attachment preview must keep their partial reset.
func (m *Model) resetImages() {
	m.imageToken++
	m.imageContent = ""
	m.imageProtocol = ClearImages()
}

// resetPrivacyPreviews invalidates display-only content when the privacy setting
// changes. The caller rebuilds the message body after restoring its preferences.
func (m *Model) resetPrivacyPreviews() tea.Cmd {
	m.resetHTML()
	m.resetImages()
	if m.attachments.cancel != nil {
		m.attachments.cancel()
	}
	m.attachments.token++
	m.attachments.reading = false
	m.attachments.viewport.SetContent("")
	if m.attachments.open && m.attachments.selected >= 0 && m.attachments.selected < len(m.attachments.parts) {
		return m.loadAttachment()
	}
	return nil
}

func (m *Model) renderImages() tea.Cmd {
	if m.attachments.open {
		return nil
	}
	if m.html.original {
		return m.renderHTML()
	}
	m.resetImages()
	if !m.imagesEnabled() {
		return nil
	}
	if m.attachmentSidebarWidth() > 0 {
		return nil
	}
	l := m.visibleLetter()
	if !kittyEnabled() || l == nil {
		return nil
	}
	attachments := l.Attachments
	token := m.imageToken
	w := max(10, m.readerWidth()-6)
	return func() tea.Msg { return renderImageParts(attachments, token, w) }
}

func (m *Model) acceptImage(v imageResult) tea.Cmd {
	if m.prefs.HideEmailAddresses || !m.prefs.RenderImages || v.token != m.imageToken {
		return nil
	}
	m.imageContent = v.content
	m.imageProtocol = v.protocol
	m.updateBody()
	if v.err != nil {
		m.setStatus(v.err.Error(), true)
	}
	return nil
}

func renderImageParts(parts []mailbox.Attachment, token, width int) imageResult {
	return renderImagePartsSized(context.Background(), parts, token, width, 12)
}
func renderImagePartsSized(parent context.Context, parts []mailbox.Attachment, token, width, height int) imageResult {
	result := imageResult{token: token, protocol: ClearImages()}
	type candidate struct {
		part   mailbox.Attachment
		cfg    image.Config
		format string
		id     uint32
	}
	var picked []candidate
	for _, a := range parts {
		if len(picked) == 3 {
			break
		}
		if err := parent.Err(); err != nil {
			result.err = err
			return result
		}
		cfg, format, err := image.DecodeConfig(bytes.NewReader(a.Data))
		if err != nil {
			continue
		}
		picked = append(picked, candidate{
			part:   a,
			cfg:    cfg,
			format: format,
			id:     graphicsID + uint32(len(picked)),
		})
	}
	if len(picked) == 0 {
		return result
	}
	rendered := make([]imageResult, len(picked))
	if len(picked) == 1 {
		rendered[0] = renderImagePartConfigured(parent, picked[0].part, picked[0].cfg, picked[0].format, picked[0].id, width, height)
	} else {
		var wg sync.WaitGroup
		for i, c := range picked {
			wg.Add(1)
			go func(idx int, cand candidate) {
				defer wg.Done()
				rendered[idx] = renderImagePartConfigured(parent, cand.part, cand.cfg, cand.format, cand.id, width, height)
			}(i, c)
		}
		wg.Wait()
	}
	var proto, content strings.Builder
	proto.WriteString(result.protocol)
	for _, part := range rendered {
		if part.err != nil {
			result.err = part.err
			continue
		}
		proto.WriteString(part.protocol)
		content.WriteString("\n\n")
		content.WriteString(part.content)
	}
	result.protocol = proto.String()
	result.content = content.String()
	return result
}

func renderImagePart(parent context.Context, a mailbox.Attachment, id uint32, width, height int) imageResult {
	if err := parent.Err(); err != nil {
		return imageResult{err: err}
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(a.Data))
	if err != nil {
		return imageResult{err: fmt.Errorf("unsupported image")}
	}
	return renderImagePartConfigured(parent, a, cfg, format, id, width, height)
}

func renderImagePartConfigured(parent context.Context, a mailbox.Attachment, cfg image.Config, format string, id uint32, width, height int) imageResult {
	if cfg.Width <= 0 || cfg.Height <= 0 || int64(cfg.Width)*int64(cfg.Height) > 16_000_000 {
		return imageResult{err: fmt.Errorf("image too large to preview; use D to download")}
	}
	ctx, cancel := context.WithTimeout(parent, 8*time.Second)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return imageResult{err: err}
	}
	if width < 1 || height < 1 {
		return imageResult{err: fmt.Errorf("image does not fit a Kitty preview; use D to download")}
	}
	cw, ch, ok := terminalCell()
	if !ok {
		cw, ch = 10, 20
	}
	cacheKey := imageCacheKey{
		hash:   sha256.Sum256(a.Data),
		name:   a.Name,
		id:     id,
		width:  width,
		height: height,
		cw:     cw,
		ch:     ch,
	}
	if cached, hit := renderedImages.get(cacheKey); hit {
		return cached
	}
	if !staticPreviewImage(a.Data, format) {
		res := renderImagePartKitten(ctx, a, id, width, height, cw, ch)
		if res.err == nil {
			renderedImages.put(cacheKey, res, len(res.protocol)+len(res.content))
		}
		return res
	}

	// A full decode still validates truncated/corrupt PNGs before their bytes
	// reach the terminal. A PNG that already fits is not scaled or re-encoded.
	decoded, err := imaging.Decode(imageContextReader{ctx, bytes.NewReader(a.Data)}, imaging.AutoOrientation(format == "jpeg"))
	if err != nil {
		if ctx.Err() != nil {
			return imageResult{err: ctx.Err()}
		}
		return imageResult{err: fmt.Errorf("unsupported image")}
	}
	if err := ctx.Err(); err != nil {
		return imageResult{err: err}
	}
	bounds := decoded.Bounds()
	pixelsW, pixelsH := fitPreviewPixels(bounds.Dx(), bounds.Dy(), width, height, cw, ch)
	cols, rows := (pixelsW+cw-1)/cw, (pixelsH+ch-1)/ch
	if most := len(placeholderNumbers) - 1; cols > most || rows > most {
		return imageResult{err: fmt.Errorf("image does not fit a Kitty preview; use D to download")}
	}
	resized := pixelsW != bounds.Dx() || pixelsH != bounds.Dy()
	if resized {
		decoded = fastResizeImage(decoded, pixelsW, pixelsH)
	}
	if err := ctx.Err(); err != nil {
		return imageResult{err: err}
	}
	picture := a.Data
	if format != "png" || resized {
		output := imageContextBuffer{ctx: ctx}
		if err := encodeFastPNG(&output, decoded); err != nil {
			if ctx.Err() != nil {
				return imageResult{err: ctx.Err()}
			}
			return imageResult{err: fmt.Errorf("could not render image")}
		}
		picture = output.Bytes()
	}
	if err := ctx.Err(); err != nil {
		return imageResult{err: err}
	}
	protocol, lines, err := placePictureSized(picture, id, cols, rows, pixelsW, pixelsH)
	if err != nil {
		return imageResult{err: err}
	}
	if err := ctx.Err(); err != nil {
		return imageResult{err: err}
	}
	content := strings.Join(lines, "\n")
	if a.Name != "" {
		content = oneLine(a.Name) + "\n" + content
	}
	res := imageResult{protocol: protocol, content: content}
	renderedImages.put(cacheKey, res, len(res.protocol)+len(res.content))
	return res
}

// Match Kitty's successive integer fits, including the intermediate rounding:
// one combined scale can lose a pixel and an entire occupied terminal row.
func fitPreviewPixels(w, h, cols, rows, cw, ch int) (int, int) {
	maxWidth, maxHeight := cols*cw, rows*ch
	if h > maxHeight {
		w, h = int(float64(maxHeight)/float64(h)*float64(w)), maxHeight
	}
	if w > maxWidth {
		w, h = maxWidth, int(float64(maxWidth)/float64(w)*float64(h))
	}
	return max(1, w), max(1, h)
}

// The standard decoder only exposes the first GIF/APNG frame. Keep kitten's
// frame disposal, timing and looping support rather than flattening animation.
// Extended WebP also carries animation and EXIF metadata that imaging cannot
// preserve; basic VP8/VP8L still uses the registered Go WebP decoder directly.
// Color-profiled JPEG and PNG metadata also need Kitty's color/orientation
// handling: the standard Go PNG decoder does not apply those transformations.
func staticPreviewImage(data []byte, format string) bool {
	switch format {
	case "jpeg":
		return !bytes.Contains(data, []byte("ICC_PROFILE\x00"))
	case "webp":
		return len(data) >= 16 && (string(data[12:16]) == "VP8 " || string(data[12:16]) == "VP8L")
	case "png":
		for offset := 8; offset <= len(data)-12; {
			size := uint64(binary.BigEndian.Uint32(data[offset:]))
			switch string(data[offset+4 : offset+8]) {
			case "acTL", "eXIf", "iCCP", "cICP", "cHRM", "gAMA":
				return false
			}
			if size > uint64(len(data)-offset-12) {
				break // The full decoder will report malformed input.
			}
			offset += int(size) + 12
		}
		return true
	default:
		return false
	}
}

type imageContextReader struct {
	ctx    context.Context
	reader *bytes.Reader
}

func (r imageContextReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.reader.Read(p)
}

type imageContextBuffer struct {
	bytes.Buffer
	ctx context.Context
}

func (b *imageContextBuffer) Write(p []byte) (int, error) {
	if err := b.ctx.Err(); err != nil {
		return 0, err
	}
	return b.Buffer.Write(p)
}

type limitedOutputBuffer struct {
	bytes.Buffer
	limit int
}

func (b *limitedOutputBuffer) Write(p []byte) (int, error) {
	if b.Len()+len(p) > b.limit {
		return 0, fmt.Errorf("image output exceeds limit")
	}
	return b.Buffer.Write(p)
}

// Retain icat for formats whose animation/metadata needs its richer decoder.
// Keep this entry point separate so protocol comparisons still exercise icat.
func renderImagePartKitten(ctx context.Context, a mailbox.Attachment, id uint32, width, height, cw, ch int) imageResult {
	result := imageResult{}
	kittenPath, err := lookPathKitty("kitten")
	if err != nil {
		result.err = fmt.Errorf("Kitty preview unavailable; install kitten or use D to download")
		return result
	}
	cmd := exec.CommandContext(ctx, kittenPath, "icat", "--engine=builtin", "--unicode-placeholder", "--transfer-mode=stream", "--passthrough=none", "--stdin=yes", "--align=left", "--fit=both", "--loop=0", fmt.Sprintf("--image-id=%d", id), fmt.Sprintf("--use-window-size=%d,%d,%d,%d", width, height, width*cw, height*ch))
	cmd.Stdin = bytes.NewReader(a.Data)
	stdout := &limitedOutputBuffer{limit: 32 << 20}
	cmd.Stdout = stdout
	if err := cmd.Run(); err != nil {
		result.err = fmt.Errorf("Kitty preview unavailable; install kitten or use D to download")
		return result
	}
	out := stdout.Bytes()
	if len(out) == 0 {
		// kitten reports success and prints nothing for an image it cannot
		// place, such as one of 297 rows or more.
		result.err = fmt.Errorf("image does not fit a Kitty preview; use D to download")
		return result
	}
	data := string(out)
	var protoBuf strings.Builder
	for _, p := range graphicsEscape.FindAllString(data, -1) {
		protoBuf.WriteString(p)
	}
	result.protocol = protoBuf.String()
	placeholders := graphicsEscape.ReplaceAllString(data, "")
	placeholders = strings.ReplaceAll(placeholders, "\r", "")
	placeholders = sgrEscape.ReplaceAllString(placeholders, "")
	placeholders = strings.Trim(placeholders, "\n")
	// Each row carries its own color so viewport scrolling preserves the image ID.
	var rows []string
	for _, row := range strings.Split(placeholders, "\n") {
		rows = append(rows, fmt.Sprintf("\x1b[38;2;%d;%d;%dm%s\x1b[39m", (id>>16)&255, (id>>8)&255, id&255, row))
	}
	if a.Name != "" {
		result.content = oneLine(a.Name) + "\n"
	}
	result.content += strings.Join(rows, "\n")
	return result
}
