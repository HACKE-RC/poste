package mailbox

import (
	"fmt"
	"net/url"
)

// Graph's unreadItemCount is local to each folder, not its descendants. Keep
// counts separate: search folders may contain the same items as real folders.
// Synthetic graph:all/graph:starred have no folder count and remain unknown.
func (g *Microsoft) UnreadCounts() (map[string]uint32, error) {
	const fields = "id,childFolderCount,unreadItemCount"
	queue := []string{"/me/mailFolders?$top=100&$select=" + fields}
	counts := map[string]uint32{}
	seenPages := map[string]bool{}
	for len(queue) > 0 {
		path := queue[0]
		queue = queue[1:]
		if seenPages[path] || len(seenPages) >= 4000 {
			return nil, fmt.Errorf("Microsoft returned an invalid folder continuation")
		}
		seenPages[path] = true
		var page struct {
			Value []struct {
				ID               string
				ChildFolderCount int
				UnreadItemCount  *uint32
			}
			Next string `json:"@odata.nextLink"`
		}
		if err := g.json("GET", path, nil, &page); err != nil {
			return nil, err
		}
		for _, folder := range page.Value {
			if folder.ID == "" || folder.UnreadItemCount == nil {
				return nil, fmt.Errorf("Microsoft omitted a folder unread count")
			}
			if _, seen := counts[folder.ID]; seen {
				continue
			}
			counts[folder.ID] = *folder.UnreadItemCount
			if len(counts) > 2000 {
				return nil, fmt.Errorf("Microsoft mailbox has too many folders")
			}
			if folder.ChildFolderCount > 0 {
				queue = append(queue, "/me/mailFolders/"+url.PathEscape(folder.ID)+"/childFolders?$top=100&$select="+fields)
			}
		}
		if page.Next != "" {
			queue = append(queue, page.Next)
		}
	}
	return counts, nil
}
