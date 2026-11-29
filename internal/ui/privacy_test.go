package ui

import (
	"context"
	"reflect"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/hacke-rc/poste/internal/account"
	"github.com/hacke-rc/poste/internal/mailbox"
)

func privacyFixture(t *testing.T) Model {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	t.Setenv("TERM", "xterm-256color")
	t.Setenv("KITTY_WINDOW_ID", "")
	return fixture(t)
}

func togglePrivacy(t *testing.T, m Model, input tea.KeyPressMsg) Model {
	t.Helper()
	m.openMenu(menuAppearance)
	found := false
	for i, item := range m.menuItems() {
		if item.id == "hide-emails" {
			m.menu.cursor = i
			found = true
			break
		}
	}
	if !found {
		t.Fatal("appearance menu has no hide-emails option")
	}
	next, _ := m.Update(input)
	m = next.(Model)
	for m.menu.kind != menuNone {
		m, _ = key(m, "esc")
	}
	return m
}

func assertPrivateAddresses(t *testing.T, view string, addresses ...string) {
	t.Helper()
	plain := ansi.Strip(view)
	for _, address := range addresses {
		local, domain, ok := strings.Cut(address, "@")
		if !ok {
			t.Fatalf("invalid test address %q", address)
		}
		for _, secret := range []string{local, domain} {
			if strings.Contains(plain, secret) {
				t.Fatalf("render leaked %q from %q:\n%s", secret, address, plain)
			}
		}
	}
	if !strings.Contains(plain, "***") {
		t.Fatalf("addresses disappeared instead of being masked:\n%s", plain)
	}
}

func TestPrivacyAppearancePersistsAndRestoresAddresses(t *testing.T) {
	m := privacyFixture(t)
	m.prefs.RenderImages = true
	m.prefs.OriginalHTML = true
	m.prefs.RemoteImages = account.RemoteImagesTrusted
	m.prefs.ListWidth = 40
	m = togglePrivacy(t, m, tea.KeyPressMsg{Code: tea.KeyRight})
	if !m.prefs.HideEmailAddresses {
		t.Fatal("right arrow did not enable address privacy")
	}
	saved, err := account.LoadPreferences()
	if err != nil {
		t.Fatal(err)
	}
	if !saved.HideEmailAddresses || !saved.RenderImages || !saved.OriginalHTML || saved.RemoteImages != account.RemoteImagesTrusted {
		t.Fatalf("privacy or rendering preferences did not survive saving: %#v", saved)
	}
	restarted := New(true)
	if got := ansi.Strip(restarted.accountSwitcher(40)); !strings.Contains(got, strings.Repeat("*", len(restarted.email))) || strings.Contains(got, "gmail.com") {
		t.Fatalf("restarted model exposed account address: %q", got)
	}
	m = togglePrivacy(t, m, tea.KeyPressMsg{Code: tea.KeyEnter})
	if !strings.Contains(ansi.Strip(m.accountSwitcher(40)), m.email) {
		t.Fatal("Enter did not restore the visible account address")
	}
	restarted = New(true)
	if !strings.Contains(ansi.Strip(restarted.accountSwitcher(40)), restarted.email) {
		t.Fatal("disabled privacy did not persist across restart")
	}
}

