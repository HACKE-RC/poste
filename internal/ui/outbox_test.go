package ui

import (
	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"fmt"
	"github.com/charmbracelet/x/ansi"
	"github.com/hacke-rc/poste/internal/account"
	"github.com/hacke-rc/poste/internal/mailbox"
	"maps"
	"strings"
	"testing"
	"time"
)

func TestSendCountdownUpdatesWithoutOtherInput(t *testing.T) {
	m := fixture(t)
	m.openDraft(mailbox.Draft{To: "test@example.com", Body: "Countdown test"})
	m.prefs.SendDelay = 10
	cmd, _ := m.queueSend()
	a := App{m}
	seconds := func() int {
		var n int
		if _, err := fmt.Sscanf(a.pendingNotice(), "Sending in %ds", &n); err != nil {
			t.Fatal("countdown disappeared before deadline", a.pendingNotice())
		}
		return n
	}
	previous := seconds()
	// Run commands as Bubble Tea does: a batch's commands at once, each
	// message back through Update.
	events := make(chan tea.Msg, 64)
	var run func(tea.Cmd)
	run = func(c tea.Cmd) {
		if c == nil {
			return
		}
		go func() {
			msg := c()
			if batch, ok := msg.(tea.BatchMsg); ok {
				for _, c := range batch {
					run(c)
				}
				return
			}
			events <- msg
		}()
	}
	if cmd == nil {
		t.Fatal("countdown did not schedule its next update")
	}
	run(cmd)
	for i := 0; i < 2; i++ {
		deadline := time.After(3 * time.Second)
		for seconds() >= previous {
			select {
			case msg := <-events:
				next, nextCmd := a.Update(msg)
				a = next.(App)
				run(nextCmd)
			case <-deadline:
				t.Fatal("countdown stayed frozen without keyboard or spinner events")
			}
		}
		current := seconds()
		if current >= previous || current <= 0 {
			t.Fatalf("countdown did not decrease: %d -> %d", previous, current)
		}
		if a.outbox[a.draftID].State != account.DraftStateQueued {
			t.Fatal("countdown sent mail before the deadline")
		}
		previous = current
	}
	a.cancelPendingSend()
	if next := a.beginDelivery(sendDue{a.email, a.draftID}); next != nil {
		t.Fatal("canceled countdown kept running")
	}
}

func TestUppercaseYConfirmsSendInVimMode(t *testing.T) {
	m := privacyFixture(t)
	m.prefs.VimBindings = true
	m.prefs.SendDelay = 0
	m.openDraft(mailbox.Draft{To: "test@example.com", Subject: "Confirmed send", Body: "Synthetic message"})
	m, _ = key(m, "esc")
	m, _ = key(m, "ctrl+x")
	if m.confirm != confirmSend {
		t.Fatal("send review did not open")
	}
	m, _ = key(m, "Y")
	if m.confirm != confirmNone || m.mode != modeMail {
		t.Fatal("uppercase Y did not confirm sending")
	}
	cmd := m.beginDelivery(sendDue{m.email, m.draftID})
	if cmd == nil {
		t.Fatal("confirmed send was not queued")
	}
	m.finishDelivery(cmd().(deliveryResult))
	page, err := m.service.List("Sent", "", 20)
	if err != nil || page.Total != 1 || page.Messages[0].Subject != "Confirmed send" {
		t.Fatalf("confirmed message not delivered to demo Sent: %#v %v", page, err)
	}
}

func TestCtrlYConfirmsSendWhenCtrlIsHeld(t *testing.T) {
	for _, vim := range []bool{false, true} {
		m := privacyFixture(t)
		m.prefs.VimBindings = vim
		m.openDraft(mailbox.Draft{To: "test@example.com", Subject: "Held ctrl", Body: "Synthetic message"})
		m, _ = key(m, "ctrl+x")
		if m.confirm != confirmSend {
			t.Fatalf("vim=%v: send review did not open", vim)
		}
		next, _ := m.Update(tea.KeyPressMsg{Code: 'y', Mod: tea.ModCtrl})
		m = next.(Model)
		if m.confirm != confirmNone || m.mode != modeMail {
			t.Fatalf("vim=%v: Ctrl+Y did not confirm sending", vim)
		}
	}
}

func TestComposerBlinkSupportsEveryRecipientField(t *testing.T) {
	m := fixture(t)
	m.openDraft(mailbox.Draft{})
	for _, field := range []int{0, 3, 4, 1, 2} {
		m.focusCompose(field)
		next, _ := m.Update(textinput.Blink())
		m = next.(Model)
	}
}

