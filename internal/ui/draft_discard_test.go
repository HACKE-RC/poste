package ui

import (
	"context"
	"os"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/hacke-rc/poste/internal/account"
	"github.com/hacke-rc/poste/internal/mailbox"
)

type discardUploadProvider struct {
	*draftSaveProvider
	deleted []mailbox.DraftRef
}

func (p *discardUploadProvider) DeleteDraft(ref mailbox.DraftRef) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.deleted = append(p.deleted, ref)
	return nil
}

func TestDiscardWhileAutosaveUploadIsInFlight(t *testing.T) {
	m := privacyFixture(t)
	m.demo = false
	m.prefs.SyncDrafts = true
	provider := &discardUploadProvider{draftSaveProvider: &draftSaveProvider{started: make(chan struct{}), release: make(chan struct{})}}
	m.service = provider
	m.openDraft(mailbox.Draft{Body: "Synthetic unsaved message"})
	if err := m.persistDraft(account.DraftStateDraft); err != nil {
		t.Fatal(err)
	}
	email, id := m.email, m.draftID
	done := make(chan error, 1)
	go func() { done <- account.SyncDraft(provider, email, id) }()
	released := false
	t.Cleanup(func() {
		if !released {
			close(provider.release)
			<-done
		}
	})
	select {
	case <-provider.started:
	case <-time.After(2 * time.Second):
		t.Fatal("autosave upload did not start")
	}

	next, _ := m.Update(tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl})
	m = next.(Model)
	m, _ = key(m, "d")
	if m.mode != modeMail || m.confirm != confirmNone {
		t.Fatalf("discard waited for network upload: mode=%q confirm=%q status=%q", m.mode, m.confirm, m.status)
	}
	pending, err := account.LoadDraftRecord(email, id)
	if err != nil || pending.State != account.DraftStateDeleted || !pending.DeleteRemote || pending.Pending == nil {
		t.Fatalf("discard lost its durable deletion or upload journal: %+v, %v", pending, err)
	}

	close(provider.release)
	released = true
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("upload did not drain the pending discard")
	}
	if _, err := account.LoadDraftRecord(email, id); !os.IsNotExist(err) {
		t.Fatalf("discarded draft reappeared after upload: %v", err)
	}
	provider.mu.Lock()
	defer provider.mu.Unlock()
	if len(provider.deleted) != 1 || provider.deleted[0] != provider.remote.Ref {
		t.Fatalf("discard did not delete the completed upload: %+v", provider.deleted)
	}
}

func TestControlCDiscardAcceptsHeldControl(t *testing.T) {
	m := privacyFixture(t)
	m.openDraft(mailbox.Draft{Body: "Synthetic message"})
	next, _ := m.Update(tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl})
	m = next.(Model)
	next, _ = m.Update(tea.KeyPressMsg{Code: 'd', Mod: tea.ModCtrl})
	m = next.(Model)
	if m.mode != modeMail || m.confirm != confirmNone || m.menu.kind != menuNone {
		t.Fatalf("Ctrl+C then Ctrl+D did not discard: mode=%q confirm=%q menu=%q", m.mode, m.confirm, m.menu.kind)
	}
}

func TestControlCDiscardDoesNotWaitForDictation(t *testing.T) {
	for _, phase := range []dictationPhase{dictationIdle, dictationStarting, dictationRecording, dictationTranscribing, dictationCancelling} {
		t.Run(string(rune('0'+phase)), func(t *testing.T) {
			m := privacyFixture(t)
			m.openDraft(mailbox.Draft{Body: "Synthetic message"})
			m.focusCompose(2)
			hold := &spaceHoldState{started: time.Now()}
			var session *dictationSession
			ctx, cancel := context.WithCancel(context.Background())
			t.Cleanup(cancel)
			if phase != dictationIdle {
				session = dictationFixture(t, &m)
				session.cancel = cancel
				m.dictationPhase = phase
				hold.session = session
			}
			m.spaceHold = hold
			next, _ := m.Update(tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl})
			m = next.(Model)
			m, _ = key(m, "d")
			if m.mode != modeMail || m.confirm != confirmNone {
				t.Fatalf("discard waited for physical release/daemon cancellation: mode=%q confirm=%q status=%q", m.mode, m.confirm, m.status)
			}
			if session != nil && ctx.Err() == nil {
				t.Fatal("discard left dictation recording")
			}
			// Late polling and transcription must not reopen or edit the draft.
			m.acceptSpaceHold(spaceHoldPoll{hold: hold})
			if session != nil {
				m.acceptDictation(dictationEvent{session: session, text: "late transcript"})
			}
			if m.mode != modeMail || m.body.Value() != "Synthetic message" {
				t.Fatalf("late dictation result changed discarded draft: mode=%q body=%q", m.mode, m.body.Value())
			}
		})
	}
}

func TestControlCDiscardWhileAccountLoads(t *testing.T) {
	m := privacyFixture(t)
	m.openDraft(mailbox.Draft{Body: "Synthetic message"})
	m.busy, m.restoring = true, true
	next, _ := m.Update(tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl})
	m = next.(Model)
	m, _ = key(m, "d")
	if m.mode != modeMail || m.confirm != confirmNone {
		t.Fatalf("account loading blocked discard: mode=%q confirm=%q", m.mode, m.confirm)
	}
}

func TestClosingDictationKeepsCleanupOwnershipWithoutBlockingEditing(t *testing.T) {
	m := privacyFixture(t)
	m.openDraft(mailbox.Draft{Body: "Original"})
	m.focusCompose(2)
	m.body.CursorEnd()
	s := dictationFixture(t, &m)
	next, _ := m.Update(tea.KeyPressMsg{Code: 'c', Mod: tea.ModCtrl})
	m = next.(Model)
	m, _ = key(m, "esc") // Keep writing while cancellation is acknowledged.
	m, _ = key(m, " ")
	if m.spaceHold != nil || m.body.Value() != "Original " {
		t.Fatalf("cleanup blocked ordinary input: hold=%p body=%q", m.spaceHold, m.body.Value())
	}
	next, cmd := m.Update(tea.KeyPressMsg{Code: 'd', Mod: tea.ModAlt})
	m = next.(Model)
	if m.dictation != s || cmd != nil {
		t.Fatal("new recording replaced a worker still owning microphone cleanup")
	}
	m.acceptDictation(dictationEvent{session: s, text: "late transcript"})
	if m.dictation != nil || m.body.Value() != "Original " {
		t.Fatal("cancelled recording inserted text or retained its input lock")
	}
}
