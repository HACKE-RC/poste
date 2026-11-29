package ui

import (
	"regexp"
	"strings"
	"testing"

	"github.com/hacke-rc/poste/internal/mailbox"
)

func TestStaticMailCommandKeysMatchCommands(t *testing.T) {
	for _, draft := range []bool{false, true} {
		for _, labels := range []bool{false, true} {
			m := fixture(t)
			if labels {
				m.folders = []mailbox.Folder{
					{Path: "INBOX", Name: "Inbox", Role: mailbox.FolderInbox},
					{Path: "[Gmail]/Drafts", Name: "Drafts", Role: mailbox.FolderDrafts},
					{Path: "Work", Name: "Work", Role: mailbox.FolderLabel},
				}
			} else {
				m.folders = []mailbox.Folder{
					{Path: "INBOX", Name: "Inbox", Role: mailbox.FolderInbox},
					{Path: "Drafts", Name: "Drafts", Role: mailbox.FolderDrafts},
				}
			}
			if draft {
				m.folder = 1
				m.messages = []mailbox.Message{{UID: 1, IsDraft: true, Subject: "Draft"}}
				m.cursor = 0
			} else {
				m.folder = 0
			}
			want := map[string]string{}
			for _, cmd := range m.commands() {
				if strings.HasPrefix(cmd.id, "setting:") {
					continue
				}
				if cmd.key != "" {
					want[cmd.id] = footerKey(cmd.key)
				}
			}
			for id, wantKey := range want {
				got, ok := m.commandKey(id)
				if !ok || got != wantKey {
					t.Errorf("draft=%v labels=%v commandKey(%q) = (%q, %v), want (%q, true)", draft, labels, id, got, ok, wantKey)
				}
			}
			for id := range staticMailCommandKeys {
				got, ok := m.commandKey(id)
				wantKey, wantOK := want[id]
				if ok != wantOK || got != wantKey {
					t.Errorf("draft=%v labels=%v static commandKey(%q) = (%q, %v), want (%q, %v)", draft, labels, id, got, ok, wantKey, wantOK)
				}
			}
		}
	}
}

func TestIsMailBoundKeyCoversAllMailCommands(t *testing.T) {
	m := fixture(t)
	for _, cmd := range m.mailCommands() {
		if cmd.bind != "" && !isMailBoundKey(cmd.bind) {
			t.Errorf("mailCommands() bind %q (id=%q) missing from isMailBoundKey", cmd.bind, cmd.id)
		}
	}
}

func TestByteLRUEvictsByCountAndBytes(t *testing.T) {
	c := newByteLRU[string, string](3, 10)
	c.put("a", "1234", 4)
	c.put("b", "5678", 4)
	if _, ok := c.get("a"); !ok {
		t.Fatal("expected a in cache")
	}
	// Adding 4 bytes pushes total to 12 > 10; "b" is LRU and must be evicted.
	c.put("c", "9012", 4)
	if _, ok := c.get("b"); ok {
		t.Fatal("expected LRU b to be evicted")
	}
	if _, ok := c.get("a"); !ok {
		t.Fatal("expected MRU a to remain")
	}
	// Oversized entry is dropped rather than retained.
	c.put("huge", "01234567890", 11)
	if _, ok := c.get("huge"); ok {
		t.Fatal("expected oversized entry not to be stored")
	}
}

func TestExcerptAroundUTF8Window(t *testing.T) {
	prefix := strings.Repeat("α", 60)
	suffix := strings.Repeat("β", 100)
	body := prefix + " target " + suffix
	re := regexp.MustCompile(`(?i)target`)
	ex, ok := excerptAround(body, re)
	if !ok || !ex.found {
		t.Fatal("expected excerpt match")
	}
	if !strings.HasPrefix(ex.before, "…") || !strings.HasSuffix(ex.after, "…") {
		t.Fatalf("expected ellipses on trimmed ends: before=%q after=%q", ex.before, ex.after)
	}
	if ex.hit != "target" {
		t.Fatalf("hit = %q, want target", ex.hit)
	}
}

func BenchmarkFooterView(b *testing.B) {
	m := benchFixture(b)
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		_ = m.footerView()
	}
}

func BenchmarkTargetAtCached(b *testing.B) {
	m := benchFixture(b)
	_, _ = m.frameAndCursor()
	x, y := m.readerLeft()+10, mailTopPadding+10
	b.ReportAllocs()
	b.ResetTimer()
	for range b.N {
		_ = m.targetAt(x, y)
	}
}
