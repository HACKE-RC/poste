package ui

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/hacke-rc/poste/internal/mailbox"
)

type savedAttachments struct {
	count int
	path  string
	err   error
}

func saveAttachmentsCmd(attachments []mailbox.Attachment) tea.Cmd {
	return func() tea.Msg { return saveAttachments(attachments) }
}

// saveLetterAttachments saves every file of the open email.
func (m *Model) saveLetterAttachments() tea.Cmd {
	l := m.visibleLetter()
	if l == nil || len(l.Attachments) == 0 {
		return nil
	}
	return saveAttachmentsCmd(append([]mailbox.Attachment(nil), l.Attachments...))
}

func (m *Model) acceptSavedAttachments(v savedAttachments) tea.Cmd {
	if v.err != nil {
		m.setStatus(v.err.Error(), true)
	} else {
		m.setStatus(fmt.Sprintf("Saved %d attachments to %s", v.count, v.path), false)
	}
	return nil
}

// saveAttachments writes files into a new folder under Downloads/poste. File
// names come from the sender, so each is reduced to a safe base name and
// never overwrites an existing file.
func saveAttachments(attachments []mailbox.Attachment) savedAttachments {
	home, err := os.UserHomeDir()
	if err != nil {
		return savedAttachments{err: err}
	}
	root := filepath.Join(home, "Downloads", "poste")
	if err = os.MkdirAll(root, 0700); err != nil {
		return savedAttachments{err: err}
	}
	info, err := os.Lstat(root)
	if err != nil {
		return savedAttachments{err: err}
	}
	if !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return savedAttachments{err: fmt.Errorf("download folder is not a real directory")}
	}
	if info.Mode().Perm()&0o077 != 0 {
		_ = os.Chmod(root, 0700)
	}
	dir, err := os.MkdirTemp(root, "mail-")
	if err != nil {
		return savedAttachments{err: err}
	}
	result := savedAttachments{path: dir}
	for i, a := range attachments {
		name := oneLine(filepath.Base(strings.ReplaceAll(a.Name, "\\", "/")))
		if name == "." || name == ".." || name == "" || name == "/" || len(name) > 150 {
			name = "attachment"
		}
		path := filepath.Join(dir, fmt.Sprintf("%02d-%s", i+1, name))
		if result.err = writeNewFile(path, a.Data); result.err != nil {
			return result
		}
		result.count++
	}
	return result
}

func writeNewFile(path string, data []byte) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	closeErr := f.Close()
	if err != nil {
		return err
	}
	return closeErr
}
