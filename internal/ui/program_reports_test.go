package ui

import (
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/hacke-rc/poste/internal/account"
	"github.com/hacke-rc/poste/internal/mailbox"
)

// resumedPlace reads the place a resume command names, or ok=false when the
// command names none.
func resumedPlace(t *testing.T, resume *tea.ProgramResume) (resumePlace, bool) {
	t.Helper()
	if resume == nil || len(resume.Args) != 3 || resume.Args[1] != "--resume" {
		return resumePlace{}, false
	}
	place, err := decodeResumePlace(resume.Args[2])
	if err != nil {
		t.Fatal(err)
	}
	return place, true
}

func TestResumeCommandReopensTheOpenMessage(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("POSTE_NO_IMAGES", "1")
	open := mailbox.Letter{Message: mailbox.Message{UID: 31, Validity: 7, GmailID: "clicked", Subject: "Open one"}, Body: "The open message.", HTMLKnown: true}
	reader := func() Model {
		m := fixture(t)
		m.demo, m.online = false, true
		m.prefs.RenderImages, m.prefs.OriginalHTML, m.prefs.MarkRead = false, false, false
		m.email = "reader@example.test"
		m.folders = []mailbox.Folder{{Path: "INBOX", Role: mailbox.FolderInbox}}
		m.service = notificationReaderFixture{Service: mailbox.NewDemo(), letter: open}
		return m
	}
	m := reader()
	m.letter = &open
	place, ok := resumedPlace(t, m.programResume())
	if !ok || place.Account != m.email || place.target() == nil {
		t.Fatalf("resume command does not name the open message: %+v", place)
	}

	// A later poste, showing another message, opens the one the command names.
	if err := account.SaveAccounts(account.Registry{Accounts: []account.Identity{{Email: m.email}}}); err != nil {
		t.Fatal(err)
	}
	resumed, err := NewResumedApp(m.programResume().Args[2])
	if err != nil || resumed.notificationTarget == nil || resumed.email != m.email {
		t.Fatalf("resumed app lost the place: %v %+v", err, resumed.notificationTarget)
	}
	later := reader()
	other := mailbox.Letter{Message: mailbox.Message{UID: 99, Validity: 7, GmailID: "other"}, Body: "Another message."}
	later.letter = &other
	cmd := later.acceptNotificationTarget(resumed.notificationTarget)
	next, _ := later.Update(cmd())
	if got := next.(Model).visibleLetter(); got == nil || got.GmailID != open.GmailID {
		t.Fatalf("resume opened %+v instead of the open message", got)
	}

	m.prefs.HideEmailAddresses = true
	if place, _ := resumedPlace(t, m.programResume()); place.target() != nil {
		t.Fatal("private mode handed the message to the terminal")
	}
	m.prefs.HideEmailAddresses = false
	m.quit()
	if m.programResume() != nil {
		t.Fatal("quitting left a resume command behind")
	}
}

func TestProgramStatusFollowsWhatPosteWaitsFor(t *testing.T) {
	m := fixture(t)
	m.busy, m.syncing = false, false
	if s := m.programStatus(); s.State != tea.ProgramStateIdle {
		t.Fatalf("idle mailbox reported %v", s.State)
	}
	m.syncing = true
	if s := m.programStatus(); s.State != tea.ProgramStateWorking {
		t.Fatalf("sync reported %v", s.State)
	}
	m.syncing = false
	m.mode, m.confirm = modeCompose, confirmSend
	if s := m.programStatus(); s.State != tea.ProgramStateBlocked || s.Kind != tea.ProgramStatusKindQuestion {
		t.Fatalf("send question reported %v/%v", s.State, s.Kind)
	}
	m.mode, m.confirm, m.email = modeSetup, confirmNone, "reader@example.test"
	if s := m.programStatus(); s.State != tea.ProgramStateBlocked || s.Kind != tea.ProgramStatusKindAuth {
		t.Fatalf("sign-in reported %v/%v", s.State, s.Kind)
	}
	m.quit()
	if s := m.programStatus(); s.State != tea.ProgramStateClear {
		t.Fatalf("quit left status %v", s.State)
	}
}
