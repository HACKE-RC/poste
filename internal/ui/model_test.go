package ui

import (
	"context"
	"os"
	"os/exec"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/hacke-rc/poste/internal/mailbox"
)

func fixture(t *testing.T) Model {
	t.Helper()
	m := New(true)
	f, e := m.service.Folders()
	if e != nil {
		t.Fatal(e)
	}
	m.folders = f
	p, e := m.service.List("INBOX", "", 50)
	if e != nil {
		t.Fatal(e)
	}
	m.messages = p.Messages
	m.total = p.Total
	m.busy = false
	m.focus = paneList
	l, e := m.service.Read(context.Background(), "INBOX", m.messages[0])
	if e != nil {
		t.Fatal(e)
	}
	m.letter = &l
	m.updateBody()
	return m
}
func key(m Model, k string) (Model, tea.Cmd) {
	var v tea.KeyPressMsg
	switch k {
	case "enter":
		v = tea.KeyPressMsg{Code: tea.KeyEnter}
	case "tab":
		v = tea.KeyPressMsg{Code: tea.KeyTab}
	case "esc":
		v = tea.KeyPressMsg{Code: tea.KeyEscape}
	case "ctrl+n":
		v = tea.KeyPressMsg{Code: 'n', Mod: tea.ModCtrl}
	case "ctrl+p":
		v = tea.KeyPressMsg{Code: 'p', Mod: tea.ModCtrl}
	case "ctrl+x":
		v = tea.KeyPressMsg{Code: 'x', Mod: tea.ModCtrl}
	case "ctrl+s":
		v = tea.KeyPressMsg{Code: 's', Mod: tea.ModCtrl}
	case "ctrl+b":
		v = tea.KeyPressMsg{Code: 'b', Mod: tea.ModCtrl}
	case "ctrl+k":
		v = tea.KeyPressMsg{Code: 'k', Mod: tea.ModCtrl}
	default:
		v = textKey(k)
	}
	next, c := m.Update(v)
	return next.(Model), c
}

func TestCommandPaletteStartsFocusedAndRunsFilteredAction(t *testing.T) {
	m := fixture(t)
	m.width, m.height = 110, 34
	before := m.messages[0].Starred

	m, blink := key(m, "ctrl+k")
	if blink == nil || m.menu.kind != menuCommands || !m.menu.editing || !m.menu.filter.Focused() {
		t.Fatal("Ctrl+K did not open a focused command palette")
	}
	view := m.menuView()
	if !strings.Contains(view, "Command palette") || !strings.Contains(view, "MESSAGE LIST") {
		t.Fatal("command palette is missing its title or context")
	}
	next, _ := m.Update(textKey("star"))
	m = next.(Model)
	items := m.menuItems()
	if len(items) == 0 || items[0].id != "s" {
		t.Fatalf("title match was not ranked first: %#v", items)
	}
	m, save := key(m, "enter")
	if m.menu.kind != menuNone || m.messages[0].Starred == before || save == nil {
		t.Fatal("Enter did not run the selected command optimistically")
	}
}

func TestCommandPaletteRanksTheFocusedWork(t *testing.T) {
	m := fixture(t)
	for _, test := range []struct {
		name  string
		setup func(*Model)
		group string
	}{
		{"list", func(m *Model) { m.focus = paneList }, "MAIL"},
		{"reader", func(m *Model) { m.focus = paneReader }, "READ"},
		{"files", func(m *Model) { m.attachments.open = true }, "FILES"},
		{"folders", func(m *Model) { m.focus = paneFolders }, "NAVIGATE"},
	} {
		t.Run(test.name, func(t *testing.T) {
			candidate := m
			test.setup(&candidate)
			items := candidate.commandItems()
			if len(items) == 0 || items[0].group != test.group {
				t.Fatalf("first command group=%q want %q", items[0].group, test.group)
			}
		})
	}
}

