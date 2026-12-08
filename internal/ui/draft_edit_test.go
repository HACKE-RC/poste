package ui

import (
	"errors"
	"os"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/hacke-rc/poste/internal/account"
	"github.com/hacke-rc/poste/internal/mailbox"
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
	record := account.DraftRecord{ID: account.NewDraftID(), Email: m.email, State: account.DraftStateDraft, Remote: ref, Draft: want}
	if err := account.SaveDraftRecord(record); err != nil {
		t.Fatal(err)
	}
	m.folders = []mailbox.Folder{{Path: "Drafts", Name: "Drafts", Role: mailbox.FolderDrafts}}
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
	if m.mode != modeCompose || m.draftID != record.ID || m.draft().Subject != want.Subject || m.draft().Body != want.Body || m.draft().BCC != want.BCC || string(m.draft().Attachments[0].Data) != "note" {
		t.Fatalf("editing used stale reader instead of local draft: %#v", m.draft())
	}
}
func TestEnterNeverOpensAnotherDraftForStaleRow(t *testing.T) {
	m := privacyFixture(t)
	m.demo = false
	other := mailbox.DraftRef{Provider: "gmail", ID: "702", Key: "other-draft", Folder: "Drafts", UID: 8, Validity: 1, Revision: "702"}
	record := account.DraftRecord{ID: account.NewDraftID(), Email: m.email, State: account.DraftStateDraft, Remote: other, Draft: mailbox.Draft{Subject: "Unrelated draft", Body: "Wrong email"}}
	if err := account.SaveDraftRecord(record); err != nil {
		t.Fatal(err)
	}
	m.folders = []mailbox.Folder{{Path: "Drafts", Name: "Drafts", Role: mailbox.FolderDrafts}}
	m.folder = 0
	m.messages = []mailbox.Message{{UID: 7, Validity: 1, GmailID: "701", IsDraft: true, Subject: "Selected draft"}}
	m.cursor = 0
	m.service = editableDraftProvider{remote: mailbox.RemoteDraft{Ref: other, Draft: record.Draft}}

	m, cmd := key(m, "enter")
	if cmd == nil {
		t.Fatal("Enter did not look up the selected draft")
	}
	next, reload := m.Update(cmd())
	m = next.(Model)
	if m.mode == modeCompose || m.draftID == record.ID {
		t.Fatalf("stale row opened a different draft: %#v", m.draft())
	}
	if reload == nil || !strings.Contains(m.status, "out of date") {
		t.Fatalf("stale row did not refresh Drafts: status=%q", m.status)
	}
}

func TestDiscardingAResumedDraftKeepsItAsItWas(t *testing.T) {
	m := privacyFixture(t)
	m.demo = false
	original := mailbox.Draft{To: "friend@example.com", Subject: "Keep me", Body: "Saved body"}
	record := account.DraftRecord{ID: account.NewDraftID(), Email: m.email, State: account.DraftStateDraft, Draft: original,
		Remote: mailbox.DraftRef{Provider: "gmail", ID: "701", Key: "k", Revision: "701"}, SyncState: account.DraftSyncSynced}
	if err := account.SaveDraftRecord(record); err != nil {
		t.Fatal(err)
	}
	m.openDraftList(false)
	m, _ = key(m, "enter")
	if m.mode != modeCompose || m.draftID != record.ID {
		t.Fatal("draft list did not open the draft for editing")
	}
	m.body.SetValue("Edits I do not want")
	if err := m.persistDraft(account.DraftStateDraft); err != nil { // autosave has already written the edits
		t.Fatal(err)
	}
	m, _ = key(m, "esc")
	if popup := ansi.Strip(m.frame()); !strings.Contains(popup, "Discard changes") {
		t.Fatalf("prompt does not say discard only drops changes: %q", popup)
	}
	m, _ = key(m, "d")
	kept, err := account.LoadDraftRecord(m.email, record.ID)
	if err != nil {
		t.Fatalf("discarding changes deleted the draft: %v", err)
	}
	if kept.Draft.Body != original.Body || kept.Draft.Subject != original.Subject || kept.State != account.DraftStateDraft || kept.DeleteRemote {
		t.Fatalf("draft not kept as it was: %+v", kept)
	}
	if m.mode != modeMail || !strings.Contains(m.status, "kept as it was") {
		t.Fatalf("mode=%s status=%q", m.mode, m.status)
	}

	// A message started in this session did not exist before: discard drops it.
	m, _ = key(m, "c")
	m.body.SetValue("New mail")
	if err := m.persistDraft(account.DraftStateDraft); err != nil {
		t.Fatal(err)
	}
	fresh := m.draftID
	m, _ = key(m, "esc")
	m, _ = key(m, "d")
	if _, err := account.LoadDraftRecord(m.email, fresh); !os.IsNotExist(err) {
		t.Fatalf("discarded new mail was kept: %v", err)
	}
}

