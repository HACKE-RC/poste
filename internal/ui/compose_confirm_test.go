package ui

import (
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/hacke-rc/poste/internal/account"
	"github.com/hacke-rc/poste/internal/mailbox"
)

func clickZone(t *testing.T, m Model, id string) (Model, tea.Cmd, bool) {
	t.Helper()
	_, zs := m.screen()
	for _, z := range zs {
		if z.id == id {
			x := (z.bounds.Min.X + z.bounds.Max.X) / 2
			y := (z.bounds.Min.Y + z.bounds.Max.Y) / 2
			next, cmd := m.Update(mouseMsg{X: x, Y: y, Action: mousePress, Button: tea.MouseLeft})
			return next.(Model), cmd, true
		}
	}
	return m, nil, false
}

func TestComposerCloseShowsModalPopupWithKeyboardAndMouse(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	m := fixture(t)
	m.width, m.height = 100, 32
	m.openDraft(mailbox.Draft{To: "alice@example.com", Subject: "Hello", Body: "Draft text"})

	// Pressing Esc opens the centered modal popup and hides the input cursor.
	m, _ = key(m, "esc")
	if m.confirm != confirmDraft || m.confirmChoice != 0 {
		t.Fatalf("Esc did not open close popup: confirm=%q choice=%d", m.confirm, m.confirmChoice)
	}
	frame, cur := m.frameAndCursor()
	if cur != nil {
		t.Fatalf("input cursor stayed visible behind close popup: %+v", cur)
	}
	plain := ansi.Strip(frame)
	for _, want := range []string{"Keep this draft?", "Save draft", "Discard & close", "Keep writing"} {
		if !strings.Contains(plain, want) {
			t.Fatalf("close popup missing %q:\n%s", want, plain)
		}
	}

	// Arrow down moves selection to Discard & close; Enter discards without saving.
	next, _ := m.Update(tea.KeyPressMsg{Code: tea.KeyDown})
	m = next.(Model)
	if m.confirmChoice != 1 {
		t.Fatalf("Down did not select Discard & close: choice=%d", m.confirmChoice)
	}
	m, _ = key(m, "enter")
	if m.mode != modeMail || m.confirm != confirmNone {
		t.Fatalf("Enter on Discard & close did not close composer: mode=%v confirm=%q", m.mode, m.confirm)
	}

	// Re-open composer, open popup, click outside popup -> dismisses back to composer.
	m.openDraft(mailbox.Draft{To: "alice@example.com", Subject: "Second", Body: "Still writing"})
	m, _ = key(m, "esc")
	next, _ = m.Update(mouseMsg{X: 0, Y: 0, Action: mousePress, Button: tea.MouseLeft})
	m = next.(Model)
	if m.mode != modeCompose || m.confirm != confirmNone {
		t.Fatalf("clicking outside close popup did not cancel: mode=%v confirm=%q", m.mode, m.confirm)
	}

	// Open popup again and click Save draft -> saves draft and returns to mail.
	m, _ = key(m, "esc")
	var clicked bool
	m, _, clicked = clickZone(t, m, "confirmOption:0")
	if !clicked || m.mode != modeMail || m.confirm != confirmNone {
		t.Fatalf("clicking Save draft did not save and close: clicked=%v mode=%v confirm=%q", clicked, m.mode, m.confirm)
	}
}

func TestComposerClosePopupResumedDraftAndSmallTerminal(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	m := fixture(t)
	m.width, m.height = 60, 18
	orig := mailbox.Draft{To: "alice@example.com", Subject: "Saved", Body: "Original"}
	m.openDraft(orig)
	m.draftOriginal = &orig

	m, _ = key(m, "esc")
	frame := ansi.Strip(m.frame())
	for _, want := range []string{"Keep your changes?", "Save changes", "Discard changes", "Keep writing"} {
		if !strings.Contains(frame, want) {
			t.Fatalf("resumed draft close popup missing %q at 60x18:\n%s", want, frame)
		}
	}
	if lines := strings.Split(frame, "\n"); len(lines) != 18 {
		t.Fatalf("popup overflowed 60x18 terminal: got %d lines", len(lines))
	}
}

