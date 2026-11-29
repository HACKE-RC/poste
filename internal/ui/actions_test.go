package ui

import (
	"github.com/hacke-rc/poste/internal/mailbox"
	"strings"
	"testing"
)

func TestTrashDuringRefreshRemovesImmediatelyAndRejectsStalePage(t *testing.T) {
	m := fixture(t)
	m.syncing = true
	m.loadToken = 42
	old := mailbox.Page{Messages: append([]mailbox.Message(nil), m.messages...), Total: m.total}
	uid := m.messages[0].UID
	cmd := m.move(mailbox.FolderTrash)
	if cmd == nil || len(m.messages) != len(old.Messages)-1 || m.syncing {
		t.Fatal("trash waited for refresh or left an orphaned refresh indicator")
	}
	m.acceptPage(loaded{token: 42, page: old})
	for _, message := range m.messages {
		if message.UID == uid {
			t.Fatal("old refresh resurrected trashed mail")
		}
	}
	m.acceptBatch(batchResultFrom(t, cmd))
	if m.syncing || len(m.pendingMoves) != 0 {
		t.Fatal("completed trash left pending work")
	}
	if m.undoAction(-1) == nil {
		t.Fatal("obsolete refresh blocked undo")
	}
}

func TestBulkMoveDuringRefreshCanRollBackFailure(t *testing.T) {
	m := fixture(t)
	m.syncing = true
	m.loadToken = 42
	uid := m.messages[0].UID
	m.batchSelection = map[uint32]bool{uid: true, m.messages[1].UID: true}
	m.service = &partialService{Service: m.service, failApply: uid, undoCalls: map[uint32]int{}}
	original := len(m.messages)
	cmd := m.applyBatch(mailbox.Mutation{Kind: mailbox.MutationMove, Destination: "Trash"})
	if cmd == nil || len(m.messages) != original-2 {
		t.Fatal("bulk move waited for refresh")
	}
	m.acceptBatch(batchResultFrom(t, cmd))
	if len(m.messages) != original-1 || m.messages[0].UID != uid || !m.failure || m.syncing {
		t.Fatal("failed move did not restore its row cleanly")
	}
}

func TestBulkArchiveAndUndoRestoreMessages(t *testing.T) {
	m := fixture(t)
	original := m.total
	m.toggleSelection(false)
	m.cursor++
	m.toggleSelection(false)
	cmd := m.applyBatch(mailbox.Mutation{Kind: mailbox.MutationMove, Destination: "All"})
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
	cmd := m.move(mailbox.FolderTrash)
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

func TestGoneCachedMessageIsNotRestoredAfterTrash(t *testing.T) {
	m := fixture(t)
	m.displayedKey = m.pageKey()
	uid := m.messages[0].UID
	count := len(m.messages)
	m.beginPendingMove([]mailbox.Message{m.messages[0]}, m.folderPath())
	cmd := m.acceptBatch(batchResult{kind: mailbox.MutationMove, failures: []actionResult{{kind: mailbox.MutationMove, uid: uid, err: mailbox.ErrMessageGone}}})
	if cmd == nil || len(m.messages) != count-1 || len(m.pendingMoves) != 0 || m.failure {
		t.Fatal("stale row was restored or refresh did not start")
	}
	for _, item := range m.messages {
		if item.UID == uid {
			t.Fatal("missing row came back")
		}
	}
}

func TestNewRefreshCannotRestorePendingMove(t *testing.T) {
	m := fixture(t)
	old := mailbox.Page{Messages: append([]mailbox.Message(nil), m.messages...), Total: m.total}
	uid := m.messages[0].UID
	m.beginPendingMove([]mailbox.Message{m.messages[0]}, m.folderPath())
	m.acceptPage(loaded{token: m.loadToken, page: old})
	for _, item := range m.messages {
		if item.UID == uid {
			t.Fatal("new refresh brought back pending trash")
		}
	}
	if m.total != old.Total-1 {
		t.Fatal("pending move count lost")
	}
}
