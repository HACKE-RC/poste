package mailbox

import (
	"bufio"
	"container/heap"
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

const (
	searchIndexBytes  = 16 << 20
	searchIndexRows   = 16384
	searchBodyBytes   = 64 << 10
	searchHeaderBytes = 32 << 10
	searchFileBytes   = 40 << 20
)

// This is a projection, not another durable database. Atomic cache replacements
// change the directory generation even when a daemon uses a different Store.
// Warm queries stat one directory; a changed generation reconciles file metadata
// and decodes only changed files. The projection disappears with its Store.
// Retained content is capped at 16 MiB/16K rows/4096 files. A single source decode
// is additionally bounded by the cache's existing 40 MiB file limit. Attachment
// payloads and HTML are never decoded into or retained by the projection.
type cacheSearchIndex struct {
	directory   os.FileInfo
	revision    uint64
	files       map[string]*indexedCacheFile
	bytes, rows int
	limited     bool
	// Cumulative work counters also support synthetic-cache tests/benchmarks.
	contentReads, reconciliations uint64
}

type indexedCacheFile struct {
	info             os.FileInfo
	folder           string // exact folder hash; empty only for legacy snapshots
	rows             []localCandidate
	saved            time.Time
	validity, next   uint32
	letter           bool
	bytes, count     int
	omitted, limited bool
}

// Bound metadata too, even when another writer has not yet applied its disk
// budget. The heap retains only the newest files while scanning in small batches.
type searchFileHeap []os.FileInfo

func (h searchFileHeap) Len() int { return len(h) }
func (h searchFileHeap) Less(i, j int) bool {
	if h[i].ModTime().Equal(h[j].ModTime()) {
		return h[i].Name() > h[j].Name()
	}
	return h[i].ModTime().Before(h[j].ModTime())
}
func (h searchFileHeap) Swap(i, j int)   { h[i], h[j] = h[j], h[i] }
func (h *searchFileHeap) Push(value any) { *h = append(*h, value.(os.FileInfo)) }
func (h *searchFileHeap) Pop() any {
	old := *h
	last := old[len(old)-1]
	old[len(old)-1] = nil
	*h = old[:len(old)-1]
	return last
}

func searchCacheFiles(ctx context.Context, path string, limit int) ([]os.FileInfo, bool, error) {
	directory, err := os.Open(path)
	if err != nil {
		return nil, false, err
	}
	defer directory.Close()
	files := searchFileHeap{}
	limited := false
	for {
		if err := ctx.Err(); err != nil {
			return nil, false, err
		}
		entries, err := directory.ReadDir(128)
		if err != nil && err != io.EOF {
			return nil, false, err
		}
		for _, entry := range entries {
			name := entry.Name()
			if entry.Type() != 0 || !strings.HasSuffix(name, ".json") || !strings.HasPrefix(name, "letter-") && !strings.HasPrefix(name, "page-") {
				continue
			}
			info, infoErr := entry.Info()
			if infoErr != nil || !info.Mode().IsRegular() {
				continue
			}
			if limit == 0 || len(files) < limit {
				heap.Push(&files, info)
			} else {
				limited = true
				oldest := files[0]
				if info.ModTime().After(oldest.ModTime()) || info.ModTime().Equal(oldest.ModTime()) && info.Name() < oldest.Name() {
					files[0] = info
					heap.Fix(&files, 0)
				}
			}
		}
		if err == io.EOF {
			return files, limited, nil
		}
	}
}

func sameCacheVersion(a, b os.FileInfo) bool {
	return a != nil && b != nil && os.SameFile(a, b) && a.Size() == b.Size() && a.ModTime().Equal(b.ModTime())
}

func (s *Store) searchGeneration() (uint64, os.FileInfo, error) {
	info, err := os.Stat(s.dir)
	return s.searchRevision.Load(), info, err
}

func (s *Store) localCandidates(ctx context.Context, folder string, floor time.Time, preview bool) (map[string]localCandidate, bool, error) {
	s.searchOnce.Do(func() {
		s.searchGate = make(chan struct{}, 1)
	})
	gate := s.searchGate
	select {
	case gate <- struct{}{}:
		defer func() { <-gate }()
	case <-ctx.Done():
		return nil, false, ctx.Err()
	}
	if err := ctx.Err(); err != nil {
		return nil, false, err
	}
	if s.search == nil {
		s.search = &cacheSearchIndex{}
	}
	index := s.search
	if err := index.reconcile(ctx, s); err != nil {
		return nil, false, err
	}
	if !preview && index.limited {
		// Preview bounds must not reduce the existing offline search coverage.
		// Reuse complete indexed files; scan omitted text only for a full query,
		// without retaining that larger projection between requests.
		var err error
		index, err = index.completeProjection(ctx, s)
		if err != nil {
			return nil, false, err
		}
	}
	folderHash := cacheHash(folder)
	pages := make(map[string]*indexedCacheFile)
	for name, file := range index.files {
		if file.folder == folderHash && !file.letter {
			pages[name] = file
		}
	}
	// Older ordinary pages lacked Folder. Recover only the exact hashed chain,
	// never infer a folder from a message ID or from another account's cache.
	for anchor, seen := uint32(0), map[uint32]bool{}; !seen[anchor]; {
		seen[anchor] = true
		name := pageFile(folder, "", anchor)
		file := index.files[name]
		if file == nil || file.letter || file.folder != "" && file.folder != folderHash {
			break
		}
		pages[name] = file
		if file.next == 0 {
			break
		}
		anchor = file.next
	}
	// Once a newer UIDVALIDITY is known, old bodies/envelopes must not revive
	// obsolete native identities, even if those cache files have not evicted yet.
	var newest time.Time
	var validity uint32
	for _, page := range pages {
		if page.validity != 0 && page.saved.After(newest) {
			newest, validity = page.saved, page.validity
		}
	}
	candidates := make(map[string]localCandidate)
	for _, page := range pages {
		if err := ctx.Err(); err != nil {
			return nil, false, err
		}
		if !floor.IsZero() && !page.saved.After(floor) {
			continue
		}
		for _, row := range page.rows {
			if validity != 0 && row.message.Validity != validity {
				continue
			}
			key := localMessageKey(row.message)
			if old, exists := candidates[key]; !exists || row.saved.After(old.saved) {
				candidates[key] = row
			}
		}
	}
	for name, file := range index.files {
		if err := ctx.Err(); err != nil {
			return nil, false, err
		}
		if !file.letter || len(file.rows) != 1 || file.folder != "" && file.folder != folderHash {
			continue
		}
		row := file.rows[0]
		if name != letterFile(folder, row.message) || validity != 0 && row.message.Validity != validity {
			continue
		}
		key := localMessageKey(row.message)
		old, exists := candidates[key]
		if !exists {
			// A letter can supply body text behind a projection fence, but only
			// a post-fence page can establish the envelope's flag/move state.
			if !floor.IsZero() {
				continue
			}
			old = row
		}
		old.text.body = row.text.body
		candidates[key] = old
	}
	return candidates, index.limited, nil
}

func (index *cacheSearchIndex) reconcile(ctx context.Context, s *Store) error {
	revision, directory, err := s.searchGeneration()
	if os.IsNotExist(err) {
		index.files, index.directory = nil, nil
		index.bytes, index.rows, index.limited = 0, 0, false
		return nil
	}
	if err != nil {
		return err
	}
	if revision == index.revision && sameCacheVersion(directory, index.directory) {
		return nil
	}
	files, limited, err := searchCacheFiles(ctx, s.dir, diskFiles)
	if err != nil {
		return err
	}
	index.reconciliations++
	sort.Slice(files, func(i, j int) bool {
		if files[i].ModTime().Equal(files[j].ModTime()) {
			return files[i].Name() < files[j].Name()
		}
		return files[i].ModTime().After(files[j].ModTime())
	})
	next := make(map[string]*indexedCacheFile, len(files))
	bytes, rows := 0, 0
	for _, info := range files {
		if err := ctx.Err(); err != nil {
			return err
		}
		name := info.Name()
		file := index.files[name]
		if file == nil || !sameCacheVersion(file.info, info) || file.omitted && bytes+file.bytes <= searchIndexBytes && rows+file.count <= searchIndexRows {
			file, err = index.decode(ctx, filepath.Join(s.dir, name), info, true)
			if err != nil {
				return err
			}
		}
		limited = limited || file.limited
		if bytes+file.bytes > searchIndexBytes || rows+file.count > searchIndexRows {
			// Keep only its cost/version, so an unrelated cache write cannot
			// force us to reread unchanged files that still cannot fit.
			file = &indexedCacheFile{
				info: info, folder: file.folder, saved: file.saved,
				validity: file.validity, next: file.next, letter: file.letter,
				bytes: file.bytes, count: file.count, omitted: true,
			}
			limited = true
		} else {
			bytes += file.bytes
			rows += file.count
		}
		next[name] = file
	}
	latestRevision, latestDirectory, err := s.searchGeneration()
	if err != nil || revision != latestRevision || !sameCacheVersion(directory, latestDirectory) {
		// Do not publish a mixed-generation projection during daemon writes.
		// Retain reconciled file versions for the next request to reuse.
		index.files, index.directory = next, nil
		if err != nil && !os.IsNotExist(err) {
			return err
		}
		return ErrMailboxChanged
	}
	index.files, index.directory, index.revision = next, directory, revision
	index.bytes, index.rows, index.limited = bytes, rows, limited
	return nil
}

func (index *cacheSearchIndex) completeProjection(ctx context.Context, s *Store) (*cacheSearchIndex, error) {
	revision, directory, err := s.searchGeneration()
	if err != nil {
		return nil, err
	}
	files, _, err := searchCacheFiles(ctx, s.dir, 0)
	if err != nil {
		return nil, err
	}
	complete := &cacheSearchIndex{files: make(map[string]*indexedCacheFile, len(files))}
	for _, info := range files {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		file := index.files[info.Name()]
		if file == nil || file.omitted || file.limited || !sameCacheVersion(file.info, info) {
			file, err = index.decode(ctx, filepath.Join(s.dir, info.Name()), info, false)
			if err != nil {
				return nil, err
			}
		}
		complete.files[info.Name()] = file
		complete.limited = complete.limited || file.limited
	}
	latestRevision, latestDirectory, err := s.searchGeneration()
	if err != nil {
		return nil, err
	}
	if revision != latestRevision || !sameCacheVersion(directory, latestDirectory) {
		return nil, ErrMailboxChanged
	}
	return complete, nil
}

type searchContextReader struct {
	ctx    context.Context
	reader io.Reader
}

func (r searchContextReader) Read(data []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	// Bound cancellation latency while reading a large cached attachment file.
	return r.reader.Read(data[:min(len(data), 64<<10)])
}

func (index *cacheSearchIndex) decode(ctx context.Context, path string, info os.FileInfo, bounded bool) (*indexedCacheFile, error) {
	file := &indexedCacheFile{info: info, bytes: 256}
	if info.Size() > searchFileBytes || info.Size() < 0 {
		file.limited = true
		return file, nil
	}
	input, err := os.Open(path)
	if err != nil {
		return file, nil
	}
	defer input.Close()
	actual, err := input.Stat()
	if err != nil || !sameCacheVersion(info, actual) {
		return file, nil
	}
	index.contentReads++
	dec := json.NewDecoder(bufio.NewReaderSize(io.LimitReader(searchContextReader{ctx, input}, searchFileBytes), 32<<10))
	file.letter = strings.HasPrefix(info.Name(), "letter-")
	if file.letter {
		var letter struct {
			Message
			Body, Folder string
		}
		err = dec.Decode(&letter)
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if err != nil {
			return file, nil
		}
		body := letter.Body
		if bounded && len(body) > searchBodyBytes {
			body = strings.Clone(body[:searchBodyBytes])
			file.limited = true
		}
		if letter.Folder != "" {
			file.folder = cacheHash(letter.Folder)
		}
		file.saved = info.ModTime()
		file.add(letter.Message, body, bounded)
	} else {
		var page searchablePage
		err = dec.Decode(&page)
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if err != nil {
			return file, nil
		}
		if page.Folder != "" {
			file.folder = cacheHash(page.Folder)
		}
		file.saved, file.validity, file.next = page.Saved, page.Page.Validity, page.Page.NextBefore
		for _, msg := range page.Page.Messages {
			if err := ctx.Err(); err != nil {
				return nil, err
			}
			file.add(msg, "", bounded)
		}
	}
	return file, ctx.Err()
}

func (file *indexedCacheFile) add(msg Message, body string, bounded bool) {
	headerBytes := len(msg.InReplyTo) + len(msg.References) + len(msg.GmailID) + len(msg.ThreadID) + len(msg.RemoteID) + len(msg.Subject) + len(msg.From) + len(msg.Address) + len(msg.To) + len(msg.CC) + len(msg.ReplyTo) + len(msg.MessageID)
	if msg.Source != nil || msg.UID == 0 || msg.Validity == 0 || bounded && (headerBytes > searchHeaderBytes || len(file.rows) >= searchIndexRows) {
		file.limited = true
		return
	}
	text := searchText(msg, body)
	cost := 512 + headerBytes + len(text.subject) + len(text.from) + len(text.address) + len(text.to) + len(text.cc) + len(text.body)
	if bounded && file.bytes+cost > searchIndexBytes {
		file.limited = true
		return
	}
	file.rows = append(file.rows, localCandidate{message: msg, text: text, saved: file.saved})
	file.bytes += cost
	file.count++
}
