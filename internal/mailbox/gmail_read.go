package mailbox

import (
	"context"
	"errors"

	"github.com/emersion/go-imap"
	"github.com/emersion/go-imap/client"
)

// One body command holds the reader session until it is answered, so a batch
// is kept small enough that a message opened meanwhile waits a second or two
// at most; a large message travels by itself.
const (
	batchMessages  = 10
	batchBytes     = 4 << 20
	batchBodyLimit = 1 << 20
)

var (
	errMessageTooLarge = errors.New("message exceeds 25 MB; open it in Gmail")
	errMessageMissing  = errors.New("message no longer exists; refresh your mailbox")
)

// Read fetches one message. A read abandoned through ctx is cut off as
// withSession describes, which frees the session for the next request.
func (g *Gmail) Read(ctx context.Context, folder string, msg Message) (Letter, error) {
	var read ReadResult
	g.ReadEach(ctx, folder, []Message{msg}, func(_ int, result ReadResult) { read = result })
	return read.Letter, read.Err
}

// ReadEach fetches the messages of one folder with one command per batch
// instead of one per message: Gmail answers each command about a third of a
// second after it is sent, however little it asks for. Each command's
// messages are answered when it is.
func (g *Gmail) ReadEach(ctx context.Context, folder string, msgs []Message, each func(n int, result ReadResult)) {
	results := make([]ReadResult, len(msgs))
	answered := make([]bool, len(msgs))
	deliver := func(i int) {
		res := results[i]
		results[i] = ReadResult{}
		if res.Err != nil {
			res.Letter = Letter{}
		}
		each(i, res)
	}
	var waiting []int
	for i, msg := range msgs {
		if msg.Size > maxMessage {
			results[i].Err, answered[i] = errMessageTooLarge, true
			deliver(i)
			continue
		}
		waiting = append(waiting, i)
	}
	for len(waiting) > 0 {
		batch := waiting[:bodyBatch(msgs, waiting)]
		waiting = waiting[len(batch):]
		err := g.withReader(ctx, func(c *client.Client) error {
			return fetchBodies(c, folder, msgs, batch, results, answered)
		})
		for _, i := range batch {
			if !answered[i] {
				results[i].Err, answered[i] = err, true
			}
			deliver(i)
		}
	}
}

// bodyBatch returns how many of the waiting messages the next command fetches.
func bodyBatch(msgs []Message, waiting []int) int {
	var bytes uint32
	for n, i := range waiting {
		size := msgs[i].Size
		if n > 0 && (n == batchMessages || size > batchBodyLimit || bytes+size > batchBytes) {
			return n
		}
		if size > batchBodyLimit {
			return 1
		}
		bytes += size
	}
	return len(waiting)
}

// fetchBodies answers the batch from one UID FETCH. A message that cannot be
// answered gets its own error; only a failed command is returned, since that
// is what costs the session.
func fetchBodies(c *client.Client, folder string, msgs []Message, batch []int, results []ReadResult, answered []bool) error {
	box, err := selectMailbox(c, folder, true)
	if err != nil {
		return err
	}
	set := new(imap.SeqSet)
	asked := map[uint32][]int{}
	for _, i := range batch {
		if msgs[i].Validity != box.UidValidity {
			results[i].Err, answered[i] = ErrMailboxChanged, true
			continue
		}
		if asked[msgs[i].UID] == nil {
			set.AddNum(msgs[i].UID)
		}
		asked[msgs[i].UID] = append(asked[msgs[i].UID], i)
	}
	if len(asked) == 0 {
		return nil
	}
	section := &imap.BodySectionName{Peek: true, Partial: []int{0, maxMessage + 1}}
	err = uidFetch(c, set, []imap.FetchItem{imap.FetchUid, section.FetchItem()}, func(raw *imap.Message) {
		body := raw.GetBody(section)
		if body == nil {
			return
		}
		for n, i := range asked[raw.Uid] {
			if answered[i] {
				continue
			}
			if n == 0 {
				results[i].Letter, results[i].Err = Parse(body, msgs[i])
			} else {
				// The same message asked for twice: the body was read once.
				first := results[asked[raw.Uid][0]]
				results[i] = ReadResult{Letter: first.Letter, Err: first.Err}
				results[i].Letter.Message = msgs[i]
			}
			answered[i] = true
		}
	})
	if err != nil {
		return err
	}
	for _, indexes := range asked {
		for _, i := range indexes {
			if !answered[i] {
				results[i].Err, answered[i] = errMessageMissing, true
			}
		}
	}
	return nil
}
