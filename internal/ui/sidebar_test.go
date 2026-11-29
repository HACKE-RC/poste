package ui

import (
	"fmt"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/hacke-rc/poste/internal/mailbox"
)

// Every kind of mailbox a provider lists starts its name in the same column:
// Outlook's All folders, Proton's All Mail and the plain folders of IMAP
// servers once sat a column left of the rest.
func TestSidebarLinesUpEveryFolderName(t *testing.T) {
	m := fixture(t)
	m.folders = nil
	for i, role := range []mailbox.FolderRole{
		mailbox.FolderInbox, mailbox.FolderStarred, mailbox.FolderSent, mailbox.FolderDrafts,
		mailbox.FolderAll, mailbox.FolderAggregate, mailbox.FolderImportant, mailbox.FolderLabel,
		mailbox.FolderRegular, mailbox.FolderSpam, mailbox.FolderTrash,
	} {
		m.folders = append(m.folders, mailbox.Folder{Name: fmt.Sprintf("Box%02d", i), Path: fmt.Sprintf("box-%d", i), Role: role})
	}
	column, seen := -1, 0
	for _, row := range strings.Split(ansi.Strip(m.sidebar(24, 32)), "\n") {
		at := strings.Index(row, "Box")
		if at < 0 {
			continue
		}
		seen++
		if c := ansi.StringWidth(row[:at]); column < 0 {
			column = c
		} else if c != column {
			t.Fatalf("%q starts at column %d, others at %d", strings.TrimSpace(row), c, column)
		}
	}
	if seen != len(m.folders) {
		t.Fatalf("sidebar showed %d of %d folders", seen, len(m.folders))
	}
}
