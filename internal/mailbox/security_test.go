package mailbox

import (
	"strings"
	"testing"
)

func TestHTMLTextBoundsNestedBlockquoteAmplification(t *testing.T) {
	raw := strings.Repeat("<blockquote>", 10000) + "hi" + strings.Repeat("</blockquote>", 10000)
	got := htmlText(raw)
	if len(got) > maxHTMLTextBytes+1024 {
		t.Fatalf("nested blockquote output grew unbounded: %d bytes", len(got))
	}
	for line := range strings.SplitSeq(got, "\n") {
		if strings.Count(line, "> ") > maxQuoteDepth {
			t.Fatalf("quote prefix depth exceeded %d: %q", maxQuoteDepth, line)
		}
	}
}

func TestCleanStripsKittyPlaceholderAndControls(t *testing.T) {
	in := "safe\x1b]52;c;ZWF2aWw=\a\u202e\U0010eeee text"
	got := Clean(in)
	if strings.ContainsAny(got, "\x1b\a\u202e\U0010eeee") {
		t.Fatalf("Clean left unsafe runes: %q", got)
	}
	if got != "safe text" {
		t.Fatalf("Clean = %q, want %q", got, "safe text")
	}
}

func TestServerTLSConfigOnlyAllowsInsecureOnLoopback(t *testing.T) {
	s := Server{Insecure: true}
	if s.tlsConfig("imap.example.com").InsecureSkipVerify {
		t.Fatal("InsecureSkipVerify allowed on remote hostname")
	}
	if s.tlsConfig("192.0.2.10").InsecureSkipVerify {
		t.Fatal("InsecureSkipVerify allowed on non-loopback IP")
	}
	if !s.tlsConfig("127.0.0.1").InsecureSkipVerify || !s.tlsConfig("localhost").InsecureSkipVerify || !s.tlsConfig("::1").InsecureSkipVerify {
		t.Fatal("loopback Bridge host did not honor InsecureSkipVerify")
	}
}

func TestMicrosoftURLRejectsDotSegments(t *testing.T) {
	g := &Microsoft{base: "https://graph.microsoft.com/v1.0"}
	for _, bad := range []string{
		"/me/messages/../move",
		"/me/mailFolders/./messages",
		"/me/messages/%2e%2e/move",
		"/me/messages/foo%2fbar",
		"/me/messages/foo\\bar",
	} {
		if _, err := g.safeURL(bad); err == nil {
			t.Fatalf("safeURL accepted traversal path %q", bad)
		}
	}
	if _, err := g.safeURL("/me/mailFolders/drafts/messages"); err != nil {
		t.Fatalf("safeURL rejected valid path: %v", err)
	}
	for _, bad := range []string{
		"https://outlook.office.com/api/v2.0/../evil",
		"https://outlook.office.com/api/v2.0/%2e%2e/evil",
	} {
		if safeGraphUploadURL(bad) {
			t.Fatalf("safeGraphUploadURL accepted traversal URL %q", bad)
		}
	}
	if !safeGraphUploadURL("https://outlook.office.com/api/v2.0/Users('x')/Messages('y')/AttachmentSessions('z')") {
		t.Fatal("safeGraphUploadURL rejected valid upload URL")
	}
}
