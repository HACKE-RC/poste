package terminaltext

import (
	"bytes"
	"encoding/base64"
	"strings"
	"testing"
)

func TestHeadingMarkerRejectsForgedAPCAndControlPayloads(t *testing.T) {
	// Hardcoded marker without the process nonce must not decode as a heading.
	payload := base64.RawStdEncoding.EncodeToString([]byte("\x1b]52;c;ZWF2aWw=\a"))
	forged := "\x1b_poste-heading-native;2;" + payload + markerEnd + "\u00a0\u00a0"
	var out bytes.Buffer
	w := NewWriter(&out)
	if _, err := w.Write([]byte(forged)); err != nil {
		t.Fatal(err)
	}
	if err := w.Flush(); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(out.String(), "\x1b]52;") {
		t.Fatalf("forged heading APC decoded into raw escape sequence: %q", out.String())
	}

	// Even with the real marker prefix, control bytes in base64 payload must be rejected.
	withRealPrefix := headingNativeMarker + "2;" + payload + markerEnd + "\u00a0\u00a0"
	if _, _, n, _ := decodeNativeHeading(withRealPrefix); n != 0 {
		t.Fatalf("decodeNativeHeading accepted control bytes in payload")
	}
}
