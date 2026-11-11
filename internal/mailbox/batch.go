package mailbox

import (
	"context"
	"sync"
)

// ReadResult is the answer for one message of a batch read.
type ReadResult struct {
	Letter Letter
	Err    error
}

// BatchReader reads several messages of one folder in fewer provider exchanges
// than one per message.
type BatchReader interface {
	// ReadEach hands the answer for msgs[n] to each as each(n, answer), as
	// soon as it has it: every message once, one call at a time. A reader
	// waiting for one message of a batch is then not kept waiting for the
	// rest of it, which can include a large attachment.
	ReadEach(ctx context.Context, folder string, msgs []Message, each func(n int, result ReadResult))
}

// sideBySideReads is how many single reads run at once for a provider that
// cannot fetch a batch. Microsoft Graph allows an app four concurrent
// requests per mailbox; one is left for whatever the reader opens meanwhile.
const sideBySideReads = 3

// ReadEach reads several messages of one folder and answers as BatchReader
// describes. A service that can fetch them together does; any other reads
// them a few at a time, side by side.
func ReadEach(ctx context.Context, service Service, folder string, msgs []Message, each func(n int, result ReadResult)) {
	if len(msgs) == 0 {
		return
	}
	if batch, ok := As[BatchReader](service); ok {
		batch.ReadEach(ctx, folder, msgs, each)
		return
	}
	turns := make(chan struct{}, sideBySideReads)
	var reads sync.WaitGroup
	var answering sync.Mutex
	for i, msg := range msgs {
		turns <- struct{}{}
		reads.Go(func() {
			defer func() { <-turns }()
			letter, err := service.Read(ctx, folder, msg)
			answering.Lock()
			defer answering.Unlock()
			each(i, ReadResult{letter, err})
		})
	}
	reads.Wait()
}

// ReadMany is ReadEach for a caller that wants all the answers together. The
// result at index i answers msgs[i].
func ReadMany(ctx context.Context, service Service, folder string, msgs []Message) []ReadResult {
	results := make([]ReadResult, len(msgs))
	ReadEach(ctx, service, folder, msgs, func(n int, result ReadResult) { results[n] = result })
	return results
}

// BatchesReads reports whether the provider under service's wrappers fetches a
// batch in one exchange. The wrappers accept a batch either way.
func BatchesReads(service Service) bool {
	for {
		wrapper, ok := service.(interface{ Unwrap() Service })
		if !ok {
			break
		}
		service = wrapper.Unwrap()
	}
	_, ok := service.(BatchReader)
	return ok
}
