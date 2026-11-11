package mailbox

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"
)

type mergedFixture struct {
	Service
	offset int
	fail   bool
	// stalled, when set, receives once a listing is in flight; that listing
	// then waits for its caller to abandon it.
	stalled chan struct{}
}

func (s *mergedFixture) Folders() ([]Folder, error) {
	return []Folder{{"Inbox", "native-inbox", FolderInbox}}, nil
}
func (s *mergedFixture) ListPage(ctx context.Context, folder, query string, before, validity uint32, limit int) (Page, error) {
	if s.stalled != nil {
		s.stalled <- struct{}{}
		<-ctx.Done()
		return Page{}, ctx.Err()
	}
	if s.fail {
		return Page{}, errors.New("offline")
	}
	if folder != "native-inbox" {
		return Page{}, fmt.Errorf("wrong folder %s", folder)
	}
	p := Page{Total: 65, Validity: 9}
	start := 65
	if before > 0 {
		start = int(before) - 1
	}
	for id := start; id > 0 && len(p.Messages) < limit; id-- {
		p.Messages = append(p.Messages, Message{UID: uint32(id), Validity: 9, Subject: query, Date: time.Unix(int64(id*2+s.offset), 0)})
	}
	if len(p.Messages) > 0 && p.Messages[len(p.Messages)-1].UID > 1 {
		p.NextBefore = p.Messages[len(p.Messages)-1].UID
	}
	return p, nil
}
func (s *mergedFixture) Read(_ context.Context, folder string, msg Message) (Letter, error) {
	if msg.Source != nil || msg.UID > 65 || msg.Validity != 9 || folder != "native-inbox" {
		return Letter{}, errors.New("synthetic identity reached provider")
	}
	return Letter{Message: msg, Body: fmt.Sprint(msg.UID)}, nil
}
func TestUnifiedPaginationIdentityAndSearch(t *testing.T) {
	u := NewUnified([]*UnifiedSource{{Key: "a", Service: &mergedFixture{offset: 0}}, {Key: "b", Service: &mergedFixture{offset: 1}}})
	var cursor, validity uint32
	seen := map[string]bool{}
	last := time.Unix(10000, 0)
	for page := 0; page < 7; page++ {
		p, err := u.ListPage(context.Background(), "inbox", "subject:test", cursor, validity, 20)
		if err != nil {
			t.Fatal(err)
		}
		if p.Total != 130 || len(p.Messages) > 20 {
			t.Fatal(p)
		}
		for _, msg := range p.Messages {
			if msg.Date.After(last) {
				t.Fatal("out of date order")
			}
			last = msg.Date
			key := fmt.Sprintf("%s:%d", msg.Source.Account, msg.Source.Message.UID)
			if seen[key] {
				t.Fatal("duplicate", key)
			}
			seen[key] = true
			if msg.Subject != "subject:test" {
				t.Fatal("query not forwarded")
			}
			if _, err := u.Read(context.Background(), "inbox", msg); err != nil {
				t.Fatal(err)
			}
		}
		cursor, validity = p.NextBefore, p.Validity
	}
	if cursor != 0 || len(seen) != 130 {
		t.Fatal("messages lost", len(seen), cursor)
	}
}
func TestUnifiedPartialFailureAndRetry(t *testing.T) {
	broken := &mergedFixture{fail: true}
	u := NewUnified([]*UnifiedSource{{Key: "healthy", Service: &mergedFixture{}}, {Key: "offline", Service: broken}})
	p, err := u.List("inbox", "", 20)
	if err != nil || len(p.Messages) != 20 || p.Notice == "" {
		t.Fatal(p, err)
	}
	broken.fail = false
	p, err = u.List("inbox", "", 20)
	if err != nil || p.Notice != "" || p.Total != 130 {
		t.Fatal(p, err)
	}
}
func TestUnifiedMutationsAndUndoStayWithOwner(t *testing.T) {
	a, b := NewDemo(), NewDemo()
	u := NewUnified([]*UnifiedSource{{Key: "a", Service: a}, {Key: "b", Service: b}})
	p, err := u.List("inbox", "", 20)
	if err != nil {
		t.Fatal(err)
	}
	var chosen Message
	for _, m := range p.Messages {
		if m.Source.Account == "b" {
			chosen = m
			break
		}
	}
	if chosen.Source == nil {
		t.Fatal("missing account b")
	}
	original := chosen.Source.Message
	receipt, err := u.Apply(Mutation{Kind: MutationMove, Folder: "inbox", Destination: "trash", Message: chosen})
	if err != nil {
		t.Fatal(err)
	}
	if a.folders[original.UID] != "INBOX" || b.folders[original.UID] != "Trash" {
		t.Fatal("move crossed accounts", a.folders[original.UID], b.folders[original.UID])
	}
	if err := u.Undo(receipt); err != nil {
		t.Fatal(err)
	}
	if b.folders[original.UID] != "INBOX" {
		t.Fatal("undo did not restore original mailbox")
	}
	if err := u.Flag("inbox", chosen, FlagSeen, true); err != nil {
		t.Fatal(err)
	}
	if b.letters[original.UID].Unread {
		t.Fatal("read flag not applied")
	}
}