type deletingDraftProvider struct {
	editableDraftProvider
	deleted *[]mailbox.DraftRef
}

func (p deletingDraftProvider) DeleteDraft(r mailbox.DraftRef) error {
	*p.deleted = append(*p.deleted, r)
	return nil
}

func TestFooterShowsHowToDeleteMailAndDrafts(t *testing.T) {
	m := privacyFixture(t)
	for _, width := range []int{110, 120, 160} {
		m.width = width
		if footer := ansi.Strip(m.footerView()); !strings.Contains(footer, "# trash") {
			t.Fatalf("mail footer at %d columns has no delete hint: %q", width, footer)
		}
	}
	m.width = 90
	m.demo = false
	ref := mailbox.DraftRef{Provider: "gmail", ID: "701", Key: "k", Folder: "Drafts", UID: 7, Validity: 1, Revision: "701"}
	record := account.DraftRecord{ID: account.NewDraftID(), Email: m.email, State: account.DraftStateDraft, Remote: ref, SyncState: account.DraftSyncSynced, Draft: mailbox.Draft{Subject: "Old draft"}}
	if err := account.SaveDraftRecord(record); err != nil {
		t.Fatal(err)
	}
	var deleted []mailbox.DraftRef
	m.service = deletingDraftProvider{editableDraftProvider{remote: mailbox.RemoteDraft{Ref: ref, Draft: record.Draft}}, &deleted}
	m.folders = []mailbox.Folder{{Path: "Drafts", Name: "Drafts", Role: mailbox.FolderDrafts}}
	m.folder = 0
	m.messages = []mailbox.Message{{UID: 7, Validity: 1, GmailID: "701", IsDraft: true, Subject: "Old draft"}, {UID: 8, Validity: 1, GmailID: "702", IsDraft: true, Subject: "Other"}}
	m.total = 2
	m.cursor = 0
	footer := ansi.Strip(m.footerView())
	if !strings.Contains(footer, "x delete") || strings.Contains(footer, "# trash") {
		t.Fatalf("draft row footer: %q", footer)
	}

	for _, press := range []string{"#", "x"} {
		m, cmd := key(m, press)
		if cmd == nil || m.confirm == confirmTrash {
			t.Fatalf("%s on a draft row moved it to Trash instead of deleting the draft", press)
		}
		next, _ := m.Update(cmd())
		m = next.(Model)
		if m.menu.kind != menuDeleteDraft || m.menu.target != record.ID {
			t.Fatalf("%s did not ask to delete this draft: menu=%q target=%q", press, m.menu.kind, m.menu.target)
		}
		if press == "#" {
			m, _ = key(m, "enter") // "Keep draft" is first
			if m.menu.kind != menuNone || len(m.messages) != 2 {
				t.Fatal("keeping the draft did not return to the mailbox unchanged")
			}
			continue
		}
		m, _ = key(m, "j")
		m, sync := key(m, "enter")
		if m.menu.kind != menuNone || m.mode != modeMail || len(m.messages) != 1 || m.messages[0].Subject != "Other" {
			t.Fatalf("deleted row still shown or draft list opened: menu=%q rows=%d", m.menu.kind, len(m.messages))
		}
		if sync == nil {
			t.Fatal("provider deletion was not started")
		}
		if batch, ok := sync().(tea.BatchMsg); ok {
			for _, c := range batch {
				if c != nil {
					c()
				}
			}
		}
		if len(deleted) != 1 || deleted[0].ID != "701" {
			t.Fatalf("provider draft not deleted: %+v", deleted)
		}
		if _, err := account.LoadDraftRecord(m.email, record.ID); !os.IsNotExist(err) {
			t.Fatalf("local draft kept after deletion: %v", err)
		}
	}
}

