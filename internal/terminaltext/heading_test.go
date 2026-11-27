package terminaltext

import (
	"bytes"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

func TestLargeHeadingLayoutAndSplitWrites(t *testing.T) {
	Enable(true)
	defer Enable(false)
	for _, original := range []string{"Your weekly GitHub alerts", "कृपया अपना अनुभव साझा करें", "Hello 👩🏽‍💻 世界"} {
		prepared := Large(original)
		if Plain(prepared) != original || Width(prepared) != ansi.StringWidth(prepared) {
			t.Fatalf("heading lost text or physical width: %q", original)
		}
		for _, line := range strings.Split(Wrap(prepared, 24), "\n") {
			if Width(line) > 24 {
				t.Fatal("heading overflow")
			}
		}
		input := "\x1b[1m" + prepared + "\x1b[0m\n"
		var expected bytes.Buffer
		writer := NewWriter(&expected)
		writer.Write([]byte(input))
		writer.Flush()
		if !strings.Contains(expected.String(), "\x1b[1A\x1b]66;s=2:n=3:d=4:v=2:w=") || HasLarge(expected.String()) {
			t.Fatal("missing size protocol")
		}
		// The redraw tags that tie a heading to the row above never reach
		// the terminal, wherever a write splits them.
		tagged := Depend(input, "the row above")
		if tagged == input {
			t.Fatal("heading cells were not tied to the row above")
		}
		for _, input := range []string{input, tagged} {
			for split := 0; split <= len(input); split++ {
				var output bytes.Buffer
				writer := NewWriter(&output)
				writer.Write([]byte(input[:split]))
				writer.Write([]byte(input[split:]))
				writer.Flush()
				if output.String() != expected.String() {
					t.Fatalf("split %d corrupted output: %q", split, output.String())
				}
			}
		}
	}
}

func TestEmojiSubjectsScaleTextWithoutScalingEmoji(t *testing.T) {
	Enable(true)
	defer Enable(false)
	for _, subject := range []string{"⚡Discover hidden performance", "Hello 👩🏽‍💻", "Flight ✈️ update"} {
		prepared := Large(subject)
		if Plain(prepared) != subject || !HasLarge(prepared) {
			t.Fatalf("mixed heading lost text scaling: %q", subject)
		}
		var output bytes.Buffer
		writer := NewWriter(&output)
		writer.Write([]byte(prepared + "\n"))
		writer.Flush()
		if !strings.Contains(output.String(), "\x1b]66;") {
			t.Fatalf("text was not emitted through the sizing protocol: %q", subject)
		}
		if !strings.Contains(output.String(), firstEmoji(subject)) {
			t.Fatalf("emoji was hidden inside a scaled span: %q", subject)
		}
		if !strings.Contains(output.String(), "\x1b[1A"+firstEmoji(subject)+"\x1b[1B") {
			t.Fatalf("emoji was not aligned to the upper heading row: %q", subject)
		}
	}
	if HasScalableHeadingText("⚡👩🏽‍💻") {
		t.Fatal("emoji-only subject should not reserve a two-row heading")
	}
}

func firstEmoji(subject string) string {
	for _, emoji := range []string{"⚡", "👩🏽‍💻", "✈️"} {
		if strings.Contains(subject, emoji) {
			return emoji
		}
	}
	return ""
}

// A heading marker whose padding was drawn over cannot become a heading,
// and must not hold back what follows it: the writer used to wait for the
// rest of it, and the terminal then saw no frame again.
func TestBrokenHeadingDoesNotStallTheWriter(t *testing.T) {
	heading := Large("Security alert")
	cut := heading[:strings.LastIndex(heading, "\u00a0")] + "│ ✓ Undone │"
	var output bytes.Buffer
	writer := NewWriter(&output)
	writer.Write([]byte(cut + "\r\n"))
	writer.Write([]byte("next frame"))
	if got := output.String(); !strings.Contains(got, "✓ Undone") || !strings.Contains(got, "next frame") {
		t.Fatalf("output after a broken heading was held back: %q", got)
	}
	if strings.Contains(output.String(), "poste-heading") {
		t.Fatalf("a broken marker reached the terminal: %q", output.String())
	}
}