func TestConfirmSendAndConflictPopups(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	m := fixture(t)
	m.width, m.height = 100, 32
	m.openDraft(mailbox.Draft{
		To:      "alice@example.com",
		CC:      "bob@example.com",
		Subject: "Quarterly report",
		Body:    "Please see the attached file.",
	})

	m, _ = key(m, "ctrl+x")
	if m.confirm != confirmSend || m.confirmChoice != 0 {
		t.Fatalf("Ctrl+X did not open send popup: confirm=%q choice=%d", m.confirm, m.confirmChoice)
	}
	frame, cur := m.frameAndCursor()
	if cur != nil {
		t.Fatalf("cursor remained visible behind send popup: %+v", cur)
	}
	plain := ansi.Strip(frame)
	for _, want := range []string{"Send this message?", "alice@example.com", "(+1 Cc/Bcc)", "Quarterly report", "mentions an attachment", "Send message", "Keep editing"} {
		if !strings.Contains(plain, want) {
			t.Fatalf("send popup missing %q:\n%s", want, plain)
		}
	}

	// Navigating to Keep editing and pressing Enter cancels without sending.
	next, _ := m.Update(tea.KeyPressMsg{Code: tea.KeyDown})
	m = next.(Model)
	m, _ = key(m, "enter")
	if m.confirm != confirmNone || m.mode != modeCompose {
		t.Fatalf("Keep editing did not return to composer: confirm=%q mode=%v", m.confirm, m.mode)
	}

	// Send conflict renders warning modal; clicking option 0 confirms send.
	m.confirm = confirmSendConflict
	m.confirmChoice = 0
	conflictPlain := ansi.Strip(m.frame())
	if !strings.Contains(conflictPlain, "Draft changed on server") || !strings.Contains(conflictPlain, "Send my version") {
		t.Fatalf("conflict popup missing expected text:\n%s", conflictPlain)
	}
	m.confirm = confirmSend
	var clicked bool
	m, _, clicked = clickZone(t, m, "confirmOption:0")
	if !clicked || m.confirm != confirmNone || m.mode != modeMail {
		t.Fatalf("clicking Send message did not queue send: clicked=%v confirm=%q mode=%v", clicked, m.confirm, m.mode)
	}
}

func TestConfirmTrashPopupSingleAndBatch(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	m := fixture(t)
	m.width, m.height = 100, 32
	m.focus = paneList
	subject := m.messages[0].Subject

	m, _ = key(m, "#")
	if m.confirm != confirmTrash || m.confirmChoice != 0 {
		t.Fatalf("# did not open trash popup: confirm=%q choice=%d", m.confirm, m.confirmChoice)
	}
	plain := ansi.Strip(m.frame())
	for _, want := range []string{"Move to Trash?", subject, "Move to Trash", "Cancel"} {
		if !strings.Contains(plain, want) {
			t.Fatalf("trash popup missing %q:\n%s", want, plain)
		}
	}

	// Clicking Cancel dismisses without deleting.
	var clicked bool
	m, _, clicked = clickZone(t, m, "confirmOption:1")
	if !clicked || m.confirm != confirmNone || m.messages[0].Subject != subject {
		t.Fatalf("clicking Cancel did not preserve message: clicked=%v confirm=%q", clicked, m.confirm)
	}

	// Batch selection shows count in popup and clicking Move moves them.
	m.batchSelection = map[uint32]bool{m.messages[0].UID: true, m.messages[1].UID: true}
	m, _ = key(m, "#")
	batchPlain := ansi.Strip(m.frame())
	if !strings.Contains(batchPlain, "Move 2 messages to Trash?") {
		t.Fatalf("batch trash popup missing count:\n%s", batchPlain)
	}
	m, _, clicked = clickZone(t, m, "confirmOption:0")
	if !clicked || m.confirm != confirmNone {
		t.Fatalf("clicking Move to Trash did not run: clicked=%v confirm=%q", clicked, m.confirm)
	}
}

func TestConfirmQuitWithPendingSendsPopup(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	m := fixture(t)
	m.width, m.height = 100, 32

	// With no pending sends, q quits immediately.
	mEmpty, cmd := key(m, "q")
	if !mEmpty.quitting || cmd == nil {
		t.Fatalf("q without pending sends did not quit immediately: quitting=%v cmd=%v", mEmpty.quitting, cmd)
	}

	// With a queued send, q opens the modal popup instead of quitting.
	m.outbox = map[string]account.DraftRecord{
		"draft-1": {
			ID:     "draft-1",
			Email:  m.email,
			State:  account.DraftStateQueued,
			SendAt: time.Now().Add(20 * time.Second),
			Draft:  mailbox.Draft{To: "alice@example.com", Subject: "Pending"},
		},
	}
	m, cmd = key(m, "q")
	if m.quitting || cmd != nil || m.confirm != confirmQuit {
		t.Fatalf("q with pending sends did not open quit popup: quitting=%v confirm=%q", m.quitting, m.confirm)
	}
	plain := ansi.Strip(m.frame())
	for _, want := range []string{"Pending sends in outbox", "Stay in Poste", "Send now & stay", "Quit anyway"} {
		if !strings.Contains(plain, want) {
			t.Fatalf("quit popup missing %q:\n%s", want, plain)
		}
	}

	// Pressing Enter on default option (Stay in Poste) keeps Poste open.
	m, cmd = key(m, "enter")
	if m.quitting || cmd != nil || m.confirm != confirmNone {
		t.Fatalf("Stay in Poste did not keep Poste open: quitting=%v confirm=%q", m.quitting, m.confirm)
	}

	// Pressing q twice quits anyway.
	m, _ = key(m, "q")
	m, cmd = key(m, "q")
	if !m.quitting || cmd == nil {
		t.Fatalf("second q in quit popup did not quit: quitting=%v cmd=%v", m.quitting, cmd)
	}
}

