package mailbox

import (
	"fmt"
	"github.com/emersion/go-imap/client"
	"slices"
	"strings"
)

type LabelManager interface {
	ManageLabel(operation, name, destination string) error
}

func ManageLabel(s Service, operation, name, destination string) error {
	if manager, ok := s.(LabelManager); ok {
		return manager.ManageLabel(operation, name, destination)
	}
	return fmt.Errorf("label management unavailable")
}
func (c *Cached) ManageLabel(op, name, dest string) error {
	return ManageLabel(c.Service, op, name, dest)
}
func (p *Persistent) ManageLabel(op, name, dest string) error {
	return ManageLabel(p.Service, op, name, dest)
}
func userLabel(name string) bool {
	return validLabel(name) && !strings.EqualFold(name, "INBOX") && !strings.HasPrefix(strings.ToLower(name), "[gmail]") && !strings.HasPrefix(strings.ToLower(name), "[googlemail]")
}
func (g *Gmail) ManageLabel(op, name, dest string) error {
	if !userLabel(name) || (op == "rename" && !userLabel(dest)) {
		return fmt.Errorf("choose a user label; system mailboxes cannot be changed")
	}
	if op != "create" {
		folders, err := g.Folders()
		if err != nil {
			return err
		}
		allowed := false
		for _, f := range folders {
			if f.Path == name && f.Role == "label" {
				allowed = true
			}
		}
		if !allowed {
			return fmt.Errorf("this is not a user label")
		}
	}
	return g.withClient(func(c *client.Client) error {
		switch op {
		case "create":
			return c.Create(name)
		case "rename":
			return c.Rename(name, dest)
		case "delete":
			return c.Delete(name)
		}
		return fmt.Errorf("unsupported label operation")
	})
}
func (d *Demo) ManageLabel(op, name, dest string) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	if !userLabel(name) {
		return fmt.Errorf("invalid label")
	}
	index := -1
	for i, f := range d.extraFolders {
		if f.Path == name {
			index = i
		}
	}
	switch op {
	case "create":
		if index >= 0 {
			return fmt.Errorf("label exists")
		}
		d.extraFolders = append(d.extraFolders, Folder{name, name, "label"})
	case "rename":
		if index < 0 || !userLabel(dest) {
			return fmt.Errorf("invalid label")
		}
		for _, f := range d.extraFolders {
			if f.Path == dest && dest != name {
				return fmt.Errorf("label exists")
			}
		}
		d.extraFolders[index] = Folder{dest, dest, "label"}
		for uid, folder := range d.folders {
			if folder == name {
				d.folders[uid] = dest
			}
		}
		for uid, labels := range d.labels {
			for i, l := range labels {
				if l == name {
					d.labels[uid][i] = dest
				}
			}
		}
	case "delete":
		if index < 0 {
			return fmt.Errorf("label missing")
		}
		d.extraFolders = append(d.extraFolders[:index], d.extraFolders[index+1:]...)
		for uid, folder := range d.folders {
			if folder == name {
				d.folders[uid] = "All"
			}
		}
		for uid, labels := range d.labels {
			d.labels[uid] = slices.DeleteFunc(labels, func(l string) bool { return l == name })
		}
	default:
		return fmt.Errorf("unsupported label operation")
	}
	return nil
}
