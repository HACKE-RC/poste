package mailbox

func (d *Demo) Thread(folder, id string, before, validity uint32) (Thread, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if before != 0 && validity != 1 {
		return Thread{}, ErrMailboxChanged
	}
	letters := d.threads[id]
	t := Thread{Total: len(letters), Validity: 1}
	for _, l := range letters {
		if before == 0 || l.UID < before {
			t.Entries = append(t.Entries, ThreadEntry{folder, l.Message})
		}
	}
	if len(t.Entries) > PageSize {
		t.Entries = t.Entries[len(t.Entries)-PageSize:]
		t.NextBefore = t.Entries[0].UID
	}
	return t, nil
}
