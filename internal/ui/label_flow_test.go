package ui

import (
	"testing"

	"github.com/hacke-rc/poste/internal/mailbox"
)

func TestCreatingLabelAppliesItToSelectionAndClosesPicker(t *testing.T) {
	m := fixture(t)
	m.batchSelection = map[uint32]bool{
		m.messages[0].UID: true,
		m.messages[1].UID: true,
	}
	m.openMenu(menuLabels)
	cmd := m.manageLabel("create", "Walkthrough", "")
	if cmd == nil {
		t.Fatal("label creation did not start")
	}
	next, apply := m.Update(cmd())
	m = next.(Model)
	if m.menu.kind != menuNone || apply == nil || m.busy {
		t.Fatal("created label was not immediately applied to the selection")
	}
	result := batchResultFrom(t, apply)
	if len(result.results) != 2 {
		t.Fatal("new label did not apply to every selected message")
	}
	for _, item := range result.results {
		if item.kind != mailbox.MutationLabel || !item.value {
			t.Fatal("new label used the wrong mutation")
		}
	}
	page, err := m.service.List("Walkthrough", "", 20)
	if err != nil || page.Total != 2 {
		t.Fatalf("created label contents: total=%d err=%v", page.Total, err)
	}
}

func TestLabelManagementReturnsToMail(t *testing.T) {
	for _, operation := range []string{"rename", "delete"} {
		m := fixture(t)
		m.openMenu(menuLabels)
		next, cmd := m.Update(labelsResult{folders: []mailbox.Folder{{Name: "Inbox", Path: "INBOX", Role: mailbox.FolderInbox}}, op: operation, name: "Walkthrough"})
		m = next.(Model)
		if cmd != nil || m.menu.kind != menuNone || m.status != "Label "+map[string]string{"rename": "renamed", "delete": "deleted"}[operation] {
			t.Fatalf("%s left the label picker open or reported the wrong result: menu=%q status=%q", operation, m.menu.kind, m.status)
		}
	}
}