func TestPrivacySurvivesCachedAccountsAndMessageSelection(t *testing.T) {
	m := privacyFixture(t)
	personal, work := "streamer.personal@private.example", "streamer.work@office.example"
	m.email = personal
	m.identities = []account.Identity{{Email: personal, Name: "Personal"}, {Email: work, Name: "Work"}}
	m.displayedKey = m.pageKey()
	cached := fixture(t)
	cached.email = work
	cached.identities = append([]account.Identity(nil), m.identities...)
	cached.displayedKey = cached.pageKey()
	cached.letter.Body = "Contact " + work + " for details."
	cached.letter.HTML = ""
	cached.updateBody()
	m.accountViews = map[string]*Model{work: &cached}
	m = togglePrivacy(t, m, tea.KeyPressMsg{Code: tea.KeyRight})

	for _, email := range []string{work, personal, work, personal} {
		m.switchAccount(email) // Do not execute refresh commands: demo snapshots are already populated.
		if m.email != email {
			t.Fatalf("account switch selected %q instead of %q", m.email, email)
		}
		assertPrivateAddresses(t, m.accountSwitcher(50), email)
		assertPrivateAddresses(t, m.frame(), personal, work)
		m.openMenu(menuAccounts)
		assertPrivateAddresses(t, m.frame(), personal, work)
		m, _ = key(m, "esc")
	}

	previous := m.letter.UID
	m.focus = paneList
	m, _ = key(m, "j")
	if m.letter == nil || m.letter.UID == previous {
		t.Fatal("message navigation did not select a different message")
	}
	address := m.letter.Address
	assertPrivateAddresses(t, m.reader(100, 30), address)
	if !m.prefs.HideEmailAddresses {
		t.Fatal("message navigation disabled privacy")
	}

	next, _ := m.Update(tea.WindowSizeMsg{Width: 60, Height: 30})
	m = next.(Model)
	assertPrivateAddresses(t, m.frame(), personal, work, address)
	if strings.Contains(ansi.Strip(m.frame()), "streamer") {
		t.Fatal("narrow layout exposed a clipped account local part")
	}
	m = togglePrivacy(t, m, tea.KeyPressMsg{Code: tea.KeyEnter})
	if !strings.Contains(ansi.Strip(m.accountSwitcher(50)), personal) {
		t.Fatal("switching accounts lost the real identity")
	}
}

func TestPrivacyMasksBeforeClippingAndAcrossANSIStyles(t *testing.T) {
	m := privacyFixture(t)
	m = togglePrivacy(t, m, tea.KeyPressMsg{Code: tea.KeyRight})
	address := "streamer.secret@hidden.example"
	styled := "Contact <streamer.\x1b[31msecret@hidden\x1b[0m.example> — 界"
	want := "Contact <" + strings.Repeat("*", len(address)) + "> — 界"
	got := m.privateText(styled)
	if ansi.Strip(got) != want {
		t.Fatalf("styled address masking = %q, want %q", ansi.Strip(got), want)
	}
	if ansi.StringWidth(got) != ansi.StringWidth(styled) {
		t.Fatal("masking changed the terminal width")
	}
	m.email = address
	for _, width := range []int{12, 22} {
		masked := ansi.Strip(m.accountSwitcher(width))
		if strings.Contains(masked, "stream") || !strings.Contains(masked, "***") {
			t.Fatalf("width %d leaked a clipped address: %q", width, masked)
		}
		visible := m
		visible.prefs.HideEmailAddresses = false
		if ansi.StringWidth(masked) != ansi.StringWidth(visible.accountSwitcher(width)) {
			t.Fatalf("privacy changed account-switcher width at %d columns", width)
		}
	}
}

func TestPrivacyMasksHTMLBeforeWrappingWithoutChangingMail(t *testing.T) {
	m := privacyFixture(t)
	address := "confidential.person@hidden.example"
	letter := mailbox.Letter{
		Message:   mailbox.Message{UID: 900, Validity: 1, From: address, Address: address, To: "viewer@recipient.example", Subject: "Contact " + address},
		Body:      "Contact " + address + " today.",
		HTML:      `<p>Contact <strong>confidential.</strong>person@hidden.example today.</p>`,
		HTMLKnown: true,
	}
	m.letter = &letter
	original := letter
	m.updateBody()
	m = togglePrivacy(t, m, tea.KeyPressMsg{Code: tea.KeyRight})
	next, _ := m.Update(tea.WindowSizeMsg{Width: 60, Height: 32})
	m = next.(Model)
	view := ansi.Strip(m.frame())
	for _, fragment := range []string{"confidential", "person", "hidden", "recipient"} {
		if strings.Contains(view, fragment) {
			t.Fatalf("narrow HTML reader leaked address fragment %q:\n%s", fragment, view)
		}
	}
	body := ansi.Strip(m.viewport.View())
	if !strings.Contains(body, "Contact") || !strings.Contains(body, "***") || !strings.Contains(body, "today.") {
		t.Fatalf("masked HTML body was lost while wrapping: %q", body)
	}
	if !reflect.DeepEqual(*m.letter, original) {
		t.Fatal("rendering changed the stored letter")
	}
	m = togglePrivacy(t, m, tea.KeyPressMsg{Code: tea.KeyEnter})
	next, _ = m.Update(tea.WindowSizeMsg{Width: 140, Height: 36})
	m = next.(Model)
	if !strings.Contains(ansi.Strip(m.viewport.View()), address) {
		t.Fatal("disabling privacy did not restore the HTML address")
	}
}