func TestConfirmSendConflictResetsBaseGeneration(t *testing.T) {
	m := privacyFixture(t)
	m.demo = false
	m.prefs.SendDelay = 20
	d := mailbox.Draft{To: "test@example.com", Subject: "Stale base", Body: "Local body"}
	m.openDraft(d)
	r := account.DraftRecord{
		ID:               m.draftID,
		Email:            m.email,
		Draft:            d,
		State:            account.DraftStateDraft,
		SyncState:        account.DraftSyncConflict,
		RemoteGeneration: 2,
		Remote:           mailbox.DraftRef{Key: m.draftID, ID: "remote"},
	}
	if err := account.SaveDraftRecord(r); err != nil {
		t.Fatal(err)
	}
	m.draftBaseGeneration = 1

	// First send attempt detects conflict and opens confirmSendConflict.
	m, _ = key(m, "ctrl+x")
	m, _ = key(m, "y")
	if m.confirm != confirmSendConflict {
		t.Fatalf("expected confirmSendConflict, got confirm=%q status=%q", m.confirm, m.status)
	}

	// Confirming "Send my version" must reset draftBaseGeneration and queue the send.
	m, cmd := key(m, "y")
	if m.confirm != confirmNone || m.mode != modeMail || cmd == nil {
		t.Fatalf("Send my version failed: confirm=%q mode=%v cmd=%v status=%q", m.confirm, m.mode, cmd, m.status)
	}
	if m.draftBaseGeneration != 0 {
		t.Fatalf("draftBaseGeneration=%d, want 0", m.draftBaseGeneration)
	}
	saved, err := account.LoadDraftRecord(m.email, m.draftID)
	if err != nil || saved.State != account.DraftStateQueued || saved.Remote.ID != "" {
		t.Fatalf("local version not queued independently: %#v %v", saved, err)
	}
}

func TestConfirmQuitSendNowFlushesBackgroundAccountViews(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	m := fixture(t)
	m.width, m.height = 100, 32
	origin := m.service
	originEmail := m.email

	// Queue a send on the first account with a long undo delay, then switch accounts.
	m.openDraft(mailbox.Draft{To: "alice@example.com", Subject: "Background queued", Body: "From first account"})
	m.prefs.SendDelay = 30
	if _, err := m.queueSend(); err != nil {
		t.Fatal(err)
	}
	bgID := m.draftID
	m.switchAccount("work@gmail.com")
	activeService := m.service

	// Also queue a send on the active account to verify both active and background flush.
	m.openDraft(mailbox.Draft{To: "bob@example.com", Subject: "Active queued", Body: "From work account"})
	m.prefs.SendDelay = 30
	if _, err := m.queueSend(); err != nil {
		t.Fatal(err)
	}

	a := App{m}
	next, cmd := a.Update(textKey("q"))
	a = next.(App)
	if a.quitting || cmd != nil || a.confirm != confirmQuit {
		t.Fatalf("q with queued sends did not open confirmQuit: quitting=%v confirm=%q", a.quitting, a.confirm)
	}
	if plain := ansi.Strip(a.frame()); !strings.Contains(plain, "Send now & stay") {
		t.Fatalf("quit popup missing Send now & stay:\n%s", plain)
	}

	// Pressing 's' flushes queued sends across both active and background accounts.
	next, cmd = a.Update(textKey("s"))
	a = next.(App)
	if a.quitting || a.confirm != confirmNone || cmd == nil {
		t.Fatalf("Send now & stay did not dispatch sends: quitting=%v confirm=%q cmd=%v", a.quitting, a.confirm, cmd)
	}
	bgView := a.accountViews[strings.ToLower(originEmail)]
	if bgView == nil || bgView.outbox[bgID].State != account.DraftStateSending {
		t.Fatalf("background account send did not enter sending state: %#v", bgView.outbox[bgID])
	}

	var deliver func(tea.Cmd)
	deliver = func(c tea.Cmd) {
		if c == nil {
			return
		}
		msg := c()
		if batch, ok := msg.(tea.BatchMsg); ok {
			for _, sub := range batch {
				deliver(sub)
			}
			return
		}
		next, _ = a.Update(msg)
		a = next.(App)
	}
	deliver(cmd)

	if a.email != "work@gmail.com" {
		t.Fatalf("delivery changed active account to %q", a.email)
	}
	bgSent, err := origin.List("Sent", "", 20)
	if err != nil || bgSent.Total != 1 || bgSent.Messages[0].Subject != "Background queued" {
		t.Fatalf("background queued send not delivered through origin service: %#v %v", bgSent, err)
	}
	activeSent, err := activeService.List("Sent", "", 20)
	if err != nil || activeSent.Total != 1 || activeSent.Messages[0].Subject != "Active queued" {
		t.Fatalf("active queued send not delivered through active service: %#v %v", activeSent, err)
	}
}

