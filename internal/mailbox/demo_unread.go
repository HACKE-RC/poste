package mailbox

import "slices"

func (d *Demo) UnreadCounts() (map[string]uint32, error) {
	folders, err := d.Folders()
	if err != nil {
		return nil, err
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	counts := make(map[string]uint32, len(folders))
	for _, folder := range folders {
		counts[folder.Path] = 0
		for uid, letter := range d.letters {
			if !letter.Unread {
				continue
			}
			path := d.folders[uid]
			if path == folder.Path || slices.Contains(d.labels[uid], folder.Path) || (folder.Path == "All" && path != "Trash") || (folder.Path == "Starred" && letter.Starred && path != "Trash") {
				counts[folder.Path]++
			}
		}
	}
	return counts, nil
}
