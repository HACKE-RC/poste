package ui

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/hacke-rc/poste/internal/account"
	"github.com/hacke-rc/poste/internal/mailbox"
)

func TestAddingAccountDoesNotInheritOutboxOrDrafts(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	m := fixture(t)
	m.openDraft(mailbox.Draft{To: "test@example.com", Body: "Keep with original account"})
	m.queueSend()
	oldEmail, id := m.email, m.draftID
	m.unreadFilter = true
	m.addAccount()
	m.chooseMenu()
	if m.email != "" || len(m.outbox) != 0 || len(m.demoDrafts) != 0 || m.unreadFilter {
		t.Fatal("new login inherited account state")
	}
	s := mailbox.NewDemo()
	f, _ := s.Folders()
	m.acceptConnection(connected{email: "new@example.com", service: s, folders: f})
	if len(m.outbox) != 0 || len(m.demoDrafts) != 0 || m.draftID != "" {
		t.Fatal("new account inherited composing state")
	}
	old := m.accountViews[oldEmail]
	if old == nil || old.outbox[id].Email != oldEmail {
		t.Fatal("original pending send was lost")
	}
	if m.cancelPendingSend() {
		t.Fatal("new account canceled the previous account's send")
	}
}

func TestSessionOnlyAccountRemainsInPicker(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	m := fixture(t)
	m.demo = false
	m.email = "session@example.com"
	m.identities = []account.Identity{{Email: m.email, Name: "Session"}}
	m.rememberView()
	m.refreshIdentities("second@example.com")
	m.openMenu(menuAccounts)
	items := m.menuItems()
	if len(items) != 4 || items[0].title != "Session" {
		t.Fatal("session connection became unreachable", items)
	}
}

type partialService struct {
	mailbox.Service
	failApply, failUndo uint32
	undoCalls           map[uint32]int
}

func (s *partialService) Apply(v mailbox.Mutation) (mailbox.Receipt, error) {
	if v.Message.UID == s.failApply {
		return mailbox.Receipt{}, errors.New("synthetic apply failure")
	}
	return mailbox.Apply(s.Service, v)
}
func (s *partialService) Undo(r mailbox.Receipt) error {
	s.undoCalls[r.After.Message.UID]++
	if r.After.Message.UID == s.failUndo {
		return errors.New("synthetic undo conflict")
	}
	return mailbox.Undo(s.Service, r)
}

func TestPartialBatchAndUndoKeepOnlyUnresolvedWork(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	m := fixture(t)
	uids := []uint32{m.messages[0].UID, m.messages[1].UID, m.messages[2].UID}
	failedBefore := m.messages[2].Starred
	s := &partialService{Service: m.service, failApply: uids[2], failUndo: uids[1], undoCalls: map[uint32]int{}}
	m.service = s
	m.batchSelection = map[uint32]bool{uids[0]: true, uids[1]: true, uids[2]: true}
	cmd := m.applyBatch(mailbox.Mutation{Kind: mailbox.MutationFlag, Flag: mailbox.FlagStarred, Value: true})
	for _, item := range m.messages[:3] {
		if !item.Starred {
			t.Fatal("batch star was not visible before Gmail completed")
		}
	}
	r := batchResultFrom(t, cmd)
	m.acceptBatch(r)
	if len(r.results) != 2 || len(r.failures) != 1 || len(m.batchSelection) != 1 || !m.batchSelection[uids[2]] {
		t.Fatal("partial batch lost failed selection")
	}
	if !m.messages[0].Starred || !m.messages[1].Starred || m.messages[2].Starred != failedBefore {
		t.Fatal("partial batch did not retain successes and restore the failure")
	}
	m.demo = false // Persist synthetic history only, using isolated config.
	m.persistHistory()
	loaded, err := account.LoadHistory(m.email)
	if err != nil || len(loaded) != 1 || len(loaded[0].Receipts) != 2 {
		t.Fatal("history did not survive reload", err)
	}
	u := m.undoAction(-1)().(undoResult)
	m.acceptUndo(u)
	if m.history[0].Undone || len(m.history[0].Receipts) != 1 {
		t.Fatal("partial undo discarded unresolved receipt")
	}
	m.syncing = false
	s.failUndo = 0
	u = m.undoAction(-1)().(undoResult)
	m.acceptUndo(u)
	if !m.history[0].Undone || s.undoCalls[uids[0]] != 1 || s.undoCalls[uids[1]] != 2 {
		t.Fatal("retry repeated successful undo")
	}
}

