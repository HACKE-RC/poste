package ui

import "testing"

func TestReplyAllResizesComposerForCC(t *testing.T) {
	m := fixture(t)
	m.width, m.height = 100, 32
	m.letter.To = m.mailAddress() + ", Bob <bob@example.com>"
	m.letter.CC = "Carol <carol@example.com>"

	m.replyAll()
	if m.compose[2].Value() == "" {
		t.Fatal("replyAll did not populate CC")
	}
	gotBodyHeight := m.body.Height()
	gotToWidth := m.compose[0].Width()

	m.resizeCompose()
	if gotBodyHeight != m.body.Height() {
		t.Fatalf("replyAll body height = %d, want %d after resizeCompose", gotBodyHeight, m.body.Height())
	}
	if gotToWidth != m.compose[0].Width() {
		t.Fatalf("replyAll To width = %d, want %d after resizeCompose", gotToWidth, m.compose[0].Width())
	}
}
