package ui

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/hacke-rc/poste/internal/account"
	"github.com/hacke-rc/poste/internal/mailbox"
)

func TestComposerSwitchFromPreservesDraftAndSwapsSignature(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	m := fixture(t)
	m.width, m.height = 100, 34
	// Pre-populate work@gmail.com's view with its signature so switching preserves identities.
	workView := fixture(t)
	workView.email = "work@gmail.com"
	workView.identities = []account.Identity{
		{Email: "you@gmail.com", Name: "Personal", Signature: "Best,\nMe"},
		{Email: "work@gmail.com", Name: "Work", Signature: "Regards,\nWork"},
	}
	m.identities = append([]account.Identity(nil), workView.identities...)
	m.accountViews = map[string]*Model{"work@gmail.com": &workView}
	m.openDraft(mailbox.Draft{
		To:          "alice@example.com",
		CC:          "bob@example.com",
		BCC:         "carol@example.com",
		Subject:     "Project update",
		Body:        "Hello team.\n\n-- \nBest,\nMe",
		Attachments: []mailbox.Attachment{{Name: "deck.pdf", Data: []byte("pdf")}},
	})
	m.focusCompose(1) // Subject

	// From row shows switch affordance when multiple accounts are logged in.
	view := ansi.Strip(m.composeView())
	if !strings.Contains(view, "you@gmail.com ▾") || !strings.Contains(view, "^A switch") {
		t.Fatalf("From row missing switch affordance:\n%s", view)
	}

	// Clicking the From row opens the account chooser.
	_, zs := m.screen()
	clicked := false
	for _, z := range zs {
		if z.id == "composeFrom" {
			next, _ := m.Update(mouseMsg{X: z.bounds.Min.X + 2, Y: z.bounds.Min.Y, Action: mousePress, Button: tea.MouseLeft})
			m = next.(Model)
			clicked = true
			break
		}
	}
	if !clicked || m.menu.kind != menuAccounts {
		t.Fatalf("clicking From row did not open accounts menu: clicked=%v menu=%q", clicked, m.menu.kind)
	}

	// Selecting work@gmail.com stays in compose with the full draft intact and swaps signature.
	m.switchComposeSender("work@gmail.com")
	if m.mode != modeCompose || m.email != "work@gmail.com" {
		t.Fatalf("switchComposeSender mode=%v email=%q", m.mode, m.email)
	}
	got := m.draft()
	if got.To != "alice@example.com" || got.CC != "bob@example.com" || got.BCC != "carol@example.com" || got.Subject != "Project update" || len(got.Attachments) != 1 {
		t.Fatalf("draft fields lost on From switch: %+v", got)
	}
	if !strings.Contains(got.Body, "Hello team.") || !strings.Contains(got.Body, "Regards,\nWork") || strings.Contains(got.Body, "Best,\nMe") {
		t.Fatalf("signature was not swapped cleanly: %q", got.Body)
	}
	if m.composeField != 1 {
		t.Fatalf("focused field changed from 1 to %d", m.composeField)
	}
}

func TestComposerColdSenderSwitchDoesNotFreezeAndPersistsDraft(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	if err := account.SaveAccounts(account.Registry{
		Active: "first@example.com",
		Accounts: []account.Identity{
			{Provider: account.GmailProvider, Email: "first@example.com"},
			{Provider: account.GmailProvider, Email: "second@example.com"},
		},
	}); err != nil {
		t.Fatal(err)
	}

	m := fixture(t)
	m.demo = false
	m.email = "first@example.com"
	m.identities = []account.Identity{
		{Provider: account.GmailProvider, Email: "first@example.com"},
		{Provider: account.GmailProvider, Email: "second@example.com"},
	}
	m.accountViews = nil // Ensure second@example.com is a cold switch with no cached snapshot.
	m.openDraft(mailbox.Draft{
		To:      "recipient@example.com",
		Subject: "Cold switch",
		Body:    "Draft body",
	})
	if err := m.persistDraft(account.DraftStateDraft); err != nil {
		t.Fatal(err)
	}
	oldID := m.draftID
	m.focusCompose(1) // Subject

	m.switchComposeSender("second@example.com")
	if m.mode != modeCompose || m.email != "second@example.com" {
		t.Fatalf("cold sender switch mode=%v email=%q", m.mode, m.email)
	}
	if m.busy {
		t.Fatal("cold sender switch left composer busy/frozen")
	}

	// Moved draft must already be persisted on the target account and removed from the old account.
	oldRecords, err := m.draftStoreFor("first@example.com").records()
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range oldRecords {
		if r.ID == oldID {
			t.Fatalf("old draft %q was not removed after successful move", oldID)
		}
	}
	newRecords, err := m.draftStoreFor("second@example.com").records()
	if err != nil {
		t.Fatal(err)
	}
	foundMoved := false
	for _, r := range newRecords {
		if r.ID == m.draftID && r.Draft.Subject == "Cold switch" && r.Draft.Body == "Draft body" {
			foundMoved = true
			break
		}
	}
	if !foundMoved {
		t.Fatalf("moved draft was not persisted on target account: %+v", newRecords)
	}

	// Typing and confirming send must both work immediately without freezing.
	m, _ = key(m, "!")
	if !strings.HasSuffix(m.compose[1].Value(), "!") {
		t.Fatalf("typing after cold sender switch was dropped: subject=%q", m.compose[1].Value())
	}
	m, _ = key(m, "ctrl+x")
	if m.confirm != confirmSend {
		t.Fatalf("ctrl+x after cold sender switch confirm=%v, want confirmSend (status=%q)", m.confirm, m.status)
	}
}

