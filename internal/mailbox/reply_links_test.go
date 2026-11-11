package mailbox

import (
	"strings"
	"testing"
)

func TestReplyLinksFollowParentsAcrossBranches(t *testing.T) {
	entries := []ThreadEntry{
		{Message: Message{MessageID: "root@example.com", ReplyHeadersKnown: true}},
		{Message: Message{MessageID: "first@example.com", InReplyTo: "<root@example.com>"}},
		{Message: Message{MessageID: "branch@example.com", InReplyTo: "<root@example.com>"}},
		{Message: Message{MessageID: "last@example.com", References: "<root@example.com> <first@example.com>"}},
	}
	links := ReplyLinks(entries)
	for i, want := range []int{-1, 0, 0, 1} {
		if links[i].Parent != want {
			t.Fatalf("message %d points to %d, want %d", i, links[i].Parent, want)
		}
	}
	if links[0].State != ReplyNone {
		t.Fatal("root incorrectly inferred to be a reply")
	}
}
func TestReplyLinksNeverInventMissingParents(t *testing.T) {
	entries := []ThreadEntry{
		{Message: Message{MessageID: "root@example.com"}},
		{Message: Message{MessageID: "reply@example.com", InReplyTo: "<missing@example.com>", References: "<root@example.com>"}},
		{Message: Message{MessageID: "ambiguous@example.com", InReplyTo: "<root@example.com> <reply@example.com>"}},
	}
	links := ReplyLinks(entries)
	if links[0].State != ReplyUnknown || links[1].Parent != -1 || links[1].State != ReplyMissing || links[2].State != ReplyMultiple {
		t.Fatal("missing relationship guessed from order or ancestry")
	}
}
func TestDuplicateIDsAndCyclesAreNotNavigable(t *testing.T) {
	for _, entries := range [][]ThreadEntry{
		{{Message: Message{MessageID: "a@example.com", InReplyTo: "a@example.com"}}},
		{{Message: Message{MessageID: "a@example.com", InReplyTo: "b@example.com"}}, {Message: Message{MessageID: "b@example.com", InReplyTo: "a@example.com"}}},
		{{Message: Message{MessageID: "a@example.com"}}, {Message: Message{MessageID: "a@example.com"}}, {Message: Message{MessageID: "b@example.com", InReplyTo: "a@example.com"}}},
	} {
		for _, link := range ReplyLinks(entries) {
			if link.Parent >= 0 {
				t.Fatal("ambiguous or cyclic parent exposed")
			}
		}
	}
}
func TestReplyHeadersArePeekedAndFoldedIDsAreParsed(t *testing.T) {
	section := replyHeaderSection()
	if !section.Peek || !strings.Contains(string(section.FetchItem()), "BODY.PEEK[HEADER.FIELDS") {
		t.Fatal("header lookup could mark read or fetch the whole message")
	}
	var m Message
	readReplyHeaders(strings.NewReader("In-Reply-To: <parent@example.com>\r\nReferences: <root@example.com>\r\n\t<parent@example.com>\r\n\r\n"), &m)
	if !m.ReplyHeadersKnown || len(MessageIDs(m.References)) != 2 || MessageIDs(m.InReplyTo)[0] != "parent@example.com" {
		t.Fatal("reply headers not preserved")
	}
}
