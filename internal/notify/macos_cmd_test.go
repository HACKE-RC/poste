package notify

import (
	"slices"
	"strings"
	"testing"
)

func TestDarwinOsascriptArgsBasicAndSound(t *testing.T) {
	silent := darwinOsascriptArgs(Notification{
		Summary: "Alice",
		Body:    "Hello there",
		Sound:   false,
	})
	wantSilent := []string{
		"-e", "on run argv",
		"-e", `display notification (item 2 of argv) with title (item 1 of argv)`,
		"-e", "end run",
		"--",
		"Alice",
		"Hello there",
	}
	if !slices.Equal(silent, wantSilent) {
		t.Fatalf("silent osascript args = %#v, want %#v", silent, wantSilent)
	}

	loud := darwinOsascriptArgs(Notification{
		Summary: "Bob",
		Body:    "Urgent update",
		Sound:   true,
	})
	wantLoud := []string{
		"-e", "on run argv",
		"-e", `display notification (item 2 of argv) with title (item 1 of argv) sound name "default"`,
		"-e", "end run",
		"--",
		"Bob",
		"Urgent update",
	}
	if !slices.Equal(loud, wantLoud) {
		t.Fatalf("sound osascript args = %#v, want %#v", loud, wantLoud)
	}
}

func TestDarwinOsascriptArgsImmuneToInjection(t *testing.T) {
	payloadTitle := `Evil " & (do shell script "id") & "`
	payloadBody := `-flag "quoted" \ backslash 'single'`
	args := darwinOsascriptArgs(Notification{
		Summary: payloadTitle,
		Body:    payloadBody,
	})
	// Script arguments precede "--" and must never contain user-supplied text.
	sep := slices.Index(args, "--")
	if sep < 0 {
		t.Fatalf("missing -- separator in osascript args: %#v", args)
	}
	for _, scriptArg := range args[:sep] {
		if strings.Contains(scriptArg, "do shell script") || strings.Contains(scriptArg, "Evil") || strings.Contains(scriptArg, "-flag") {
			t.Fatalf("untrusted text leaked into AppleScript source: %q", scriptArg)
		}
	}
	if got := args[sep+1:]; !slices.Equal(got, []string{payloadTitle, payloadBody}) {
		t.Fatalf("argv payload = %#v, want [%q %q]", got, payloadTitle, payloadBody)
	}
}

func TestDarwinOsascriptArgsEmptyTitleDefaultsToPoste(t *testing.T) {
	args := darwinOsascriptArgs(Notification{Summary: "   ", Body: "Body"})
	sep := slices.Index(args, "--")
	if sep < 0 || args[sep+1] != "Poste" || args[sep+2] != "Body" {
		t.Fatalf("unexpected empty-title args: %#v", args)
	}
}

func TestDarwinTerminalNotifierArgs(t *testing.T) {
	token := strings.Repeat("a", 64)

	basic := darwinTerminalNotifierArgs(Notification{
		Summary: "Alice",
		Body:    "Meeting at 3",
		Sound:   false,
	}, "/usr/local/bin/poste", "")
	wantBasic := []string{
		"-title", "Alice",
		"-message", "Meeting at 3",
		"-group", "poste",
	}
	if !slices.Equal(basic, wantBasic) {
		t.Fatalf("basic terminal-notifier args = %#v, want %#v", basic, wantBasic)
	}

	full := darwinTerminalNotifierArgs(Notification{
		Summary: "Alice",
		Body:    "Meeting at 3",
		Sound:   true,
	}, "/Applications/My Poste/poste", token)
	wantFull := []string{
		"-title", "Alice",
		"-message", "Meeting at 3",
		"-group", "poste",
		"-sound", "default",
		"-execute", "'/Applications/My Poste/poste' --open-message " + token,
	}
	if !slices.Equal(full, wantFull) {
		t.Fatalf("full terminal-notifier args = %#v, want %#v", full, wantFull)
	}

	quoted := darwinTerminalNotifierArgs(Notification{
		Summary: "",
		Body:    "",
	}, "/Users/o'connor/bin/poste", token)
	wantQuoted := []string{
		"-title", "Poste",
		"-message", " ",
		"-group", "poste",
		"-execute", `'/Users/o'\''connor/bin/poste' --open-message ` + token,
	}
	if !slices.Equal(quoted, wantQuoted) {
		t.Fatalf("quoted terminal-notifier args = %#v, want %#v", quoted, wantQuoted)
	}
}
