package terminaltext

import (
	"bytes"
	"github.com/charmbracelet/x/ansi"
	"regexp"
	"strings"
	"testing"
)

func TestIndicGroupsPreserveTextAndReserveRoom(t *testing.T) {
	Enable(true)
	defer Enable(false)
	for _, text := range []string{"कृपया अपना अनुभव साझा करें हमारी सेवाओं को बेहतर बनाने में हमारी सहायता करें।", "हमारे साथ DEL से BHO की यात्रा करने के लिए आपका धन्यवाद।", "क्षेत्र अंतरराष्ट्रीय संविधान"} {
		prepared := Prepare(text)
		if Plain(prepared) != text {
			t.Fatalf("text changed: %q", Plain(prepared))
		}
		if Prepare(prepared) != prepared {
			t.Fatal("preparation is not idempotent")
		}
		s := prepared
		for len(s) > 0 {
			seq, w, n, plain := Decode(s)
			if n == 0 {
				t.Fatal("decoder stalled")
			}
			if strings.Contains(seq, marker) {
				if w <= kittyCells(plain) || w > 7 {
					t.Fatalf("not enough room: %q width %d", plain, w)
				}
				if ansi.StringWidth(seq) != w {
					t.Fatal("layout width mismatch")
				}
			}
			s = s[n:]
		}
	}
}

func TestPlainPreservesZeroWidthText(t *testing.T) {
	// Wc display widths are not a filter for source characters. These marks
	// and joiners affect the copied value even though they occupy no cell.
	for _, text := range []string{"a\u03013e\u03017", "a\u0301\u0323X", "क्षि१२", "ا\u0651٧", "क्\u200dष", "क्\u200cष", "✈\ufe0f"} {
		styled := "\x1b[1m" + text + "\x1b[0m\x1b]8;;https://example.invalid\x1b\\\x1b]8;;\x1b\\\a"
		if got := Plain(styled); got != text {
			t.Fatalf("source characters changed: got %q, want %q", got, text)
		}
		if got := Plain(Unstyled(styled)); got != text {
			t.Fatalf("unstyled source characters changed: got %q, want %q", got, text)
		}
	}
}
func TestIndicWriterAcrossEverySplit(t *testing.T) {
	Enable(true)
	defer Enable(false)
	input := "\x1b[1m" + Prepare("कृपया अपना अनुभव साझा करें।") + "\x1b[0m\n"
	var expected bytes.Buffer
	writer := NewWriter(&expected)
	_, _ = writer.Write([]byte(input))
	_ = writer.Flush()
	if !strings.Contains(expected.String(), "\x1b]66;w=4;कृपया\a") || strings.Contains(expected.String(), marker) {
		t.Fatal("shaping protocol missing")
	}
	for split := 0; split <= len(input); split++ {
		var output bytes.Buffer
		w := NewWriter(&output)
		_, _ = w.Write([]byte(input[:split]))
		_, _ = w.Write([]byte(input[split:]))
		_ = w.Flush()
		if !bytes.Equal(expected.Bytes(), output.Bytes()) {
			t.Fatalf("split %d changed output: %q", split, output.String())
		}
	}
	var output bytes.Buffer
	w := NewWriter(&output)
	for _, c := range []byte(input) {
		_, _ = w.Write([]byte{c})
	}
	_ = w.Flush()
	if !bytes.Equal(expected.Bytes(), output.Bytes()) {
		t.Fatal("byte-at-a-time writes changed shaping")
	}
}
func TestIndicLeavesHyperlinkAndGraphicsPayloadsUntouched(t *testing.T) {
	Enable(true)
	defer Enable(false)
	input := "\x1b]8;;https://example.com/हिंदी\x1b\\link\x1b]8;;\x1b\\\x1b_Ga=t;YWJj\x1b\\"
	if Prepare(input) != input {
		t.Fatal("modified escape payload")
	}
	var out bytes.Buffer
	w := NewWriter(&out)
	_, _ = w.Write([]byte(input))
	_ = w.Flush()
	if out.String() != input {
		t.Fatal("writer changed escape payload")
	}
}

// Each shaped group keeps the cells poste gave it before Bubble Tea v2, so
// Hindi mail lays out as it always has. Widths recorded from poste 0.15.4.
func TestIndicGroupWidthsMatchKittyLayout(t *testing.T) {
	Enable(true)
	defer Enable(false)
	var output bytes.Buffer
	writer := NewWriter(&output)
	writer.Write([]byte(Prepare("कृपया अपना अनुभव साझा करें । हमारी सेवाओं को बेहतर बनाने में हमारी सहायता करें ।")))
	writer.Flush()
	var got []string
	for _, m := range regexp.MustCompile("\x1b]66;w=([0-9]+);([^\a]*)\a").FindAllStringSubmatch(output.String(), -1) {
		got = append(got, m[2]+"="+m[1])
	}
	want := "कृपया=4 अपना=4 अनुभव=5 साझा=4 करें=3 हमारी=5 सेवाओं=4 को=2 बेहतर=5 बनाने=4 में=2 हमारी=5 सहायता=6 करें=3"
	if strings.Join(got, " ") != want {
		t.Fatalf("group widths\n got %s\nwant %s", strings.Join(got, " "), want)
	}
}

func TestWriterPreservesKittyGraphicsAndPlaceholdersAcrossSplits(t *testing.T) {
	Enable(true)
	defer Enable(false)
	input := "\x1b_Ga=T,q=2,f=100,i=1001;YWJjZGVm\x1b\\\x1b[38;2;0;3;233m\U0010eeee\u0305\u0305\u0305\x1b[39m\x1b]8;;https://example.com/हिंदी\x1b\\link\x1b]8;;\x1b\\"
	for split := 0; split <= len(input); split++ {
		var out bytes.Buffer
		w := NewWriter(&out)
		_, _ = w.Write([]byte(input[:split]))
		_, _ = w.Write([]byte(input[split:]))
		_ = w.Flush()
		if out.String() != input {
			t.Fatalf("split %d changed Kitty/OSC8 payload:\n got %q\nwant %q", split, out.String(), input)
		}
	}
}
