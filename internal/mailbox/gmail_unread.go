package mailbox

import (
	"fmt"

	"github.com/emersion/go-imap"
	"github.com/emersion/go-imap/client"
)

func (g *Gmail) UnreadCounts() (map[string]uint32, error) {
	// Folders already filters LIST's \\Noselect containers and retains exact
	// provider paths, including localized system folders and user labels.
	folders, err := g.Folders()
	if err != nil {
		return nil, err
	}
	counts := make(map[string]uint32, len(folders))
	err = g.withClient(func(c *client.Client) error {
		for _, folder := range folders {
			status, err := c.Status(folder.Path, []imap.StatusItem{imap.StatusUnseen})
			if err != nil {
				return err
			}
			if _, ok := status.Items[imap.StatusUnseen]; !ok {
				return fmt.Errorf("Gmail omitted the unread count")
			}
			counts[folder.Path] = status.Unseen
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return counts, nil
}
