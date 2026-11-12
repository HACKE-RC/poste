package mailbox

import (
	"bytes"
	"context"
	"image/png"
	"testing"
)

func TestDemoPostcardsAreIndependent(t *testing.T) {
	first, second := NewDemo(), NewDemo()
	a, err := first.Read(context.Background(), "INBOX", Message{UID: 9, Validity: 1})
	if err != nil {
		t.Fatal(err)
	}
	b, err := second.Read(context.Background(), "INBOX", Message{UID: 9, Validity: 1})
	if err != nil {
		t.Fatal(err)
	}
	original := bytes.Clone(b.Attachments[0].Data)
	a.Attachments[0].Data[0] ^= 0xff
	if !bytes.Equal(b.Attachments[0].Data, original) {
		t.Fatal("changing one demo's attachment changed another account's image")
	}
	third, err := NewDemo().Read(context.Background(), "INBOX", Message{UID: 9, Validity: 1})
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(third.Attachments[0].Data, original) {
		t.Fatal("changing a demo attachment corrupted later demo accounts")
	}
	if _, err := png.Decode(bytes.NewReader(third.Attachments[0].Data)); err != nil {
		t.Fatalf("postcard is not a readable PNG: %v", err)
	}
}
