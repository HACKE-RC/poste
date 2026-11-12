package ui

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/binary"
	"fmt"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"poste/internal/mailbox"
)

var graphicsID = func() uint32 {
	var b [4]byte
	_, _ = rand.Read(b[:])
	return (binary.LittleEndian.Uint32(b[:]) & 0x7fffff) + 1000
}()
var graphicsEscape = regexp.MustCompile("\x1b_G[^\x1b]*\x1b\\\\")
var sgrEscape = regexp.MustCompile("\x1b\\[[0-9;:]*m")

type imageResult struct {
	token             int
	protocol, content string
	err               error
}

func kittyEnabled() bool {
	return (os.Getenv("TERM") == "xterm-kitty" || os.Getenv("KITTY_WINDOW_ID") != "") && os.Getenv("TMUX") == "" && os.Getenv("POSTE_NO_IMAGES") == ""
}

func KittyTextSizingAvailable() bool {
	if !kittyEnabled() || os.Getenv("POSTE_NO_TEXT_SIZING") != "" {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	b, err := exec.CommandContext(ctx, "kitty", "--version").Output()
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
	return b.String()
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
	m.resetRemoteImages()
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
	count := 0
	for _, a := range parts {
		if _, _, err := image.DecodeConfig(bytes.NewReader(a.Data)); err != nil {
			continue
		}
		if count == 3 {
			break
		}
		id := graphicsID + uint32(count)
		part := renderImagePart(parent, a, id, width, height)
		if part.err != nil {
			result.err = part.err
			continue
		}
		result.protocol += part.protocol
		result.content += "\n\n" + part.content
		count++
	}
	return result
}

func renderImagePart(parent context.Context, a mailbox.Attachment, id uint32, width, height int) imageResult {
	result := imageResult{}
	cfg, _, err := image.DecodeConfig(bytes.NewReader(a.Data))
	if err != nil {
		result.err = fmt.Errorf("unsupported image")
		return result
	}
	if cfg.Width <= 0 || cfg.Height <= 0 || int64(cfg.Width)*int64(cfg.Height) > 16_000_000 {
		result.err = fmt.Errorf("image too large to preview; use D to download")
		return result
	}
	ctx, cancel := context.WithTimeout(parent, 8*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "kitten", "icat", "--engine=builtin", "--unicode-placeholder", "--transfer-mode=stream", "--passthrough=none", "--stdin=yes", "--align=left", "--fit=both", "--loop=0", fmt.Sprintf("--image-id=%d", id), fmt.Sprintf("--use-window-size=%d,%d,%d,%d", width, height, width*10, height*20))
	cmd.Stdin = bytes.NewReader(a.Data)
	out, err := cmd.Output()
	if err != nil {
		result.err = fmt.Errorf("Kitty preview unavailable; install kitten or use D to download")
		return result
	}
	if len(out) == 0 {
		// kitten reports success and prints nothing for an image it cannot
		// place, such as one of 297 rows or more.
		result.err = fmt.Errorf("image does not fit a Kitty preview; use D to download")
		return result
	}
	data := string(out)
	for _, p := range graphicsEscape.FindAllString(data, -1) {
		result.protocol += p
	}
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
