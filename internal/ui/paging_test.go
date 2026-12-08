package ui

import (
	tea "charm.land/bubbletea/v2"
	"context"
	"fmt"
	"github.com/hacke-rc/poste/internal/mailbox"
	"strings"
	"testing"
	"time"
)

func cachedStartup(t *testing.T) Model {
	t.Helper()
	m := savedStartup(t)
	store, _ := mailbox.OpenStore(m.email)
	service := mailbox.NewDemo()
	f, _ := service.Folders()
	p, _ := service.ListPage(context.Background(), "INBOX", "", 0, 0, 20)
	l, _ := service.Read(context.Background(), "INBOX", p.Messages[0])
	store.SaveFolders(f)
	store.SavePage("INBOX", "", 0, p)
	store.SaveLetter("INBOX", l)
	return New(false)
}
func TestCachedStartupShowsMailBeforeConnecting(t *testing.T) {
	m := cachedStartup(t)
	if m.mode != modeMail || m.online || !m.restoring || !m.syncing || len(m.messages) == 0 || m.letter == nil {
		t.Fatal("cached mail not visible before network")
	}
	v := m.frame()
	if !strings.Contains(v, "Mira Chen") || !strings.Contains(v, "Connecting to Gmail") || strings.Contains(v, "App password") {
		t.Fatal("cached startup view incorrect")
	}
	n, _ := m.Update(connected{err: fmt.Errorf("offline")})
	m = n.(Model)
	if len(m.messages) == 0 || m.mode != modeMail || m.syncing {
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
	m, cmd := key(m, "ctrl+n")
	if cmd == nil || m.pageIndex != 1 || len(m.messages) != 1 || m.messages[0].UID != 99 || !m.syncing {
		t.Fatal("next page did not display cache before fetching")
	}
	currentToken := m.loadToken
	n, _ := m.Update(loaded{token: currentToken + 1, page: mailbox.Page{Messages: []mailbox.Message{{UID: 999}}}})
	if n.(Model).messages[0].UID == 999 {
		t.Fatal("stale request overwrote page")
	}
	m, _ = key(m, "ctrl+p")
	if m.pageIndex != 0 || !strings.Contains(m.frame(), "Mira Chen") {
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
func TestVisiblePageRequestsOnlyTwentyMessages(t *testing.T) {
	m := fixture(t)
	p := &pageProbe{Service: m.service}
	m.service = p
	m.online = true
	m.nextBefore = 99
	m.pageValidity = 7
	cmd := m.turnPage(1)
	runPageCommand(t, cmd)
	if p.before != 99 || p.validity != 7 || p.limit != 20 {
		t.Fatalf("wrong fetch boundary: %#v", p)
	}
}

func TestVisibleCacheRefreshDoesNotUseInteractivePager(t *testing.T) {
	m := fixture(t)
	m.displayedKey = m.pageKey()
	probe := &pageProbe{Service: m.service}
	m.service = probe
	result := requireLoaded(t, m.load())
	if result.prefetch || !result.request.background || probe.backgroundCalls != 1 {
		t.Fatal("visible cached refresh occupied the interactive pager")
	}
}

func TestNextTwoPagesPrefetchProgressively(t *testing.T) {
	m := fixture(t)
	pages := map[uint32]mailbox.Page{
		0:  testPage(100, 81, 81),
		81: testPage(80, 61, 61),
		61: testPage(60, 41, 41),
		41: testPage(40, 21, 21),
	}
	probe := &pageProbe{Service: m.service, pages: pages}
	m.service = probe
	first := requireLoaded(t, m.load())
	if probe.calls != 1 || probe.limit != pageSize || first.prefetch {
		t.Fatal("visible page did not load by itself")
	}
	secondCmd := m.acceptPage(first)
	if len(m.messages) != 20 || m.messages[0].UID != 100 || probe.calls != 1 {
		t.Fatal("current page was not painted before prefetch")
	}
	second := requireLoaded(t, secondCmd)
	if probe.calls != 2 || !second.prefetch || second.request.anchor.before != 81 {
		t.Fatal("second page was not the first progressive prefetch")
	}
	third := requireLoaded(t, m.acceptPage(second))
	if probe.calls != 3 || !third.prefetch || third.request.anchor.before != 61 {
		t.Fatal("third page did not wait for the second page")
	}
	if len(m.messages) != 20 || m.messages[0].UID != 100 {
		t.Fatal("prefetch replaced the visible page")
	}
	_ = m.acceptPage(third)
	if probe.backgroundCalls != 2 {
		t.Fatal("speculative pages did not use the background pager")
	}
	if _, ok := m.preloaded[pageKey(m.folderPath(), m.effectiveQuery(), pageAnchor{81, 7})]; !ok {
		t.Fatal("second page was not warmed")
	}
	if _, ok := m.preloaded[pageKey(m.folderPath(), m.effectiveQuery(), pageAnchor{61, 7})]; !ok {
		t.Fatal("third page was not warmed")
	}
	fourth := requireLoaded(t, m.turnPage(1))
	if len(m.messages) != 20 || m.messages[0].UID != 80 {
		t.Fatal("warmed second page was not shown immediately")
	}
	if probe.calls != 4 || !fourth.prefetch || fourth.request.anchor.before != 41 {
		t.Fatal("moving forward did not keep two pages warm from the new current page")
	}
	if probe.backgroundCalls != 3 {
		t.Fatal("new speculative page used the interactive pager")
	}
}

func TestFastNextPageWaitsForInflightPrefetchAndRetries(t *testing.T) {
	m := fixture(t)
	probe := &pageProbe{Service: m.service, pages: map[uint32]mailbox.Page{0: testPage(100, 81, 81), 81: testPage(80, 61, 61)}, failures: map[uint32]int{81: 1}}
	m.service = probe
	first := requireLoaded(t, m.load())
	prefetch := m.acceptPage(first)
	if m.prefetchingKey == "" {
		t.Fatal("next page is not marked as in flight")
	}
	_ = m.turnPage(1)
	if probe.calls != 1 || !m.syncing {
		t.Fatal("fast navigation duplicated the in-flight request")
	}
	failure := requireLoaded(t, prefetch)
	retry := m.acceptPage(failure)
	if retry == nil || !m.syncing || !strings.Contains(m.status, "retrying in 500ms") {
		t.Fatal("promoted prefetch failure did not schedule an automatic retry")
	}
	request := failure.request
	request.retryCount++
	success := requireLoaded(t, m.resumePage(pageRetry{prefetch: true, request: request}))
	_ = m.acceptPage(success)
	if len(m.messages) != 20 || m.messages[0].UID != 80 || m.syncing {
		t.Fatal("retried prefetch did not become the visible second page")
	}
}

func TestPageRetryDelayIsExponentialAndCapped(t *testing.T) {
	want := []time.Duration{500 * time.Millisecond, time.Second, 2 * time.Second, 4 * time.Second, 8 * time.Second, 8 * time.Second}
	for attempt, expected := range want {
		if got := pageRetryDelay(attempt); got != expected {
			t.Fatalf("attempt %d delay=%s want %s", attempt, got, expected)
		}
	}
}

func TestStalePageRetryStopsBeforeCallingGmail(t *testing.T) {
	m := fixture(t)
	probe := &pageProbe{Service: m.service}
	m.service = probe
	m.loadToken = 9
	request := pageRequest{token: 8, folder: m.folderPath(), query: m.effectiveQuery(), key: m.pageKey()}
	if cmd := m.resumePage(pageRetry{request: request}); cmd != nil || probe.calls != 0 {
		t.Fatal("stale retry reached Gmail")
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
	if m.query != "from:sample" || m.pageIndex != 1 {
		t.Fatal("a single Esc cleared the search")
	}
	m, _ = key(m, "j")
	m, _ = key(m, "esc")
	if m.query != "from:sample" {
		t.Fatal("Esc after another key cleared the search")
	}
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
	if m.mode != modeCompose || m.body.Value() != "In progress" {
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
	backgroundCalls  int
	pages            map[uint32]mailbox.Page
	failures         map[uint32]int
}

func (p *pageProbe) ListPageBackground(ctx context.Context, folder, query string, before, validity uint32, limit int) (mailbox.Page, error) {
	p.backgroundCalls++
	return p.ListPage(ctx, folder, query, before, validity, limit)
}

func (p *pageProbe) ListPage(_ context.Context, folder, query string, before, validity uint32, limit int) (mailbox.Page, error) {
	p.before = before
	p.validity = validity
	p.limit = limit
	p.calls++
	if p.failures[before] > 0 {
		p.failures[before]--
		return mailbox.Page{}, fmt.Errorf("temporary Gmail throttle")
	}
	if page, ok := p.pages[before]; ok {
		return page, nil
	}
	return mailbox.Page{}, nil
}

func testPage(first, last, next uint32) mailbox.Page {
	page := mailbox.Page{Total: 100, Validity: 7, NextBefore: next}
	for uid := first; uid >= last; uid-- {
		page.Messages = append(page.Messages, mailbox.Message{UID: uid, Validity: 7})
		if uid == 0 {
			break
		}
	}
	return page
}

func requireLoaded(t *testing.T, cmd tea.Cmd) loaded {
	t.Helper()
	if cmd == nil {
		t.Fatal("missing page command")
	}
	switch msg := cmd().(type) {
	case loaded:
		return msg
	case tea.BatchMsg:
		for _, nested := range msg {
			if nested == nil {
				continue
			}
			if result, ok := findLoaded(nested); ok {
				return result
			}
		}
	}
	t.Fatal("command did not contain a page result")
	return loaded{}
}

func findLoaded(cmd tea.Cmd) (loaded, bool) {
	switch msg := cmd().(type) {
	case loaded:
		return msg, true
	case tea.BatchMsg:
		for _, nested := range msg {
			if nested == nil {
				continue
			}
			if result, ok := findLoaded(nested); ok {
				return result, true
			}
		}
	}
	return loaded{}, false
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

func TestSingleAccountQueuedChangesNoticeHasNoDoubleDotOrUnifiedPrefix(t *testing.T) {
	m := cachedStartup(t)
	m.online = true
	p := mailbox.Page{Messages: m.messages, Total: m.total, Validity: m.pageValidity, Notice: "local queued changes"}
	m.acceptVisiblePage(loaded{token: m.loadToken, page: p})
	if m.status != "local queued changes" || m.failure {
		t.Fatalf("single-account queued notice misformatted: status=%q failure=%v", m.status, m.failure)
	}
	if strings.Contains(m.status, "Some accounts") || strings.Contains(m.status, "·  ·") {
		t.Fatalf("unexpected unified prefix or double separator: %q", m.status)
	}
	m.email = allAccountsKey
	p.Notice = "work@example.com: timeout · local queued changes"
	m.acceptVisiblePage(loaded{token: m.loadToken, page: p})
	if !strings.HasPrefix(m.status, "Some accounts could not refresh · ") || !m.failure {
		t.Fatalf("unified notice missing prefix or warning: status=%q failure=%v", m.status, m.failure)
	}
}
