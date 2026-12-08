package ui

import (
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/hacke-rc/poste/internal/account"
)

func TestOnboardingFullFlowPersistsPrefsAndRoutesToProvider(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	old := themeStyles().theme.ID
	defer SetTheme(old)
	_ = SetTheme("poste")

	m := New(false)
	m.width, m.height = 100, 32
	if m.mode != modeOnboarding || m.onboarding.step != onboardingWelcome {
		t.Fatalf("expected onboarding welcome on first run, got mode=%q step=%d", m.mode, m.onboarding.step)
	}
	welcomePlain := ansi.Strip(m.frame())
	for _, want := range []string{"No tabs. No banners.", "Welcome to poste.", "Set things up", "Look around first", "Skip to sign-in"} {
		if !strings.Contains(welcomePlain, want) {
			t.Fatalf("welcome screen missing %q:\n%s", want, welcomePlain)
		}
	}

	// Step 0 -> Step 1 (Look & Feel)
	m, _ = key(m, "enter")
	if m.onboarding.step != onboardingLook {
		t.Fatalf("expected look step, got %d", m.onboarding.step)
	}
	// Cycle theme to Tokyo Night, toggle Compact on, toggle Unread counts on.
	next, _ := m.Update(tea.KeyPressMsg{Code: tea.KeyRight})
	m = next.(Model)
	if themeStyles().theme.ID != "tokyo-night" {
		t.Fatalf("right arrow did not live-switch theme: got %q", themeStyles().theme.ID)
	}
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyDown})
	m = next.(Model)
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyRight})
	m = next.(Model)
	if !m.prefs.Compact {
		t.Fatal("Compact spacing did not toggle on")
	}
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyDown})
	m = next.(Model)
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyRight})
	m = next.(Model)
	if !m.prefs.ShowUnreadCounts {
		t.Fatal("ShowUnreadCounts did not toggle on")
	}
	lookPlain := ansi.Strip(m.frame())
	if !strings.Contains(lookPlain, "Tokyo Night") || !strings.Contains(lookPlain, "Sam") || !strings.Contains(lookPlain, "(2)") {
		t.Fatalf("look step missing live mini-inbox preview:\n%s", lookPlain)
	}

	// Step 1 -> Step 2 (Hands & Safety Net)
	m, _ = key(m, "enter")
	if m.onboarding.step != onboardingHands {
		t.Fatalf("expected hands step, got %d", m.onboarding.step)
	}
	// Enable Vim bindings, change undo-send delay to 30s.
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyRight})
	m = next.(Model)
	if !m.prefs.VimBindings {
		t.Fatal("VimBindings did not toggle on")
	}
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyDown})
	m = next.(Model)
	next, _ = m.Update(tea.KeyPressMsg{Code: tea.KeyRight})
	m = next.(Model)
	if m.prefs.SendDelay != 30 {
		t.Fatalf("SendDelay = %d, want 30", m.prefs.SendDelay)
	}

	// Step 2 -> Step 3 (Interactive Split-Pane Sandbox)
	m, _ = key(m, "enter")
	if m.onboarding.step != onboardingTryKeys {
		t.Fatalf("expected try-keys sandbox step, got %d", m.onboarding.step)
	}
	m, _ = key(m, "j")
	m, _ = key(m, "s")
	m, _ = key(m, "u")
	m, _ = key(m, "e")
	if !m.onboardingSandboxDone() {
		t.Fatalf("sandbox completion flags not set: move=%v star=%v read=%v archive=%v", m.onboarding.triedMove, m.onboarding.triedStar, m.onboarding.triedRead, m.onboarding.triedArchive)
	}
	// Undo brings the archived message right back.
	beforeUndo := len(m.onboardingVisibleSandbox())
	m, _ = key(m, "z")
	if len(m.onboardingVisibleSandbox()) != beforeUndo+1 {
		t.Fatalf("z did not undo archived message: before=%d after=%d", beforeUndo, len(m.onboardingVisibleSandbox()))
	}
	sandboxPlain := ansi.Strip(m.frame())
	if !strings.Contains(sandboxPlain, "Got the hang of it. Hit Enter when ready.") || !strings.Contains(sandboxPlain, "Just testing j and k.") {
		t.Fatalf("sandbox missing split-pane reading view or completion message:\n%s", sandboxPlain)
	}

	// Step 3 -> Step 4 (Provider picker -> Custom IMAP / SMTP)
	m, _ = key(m, "enter")
	if m.onboarding.step != onboardingFinish {
		t.Fatalf("expected finish step, got %d", m.onboarding.step)
	}
	var clicked bool
	m, _, clicked = clickZone(t, m, "onboardProvider:6") // Custom IMAP / SMTP
	if !clicked || m.mode != modeSetup || m.setupProvider != account.CustomProvider {
		t.Fatalf("choosing Custom provider did not open custom setup: clicked=%v mode=%q provider=%q", clicked, m.mode, m.setupProvider)
	}

	// Verify preferences persisted cleanly to disk.
	saved, err := account.LoadPreferences()
	if err != nil {
		t.Fatal(err)
	}
	if !saved.OnboardingDone || saved.Theme != "tokyo-night" || !saved.Compact || !saved.ShowUnreadCounts || !saved.VimBindings || saved.SendDelay != 30 {
		t.Fatalf("onboarding preferences not persisted accurately: %+v", saved)
	}
}

