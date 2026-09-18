package main

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func TestNormalizeProductionFixtures(t *testing.T) {
	fixtures := []request{
		{Subject: "Login", Body: "Your code: 007 251\n> Old code: 999999\nhttps://example.invalid/123456"},
		{Subject: "Verify", Body: "plain alternative", HTML: `<p>Use <b>AB</b>-07</p><div style="display:none">654321</div><blockquote>111111</blockquote>`},
		{Subject: "Verify", Body: "Your code: a\u03013e\u03017"},
		{Subject: "Verify", HTML: "<p>Your code: a\u03013e\u03017</p>"},
		{Subject: "Verify", Body: "Your code: a\u0301\u0323X7"},
	}
	var input, output bytes.Buffer
	for _, fixture := range fixtures {
		if err := json.NewEncoder(&input).Encode(fixture); err != nil {
			t.Fatal(err)
		}
	}
	if err := run(&input, &output); err != nil {
		t.Fatal(err)
	}
	decoder := json.NewDecoder(&output)
	for i, wanted := range []string{"007 251", "AB-07", "a\u03013e\u03017", "a\u03013e\u03017", "a\u0301\u0323X7"} {
		var out struct{ Text string }
		if err := decoder.Decode(&out); err != nil {
			t.Fatal(err)
		}
		if !strings.Contains(out.Text, wanted) {
			t.Fatalf("fixture %d lost visible code: %q", i, out.Text)
		}
		for _, excluded := range []string{"999999", "example.invalid", "654321", "111111", "plain alternative"} {
			if strings.Contains(out.Text, excluded) {
				t.Fatalf("fixture %d retained excluded text %q: %q", i, excluded, out.Text)
			}
		}
	}
}

func TestNormalizeRejectsMalformedInput(t *testing.T) {
	if err := run(strings.NewReader("{invalid}\n"), &bytes.Buffer{}); err == nil {
		t.Fatal("malformed fixture accepted")
	}
}
