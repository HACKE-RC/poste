package ui

import (
	"fmt"
	tea "github.com/charmbracelet/bubbletea"
	"poste/internal/mailbox"
	"strings"
	"testing"
)

func cachedStartup(t *testing.T) Model {
	t.Helper()
	m := savedStartup(t)
	store, _ := mailbox.OpenStore(m.email)
	service := mailbox.NewDemo()
	f, _ := service.Folders()
	p, _ := service.ListPage("INBOX", "", 0, 0, 20)
	l, _ := service.Read("INBOX", p.Messages[0])
	store.SaveFolders(f)
	store.SavePage("INBOX", "", 0, p)
	store.SaveLetter("INBOX", l)
	return New(false)
}
func TestCachedStartupShowsMailBeforeConnecting(t *testing.T) {
	m := cachedStartup(t)
	if m.mode != "mail" || m.online || !m.restoring || !m.syncing || len(m.messages) == 0 || m.letter == nil {
		t.Fatal("cached mail not visible before network")
	}
	v := m.View()
	if !strings.Contains(v, "Mira Chen") || !strings.Contains(v, "Connecting to Gmail") || strings.Contains(v, "APP PASSWORD") {
		t.Fatal("cached startup view incorrect")
	}
	n, _ := m.Update(connected{err: fmt.Errorf("offline")})
	m = n.(Model)
	if len(m.messages) == 0 || m.mode != "mail" || m.syncing {
		t.Fatal("offline failure hid cached mail")
	}
}
func TestCachedPagingAndLateRefreshIsolation(t *testing.T) {
	m := cachedStartup(t)
	m.online = true
	m.restoring = false
	m.syncing = false
	m.total = 45
	m.nextBefore = 100
	m.pageValidity = 1
	m.messages = []mailbox.Message{{UID: 100, Validity: 1}}
	m.store.SavePage("INBOX", "", 100, mailbox.Page{Messages: []mailbox.Message{{UID: 99, Validity: 1, From: "Cached older sender"}}, Total: 45, NextBefore: 80, Validity: 1})
	m, cmd := key(m, "n")
	if cmd == nil || m.pageIndex != 1 || len(m.messages) != 1 || m.messages[0].UID != 99 || !m.syncing {
		t.Fatal("next page did not display cache before fetching")
	}
	currentToken := m.loadToken
	n, _ := m.Update(loaded{token: currentToken + 1, page: mailbox.Page{Messages: []mailbox.Message{{UID: 999}}}})
	if n.(Model).messages[0].UID == 999 {
		t.Fatal("stale request overwrote page")
	}
	m, _ = key(m, "p")
	if m.pageIndex != 0 || !strings.Contains(m.View(), "Mira Chen") {
		t.Fatal("previous page not restored from cache")
	}
}
func TestBackgroundRefreshDoesNotBlockReading(t *testing.T) {
	m := cachedStartup(t)
	m.online = true
	_ = m.load()
	if m.busy || !m.syncing {
		t.Fatal("background refresh blocks controls")
	}
	m, cmd := key(m, "j")
	if m.cursor != 1 || cmd == nil {
		t.Fatal("cannot navigate while refreshing")
	}
	n, _ := m.Update(loaded{token: m.loadToken + 1, page: mailbox.Page{Messages: []mailbox.Message{{UID: 999}}}})
	if n.(Model).messages[0].UID == 999 {
		t.Fatal("wrong generation accepted")
	}
}
func TestThreePagesRequestedAndNoCumulativeFetch(t *testing.T) {
	m := fixture(t)
	p := &pageProbe{Service: m.service}
	m.service = p
	m.online = true
	m.nextBefore = 99
	m.pageValidity = 7
	cmd := m.turnPage(1)
	runPageCommand(t, cmd)
	if p.before != 99 || p.validity != 7 || p.limit != 60 {
		t.Fatalf("wrong fetch boundary: %#v", p)
	}
}

