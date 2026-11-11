package mailbox

import "fmt"

// Graph's unreadItemCount is local to each folder, not its descendants. Keep
// counts separate: search folders may contain the same items as real folders.
// Synthetic graph:all/graph:starred have no folder count and remain unknown.
func (g *Microsoft) UnreadCounts() (map[string]uint32, error) {
	counts := map[string]uint32{}
	err := g.walkFolders("id,childFolderCount,unreadItemCount", true, func(f graphFolder, repeated bool) error {
		if f.ID == "" || f.UnreadItemCount == nil {
			return fmt.Errorf("Microsoft omitted a folder unread count")
		}
		if !repeated {
			counts[f.ID] = *f.UnreadItemCount
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return counts, nil
}