func TestCancelSendPreventsDeliveryAndKeepsDraft(t *testing.T) {
	m := fixture(t)
	m.openDraft(mailbox.Draft{To: "test@example.com", Body: "Saved, not sent"})
	m.prefs.SendDelay = 30
	m.queueSend()
	id := m.draftID
	if !m.cancelPendingSend() {
		t.Fatal("no pending send to cancel")
	}
	if cmd := m.beginDelivery(sendDue{m.email, id}); cmd != nil {
		t.Fatal("canceled message dispatched")
	}
	p, _ := m.service.List("Sent", "", 20)
	if p.Total != 0 {
		t.Fatal("cancel sent mail")
	}
	if m.demoDrafts[id].State != account.DraftStateDraft {
		t.Fatal("cancellation lost draft")
	}
}

func TestRequeuedDraftKeepsItsNewUndoWindow(t *testing.T) {
	m := fixture(t)
	m.openDraft(mailbox.Draft{To: "test@example.com", Body: "Rescheduled"})
	m.prefs.SendDelay = 0
	m.queueSend()
	stale := sendDue{m.email, m.draftID}
	m.cancelPendingSend()
	m.mode = modeCompose
	m.prefs.SendDelay = 30
	m.queueSend()
	cmd := m.beginDelivery(stale)
	if cmd == nil || m.outbox[m.draftID].State != account.DraftStateQueued {
		t.Fatal("old timer shortened new undo window")
	}
	p, _ := m.service.List("Sent", "", 20)
	if p.Total != 0 {
		t.Fatal("rescheduled draft sent prematurely")
	}
}
func TestPendingSendStaysWithOriginatingAccount(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	m := fixture(t)
	origin := m.service
	m.openDraft(mailbox.Draft{To: "test@example.com", Body: "Account isolated send"})
	m.prefs.SendDelay = 0
	m.queueSend()
	id, email := m.draftID, m.email
	m.switchAccount("work@gmail.com")
	a := App{m}
	next, cmd := a.Update(sendDue{email, id})
	a = next.(App)
	if cmd == nil {
		t.Fatal("origin send lost on account switch")
	}
	next, _ = a.Update(cmd())
	a = next.(App)
	if a.email != "work@gmail.com" {
		t.Fatal("delivery changed active account")
	}
	p, _ := origin.List("Sent", "", 20)
	if p.Total != 1 {
		t.Fatal("message did not send through original service")
	}
	p, _ = a.service.List("Sent", "", 20)
	if p.Total != 0 {
		t.Fatal("message sent through wrong account")
	}
}
func TestRestartRequiresOutboxReview(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	r := account.DraftRecord{ID: account.NewDraftID(), Email: "first@gmail.com", State: account.DraftStateQueued, SendAt: time.Now().Add(-time.Minute), Draft: mailbox.Draft{To: "test@example.com", Body: "Do not automatically send"}}
	if err := account.SaveDraftRecord(r); err != nil {
		t.Fatal(err)
	}
	m := fixture(t)
	m.demo = false
	m.email = r.Email
	m.openDraftList(true)
	if len(m.outbox) != 0 || len(m.draftRecords) != 1 {
		t.Fatal("restart auto-armed pending send")
	}
	if cmd := m.beginDelivery(sendDue{r.Email, r.ID}); cmd != nil {
		t.Fatal("persisted queue was automatically dispatched")
	}
}
func TestAutosaveAndSwitchPreserveComposeFields(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	m := fixture(t)
	m.openDraft(mailbox.Draft{To: "first@example.com", CC: "cc@example.com", BCC: "bcc@example.com", Subject: "Keep me", Body: "Content", Attachments: []mailbox.Attachment{{Name: "notes.txt", Data: []byte("notes")}}})
	m.persistDraft(account.DraftStateDraft)
	m.openMenu(menuAccounts)
	m.switchAccount("work@gmail.com")
	m.busy = false
	m.switchAccount("you@gmail.com")
	if m.mode != modeCompose || m.draft().BCC != "bcc@example.com" || len(m.draft().Attachments) != 1 {
		t.Fatal("switch discarded unfinished draft")
	}
	// A delayed autosave for another editor must not replace this draft.
	before := m.draftID
	next, _ := m.Update(autosaveDue{999, "old"})
	if next.(Model).draftID != before {
		t.Fatal("stale autosave replaced active draft")
	}
}