func TestTypingAutosavesWithoutClosingEditor(t *testing.T) {
	m := fixture(t)
	m.openDraft(mailbox.Draft{To: "one@example.com", Body: "Draft"})
	m.focusCompose(2)
	next, cmd := m.Update(textKey(" written"))
	m = next.(Model)
	var dispatch func(tea.Cmd)
	dispatch = func(cmd tea.Cmd) {
		if cmd == nil {
			return
		}
		switch msg := cmd().(type) {
		case tea.BatchMsg:
			for _, c := range msg {
				dispatch(c)
			}
		case autosaveDue:
			next, _ := m.Update(msg)
			m = next.(Model)
		}
	}
	dispatch(cmd)
	if m.mode != modeCompose || !strings.Contains(m.demoDrafts[m.draftID].Draft.Body, "written") {
		t.Fatal("typing did not autosave the current draft")
	}
}

func TestSavedSearchAndUnreadCacheIsolation(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	m := fixture(t)
	m.demo = false
	all := m.pageKey()
	m.unreadFilter = true
	if m.pageKey() == all || m.effectiveQuery() != "is:unread" {
		t.Fatal("unread filter reuses unfiltered cache")
	}
	m.saveSearchPrompt()
	m.menu.filter.SetValue("Unread mail")
	m.saveSearch()
	if len(account.Searches(m.email)) != 1 || len(account.Searches("other@example.com")) != 0 {
		t.Fatal("saved searches crossed accounts")
	}
	m.unreadFilter = false
	m.chooseSearch("0")
	if m.query != "is:unread" || m.unreadFilter {
		t.Fatal("saved query was not restored")
	}
}

func TestHelpUsesSingleHeadingsAndSharedMouseRows(t *testing.T) {
	m := fixture(t)
	m.width, m.height = 100, 34
	m.openMenu(menuHelp)
	if strings.Count(m.menuView(), "NAVIGATE") != 1 {
		t.Fatal("help repeats section names")
	}
	for _, line := range strings.Split(m.menuView(), "\n") {
		if strings.Contains(line, "Keyboard guide") && !strings.Contains(line, fmt.Sprintf("1 / %d", len(m.menuItems()))) {
			t.Fatal("help header wrapped inside its padding")
		}
	}
	m.menu.filter.SetValue("bcc")
	if len(m.menuItems()) == 0 {
		t.Fatal("composer fields missing from help")
	}
	m.openMenu(menuSettings)
	layout := m.menuLayout()
	m.mouseEvent(mouseMsg{X: layout.x + 5, Y: layout.y + 6, Button: tea.MouseLeft, Action: mousePress})
	if m.menu.kind != menuAppearance {
		t.Fatal("settings mouse hit does not match its visible row", m.menu.kind)
	}
}

func TestRefreshPreferenceInvalidatesPreviousTimer(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	m := fixture(t)
	m.prefs.RefreshSeconds = 600
	old := m.refreshEpoch
	m.changeSetting("refresh")
	m.menu.numberInput.SetValue("0")
	m.saveNumberSetting()
	if m.prefs.RefreshSeconds != 0 {
		t.Fatal("manual refresh not selected")
	}
	_, cmd := m.Update(refreshDue(old))
	if cmd != nil {
		t.Fatal("old automatic refresh timer remained active")
	}
	if m.refreshTimer() != nil {
		t.Fatal("manual refresh scheduled a timer")
	}
}

func TestWindowFocusRefreshesAfterBlur(t *testing.T) {
	m := fixture(t)
	m.displayedKey = m.pageKey()
	m.status = "Ready"

	next, cmd := m.Update(tea.FocusMsg{})
	m = next.(Model)
	if cmd != nil || m.syncing {
		t.Fatal("initial focus caused a duplicate startup refresh")
	}

	next, cmd = m.Update(tea.BlurMsg{})
	m = next.(Model)
	if cmd != nil || !m.windowBlurred {
		t.Fatal("window blur was not recorded")
	}

	next, cmd = m.Update(tea.FocusMsg{})
	m = next.(Model)
	if cmd == nil || m.windowBlurred || !m.syncing || m.status != "Ready" {
		t.Fatalf("foreground refresh did not start: syncing=%v status=%q", m.syncing, m.status)
	}
}