func TestEditDraftRebindsProviderReplacementAndRetainsLocalContent(t *testing.T) {
	m := privacyFixture(t)
	m.demo = false
	old := mailbox.DraftRef{Provider: "gmail", ID: "701", Key: "stable-draft", Folder: "Drafts", UID: 7, Validity: 1, Revision: "701"}
	current := mailbox.DraftRef{Provider: "gmail", ID: "702", Key: "stable-draft", Folder: "Drafts", UID: 8, Validity: 1, Revision: "702"}
	record := account.DraftRecord{
		ID:         account.NewDraftID(),
		Email:      m.email,
		State:      account.DraftStateDraft,
		Remote:     old,
		SyncState:  account.DraftSyncSynced,
		Draft:      mailbox.Draft{Subject: "Old subject", Body: "Old body"},
		Generation: 1,
	}
	if err := account.SaveDraftRecord(record); err != nil {
		t.Fatal(err)
	}
	m.folders = []mailbox.Folder{{Path: "Drafts", Name: "Drafts", Role: mailbox.FolderDrafts}}
	m.folder = 0
	m.messages = []mailbox.Message{{UID: 8, Validity: 1, GmailID: "702", IsDraft: true, Subject: "Latest subject"}}
	m.cursor = 0
	m.service = editableDraftProvider{remote: mailbox.RemoteDraft{Ref: current, Draft: mailbox.Draft{Subject: "Latest subject", Body: "Latest body"}}}

	m, cmd := key(m, "enter")
	if cmd == nil {
		t.Fatal("Enter did not load the current provider draft")
	}
	next, _ := m.Update(cmd())
	m = next.(Model)
	saved, err := account.LoadDraftRecord(m.email, record.ID)
	if err != nil {
		t.Fatal(err)
	}
	if m.mode != modeCompose || m.draft().Body != "Old body" || saved.Remote.ID != current.ID || saved.Draft.Body != "Old body" {
		t.Fatalf("provider replacement was not rebound: draft=%#v saved=%+v", m.draft(), saved)
	}
}
func TestEditProviderDraftImportsCompleteContent(t *testing.T) {
	m := privacyFixture(t)
	m.demo = false
	remote := mailbox.RemoteDraft{Ref: mailbox.DraftRef{Provider: "microsoft", ID: "immutable", Key: "provider-key", Folder: "drafts", Revision: "revision"}, Draft: mailbox.Draft{To: "friend@example.com", Subject: "External draft", Body: "From another client"}}
	m.service = editableDraftProvider{remote: remote}
	m.folders = []mailbox.Folder{{Path: "drafts", Role: mailbox.FolderDrafts}}
	m.folder = 0
	m.messages = []mailbox.Message{{UID: 1, Validity: 1, RemoteID: "immutable", IsDraft: true}}
	m.cursor = 0
	cmd := m.executeCommand("edit-draft")
	if cmd == nil {
		t.Fatal("palette did not open provider draft")
	}
	next, _ := m.Update(cmd())
	m = next.(Model)
	if m.mode != modeCompose || m.draft().Subject != remote.Draft.Subject || m.draft().Body != remote.Draft.Body {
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
	first := account.DraftRecord{ID: account.NewDraftID(), Email: m.email, State: account.DraftStateDraft, Draft: mailbox.Draft{Subject: "Draft first", Body: "First"}}
	second := account.DraftRecord{ID: account.NewDraftID(), Email: m.email, State: account.DraftStateDraft, Draft: mailbox.Draft{Subject: "Draft second", Body: "Second"}}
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
	if m.mode != modeCompose || m.draft().Body != "First" {
		t.Fatal("Enter edited a different draft after refresh")
	}
}

func TestAcceptEditDraftRejectsStaleTokenAndNonMailMode(t *testing.T) {
	m := privacyFixture(t)
	m.demo = false
	ref := mailbox.DraftRef{Provider: "gmail", ID: "701", Key: "local-draft", Folder: "Drafts", UID: 7, Validity: 1, Revision: "701"}
	record := account.DraftRecord{
		ID:     account.NewDraftID(),
		Email:  m.email,
		State:  account.DraftStateDraft,
		Remote: ref,
		Draft:  mailbox.Draft{Subject: "Stale candidate", Body: "Should not open"},
	}
	if err := account.SaveDraftRecord(record); err != nil {
		t.Fatal(err)
	}
	m.folders = []mailbox.Folder{{Path: "Drafts", Name: "Drafts", Role: mailbox.FolderDrafts}}
	m.folder = 0
	m.messages = []mailbox.Message{{UID: 7, Validity: 1, GmailID: "701", IsDraft: true, Subject: "Stale candidate"}}
	m.cursor = 0
	m.service = editableDraftProvider{remote: mailbox.RemoteDraft{Ref: ref, Draft: record.Draft}}
	m.loadToken = 5

	// Stale token after navigating to another folder/page must be ignored.
	m, cmd := key(m, "enter")
	if cmd == nil {
		t.Fatal("Enter did not start loading draft")
	}
	msg := cmd()
	m.loadToken++
	next, follow := m.Update(msg)
	m = next.(Model)
	if follow != nil || m.mode != modeMail || m.draftID != "" || m.menu.kind != menuNone {
		t.Fatalf("stale editDraftResult was applied: mode=%s draftID=%q menu=%q", m.mode, m.draftID, m.menu.kind)
	}

	// Delete response with stale token must not open the delete menu.
	m.busy = false
	m, cmd = key(m, "x")
	if cmd == nil {
		t.Fatal("x did not start loading draft for delete")
	}
	delMsg := cmd()
	m.loadToken++
	next, follow = m.Update(delMsg)
	m = next.(Model)
	if follow != nil || m.menu.kind != menuNone {
		t.Fatalf("stale delete editDraftResult opened menu: menu=%q", m.menu.kind)
	}

	// Non-mail mode must reject even a matching token.
	m.busy = false
	m, cmd = key(m, "enter")
	if cmd == nil {
		t.Fatal("Enter did not start loading draft")
	}
	modeMsg := cmd()
	m.mode = modeSetup
	next, follow = m.Update(modeMsg)
	m = next.(Model)
	if follow != nil || m.mode != modeSetup || m.draftID != "" {
		t.Fatalf("editDraftResult applied outside modeMail: mode=%s draftID=%q", m.mode, m.draftID)
	}
}

func TestDeleteSavedDraftFromMailboxOfflineUpdatesReader(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("POSTE_NO_IMAGES", "1")
	m := privacyFixture(t)
	m.demo = false
	m.online = false
	store, err := mailbox.OpenStore(m.email)
	if err != nil {
		t.Fatal(err)
	}
	m.store = store

	firstRecord := account.DraftRecord{
		ID:    account.NewDraftID(),
		Email: m.email,
		State: account.DraftStateDraft,
		Draft: mailbox.Draft{Subject: "First draft", Body: "First body"},
	}
	secondRecord := account.DraftRecord{
		ID:    account.NewDraftID(),
		Email: m.email,
		State: account.DraftStateDraft,
		Draft: mailbox.Draft{Subject: "Second draft", Body: "Second body"},
	}
	for _, r := range []account.DraftRecord{firstRecord, secondRecord} {
		if err := account.SaveDraftRecord(r); err != nil {
			t.Fatal(err)
		}
	}

	m.folders = []mailbox.Folder{{Path: "Drafts", Name: "Drafts", Role: mailbox.FolderDrafts}}
	m.folder = 0
	firstMsg := mailbox.Message{UID: 1, Validity: 1, IsDraft: true, Subject: "First draft"}
	secondMsg := mailbox.Message{UID: 2, Validity: 1, IsDraft: true, Subject: "Second draft"}
	m.messages = []mailbox.Message{firstMsg, secondMsg}
	m.total = 2
	m.cursor = 0
	m.letter = &mailbox.Letter{Message: firstMsg, Body: "First body", HTMLKnown: true}
	store.SaveLetter(m.folderPath(), mailbox.Letter{Message: secondMsg, Body: "Second cached body", HTMLKnown: true})

	prevToken := m.loadToken
	m.deleteSavedDraft(firstRecord.ID, true)
	if m.loadToken == prevToken {
		t.Fatal("deleteSavedDraft did not invalidate visible page token")
	}
	if len(m.messages) != 1 || m.messages[0].UID != secondMsg.UID {
		t.Fatalf("unexpected remaining messages: %+v", m.messages)
	}
	if m.letter == nil || m.letter.UID != secondMsg.UID || m.letter.Body != "Second cached body" {
		t.Fatalf("offline draft deletion left blank or stale reader: %#v", m.letter)
	}

	// Deleting the last draft clears the reader cleanly.
	m.deleteSavedDraft(secondRecord.ID, true)
	if len(m.messages) != 0 || m.letter != nil || m.reading {
		t.Fatalf("deleting last draft did not clear reader cleanly: rows=%d letter=%#v reading=%v", len(m.messages), m.letter, m.reading)
	}
}