func TestOnboardingSampleInboxLaunchAndSkipFromMail(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	old := themeStyles().theme.ID
	defer SetTheme(old)
	_ = SetTheme("poste")

	// Launching sample inbox directly from Welcome via 'd'.
	m := New(false)
	m.width, m.height = 100, 32
	m, cmd := key(m, "d")
	if !m.demo || m.mode != modeMail || cmd == nil {
		t.Fatalf("pressing d on onboarding welcome did not start demo inbox: demo=%v mode=%q cmd=%v", m.demo, m.mode, cmd)
	}

	// Re-running onboarding from an open mailbox: changing theme then skipping restores prior theme!
	m = fixture(t)
	m.width, m.height = 100, 32
	m.OpenOnboarding()
	if m.mode != modeOnboarding || !m.onboarding.fromMail {
		t.Fatalf("OpenOnboarding from mail failed: mode=%q fromMail=%v", m.mode, m.onboarding.fromMail)
	}
	m, _ = key(m, "enter") // step 1
	next, _ := m.Update(tea.KeyPressMsg{Code: tea.KeyRight})
	m = next.(Model)
	if themeStyles().theme.ID == "poste" {
		t.Fatal("expected theme preview change during mail onboarding")
	}
	// Clicking Skip restores original theme and returns to inbox.
	var clicked bool
	m, _, clicked = clickZone(t, m, "onboardSkip")
	if !clicked || m.mode != modeMail || themeStyles().theme.ID != "poste" {
		t.Fatalf("skipping onboarding from mail did not restore state: clicked=%v mode=%q theme=%q", clicked, m.mode, themeStyles().theme.ID)
	}
}

func TestOnboardingFitsEveryTerminalSizeWithoutOverflow(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	old := themeStyles().theme.ID
	defer SetTheme(old)
	_ = SetTheme("poste")

	sizes := [][2]int{{60, 18}, {80, 24}, {100, 32}, {140, 40}}
	for _, fromMail := range []bool{false, true} {
		for _, sz := range sizes {
			for step := range onboardingSteps {
				t.Run(fmt.Sprintf("mail=%v/%dx%d/step=%d", fromMail, sz[0], sz[1], step), func(t *testing.T) {
					m := New(false)
					if fromMail {
						m = fixture(t)
						m.OpenOnboarding()
					}
					m.width, m.height = sz[0], sz[1]
					m.onboardingStepTo(step)
					frame := ansi.Strip(m.frame())
					lines := strings.Split(frame, "\n")
					if len(lines) != sz[1] {
						t.Fatalf("frame height = %d, want %d:\n%s", len(lines), sz[1], frame)
					}
					for y, ln := range lines {
						if w := ansi.StringWidth(ln); w > sz[0] {
							t.Fatalf("row %d overflowed width %d (got %d): %q", y, sz[0], w, ln)
						}
					}
				})
			}
		}
	}
}

func TestOnboardingMousePipsAndFooterNavigation(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	m := New(false)
	m.width, m.height = 100, 32

	// Clicking progress pip 3 jumps directly to the interactive sandbox step.
	var clicked bool
	m, _, clicked = clickZone(t, m, "onboardStep:3")
	if !clicked || m.onboarding.step != onboardingTryKeys {
		t.Fatalf("clicking step pip 3 failed: clicked=%v step=%d", clicked, m.onboarding.step)
	}
	// Clicking Back moves to step 2.
	m, _, clicked = clickZone(t, m, "onboardBack")
	if !clicked || m.onboarding.step != onboardingHands {
		t.Fatalf("clicking Back failed: clicked=%v step=%d", clicked, m.onboarding.step)
	}
	// Clicking Delay pill 0 sets SendDelay to 0.
	m, _, clicked = clickZone(t, m, "onboardDelay:0")
	if !clicked || m.prefs.SendDelay != 0 {
		t.Fatalf("clicking delay pill 0 failed: clicked=%v delay=%d", clicked, m.prefs.SendDelay)
	}
	// Backspace and 'b' step backward cleanly.
	next, _ := m.Update(tea.KeyPressMsg{Code: tea.KeyBackspace})
	m = next.(Model)
	if m.onboarding.step != onboardingLook {
		t.Fatalf("Backspace did not go back to step 1: step=%d", m.onboarding.step)
	}
	m, _ = key(m, "b")
	if m.onboarding.step != onboardingWelcome {
		t.Fatalf("'b' did not go back to step 0: step=%d", m.onboarding.step)
	}
	// Pressing Esc from sign-in form opened via onboarding Step 4 returns to provider picker instead of quitting.
	m.onboardingStepTo(onboardingFinish)
	m, _, _ = clickZone(t, m, "onboardProvider:0")
	if m.mode != modeSetup || m.browserOAuthSetup || m.setupProvider != account.GmailProvider {
		t.Fatalf("expected Gmail app-password setup after picking Gmail, got mode=%q browser=%v provider=%q", m.mode, m.browserOAuthSetup, m.setupProvider)
	}
	m, cmd := key(m, "esc")
	if m.mode != modeOnboarding || m.onboarding.step != onboardingFinish || m.quitting || cmd != nil {
		t.Fatalf("Esc from onboarding sign-in did not return to provider list: mode=%q step=%d quitting=%v", m.mode, m.onboarding.step, m.quitting)
	}
}

func TestOnboardingFinishToDemoBumpsRefreshEpoch(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	m := blankModel(false, nil)
	m.startOnboarding(false)
	oldEpoch := m.refreshEpoch
	m.finishOnboardingToDemo()
	if m.refreshEpoch <= oldEpoch {
		t.Fatalf("finishOnboardingToDemo did not bump refreshEpoch: old=%d new=%d", oldEpoch, m.refreshEpoch)
	}
	if cmd := m.acceptRefreshDue(refreshDue(oldEpoch)); cmd != nil {
		t.Fatal("stale refreshDue from prior epoch was not ignored")
	}
}
