package ui

import (
	"poste/internal/mailbox"
	"strings"
	"testing"
)

func TestBulkArchiveAndUndoRestoreMessages(t *testing.T) {
	m := fixture(t)
	original := m.total
	m.toggleSelection(false)
	m.cursor++
	m.toggleSelection(false)
	cmd := m.applyBatch(mailbox.Mutation{Kind: "move", Destination: "All"})
	if cmd == nil {
		t.Fatal("no batch action")
	}
	if m.total != original-2 {
		t.Fatal("batch move did not update the list before Gmail completed")
	}
	r := batchResultFrom(t, cmd)
	m.acceptBatch(r)
	if m.total != original-2 || len(m.history) != 1 || len(m.history[0].Receipts) != 2 {
		t.Fatal("batch not recorded as one action")
	}
	cmd = m.undoAction(-1)
	if cmd == nil {
		t.Fatal("undo unavailable")
	}
	u := cmd().(undoResult)
	if len(u.failures) > 0 {
		t.Fatal(u.failures)
	}
	m.acceptUndo(u)
	p, err := m.service.List("INBOX", "", 20)
	if err != nil || p.Total != original {
		t.Fatal("undo did not restore both messages")
	}
	if !m.history[0].Undone {
		t.Fatal("history did not mark undo complete")
	}
}

func TestMoveFailureRestoresOptimisticRow(t *testing.T) {
	m := fixture(t)
	uid := m.messages[0].UID
	m.service = &partialService{Service: m.service, failApply: uid, undoCalls: map[uint32]int{}}
	cmd := m.move("trash")
	if cmd == nil {
		t.Fatal("move did not start")
	}
	for _, item := range m.messages {
		if item.UID == uid {
			t.Fatal("move did not remove the row immediately")
		}
	}
	next, _ := m.Update(batchResultFrom(t, cmd))
	m = next.(Model)
	if len(m.messages) == 0 || m.messages[0].UID != uid {
		t.Fatal("failed move did not restore the original row")
	}
	if !m.failure || !strings.Contains(m.status, "restored") {
		t.Fatal("failed move did not explain the rollback")
	}
}
