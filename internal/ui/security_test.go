package ui

import (
	"context"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/hacke-rc/poste/internal/mailbox"
)

func TestSearchExcerptCleansHTMLControlAndBidiEntities(t *testing.T) {
	pattern := regexp.MustCompile("(?i)invoice")
	letter := mailbox.Letter{
		HTML: `<p>Pay &#27;]8;;https://evil.test&#27;\invoice&#27;]8;;&#27;\ &#8238;now` + "\x1b_Gevil\x1b\\" + `</p>`,
	}
	ex := findSearchExcerpt(letter, pattern)
	if !ex.found {
		t.Fatal("expected search match")
	}
	joined := ex.before + ex.hit + ex.after
	if strings.ContainsAny(joined, "\x1b\a\u202e") || strings.Contains(joined, "\x1b_G") {
		t.Fatalf("search excerpt retained control or bidi sequences: %q", joined)
	}
}

func TestStyledHTMLBlocksWideMarkerAmplificationAndStyledLinkSpoofing(t *testing.T) {
	wideBlock := strings.Repeat("X", 200)
	injected := "<pre>" + wideBlock + "</pre><pre>" + strings.Repeat(wideMarkOpen+"0"+wideMarkClose+"\n", 500) + "</pre>"
	rendered := renderStyledHTML(injected, 60, false, false).text
	if strings.Count(rendered, wideBlock) != 1 {
		t.Fatalf("wide block was amplified %d times", strings.Count(rendered, wideBlock))
	}

	spoof := `<a href="https://evil.example/login"><b>https://bank.example/secure</b></a>`
	doc := renderStyledHTML(spoof, 80, false, false)
	plain := ansi.Strip(doc.text)
	if strings.Contains(plain, "bank.example") {
		t.Fatalf("styled anchor bypassed URL anti-spoofing: %q", plain)
	}
	if !strings.Contains(plain, "evil.example") {
		t.Fatalf("real destination host missing from styled anchor: %q", plain)
	}
}

func TestRemoteImageBlocksCGNATAndTrackingPixelAttributes(t *testing.T) {
	for _, raw := range []string{"100.64.0.1", "100.100.100.200", "0.0.0.1", "240.0.0.1", "64:ff9b::127.0.0.1", "2001:db8::1"} {
		if !unsafeRemoteIP(netParseIP(t, raw)) {
			t.Fatalf("special-purpose address was not blocked: %s", raw)
		}
	}
	// Hidden and <=2x2 tracking pixel <img> tags must be skipped before any fetch.
	letter := mailbox.Letter{
		HTML: `<body>` +
			`<img width="1" height="1" src="https://tracker.invalid/pixel.gif">` +
			`<img style="width: 1px; height: 1px" src="https://tracker.invalid/style.gif">` +
			`<div style="display:none"><img src="https://tracker.invalid/hidden.png"></div>` +
			`<noscript><img src="https://tracker.invalid/noscript.png"></noscript>` +
			`</body>`,
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, missing := inlineRemoteImages(ctx, letter, nil, "INBOX")
	if missing != 0 {
		t.Fatalf("hidden/tracking pixel images were queued for fetch: missing=%d", missing)
	}
}

func TestSanitizeOpenLinkRejectsHostlessUserinfoAndAttachParam(t *testing.T) {
	for _, bad := range []string{
		"http:/etc/passwd",
		"https:///etc/passwd",
		"https://bank.example@evil.example/",
		"http://example.com/\r\nfoo",
		"mailto:",
	} {
		if _, err := sanitizeOpenLink(bad); err == nil {
			t.Fatalf("sanitizeOpenLink accepted %q", bad)
		}
	}
	got, err := sanitizeOpenLink("mailto:alice@example.com?subject=Hello&attach=/etc/passwd&body=Hi")
	if err != nil {
		t.Fatalf("valid mailto rejected: %v", err)
	}
	if strings.Contains(got, "attach") || !strings.Contains(got, "subject=Hello") || !strings.Contains(got, "body=Hi") {
		t.Fatalf("mailto query not sanitized properly: %q", got)
	}
}

func TestDroppedFilesRejectsHiddenSymlinksAndPseudoFiles(t *testing.T) {
	dir := t.TempDir()
	hidden := filepath.Join(dir, ".secret")
	if err := os.WriteFile(hidden, []byte("secret"), 0600); err != nil {
		t.Fatal(err)
	}
	realFile := filepath.Join(dir, "doc.txt")
	if err := os.WriteFile(realFile, []byte("ok"), 0600); err != nil {
		t.Fatal(err)
	}
	link := filepath.Join(dir, "link.txt")
	if err := os.Symlink(realFile, link); err != nil {
		t.Fatal(err)
	}
	if got := droppedPaths(hidden); len(got) != 0 {
		t.Fatalf("dotfile was auto-attached: %v", got)
	}
	if got := droppedPaths(link); len(got) != 0 {
		t.Fatalf("symlink was auto-attached: %v", got)
	}
	if got := droppedPaths("/proc/self/environ"); len(got) != 0 {
		t.Fatalf("pseudo-file was auto-attached: %v", got)
	}
	if got := droppedPaths(realFile); len(got) != 1 || got[0] != realFile {
		t.Fatalf("ordinary regular file rejected: %v", got)
	}
}

func TestDictationDisabledOnSetupPasswordField(t *testing.T) {
	m := fixture(t)
	m.mode = modeSetup
	m.microsoftSetup = false
	m.field = 1 // password input
	if _, ok := m.activeDictationTarget(); ok {
		t.Fatal("dictation was active on setup password field")
	}
	m.microsoftSetup = true
	m.field = 0
	if _, ok := m.activeDictationTarget(); ok {
		t.Fatal("dictation was active on Microsoft setup screen")
	}
}

func TestResumeCommandOmitsAccountInPrivacyMode(t *testing.T) {
	m := fixture(t)
	m.demo = false
	m.email = "private@example.com"
	m.prefs.HideEmailAddresses = true
	resume := m.programResume()
	if resume == nil || len(resume.Args) != 1 {
		t.Fatalf("privacy mode resume leaked arguments: %+v", resume)
	}
}
