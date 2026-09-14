package ui

import (
	"poste/internal/mailbox"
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
	r := cmd().(batchResult)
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