func TestConflictedDraftAsksBeforeSendingLocalVersion(t *testing.T) {
	m := privacyFixture(t)
	m.demo = false
	m.prefs.SendDelay = 20
	d := mailbox.Draft{To: "test@example.com", Subject: "Changed elsewhere", Body: "Local body"}
	m.openDraft(d)
	r := account.DraftRecord{ID: m.draftID, Email: m.email, Draft: d, State: account.DraftStateDraft, SyncState: account.DraftSyncConflict, Remote: mailbox.DraftRef{Key: m.draftID, ID: "remote"}}
	if err := account.SaveDraftRecord(r); err != nil {
		t.Fatal(err)
	}
	askToSend := func() {
		m, _ = key(m, "ctrl+x")
		m, _ = key(m, "y")
		footer := ansi.Strip(m.composeBottom(200))
		if m.confirm != confirmSendConflict || !strings.Contains(footer, "Send your version") {
			t.Fatalf("conflict was not explained: confirm=%q footer=%q", m.confirm, footer)
		}
	}
	askToSend()
	m, _ = key(m, "esc")
	saved, err := account.LoadDraftRecord(m.email, m.draftID)
	if err != nil || m.confirm != confirmNone || saved.State != account.DraftStateDraft || saved.Remote.ID != "remote" {
		t.Fatalf("Esc changed the conflicted draft: %#v %v", saved, err)
	}
	askToSend()
	m, _ = key(m, "y")
	if m.confirm != confirmNone || m.mode != modeMail {
		t.Fatalf("second confirmation did not send: confirm=%q status=%q", m.confirm, m.status)
	}
	saved, err = account.LoadDraftRecord(m.email, m.draftID)
	if err != nil || saved.State != account.DraftStateQueued || saved.Remote.ID != "" {
		t.Fatalf("local version not queued independently: %#v %v", saved, err)
	}
}

func TestQueueErrorReplacesSendPrompt(t *testing.T) {
	m := privacyFixture(t)
	m.demo = false
	d := mailbox.Draft{To: "test@example.com", Subject: "Gone", Body: "Body"}
	m.openDraft(d)
	if err := account.SaveDraftRecord(account.DraftRecord{ID: m.draftID, Email: m.email, Draft: d, State: account.DraftStateSent}); err != nil {
		t.Fatal(err)
	}
	m, _ = key(m, "ctrl+x")
	m, _ = key(m, "y")
	footer := ansi.Strip(m.composeBottom(200))
	if m.confirm != confirmNone || !strings.Contains(footer, "Cannot queue message") || strings.Contains(footer, "Send this message") {
		t.Fatalf("queue error hidden behind prompt: %q", footer)
	}
}

func TestCtrlXSendsQueuedMessageBeforeDelayEnds(t *testing.T) {
	for _, demo := range []bool{true, false} {
		m := privacyFixture(t)
		m.demo = demo
		m.prefs.SendDelay = 20
		m.openDraft(mailbox.Draft{To: "test@example.com", Subject: "Send now", Body: "Synthetic message"})
		m, _ = key(m, "ctrl+x")
		m, _ = key(m, "y")
		if m.mode != modeMail || !strings.Contains(m.pendingNotice(), sendNowLabel) {
			t.Fatalf("demo=%v: countdown does not offer send now: %q", demo, m.pendingNotice())
		}
		m, cmd := key(m, "ctrl+x")
		if cmd == nil || m.pendingNotice() != "Sending…" {
			t.Fatalf("demo=%v: Ctrl+X did not start delivery: %q", demo, m.pendingNotice())
		}
		m.finishDelivery(cmd().(deliveryResult))
		page, err := m.service.List("Sent", "", 20)
		if err != nil || page.Total != 1 || page.Messages[0].Subject != "Send now" {
			t.Fatalf("demo=%v: message not delivered: %#v %v", demo, page, err)
		}
		if !demo {
			if r, err := account.LoadDraftRecord(m.email, m.draftID); err != nil || r.State != account.DraftStateSent {
				t.Fatalf("record not sent: %#v %v", r, err)
			}
		}
	}
}

func TestSendNowAndCancelActOnTheMessageShown(t *testing.T) {
	m := privacyFixture(t)
	m.prefs.SendDelay = 20
	var ids []string
	for i, subject := range []string{"First", "Second", "Third"} {
		m.openDraft(mailbox.Draft{To: "test@example.com", Subject: subject, Body: "Synthetic message"})
		m, _ = key(m, "ctrl+x")
		m, _ = key(m, "y")
		r := m.outbox[m.draftID]
		r.SendAt = time.Now().Add(time.Duration(10+i) * time.Second)
		m.outbox[r.ID] = r
		ids = append(ids, r.ID)
	}
	m, _ = key(m, "z")
	if _, ok := m.outbox[ids[0]]; ok || len(m.outbox) != 2 {
		t.Fatal("z did not cancel the countdown the notice showed")
	}
	m, send := key(m, "ctrl+x")
	if send == nil || m.outbox[ids[1]].State != account.DraftStateSending {
		t.Fatal("Ctrl+X did not send the countdown the notice showed")
	}
	m, again := key(m, "ctrl+x")
	if again != nil || m.outbox[ids[2]].State != account.DraftStateQueued {
		t.Fatal("second Ctrl+X skipped the undo window of a message not shown")
	}
	m, _ = key(m, "z")
	if _, ok := m.outbox[ids[2]]; !ok {
		t.Fatal("z canceled a message not shown while another was sending")
	}
	m.finishDelivery(send().(deliveryResult))
	if shown, _ := m.pendingSend(); shown.ID != ids[2] || !strings.Contains(m.pendingNotice(), sendNowLabel) {
		t.Fatalf("remaining countdown not shown: %q", m.pendingNotice())
	}
}