func TestPrivacyComposerKeepsRealRecipientsAndSendsOriginalBody(t *testing.T) {
	m := privacyFixture(t)
	identity := m.mailAddress()
	draft := mailbox.Draft{
		To:      "delivery.target@recipient.example",
		CC:      "copy.target@carbon.example",
		BCC:     "blind.target@private.example",
		Subject: "Contact topic.target@subject.example",
		Body:    "Write to body.target@message.example today.",
	}
	m = togglePrivacy(t, m, tea.KeyPressMsg{Code: tea.KeyRight})
	m.openDraft(draft)
	for _, width := range []int{120, 60} {
		next, _ := m.Update(tea.WindowSizeMsg{Width: width, Height: 36})
		m = next.(Model)
		assertPrivateAddresses(t, m.frame(), draft.To, draft.CC, draft.BCC, "topic.target@subject.example", "body.target@message.example")
		for _, fragment := range []string{"delivery", "copy.target", "blind.target", "topic.target", "body.target", "gmail.com"} {
			if strings.Contains(ansi.Strip(m.frame()), fragment) {
				t.Fatalf("composer at width %d leaked %q", width, fragment)
			}
		}
	}
	if !reflect.DeepEqual(m.draft(), draft) || m.mailAddress() != identity {
		t.Fatal("privacy rendering changed outgoing content or sender identity")
	}
	m = togglePrivacy(t, m, tea.KeyPressMsg{Code: tea.KeyEnter})
	next, _ := m.Update(tea.WindowSizeMsg{Width: 120, Height: 36})
	m = next.(Model)
	if !strings.Contains(ansi.Strip(m.frame()), draft.To) || !strings.Contains(ansi.Strip(m.frame()), "body.target@message.example") {
		t.Fatal("disabling privacy did not restore composer addresses")
	}
	m = togglePrivacy(t, m, tea.KeyPressMsg{Code: tea.KeyRight})
	m.prefs.SendDelay = 0
	m, _ = key(m, "ctrl+x")
	m, _ = key(m, "enter")
	delivery := m.beginDelivery(sendDue{m.email, m.draftID})
	if delivery == nil {
		t.Fatal("privacy prevented sending through the demo service")
	}
	result, ok := delivery().(deliveryResult)
	if !ok || result.err != nil {
		t.Fatalf("demo delivery failed: %#v", result)
	}
	sent, err := m.service.List("Sent", "", 10)
	if err != nil || len(sent.Messages) != 1 {
		t.Fatalf("sent message missing: %#v, %v", sent, err)
	}
	message, err := m.service.Read(context.Background(), "Sent", sent.Messages[0])
	if err != nil {
		t.Fatal(err)
	}
	if message.To != draft.To || message.Subject != draft.Subject || message.Body != draft.Body || message.Address != identity {
		t.Fatalf("privacy altered the delivered message: %#v", message)
	}
}

// The terminal's window title can be seen in task switchers and screen
// shares: privacy mode keeps the account address out of it.
func TestWindowTitleNamesMailboxAndHidesAddressInPrivacyMode(t *testing.T) {
	m := fixture(t)
	m.mode = modeMail
	if title := m.windowTitle(); !strings.Contains(title, m.email) || !strings.HasPrefix(title, "Inbox") {
		t.Fatalf("title %q does not name the mailbox and account", title)
	}
	m.prefs.HideEmailAddresses = true
	if title := m.windowTitle(); strings.Contains(title, "@") {
		t.Fatalf("privacy mode title shows an address: %q", title)
	}
}
