package terminaltext

import (
	"bytes"
	"github.com/charmbracelet/x/ansi"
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
				if w <= ansi.StringWidthWc(plain) || w > 7 {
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
