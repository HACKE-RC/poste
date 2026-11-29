package ui

import (
	"bytes"
	"errors"
	"sync"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	messagemail "github.com/emersion/go-message/mail"
	"github.com/hacke-rc/poste/internal/account"
	"github.com/hacke-rc/poste/internal/mailbox"
)

// The provider stores real serialized MIME, but holds the first upload so typing
// and Ctrl+S can race with an earlier empty autosave deterministically.
type draftSaveProvider struct {
	mailbox.Service
	mu      sync.Mutex
	started chan struct{}
	release chan struct{}
	writes  int
	raw     []byte
	remote  mailbox.RemoteDraft
}

func (p *draftSaveProvider) SaveDraft(w mailbox.DraftWrite) (mailbox.RemoteDraft, error) {
	p.mu.Lock()
	p.writes++
	first := p.writes == 1
	p.mu.Unlock()
	if first {
		close(p.started)
		<-p.release
	}
	raw, err := mailbox.EncodeDraft("sender@example.com", w.Draft, w.Key, w.Operation)
	if err != nil {
		return mailbox.RemoteDraft{}, err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.raw = raw
	p.remote = mailbox.RemoteDraft{Ref: mailbox.DraftRef{Provider: "gmail", ID: w.Operation, Key: w.Key, Revision: w.Operation}, Draft: w.Draft}
	return p.remote, nil
}
func (p *draftSaveProvider) ListDrafts() ([]mailbox.RemoteDraft, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return []mailbox.RemoteDraft{p.remote}, nil
}
func (p *draftSaveProvider) LoadDraft(mailbox.DraftRef) (mailbox.RemoteDraft, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.remote, nil
}
func (p *draftSaveProvider) DeleteDraft(mailbox.DraftRef) error { return nil }

func TestManualDraftSaveCatchesUpWithInFlightEmptyAutosave(t *testing.T) {
	m := privacyFixture(t)
	m.demo = false
	m.prefs.SyncDrafts = true
	provider := &draftSaveProvider{started: make(chan struct{}), release: make(chan struct{})}
	m.service = provider
	m.openDraft(mailbox.Draft{})
	if err := m.persistDraft(account.DraftStateDraft); err != nil {
		t.Fatal(err)
	}
	upload := m.syncDraftCmd(m.draftID)
	done := make(chan draftSyncResult, 1)
	go func() { done <- upload().(draftSyncResult) }()
	select {
	case <-provider.started:
	case <-time.After(2 * time.Second):
		t.Fatal("autosave did not start")
	}
	want := mailbox.Draft{To: "friend@example.com", Subject: "Complete manually saved subject", Body: "This complete body must be available after Ctrl+S."}
	m.compose[0].SetValue(want.To)
	m.compose[1].SetValue(want.Subject)
	m.body.SetValue(want.Body)
	m, manual := key(m, "ctrl+s")
	if manual == nil {
		t.Fatal("manual save did not schedule sync")
	}
	// Ctrl+S also starts its toast; the sync is the command that reports back.
	msg := manual()
	if batch, ok := msg.(tea.BatchMsg); ok {
		for _, c := range batch {
			if r, ok := c().(draftSyncResult); ok {
				msg = r
				break
			}
		}
	}
	manualResult := msg.(draftSyncResult)
	if manualResult.err != nil && !errors.Is(manualResult.err, account.ErrDraftBusy) {
		t.Fatal(manualResult.err)
	}
	local, err := account.LoadDraftRecord(m.email, m.draftID)
	if err != nil || local.Draft.Subject != want.Subject || local.Draft.Body != want.Body {
		t.Fatalf("manual local save failed: %#v %v", local, err)
	}
	close(provider.release)
	select {
	case result := <-done:
		if result.err != nil {
			t.Fatal(result.err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("sync did not finish")
	}
	provider.mu.Lock()
	raw := append([]byte(nil), provider.raw...)
	provider.mu.Unlock()
	reader, err := messagemail.CreateReader(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	subject, err := reader.Header.Subject()
	reader.Close()
	if err != nil {
		t.Fatal(err)
	}
	letter, err := mailbox.Parse(bytes.NewReader(raw), mailbox.Message{Subject: subject})
	if err != nil || letter.Subject != want.Subject || letter.Body != want.Body {
		t.Fatalf("provider draft after Ctrl+S: subject=%q body=%q error=%v", letter.Subject, letter.Body, err)
	}
	stored, err := account.LoadDraftRecord(m.email, m.draftID)
	if err != nil || stored.SyncState != account.DraftSyncSynced {
		t.Fatalf("manual draft left pending: %s %v", stored.SyncState, err)
	}
}