func TestRemoveBackgroundSyncRequiresConfirmation(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	oldInstalled, oldRemove := backgroundInstalled, backgroundRemove
	defer func() {
		backgroundInstalled = oldInstalled
		backgroundRemove = oldRemove
	}()
	removed := false
	backgroundInstalled = func() bool { return true }
	backgroundRemove = func() error {
		removed = true
		return nil
	}

	m := fixture(t)
	m.width, m.height = 100, 32
	m.openMenu(menuSync)
	cmd := m.toggleBackgroundService()
	if cmd != nil || removed || m.menu.kind != menuRemoveBackground {
		t.Fatalf("Remove background sync did not open confirmation menu: menu=%q removed=%v", m.menu.kind, removed)
	}

	// Default selection (Keep background sync) returns to Sync & storage without removing.
	m, cmd = key(m, "enter")
	if cmd != nil || removed || m.menu.kind != menuSync {
		t.Fatalf("Keep background sync did not cancel cleanly: menu=%q removed=%v", m.menu.kind, removed)
	}

	// Confirming Remove runs backgroundRemove.
	m.toggleBackgroundService()
	next, _ := m.Update(tea.KeyPressMsg{Code: tea.KeyDown})
	m = next.(Model)
	m, cmd = key(m, "enter")
	if cmd == nil || m.menu.kind != menuSync {
		t.Fatalf("Remove background sync did not dispatch removal: menu=%q cmd=%v", m.menu.kind, cmd)
	}
	_ = cmd()
	if !removed {
		t.Fatal("confirmed removal did not invoke backgroundRemove")
	}
}

func TestFolderPickerFloatsOverDimmedInboxWithMouse(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	m := fixture(t)
	m.width, m.height = 100, 32
	m, _ = key(m, "b")
	if !m.folderPicker {
		t.Fatal("b did not open folder picker")
	}
	plain := ansi.Strip(m.frame())
	if !strings.Contains(plain, "Mailboxes") || !strings.Contains(plain, "●") {
		t.Fatalf("folder popup missing title or active marker:\n%s", plain)
	}
	// Clicking outside the popup closes it.
	next, _ := m.Update(mouseMsg{X: 0, Y: 0, Action: mousePress, Button: tea.MouseLeft})
	m = next.(Model)
	if m.folderPicker {
		t.Fatal("clicking outside folder popup did not close it")
	}
	// Clicking a mailbox row opens that folder.
	m, _ = key(m, "b")
	var clicked bool
	m, _, clicked = clickZone(t, m, "folderChoice:1")
	if !clicked || m.folderPicker || m.folder != 1 {
		t.Fatalf("clicking folderChoice:1 did not open folder 1: clicked=%v open=%v folder=%d", clicked, m.folderPicker, m.folder)
	}
}

func TestThemePickerFloatsOverLiveInboxWithMouse(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	old := themeStyles().theme.ID
	defer SetTheme(old)
	_ = SetTheme("poste")

	m := fixture(t)
	m.width, m.height = 120, 34
	m, _ = key(m, "T")
	if !m.themePicker {
		t.Fatal("T did not open theme picker")
	}
	plain := ansi.Strip(m.frame())
	// Live mail screen stays visible around the floating theme popup.
	if !strings.Contains(plain, "Choose your colors") || !strings.Contains(plain, "MAILBOXES") || !strings.Contains(plain, "Inbox") {
		t.Fatalf("theme popup did not float over live inbox:\n%s", plain)
	}
	// Clicking another theme previews it; clicking outside cancels and reverts.
	var clicked bool
	m, _, clicked = clickZone(t, m, "theme:1")
	if !clicked || !m.themePicker || themeStyles().theme.ID != themes[1].ID {
		t.Fatalf("clicking theme:1 did not preview: clicked=%v open=%v theme=%q", clicked, m.themePicker, themeStyles().theme.ID)
	}
	next, _ := m.Update(mouseMsg{X: 0, Y: 0, Action: mousePress, Button: tea.MouseLeft})
	m = next.(Model)
	if m.themePicker || themeStyles().theme.ID != "poste" {
		t.Fatalf("clicking outside theme popup did not revert: open=%v theme=%q", m.themePicker, themeStyles().theme.ID)
	}
}