func TestCommandPaletteActionsIgnoreIncidentalPaneRouting(t *testing.T) {
	m := fixture(t)
	m.focus = paneReader
	m.readerFind.query = "old find"
	if cmd := m.executeCommand("search-mail"); cmd == nil || !m.searching || m.readerFind.query != "" {
		t.Fatal("mail search was routed into the reader")
	}
	m.searching = false
	m.search.Blur()
	m.attachments.open = true
	before := m.messages[0].Starred
	if cmd := m.executeCommand("s"); cmd == nil || m.messages[0].Starred == before {
		t.Fatal("mail action was swallowed by the attachment viewer")
	}
}

func TestCommandPaletteWorksInsideComposer(t *testing.T) {
	m := fixture(t)
	m, _ = key(m, "c")
	if m.mode != modeCompose {
		t.Fatal("composer did not open")
	}
	m, cmd := key(m, "ctrl+k")
	items := m.menuItems()
	if cmd == nil || m.menu.kind != menuCommands || len(items) == 0 {
		t.Fatal("Ctrl+K did not open from the composer")
	}
	for _, item := range items {
		if item.group != "COMPOSER" && !strings.HasPrefix(item.id, "setting:") {
			t.Fatalf("composer palette exposed an unsafe mail command: %#v", item)
		}
	}
	next, _ := m.Update(textKey("save and close"))
	m = next.(Model)
	m, _ = key(m, "enter")
	if m.menu.kind != menuNone || m.mode != modeMail {
		t.Fatal("composer command did not return to mail")
	}
}

func batchResultFrom(t *testing.T, cmd tea.Cmd) batchResult {
	t.Helper()
	msg := cmd()
	if result, ok := msg.(batchResult); ok {
		return result
	}
	if batch, ok := msg.(tea.BatchMsg); ok {
		for _, next := range batch {
			if next == nil {
				continue
			}
			if result, ok := next().(batchResult); ok {
				return result
			}
		}
	}
	t.Fatalf("command returned %T, not batchResult", msg)
	return batchResult{}
}

func TestNavigationAndStalePreview(t *testing.T) {
	m := fixture(t)
	old := m.previewToken
	m, _ = key(m, "j")
	if m.cursor != 1 || m.reading || m.letter == nil {
		t.Fatalf("navigation did not persist: cursor=%d reading=%v", m.cursor, m.reading)
	}
	current := m.letter.Body
	next, _ := m.Update(readResult{token: old, letter: mailbox.Letter{Body: "stale"}})
	m = next.(Model)
	if m.letter == nil || m.letter.Body != current || m.letter.Body == "stale" {
		t.Fatal("stale preview replaced current selection")
	}
}

func TestCachedPreviewRendersWithoutDebounce(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("POSTE_NO_IMAGES", "1")
	m := fixture(t)
	store, err := mailbox.OpenStore(m.email)
	if err != nil {
		t.Fatal(err)
	}
	m.store = store
	m.cursor = 1
	item := m.messages[m.cursor]
	store.SaveLetter(m.folderPath(), mailbox.Letter{Message: item, Body: "instant cached body", HTMLKnown: true})
	m.preview()
	if m.reading || m.letter == nil || m.letter.Body != "instant cached body" {
		t.Fatal("cached email did not render during selection update")
	}
}
func TestReadFlagAndTrashConfirmation(t *testing.T) {
	m := fixture(t)
	uid := m.messages[0].UID
	wasUnread := m.messages[0].Unread
	m, cmd := key(m, "enter")
	if m.busy || m.focus != paneReader || cmd == nil {
		t.Fatal("read action state lost")
	}
	if wasUnread && m.messages[0].Unread {
		t.Fatal("read state did not update before Gmail completed")
	}
	next, _ := m.Update(cmd())
	m = next.(Model)
	if m.messages[0].Unread {
		t.Fatal("read flag not updated")
	}
	m, cmd = key(m, "#")
	if m.confirm != confirmTrash || cmd != nil {
		t.Fatal("trash must wait for confirmation")
	}
	m, _ = key(m, "esc")
	if m.confirm != confirmNone {
		t.Fatal("cancel failed")
	}
	m, _ = key(m, "#")
	m, cmd = key(m, "y")
	if cmd == nil || m.busy {
		t.Fatal("confirmed move blocked the UI")
	}
	for _, item := range m.messages {
		if item.UID == uid {
			t.Fatal("moved mail still in inbox before Gmail completed")
		}
	}
	next, _ = m.Update(batchResultFrom(t, cmd))
	m = next.(Model)
}

