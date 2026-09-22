package mailbox

import "fmt"

// Only Inbox can represent an account's unread total without counting the same
// Gmail message again through Starred, All Mail, or a user label.
func (u *Unified) UnreadCounts() (map[string]uint32, error) {
	var total uint64
	for _, source := range u.sources {
		service, folders, err := source.connect()
		if err != nil {
			return nil, err
		}
		counts, err := unreadCounts(service)
		if err != nil {
			return nil, err
		}
		count, known := InboxUnread(folders, counts)
		if !known {
			return nil, ErrUnreadUnsupported
		}
		total += uint64(count)
		if total > uint64(^uint32(0)) {
			return nil, fmt.Errorf("unified unread count exceeds supported range")
		}
	}
	if len(u.sources) == 0 {
		return nil, ErrUnreadUnsupported
	}
	return map[string]uint32{"inbox": uint32(total)}, nil
}
