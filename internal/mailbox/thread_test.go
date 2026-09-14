package mailbox

import (
	"github.com/emersion/go-imap"
	"testing"
)

func TestThreadIDKeeps64BitPrecision(t *testing.T) {
	const id = "18446744073709551614"
	cmd, err := threadSearchCommand(id)
	if err != nil || string(cmd.Arguments[1].(imap.RawString)) != id {
		t.Fatal("thread ID truncated")
	}
	raw := &imap.Message{Envelope: &imap.Envelope{}, Items: map[imap.FetchItem]interface{}{"X-GM-THRID": id, "X-GM-MSGID": "1278455344230334865"}}
	m := envelope(raw, 7)
	if m.ThreadID != id || m.GmailID != "1278455344230334865" {
		t.Fatal("Gmail identity lost")
	}
	for _, bad := range []string{"0", "-1", "1 ALL", "1\r\nLOGOUT", "18446744073709551616"} {
		if _, err := threadSearchCommand(bad); err == nil {
			t.Fatalf("unsafe thread ID %q", bad)
		}
	}
}
func TestThreadCacheKeepsFolderAndMessageIdentity(t *testing.T) {
	t.Setenv("XDG_CACHE_HOME", t.TempDir())
	s, _ := OpenStore("test@example.com")
	service := WithStore(NewDemo(), s).(Threader)
	result, err := service.Thread("All", "900", 0, 0)
	if err != nil || len(result.Entries) != 3 {
		t.Fatal("demo conversation missing")
	}
	cached, err := s.Thread("All", "900", 0)
	if err != nil || cached.Entries[1].Folder != "All" || cached.Entries[1].Address != "you@gmail.com" {
		t.Fatal("sent reply not cached")
	}
	if _, err := s.Thread("Trash", "900", 0); err == nil {
		t.Fatal("thread cache crossed folders")
	}
}