func TestFlagFailureRestoresOptimisticState(t *testing.T) {
	m := fixture(t)
	uid := m.messages[0].UID
	before := m.messages[0].Starred
	serverLetter := *m.letter
	m.service = &partialService{Service: m.service, failApply: uid, undoCalls: map[uint32]int{}}
	m, cmd := key(m, "s")
	if cmd == nil || m.messages[0].Starred == before {
		t.Fatal("star did not update optimistically")
	}
	next, _ := m.Update(readResult{token: m.previewToken, letter: serverLetter})
	m = next.(Model)
	if m.letter.Starred == before {
		t.Fatal("a concurrent message read overwrote the optimistic star")
	}
	next, _ = m.Update(cmd())
	m = next.(Model)
	if m.messages[0].Starred != before || m.letter.Starred != before {
		t.Fatal("failed star did not restore the list and reader")
	}
	if !m.failure {
		t.Fatal("failed mutation did not report an error")
	}
	if len(m.pendingFlagValues) != 0 {
		t.Fatal("failed flag left stale optimistic state")
	}
}

func TestRefreshCannotRestoreUnreadWhileReadIsPending(t *testing.T) {
	m := fixture(t)
	m.messages[0].Unread = true
	m.letter.Message = m.messages[0]
	m.displayedKey = m.pageKey()
	m.pendingKey = m.displayedKey
	m.loadToken = 7
	m.syncing = true
	stale := append([]mailbox.Message(nil), m.messages...)

	m, save := key(m, "enter")
	if save == nil || m.messages[0].Unread || m.letter.Unread {
		t.Fatal("opening mail during refresh did not mark it read immediately")
	}
	refreshToken := m.loadToken
	next, _ := m.Update(loaded{
		token:   refreshToken,
		request: pageRequest{token: refreshToken, folder: m.folderPath(), key: m.pendingKey},
		page:    mailbox.Page{Messages: stale, Total: len(stale)},
	})
	m = next.(Model)
	if m.syncing || m.messages[0].Unread || m.letter.Unread {
		t.Fatal("stale refresh restored unread state while the read was pending")
	}

	next, _ = m.Update(save())
	m = next.(Model)
	if m.messages[0].Unread || m.letter.Unread || len(m.pendingFlagValues) != 0 {
		t.Fatal("confirmed read did not preserve the optimistic state")
	}
}

func TestConfirmedReadInvalidatesOlderRefresh(t *testing.T) {
	m := fixture(t)
	m.messages[0].Unread = true
	m.letter.Message = m.messages[0]
	m.displayedKey = m.pageKey()
	m.pendingKey = m.displayedKey
	m.loadToken = 11
	m.syncing = true
	stale := append([]mailbox.Message(nil), m.messages...)

	m, save := key(m, "enter")
	oldToken := m.loadToken
	next, refresh := m.Update(save())
	m = next.(Model)
	if refresh == nil || m.loadToken <= oldToken || !m.syncing {
		t.Fatalf("confirmed read did not replace the older refresh: refresh=%v token=%d old=%d syncing=%v status=%q", refresh != nil, m.loadToken, oldToken, m.syncing, m.status)
	}
	next, _ = m.Update(loaded{
		token:   oldToken,
		request: pageRequest{token: oldToken, folder: m.folderPath(), key: m.pendingKey},
		page:    mailbox.Page{Messages: stale, Total: len(stale)},
	})
	m = next.(Model)
	if m.messages[0].Unread {
		t.Fatal("invalidated refresh restored unread state")
	}
}

