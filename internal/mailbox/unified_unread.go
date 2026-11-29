package mailbox

import (
	"fmt"
	"sync"
)

// Only Inbox can represent an account's unread total without counting the same
// Gmail message again through Starred, All Mail, or a user label.
func (u *Unified) UnreadCounts() (map[string]uint32, error) {
	if len(u.sources) == 0 {
		return nil, ErrUnreadUnsupported
	}
	type result struct {
		count uint32
		err   error
	}
	results := make([]result, len(u.sources))
	var wg sync.WaitGroup
	for i, source := range u.sources {
		wg.Go(func() {
			service, folders, err := source.connect()
			if err != nil {
				results[i].err = err
				return
			}
			counts, err := unreadCounts(service)
			if err != nil {
				results[i].err = err
				return
			}
			count, known := InboxUnread(folders, counts)
			if !known {
				results[i].err = ErrUnreadUnsupported
				return
			}
			results[i].count = count
		})
	}
	wg.Wait()
	var total uint64
	for _, r := range results {
		if r.err != nil {
			return nil, r.err
		}
		total += uint64(r.count)
		if total > uint64(^uint32(0)) {
			return nil, fmt.Errorf("unified unread count exceeds supported range")
		}
	}
	return map[string]uint32{"inbox": uint32(total)}, nil
}