func TestWindowFocusDoesNotInterruptActiveRefresh(t *testing.T) {
	m := fixture(t)
	m.windowBlurred = true
	m.syncing = true
	next, cmd := m.Update(tea.FocusMsg{})
	m = next.(Model)
	if cmd != nil || m.windowBlurred {
		t.Fatal("focus restarted an active refresh")
	}
}

func TestBackgroundSyncSettingShowsInstallState(t *testing.T) {
	config := t.TempDir()
	t.Setenv("XDG_CONFIG_HOME", config)
	t.Setenv("HOME", config)
	m := fixture(t)
	m.openMenu(menuSync)
	find := func() menuItem {
		for _, item := range m.settingItems(menuSync) {
			if item.id == "background" {
				return item
			}
		}
		t.Fatal("background sync setting missing")
		return menuItem{}
	}
	if item := find(); item.key != "Install…" || !strings.Contains(item.detail, "closed") {
		t.Fatalf("install action is unclear: %#v", item)
	}
	cmd := m.changeSetting("background")
	if cmd == nil || !m.busy {
		t.Fatal("install action did not start in the background")
	}
	next, _ := m.Update(backgroundServiceResult{installed: true})
	m = next.(Model)
	if m.busy || !strings.Contains(m.status, "installed and running") {
		t.Fatal("successful installation was not reported")
	}
	unitPath := filepath.Join(config, "systemd", "user", "poste-sync.service")
	if runtime.GOOS == "darwin" {
		unitPath = filepath.Join(config, "Library", "LaunchAgents", "com.hacke-rc.poste.sync.plist")
	}
	if err := os.MkdirAll(filepath.Dir(unitPath), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(unitPath, []byte("test"), 0600); err != nil {
		t.Fatal(err)
	}
	if item := find(); item.key != "Remove…" || !strings.Contains(item.detail, "Installed") {
		t.Fatalf("remove action is unclear: %#v", item)
	}
}

func TestReplyAllForwardAndContactsStayWithAccount(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	m := fixture(t)
	m.identities[0].Signature = "My signature"
	m.letter.To = m.email + ", teammate@example.com"
	m.letter.CC = "teammate@example.com, cc@example.com"
	m.replyAll()
	if strings.Count(m.draft().CC, "teammate@example.com") != 1 || strings.Contains(m.draft().CC, m.email) || !strings.Contains(m.draft().Body, "My signature") {
		t.Fatal("reply-all recipients/signature incorrect", m.draft().CC)
	}
	m.mode = modeMail
	m.startForward()
	if !strings.Contains(m.draft().Body, "Forwarded message") || !strings.Contains(m.draft().Body, "My signature") || len(m.draft().Attachments) != len(m.letter.Attachments) {
		t.Fatal("forward lost content")
	}
	if err := account.SaveContacts("other@example.com", []string{"private@example.com"}); err != nil {
		t.Fatal(err)
	}
	m.demo = false
	if strings.Contains(strings.Join(m.recipientCandidates(), " "), "private@example.com") {
		t.Fatal("contact suggestion crossed accounts")
	}
}

func TestReplyAllShortcutAltShiftR(t *testing.T) {
	for _, tc := range []struct {
		name string
		msg  tea.KeyPressMsg
	}{
		{"alt+shift+r", tea.KeyPressMsg{Code: 'r', Mod: tea.ModAlt | tea.ModShift}},
		{"alt+R", tea.KeyPressMsg{Code: 'R', Mod: tea.ModAlt}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("XDG_CONFIG_HOME", t.TempDir())
			m := fixture(t)
			m.letter.To = m.email + ", teammate@example.com"
			m.letter.CC = "cc@example.com"
			next, _ := m.Update(tc.msg)
			m = next.(Model)
			if m.mode != modeCompose {
				t.Fatalf("%s (%q) did not open reply-all composer; mode=%v", tc.name, tc.msg.String(), m.mode)
			}
			if !strings.Contains(m.draft().CC, "teammate@example.com") || !strings.Contains(m.draft().CC, "cc@example.com") {
				t.Fatalf("%s (%q) did not populate reply-all recipients: CC=%q", tc.name, tc.msg.String(), m.draft().CC)
			}
		})
	}
}
