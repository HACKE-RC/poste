package ui

import (
	"errors"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"poste/internal/account"
	"poste/internal/mailbox"
)

type editableDraftProvider struct {
	mailbox.Service
	remote mailbox.RemoteDraft
}

func (p editableDraftProvider) ListDrafts() ([]mailbox.RemoteDraft, error) {
	return []mailbox.RemoteDraft{p.remote}, nil
}
func (p editableDraftProvider) LoadDraft(ref mailbox.DraftRef) (mailbox.RemoteDraft, error) {
	if ref.ID != p.remote.Ref.ID {
		return mailbox.RemoteDraft{}, mailbox.ErrDraftGone
	}
	return p.remote, nil
}
func (p editableDraftProvider) SaveDraft(mailbox.DraftWrite) (mailbox.RemoteDraft, error) {
	return mailbox.RemoteDraft{}, errors.New("editing should not upload before autosave")
}
func (p editableDraftProvider) DeleteDraft(mailbox.DraftRef) error {
	return errors.New("editing must not delete")
}

func TestEnterEditsSelectedDraftUsingLatestLocalContent(t *testing.T) {
	m := privacyFixture(t)
	m.demo = false
	ref := mailbox.DraftRef{Provider: "gmail", ID: "701", Key: "local-draft", Folder: "Drafts", UID: 7, Validity: 1, Revision: "701"}
	want := mailbox.Draft{To: "friend@example.com", CC: "cc@example.com", BCC: "hidden@example.com", Subject: "Finished subject", Body: "Complete saved body", Attachments: []mailbox.Attachment{{Name: "note.txt", Data: []byte("note")}}}
	record := account.DraftRecord{ID: account.NewDraftID(), Email: m.email, State: "draft", Remote: ref, Draft: want}
	if err := account.SaveDraftRecord(record); err != nil {
		t.Fatal(err)
	}
	m.folders = []mailbox.Folder{{Path: "Drafts", Name: "Drafts", Role: "drafts"}}
	m.folder = 0
	message := mailbox.Message{UID: 7, Validity: 1, GmailID: "701", IsDraft: true, Subject: "Old empty subject"}
	m.messages = []mailbox.Message{message}
	m.cursor = 0
	m.letter = &mailbox.Letter{Message: message, Body: "This message has no readable text body."}
	m.service = editableDraftProvider{remote: mailbox.RemoteDraft{Ref: ref, Draft: mailbox.Draft{Subject: message.Subject}}}
	if !strings.Contains(ansi.Strip(m.footerView()), "Enter edit draft") {
		t.Fatal("selected draft has no visible edit hint")
	}
	found := false
	for _, item := range m.commandItems() {
		if item.id == "edit-draft" {
			found = true
		}
	}
	if !found {
		t.Fatal("selected draft missing from command palette")
	}
	m, cmd := key(m, "enter")
	if cmd == nil {
		t.Fatal("Enter did not load editable draft")
	}
	next, _ := m.Update(cmd())
	m = next.(Model)
	if m.mode != "compose" || m.draftID != record.ID || m.draft().Subject != want.Subject || m.draft().Body != want.Body || m.draft().BCC != want.BCC || string(m.draft().Attachments[0].Data) != "note" {
		t.Fatalf("editing used stale reader instead of local draft: %#v", m.draft())
	}
}

func TestEditProviderDraftImportsCompleteContent(t *testing.T) {
	m := privacyFixture(t)
	m.demo = false
	remote := mailbox.RemoteDraft{Ref: mailbox.DraftRef{Provider: "microsoft", ID: "immutable", Key: "provider-key", Folder: "drafts", Revision: "revision"}, Draft: mailbox.Draft{To: "friend@example.com", Subject: "External draft", Body: "From another client"}}
	m.service = editableDraftProvider{remote: remote}
	m.folders = []mailbox.Folder{{Path: "drafts", Role: "drafts"}}
	m.folder = 0
	m.messages = []mailbox.Message{{UID: 1, Validity: 1, RemoteID: "immutable", IsDraft: true}}
	m.cursor = 0
	cmd := m.executeCommand("edit-draft")
	if cmd == nil {
		t.Fatal("palette did not open provider draft")
	}
	next, _ := m.Update(cmd())
	m = next.(Model)
	if m.mode != "compose" || m.draft().Subject != remote.Draft.Subject || m.draft().Body != remote.Draft.Body {
		t.Fatalf("provider content not imported: %#v", m.draft())
	}
	saved, err := account.LoadDraftRecord(m.email, m.draftID)
	if err != nil || saved.Remote.ID != "immutable" {
		t.Fatalf("provider identity lost: %#v %v", saved, err)
	}
}

func TestDraftRefreshPreservesSelectedDraftAndFilter(t *testing.T) {
	m := privacyFixture(t)
	m.demo = false
	first := account.DraftRecord{ID: account.NewDraftID(), Email: m.email, State: "draft", Draft: mailbox.Draft{Subject: "Draft first", Body: "First"}}
	second := account.DraftRecord{ID: account.NewDraftID(), Email: m.email, State: "draft", Draft: mailbox.Draft{Subject: "Draft second", Body: "Second"}}
	for _, r := range []account.DraftRecord{first, second} {
		if err := account.SaveDraftRecord(r); err != nil {
			t.Fatal(err)
		}
	}
	m.openDraftList(false)
	m.menu.filter.SetValue("Draft")
	for i, item := range m.menuItems() {
		if item.id == first.ID {
			m.menu.cursor = i
		}
	}
	if err := account.SaveDraftRecord(first); err != nil {
		t.Fatal(err)
	}
	m.finishDraftSync(draftSyncResult{email: m.email, refresh: true})
	if m.menu.filter.Value() != "Draft" || m.menuItems()[m.menu.cursor].id != first.ID {
		t.Fatal("background draft refresh changed selected draft")
	}
	m, cmd := key(m, "enter")
	_ = cmd
	if m.mode != "compose" || m.draft().Body != "First" {
		t.Fatal("Enter edited a different draft after refresh")
	}
}
