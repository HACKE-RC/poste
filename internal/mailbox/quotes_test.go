package mailbox

import (
	"strings"
	"testing"
)

func TestReplyPartsPreserveNestedOriginals(t *testing.T) {
	body := "Newest reply\n\n--- original message ---\nOn Monday, Mira <mira@example.com>\nwrote:\n> Previous reply\n>\n> On Sunday, You wrote:\n>> Original text\n>>   code sample"
	latest, parts := ReplyParts(body)
	if latest != "Newest reply" || len(parts) != 2 {
		t.Fatalf("wrong reply split: %q %#v", latest, parts)
	}
	if !strings.Contains(parts[0].Header, "Mira") || !strings.Contains(parts[0].Body, "Previous reply") || !strings.Contains(parts[1].Body, "Original text") {
		t.Fatal("original message lost")
	}
}
func TestForwardAndOrdinaryTextStayVisible(t *testing.T) {
	for _, body := range []string{"On Monday we should talk.\n\nThanks!", "Forwarded message\nFrom: Mira\nA forwarded document", "    code\n> a quote without a reply boundary"} {
		latest, parts := ReplyParts(body)
		if latest != body || len(parts) != 0 {
			t.Fatalf("ordinary text was hidden: %q", body)
		}
	}
}
func TestOutlookHeaderAndHTMLQuoteStructure(t *testing.T) {
	latest, parts := ReplyParts("New reply\n\nFrom: Mira\nSent: Monday\nTo: You\nSubject: Plans\n\nOriginal content")
	if latest != "New reply" || len(parts) != 1 || parts[0].Body != "Original content" {
		t.Fatal("Outlook original missing")
	}
	text := htmlText("<p>New reply</p><div>On Monday, Mira wrote:</div><blockquote><p>Original content</p><blockquote><p>Earlier content</p></blockquote></blockquote>")
	if !strings.Contains(text, "> Original content") || !strings.Contains(text, "> > Earlier content") {
		t.Fatalf("HTML quotation flattened: %q", text)
	}
}