func TestComposerRecipientAutocompleteForToCcBcc(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	m := fixture(t)
	m.width, m.height = 100, 34
	m.messages = []mailbox.Message{
		{From: "Sarah Chen", Address: "sarah@example.com", To: "Samir Patel <samir@company.io>", CC: "Priya Rao <priya@studio.dev>"},
	}
	m.openDraft(mailbox.Draft{})

	// Type "sa" in To -> suggests Sarah Chen and Samir Patel.
	m.focusCompose(0)
	m, _ = key(m, "s")
	m, _ = key(m, "a")
	if len(m.composeChoices) != 2 {
		t.Fatalf("expected 2 matches for 'sa', got %+v", m.composeChoices)
	}
	// Cursor stays aligned on the To row right after "sa" while suggestions are visible.
	frame, cur := m.frameAndCursor()
	rows := strings.Split(ansi.Strip(frame), "\n")
	if cur == nil || cur.Y < 0 || cur.Y >= len(rows) {
		t.Fatalf("missing cursor when autocomplete opened: %+v", cur)
	}
	row := rows[cur.Y]
	idx := strings.Index(row, "To      sa")
	if idx < 0 || cur.X != len([]rune(row[:idx]))+len("To      sa") {
		t.Fatalf("cursor shifted when autocomplete opened: cur=%+v row=%q", cur, row)
	}
	// Down picks second match, Tab accepts it into To.
	m, _ = key(m, "down")
	m, _ = key(m, "tab")
	if got := m.compose[0].Value(); !strings.Contains(got, "sarah@example.com") {
		t.Fatalf("To after autocomplete = %q", got)
	}
	if len(m.composeChoices) != 0 {
		t.Fatalf("suggestions did not close after accept: %+v", m.composeChoices)
	}

	// Comma-separated second recipient in To excludes already-added Sarah and completes Samir.
	m, _ = key(m, ",")
	next, _ := m.Update(tea.PasteMsg{Content: " sa"})
	m = next.(Model)
	if len(m.composeChoices) != 1 || m.composeChoices[0].address != "samir@company.io" {
		t.Fatalf("second recipient choices = %+v (To=%q pos=%d), want only samir@company.io", m.composeChoices, m.compose[0].Value(), m.compose[0].Position())
	}
	// Esc dismisses autocomplete WITHOUT opening the "Keep this draft?" confirmation.
	m, _ = key(m, "esc")
	if len(m.composeChoices) != 0 || m.confirm != confirmNone {
		t.Fatalf("Esc did not cleanly dismiss autocomplete: choices=%d confirm=%q", len(m.composeChoices), m.confirm)
	}

	// Works in Cc (field 3) and Bcc (field 4) as well, including mouse click selection.
	m.focusCompose(3) // Cc
	m, _ = key(m, "p")
	m, _ = key(m, "r")
	if len(m.composeChoices) != 1 || m.composeChoices[0].address != "priya@studio.dev" {
		t.Fatalf("Cc choices = %+v", m.composeChoices)
	}
	_, zs := m.screen()
	for _, z := range zs {
		if z.id == "composeChoice:0" {
			next, _ := m.Update(mouseMsg{X: z.bounds.Min.X + 2, Y: z.bounds.Min.Y, Action: mousePress, Button: tea.MouseLeft})
			m = next.(Model)
			break
		}
	}
	if got := m.compose[2].Value(); !strings.Contains(got, "priya@studio.dev") {
		t.Fatalf("Cc after click = %q", got)
	}

	m.focusCompose(4) // Bcc
	m, _ = key(m, "s")
	m, _ = key(m, "a")
	m, _ = key(m, "m")
	m, _ = key(m, "enter")
	if got := m.compose[3].Value(); !strings.Contains(got, "samir@company.io") {
		t.Fatalf("Bcc after enter = %q", got)
	}

	// Sending remembers new recipients into persisted contacts for this account.
	m.demo = false
	m.rememberSentContacts(mailbox.Draft{To: "New Person <new@partner.org>", CC: "copy@partner.org"})
	saved := strings.Join(account.Contacts(m.email), " ")
	if !strings.Contains(saved, "new@partner.org") || !strings.Contains(saved, "copy@partner.org") {
		t.Fatalf("sent recipients not saved to contacts: %q", saved)
	}
}