func TestSendNowForgetsSendCanceledElsewhere(t *testing.T) {
	m := privacyFixture(t)
	m.demo = false
	m.prefs.SendDelay = 20
	m.openDraft(mailbox.Draft{To: "test@example.com", Subject: "Canceled elsewhere", Body: "Synthetic message"})
	m, _ = key(m, "ctrl+x")
	m, _ = key(m, "y")
	if _, err := account.EditDraftRecord(m.email, m.draftID); err != nil {
		t.Fatal(err)
	}
	m, cmd := key(m, "ctrl+x")
	if cmd != nil || m.pendingNotice() != "" || !strings.Contains(m.status, "canceled or handled") {
		t.Fatalf("stale countdown kept or sent: notice=%q status=%q", m.pendingNotice(), m.status)
	}
}

func TestSendNowButtonCoversExactlyItsLabel(t *testing.T) {
	m := privacyFixture(t)
	m.width, m.height = 140, 40
	m.prefs.SendDelay = 20
	m.openDraft(mailbox.Draft{To: "test@example.com", Subject: "Clicked", Body: "Synthetic message"})
	m, _ = key(m, "ctrl+x")
	m, _ = key(m, "y")
	var hits []int
	for x := range m.width {
		trial := m
		trial.outbox, trial.demoDrafts = maps.Clone(m.outbox), maps.Clone(m.demoDrafts)
		next, _ := trial.Update(mouseMsg{X: x, Y: m.height - 1, Button: tea.MouseLeft, Action: mousePress})
		if next.(Model).pendingNotice() == "Sending…" {
			hits = append(hits, x)
		}
	}
	rows := strings.Split(m.footerView(), "\n")
	row := []rune(ansi.Strip(rows[len(rows)-1]))
	if len(hits) != len(sendNowLabel) || hits[len(hits)-1]-hits[0] != len(hits)-1 || string(row[hits[0]:hits[0]+len(hits)]) != sendNowLabel {
		t.Fatalf("clickable columns %v do not match the label in %q", hits, string(row))
	}
}

// While a sent message waits, the rule above the footer is a bar that
// drains with the undo delay over the row above the footer; cancelling
// flashes it red, then it goes.
func TestSendBarDrainsWithTheUndoDelay(t *testing.T) {
	m := fixture(t)
	m.width, m.height = 120, 34
	m.openDraft(mailbox.Draft{To: "test@example.com", Body: "Bar test"})
	m.prefs.SendDelay = 10
	if _, err := m.queueSend(); err != nil {
		t.Fatal(err)
	}
	// Play the spring that opens the bar, frame by frame.
	frame := m.sendBar.SetPercent(1)
	for i := 0; m.sendBar.IsAnimating() && i < 300; i++ {
		m.sendBar, frame = m.sendBar.Update(frame())
	}
	if m.sendBar.IsAnimating() {
		t.Fatal("the opening spring never settled")
	}
	filled := func() int {
		rule := strings.Split(ansi.Strip(m.frame()), "\n")[m.height-2]
		return strings.Count(rule, "━")
	}
	shift := func(left time.Duration) {
		r := m.outbox[m.draftID]
		r.SendAt = time.Now().Add(left)
		m.outbox[m.draftID] = r
	}
	shift(8 * time.Second)
	early := filled()
	shift(2 * time.Second)
	late := filled()
	// 80% and 20% of a 120-cell bar, give or take a cell of rounding.
	if early < 94 || early > 98 || late < 22 || late > 26 {
		t.Fatalf("bar cells at 8s and 2s left = %d, %d; want about 96 and 24", early, late)
	}
	// z cancels: the whole line turns the warning colour, then goes.
	m, done := key(m, "z")
	rule := strings.Split(m.frame(), "\n")[m.height-2]
	if filled() != m.width || !strings.Contains(rule, strings.TrimSuffix(themeStyles().warning.Render("━"), "━\x1b[m")+"━") {
		t.Fatalf("cancelling did not turn the whole line red: %q", rule)
	}
	if done == nil {
		t.Fatal("the red line has nothing to end it")
	}
	msgs := []tea.Msg{done()}
	if batch, ok := msgs[0].(tea.BatchMsg); ok {
		msgs = nil
		for _, c := range batch {
			msgs = append(msgs, c())
		}
	}
	for _, msg := range msgs {
		n, _ := m.Update(msg)
		m = n.(Model)
	}
	if filled() != 0 {
		t.Fatal("the bar stayed after the send was cancelled")
	}
}