func TestThreePageBatchNavigatesWithoutFetchingAgain(t *testing.T) {
	m := fixture(t)
	probe := &pageProbe{Service: m.service}
	m.service = probe
	_ = m.load()
	batch := mailbox.Page{Total: 100, Validity: 7, NextBefore: 41}
	for uid := uint32(100); uid > 40; uid-- {
		batch.Messages = append(batch.Messages, mailbox.Message{UID: uid, Validity: 7})
	}
	_ = m.acceptPage(loaded{token: m.loadToken, page: batch})
	for page := 0; page < 3; page++ {
		if len(m.messages) != 20 || m.messages[0].UID != uint32(100-page*20) || m.syncing {
			t.Fatalf("incorrect prefetched page %d", page+1)
		}
		if page < 2 {
			runPageCommand(t, m.turnPage(1))
		}
	}
	if probe.calls != 0 {
		t.Fatal("prefetched pages made network requests")
	}
	runPageCommand(t, m.turnPage(1))
	if probe.calls != 1 || probe.before != 41 || probe.limit != 60 {
		t.Fatal("next batch did not start at page four")
	}
}

func TestExpiredPageBoundaryReturnsToFirstPage(t *testing.T) {
	m := fixture(t)
	m.online = true
	m.pageIndex = 1
	m.anchors = []pageAnchor{{}, {before: 99, validity: 7}}
	n, cmd := m.Update(loaded{err: mailbox.ErrMailboxChanged})
	if n.(Model).pageIndex != 0 || cmd == nil {
		t.Fatal("expired page did not restart")
	}
}

func TestClearSearchResetsPageBoundary(t *testing.T) {
	m := fixture(t)
	m.query = "from:sample"
	m.pageIndex = 1
	m.anchors = []pageAnchor{{}, {before: 99, validity: 7}}
	m, _ = key(m, "esc")
	if m.query != "" || m.pageIndex != 0 || m.anchor().before != 0 {
		t.Fatal("search boundary leaked into inbox")
	}
}

func TestAccountSwitchUsesSeparateStore(t *testing.T) {
	m := cachedStartup(t)
	oldStore := m.store
	f, _ := mailbox.NewDemo().Folders()
	n, _ := m.Update(connected{email: "other@gmail.com", service: mailbox.NewDemo(), folders: f})
	m = n.(Model)
	if m.store == oldStore || m.hasSnapshot || len(m.messages) != 0 || m.letter != nil {
		t.Fatal("account cache crossed accounts")
	}
}

func TestBackgroundConnectionKeepsComposerOpen(t *testing.T) {
	m := cachedStartup(t)
	m.openDraft(mailbox.Draft{Body: "In progress"})
	f, _ := mailbox.NewDemo().Folders()
	n, _ := m.Update(connected{email: m.email, service: mailbox.NewDemo(), folders: f})
	m = n.(Model)
	if m.mode != "compose" || m.body.Value() != "In progress" {
		t.Fatal("background connection interrupted draft")
	}
}

func TestRefreshKeepsDisplayedBody(t *testing.T) {
	m := cachedStartup(t)
	m.online = true
	p := mailbox.Page{Messages: m.messages, Total: m.total, Validity: m.pageValidity}
	body := m.letter.Body
	_ = m.load()
	n, cmd := m.Update(loaded{token: m.loadToken, page: p})
	m = n.(Model)
	if m.letter == nil || m.letter.Body != body || cmd != nil {
		t.Fatal("refresh blanked existing body")
	}
}

type pageProbe struct {
	mailbox.Service
	before, validity uint32
	limit            int
	calls            int
}

func (p *pageProbe) ListPage(folder, query string, before, validity uint32, limit int) (mailbox.Page, error) {
	p.before = before
	p.validity = validity
	p.limit = limit
	p.calls++
	return mailbox.Page{}, nil
}
func runPageCommand(t *testing.T, cmd tea.Cmd) {
	t.Helper()
	if cmd == nil {
		return
	}
	switch msg := cmd().(type) {
	case tea.BatchMsg:
		for _, c := range msg {
			runPageCommand(t, c)
		}
	case loaded:
	default:
	}
}
