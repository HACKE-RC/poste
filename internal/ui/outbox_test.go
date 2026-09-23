package ui

import (
	"fmt"
	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"
	"poste/internal/account"
	"poste/internal/mailbox"
	"testing"
	"time"
)

func TestSendCountdownUpdatesWithoutOtherInput(t *testing.T) {
	m := fixture(t)
	m.openDraft(mailbox.Draft{To: "test@example.com", Body: "Countdown test"})
	m.prefs.SendDelay = 10
	cmd := m.queueSend()
	a := App{m}
	seconds := func() int {
		var n int
		if _, err := fmt.Sscanf(a.pendingNotice(), "Sending in %ds", &n); err != nil {
			t.Fatal("countdown disappeared before deadline", a.pendingNotice())
		}
		return n
	}
	previous := seconds()
	for i := 0; i < 2; i++ {
		if cmd == nil {
			t.Fatal("countdown did not schedule its next update")
		}
		events := make(chan tea.Msg, 1)
		go func(c tea.Cmd) { events <- c() }(cmd)
		select {
		case msg := <-events:
			next, nextCmd := a.Update(msg)
			a, cmd = next.(App), nextCmd
		case <-time.After(3 * time.Second):
			t.Fatal("countdown stayed frozen without keyboard or spinner events")
		}
		current := seconds()
		if current >= previous || current <= 0 {
			t.Fatalf("countdown did not decrease: %d -> %d", previous, current)
		}
		if a.outbox[a.draftID].State != "queued" {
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
	if m.confirm != "send" {
		t.Fatal("send review did not open")
	}
	m, _ = key(m, "Y")
	if m.confirm != "" || m.mode != "mail" {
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
		if m.confirm != "send" {
			t.Fatalf("vim=%v: send review did not open", vim)
		}
		next, _ := m.Update(tea.KeyMsg{Type: tea.KeyCtrlY})
		m = next.(Model)
		if m.confirm != "" || m.mode != "mail" {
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
	if m.demoDrafts[id].State != "draft" {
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
	m.mode = "compose"
	m.prefs.SendDelay = 30
	m.queueSend()
	cmd := m.beginDelivery(stale)
	if cmd == nil || m.outbox[m.draftID].State != "queued" {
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
	r := account.DraftRecord{ID: account.NewDraftID(), Email: "first@gmail.com", State: "queued", SendAt: time.Now().Add(-time.Minute), Draft: mailbox.Draft{To: "test@example.com", Body: "Do not automatically send"}}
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
	m.persistDraft("draft")
	m.openMenu("accounts")
	m.switchAccount("work@gmail.com")
	m.busy = false
	m.switchAccount("you@gmail.com")
	if m.mode != "compose" || m.draft().BCC != "bcc@example.com" || len(m.draft().Attachments) != 1 {
		t.Fatal("switch discarded unfinished draft")
	}
	// A delayed autosave for another editor must not replace this draft.
	before := m.draftID
	next, _ := m.Update(autosaveDue{999, "old"})
	if next.(Model).draftID != before {
		t.Fatal("stale autosave replaced active draft")
	}
}
