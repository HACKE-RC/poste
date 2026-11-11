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
// than one per message. The result at index i answers msgs[i].
type BatchReader interface {
	ReadMany(ctx context.Context, folder string, msgs []Message) []ReadResult
}

// sideBySideReads is how many single reads run at once for a provider that
// cannot fetch a batch. Microsoft Graph allows an app four concurrent
// requests per mailbox; one is left for whatever the reader opens meanwhile.
const sideBySideReads = 3

// ReadMany reads several messages of one folder. A service that can fetch them
// together does; any other reads them a few at a time, side by side.
func ReadMany(ctx context.Context, service Service, folder string, msgs []Message) []ReadResult {
	if len(msgs) == 0 {
		return nil
	}
	if batch, ok := As[BatchReader](service); ok {
		return batch.ReadMany(ctx, folder, msgs)
	}
	results := make([]ReadResult, len(msgs))
	turns := make(chan struct{}, sideBySideReads)
	var reads sync.WaitGroup
	for i, msg := range msgs {
		turns <- struct{}{}
		reads.Go(func() {
			defer func() { <-turns }()
			results[i].Letter, results[i].Err = service.Read(ctx, folder, msg)
		})
	}
	reads.Wait()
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