func TestPreviewMarksReadDuringRefresh(t *testing.T) {
	m := fixture(t)
	m.prefs.MarkRead = true
	m.syncing = true
	m.messages[0].Unread = true
	letter := *m.letter
	letter.Unread = true

	cmd := m.showLetter(letter)
	if cmd == nil || m.messages[0].Unread || m.letter.Unread || len(m.pendingFlagValues) != 1 {
		t.Fatal("preview did not mark unread mail immediately during refresh")
	}
}
func TestComposeRetainsDraftAndRequiresSendConfirmation(t *testing.T) {
	m := fixture(t)
	m, _ = key(m, "r")
	if m.mode != modeCompose || m.composeField != 2 || !strings.HasPrefix(m.compose[1].Value(), "Re:") {
		t.Fatal("reply not initialized")
	}
	m.body.SetValue("Coffee sounds great.")
	m, cmd := key(m, "ctrl+x")
	if m.confirm != confirmSend || cmd != nil {
		t.Fatal("send must wait for confirmation")
	}
	m, _ = key(m, "esc")
	if m.body.Value() == "" {
		t.Fatal("cancel discarded draft")
	}
	m, _ = key(m, "ctrl+x")
	m.prefs.SendDelay = 0
	m, cmd = key(m, "y")
	if m.mode != modeMail || cmd == nil || len(m.outbox) != 1 {
		t.Fatal("send not queued")
	}
	next, sendCmd := m.Update(cmd())
	m = next.(Model)
	if sendCmd == nil {
		t.Fatal("send countdown did not dispatch")
	}
	next, _ = m.Update(sendCmd())
	m = next.(Model)
	p, _ := m.service.List("Sent", "", 50)
	if p.Total != 1 {
		t.Fatalf("expected one demo message, got %d", p.Total)
	}
}
func TestSplitViewFitsTerminal(t *testing.T) {
	for _, w := range []int{60, 80, 100, 110, 140, 200} {
		t.Run(string(rune(w)), func(t *testing.T) {
			m := fixture(t)
			m.width = w
			m.height = 30
			m.updateBody()
			for _, focus := range []pane{paneFolders, paneList, paneReader} {
				m.focus = focus
				view := m.frame()
				if !strings.Contains(view, "Mira Chen") || !strings.Contains(view, "Found our next") {
					t.Fatalf("missing list or reader at width %d", w)
				}
				for _, line := range strings.Split(view, "\n") {
					if ansi.StringWidth(line) > w {
						t.Fatalf("line width %d exceeds %d: %q", ansi.StringWidth(line), w, line)
					}
				}
				if len(strings.Split(view, "\n")) > m.height {
					t.Fatalf("height exceeds terminal")
				}
			}
		})
	}
}
func TestAttachmentPathsCannotEscape(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	r := saveAttachments([]mailbox.Attachment{{Name: "../../outside.txt", Data: []byte("test")}, {Name: "../../outside.txt", Data: []byte("other")}})
	if r.err != nil || r.count != 2 {
		t.Fatal(r)
	}
	entries, e := os.ReadDir(r.path)
	if e != nil || len(entries) != 2 {
		t.Fatal(e)
	}
	if _, e = os.Stat(home + "/outside.txt"); !os.IsNotExist(e) {
		t.Fatal("attachment escaped destination")
	}
}
func TestKittyImageProtocol(t *testing.T) {
	if _, err := exec.LookPath("kitten"); err != nil {
		t.Skip("kitten unavailable")
	}
	t.Setenv("TERM", "xterm-kitty")
	t.Setenv("TMUX", "")
	t.Setenv("POSTE_NO_IMAGES", "")
	m := fixture(t)
	r := renderImageParts(m.letter.Attachments, 7, 45)
	if r.err != nil {
		t.Fatal(r.err)
	}
	if !strings.Contains(r.protocol, "a=T") || !strings.Contains(r.content, "\U0010eeee") {
		t.Fatal("missing Kitty upload or placeholders")
	}
	if r.token != 7 {
		t.Fatal("wrong image generation")
	}
	for _, line := range strings.Split(r.content, "\n") {
		if ansi.StringWidth(line) > 45 {
			t.Fatal("image exceeds pane")
		}
	}
}
