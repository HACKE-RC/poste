package mailbox

import (
	"errors"
	"fmt"
	"sort"
	"strconv"

	"github.com/emersion/go-imap"
	"github.com/emersion/go-imap/client"
	"github.com/emersion/go-imap/responses"
)

var ErrThreadUnavailable = errors.New("conversation lookup is unavailable; quoted history is still readable")

type ThreadEntry struct {
	Folder string
	Message
}
type Thread struct {
	Entries    []ThreadEntry
	Total      int
	NextBefore uint32
	Validity   uint32
}
type Threader interface {
	Thread(folder, id string, before, validity uint32) (Thread, error)
}

func extensionID(v interface{}) string {
	id, err := strconv.ParseUint(fmt.Sprint(v), 10, 64)
	if err != nil || id == 0 {
		return ""
	}
	return strconv.FormatUint(id, 10)
}
func fetchMetadata(c *client.Client) ([]imap.FetchItem, error) {
	items := []imap.FetchItem{imap.FetchUid, imap.FetchEnvelope, imap.FetchFlags, imap.FetchRFC822Size}
	ok, err := c.Support("X-GM-EXT-1")
	if ok {
		items = append(items, "X-GM-THRID", "X-GM-MSGID")
	}
	return items, err
}
func threadSearchCommand(id string) (*imap.Command, error) {
	if extensionID(id) != id {
		return nil, fmt.Errorf("invalid conversation ID")
	}
	return &imap.Command{Name: "UID SEARCH", Arguments: []interface{}{imap.RawString("X-GM-THRID"), imap.RawString(id)}}, nil
}

func (g *Gmail) Thread(folder, id string, before, validity uint32) (Thread, error) {
	cmd, err := threadSearchCommand(id)
	if err != nil {
		return Thread{}, err
	}
	c, err := g.connect()
	if err != nil {
		return Thread{}, err
	}
	defer c.Terminate()
	ok, err := c.Support("X-GM-EXT-1")
	if err != nil {
		return Thread{}, err
	}
	if !ok {
		return Thread{}, ErrThreadUnavailable
	}
	box, err := c.Select(folder, true)
	if err != nil {
		return Thread{}, err
	}
	if before != 0 && validity != box.UidValidity {
		return Thread{}, ErrMailboxChanged
	}
	search := new(responses.Search)
	status, err := c.Execute(cmd, search)
	if err != nil {
		return Thread{}, err
	}
	if err = status.Err(); err != nil {
		return Thread{}, err
	}
	result := Thread{Total: len(search.Ids), Validity: box.UidValidity}
	uids := make([]uint32, 0, len(search.Ids))
	for _, uid := range search.Ids {
		if before == 0 || uid < before {
			uids = append(uids, uid)
		}
	}
	sort.Slice(uids, func(i, j int) bool { return uids[i] < uids[j] })
	if len(uids) > PageSize {
		uids = uids[len(uids)-PageSize:]
		result.NextBefore = uids[0]
	}
	if len(uids) == 0 {
		return result, nil
	}
	set := new(imap.SeqSet)
	set.AddNum(uids...)
	items, err := fetchMetadata(c)
	if err != nil {
		return Thread{}, err
	}
	section := replyHeaderSection()
	items = append(items, section.FetchItem())
	ch := make(chan *imap.Message, PageSize)
	done := make(chan error, 1)
	go func() { done <- c.UidFetch(set, items, ch) }()
	for raw := range ch {
		if raw.Envelope != nil {
			msg := envelope(raw, box.UidValidity)
			readReplyHeaders(raw.GetBody(section), &msg)
			result.Entries = append(result.Entries, ThreadEntry{folder, msg})
		}
	}
	if err := <-done; err != nil {
		return Thread{}, err
	}
	sort.Slice(result.Entries, func(i, j int) bool { return result.Entries[i].UID < result.Entries[j].UID })
	return result, nil
}

func (c *Cached) Thread(folder, id string, before, validity uint32) (Thread, error) {
	if s, ok := c.Service.(Threader); ok {
		return s.Thread(folder, id, before, validity)
	}
	return Thread{}, ErrThreadUnavailable
}
func (p *Persistent) Thread(folder, id string, before, validity uint32) (Thread, error) {
	s, ok := p.Service.(Threader)
	if !ok {
		return Thread{}, ErrThreadUnavailable
	}
	t, err := s.Thread(folder, id, before, validity)
	if err == nil {
		p.Store.SaveThread(folder, id, before, t)
	}
	return t, err
}
func threadFile(folder, id string, before uint32) string {
	return "thread-" + cacheHash(fmt.Sprintf("%s\x00%s\x00%d", folder, id, before)) + ".json"
}
func (s *Store) Thread(folder, id string, before uint32) (Thread, error) {
	var t Thread
	err := s.read(threadFile(folder, id, before), &t)
	return t, err
}
func (s *Store) SaveThread(folder, id string, before uint32, t Thread) {
	s.write(threadFile(folder, id, before), t)
}
