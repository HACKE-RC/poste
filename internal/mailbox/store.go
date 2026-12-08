package mailbox

import (
	"bufio"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/hacke-rc/poste/internal/localfs"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	diskBudget = 128 << 20
	// diskFiles bounds the number of cached files. At an ordinary message's
	// size the byte budget is reached first; the count keeps a cache of tiny
	// files from growing without limit. It was 512, which evicted messages
	// with an eighth of the byte budget used.
	diskFiles = 4096
	// The cache is measured again after this many writes or bytes, not after
	// each write: measuring means a stat of every file. It can therefore run
	// past its budget by this much between measurements.
	pruneWrites = 32
	pruneBytes  = 8 << 20
	// writeTemp prefixes the temporary file of a cache write in progress.
	writeTemp = ".write-"
	// A cache write takes milliseconds. A temporary file this old belongs to a
	// process that died; a younger one may be another process's write in flight.
	abandonedWriteAge = time.Hour
)

// Store is an account-scoped, bounded cache. Credentials never enter this store.
// Files are private to the OS user, but mail content is plaintext on disk.
type Store struct {
	budget  int64
	dir     string
	mu      sync.RWMutex
	lastErr error

	// budgeted is set once the owner has said what the cache may hold. A
	// store opened only to write something small, such as unread totals, was
	// never told and prunes nothing: it would cut a cache its owner allowed
	// more than the default down to the default.
	budgeted bool
	// What was written since the cache was last measured against its budget.
	measured     bool
	writes       int
	writtenBytes int64

	// Search holds only bounded envelope/text projections, never attachments.
	// Its gate is separate from disk writes and can be acquired with context.
	searchOnce     sync.Once
	searchGate     chan struct{}
	search         *cacheSearchIndex
	searchRevision atomic.Uint64
}
type pageSnapshot struct {
	Page  Page
	Saved time.Time
}

func OpenStore(email string) (*Store, error) {
	root, err := localfs.CacheDir()
	if err != nil {
		return nil, err
	}
	return &Store{dir: filepath.Join(root, cacheHash(strings.ToLower(email)))}, nil
}
func cacheHash(key string) string { return fmt.Sprintf("%x", sha256.Sum256([]byte(key))) }
func pageFile(folder, query string, before uint32) string {
	return "page-" + cacheHash(fmt.Sprintf("%s\x00%s\x00%d", folder, query, before)) + ".json"
}
func letterFile(folder string, msg Message) string {
	return "letter-" + cacheHash(fmt.Sprintf("%s\x00%d\x00%d", folder, msg.Validity, msg.UID)) + ".json"
}
func remoteImageFile(folder string, msg Message) string {
	return "remote-images-" + cacheHash(fmt.Sprintf("%s\x00%d\x00%d", folder, msg.Validity, msg.UID)) + ".json"
}
func (s *Store) read(name string, value any) error {
	s.mu.RLock()
	b, e := os.ReadFile(filepath.Join(s.dir, name))
	s.mu.RUnlock()
	if e != nil {
		return e
	}
	return json.Unmarshal(b, value)
}

func (s *Store) write(name string, value any) {
	data, err := json.Marshal(value)
	s.mu.Lock()
	defer s.mu.Unlock()
	if err != nil {
		s.lastErr = err
		return
	}
	s.lastErr = s.writeBytesLocked(name, data)
}

func (s *Store) writeBytesLocked(name string, data []byte) error {
	if len(data) > 40<<20 {
		return fmt.Errorf("message too large for local cache")
	}
	if err := os.MkdirAll(s.dir, 0700); err != nil {
		return err
	}
	if err := localfs.AtomicWrite(filepath.Join(s.dir, name), writeTemp, data, 0); err != nil {
		return err
	}
	s.searchRevision.Add(1)
	if !s.budgeted {
		return nil
	}
	s.writes++
	s.writtenBytes += int64(len(data))
	if s.measured && s.writes < pruneWrites && s.writtenBytes < pruneBytes {
		return nil
	}
	s.measured, s.writes, s.writtenBytes = true, 0, 0
	return s.pruneLocked()
}

func (s *Store) pruneLocked() error {
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return err
	}
	var files []os.FileInfo
	var size int64
	for _, e := range entries {
		abandonable := strings.HasPrefix(e.Name(), writeTemp)
		if e.IsDir() || !abandonable && !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		info, err := e.Info()
		if err != nil {
			continue
		}
		if abandonable {
			// Outside the budget below, so a crashed write must not linger.
			// Another process may remove the same leftover first.
			if time.Since(info.ModTime()) > abandonedWriteAge {
				_ = os.Remove(filepath.Join(s.dir, e.Name()))
			}
			continue
		}
		files = append(files, info)
		size += info.Size()
	}
	sort.Slice(files, func(i, j int) bool { return files[i].ModTime().Before(files[j].ModTime()) })
	budget := s.budget
	if budget == 0 {
		budget = diskBudget
	}
	protected := s.protectedFilesLocked()
	count := len(files)
	for _, f := range files {
		if size <= budget && count <= diskFiles {
			break
		}
		if protected[f.Name()] {
			continue
		}
		if err = os.Remove(filepath.Join(s.dir, f.Name())); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
		size -= f.Size()
		count--
	}
	return nil
}

func (s *Store) protectedFilesLocked() map[string]bool {
	protected := map[string]bool{
		"folders.json":           true,
		pageFile("INBOX", "", 0): true,
		pageFile("inbox", "", 0): true,
	}
	if data, err := os.ReadFile(filepath.Join(s.dir, "folders.json")); err == nil {
		var folders []Folder
		if json.Unmarshal(data, &folders) == nil {
			for _, folder := range folders {
				if folder.Role == FolderInbox && folder.Path != "" {
					protected[pageFile(folder.Path, "", 0)] = true
				}
			}
		}
	}
	return protected
}

func (s *Store) Folders() ([]Folder, error) {
	var f []Folder
	err := s.read("folders.json", &f)
	return f, err
}
func (s *Store) SaveFolders(f []Folder) { s.write("folders.json", f) }
func (s *Store) Page(folder, query string, before uint32) (Page, time.Time, error) {
	var snap pageSnapshot
	err := s.read(pageFile(folder, query, before), &snap)
	if err == nil {
		floor, floorErr := s.ProjectionFloor()
		if floorErr != nil {
			return Page{}, snap.Saved, floorErr
		}
		if !floor.IsZero() && !snap.Saved.After(floor) {
			return Page{}, snap.Saved, ErrOffline
		}
	}
	return snap.Page, snap.Saved, err
}
func (s *Store) SavePage(folder, query string, before uint32, p Page) {
	s.write(pageFile(folder, query, before), searchablePage{pageSnapshot{p, time.Now()}, folder, query})
}
func (s *Store) Letter(folder string, m Message) (Letter, error) {
	var l Letter
	err := s.read(letterFile(folder, m), &l)
	if err == nil {
		l.Message = m
	}
	return l, err
}

// HasCompleteLetter reports whether a cached letter exists with HTMLKnown set,
// streaming the JSON file without buffering its body, HTML, or attachments.
func (s *Store) HasCompleteLetter(folder string, m Message) bool {
	s.mu.RLock()
	f, err := os.Open(filepath.Join(s.dir, letterFile(folder, m)))
	s.mu.RUnlock()
	if err != nil {
		return false
	}
	defer f.Close()
	var meta struct {
		HTMLKnown bool
	}
	if err := json.NewDecoder(bufio.NewReaderSize(f, 8<<10)).Decode(&meta); err != nil {
		return false
	}
	return meta.HTMLKnown
}
func (s *Store) SaveLetter(folder string, l Letter) {
	s.write(letterFile(folder, l.Message), struct {
		Letter
		Folder string
	}{l, folder})
}
func (s *Store) RemoteImages(folder string, m Message) ([]RemoteImage, error) {
	var images []RemoteImage
	err := s.read(remoteImageFile(folder, m), &images)
	return images, err
}
func (s *Store) SaveRemoteImages(folder string, m Message, images []RemoteImage) {
	s.write(remoteImageFile(folder, m), images)
}

func (s *Store) Warning() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lastErr
}

func (s *Store) Clear() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.searchRevision.Add(1)
	return os.RemoveAll(s.dir)
}

// SetBudget says how much the cache may hold: megabytes from 32 to 1024, or
// the default for any other value.
func (s *Store) SetBudget(megabytes int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	want := int64(0)
	if megabytes >= 32 && megabytes <= 1024 {
		want = int64(megabytes) << 20
	}
	if s.budget != want {
		s.budget = want
		s.measured = false // the next write applies the new budget
	}
	if !s.budgeted {
		s.budgeted, s.measured = true, false
	}
}

// ProjectionFloor is outside the evictable cache directory. A pruned journal
// correction must not become necessary again if an old in-flight fetch lands.
func (s *Store) ProjectionFloor() (time.Time, error) {
	var floor time.Time
	data, err := os.ReadFile(s.projectionFloorFile())
	if os.IsNotExist(err) {
		return floor, nil
	}
	if err != nil {
		return floor, err
	}
	err = json.Unmarshal(data, &floor)
	return floor, err
}

func (s *Store) projectionFloorFile() string { return s.dir + ".projection-floor" }

// AdvanceProjectionFloor is serialized by the account operation-journal lock.
// Sync the fence before dropping receipts; losing only the cache is recoverable.
func (s *Store) AdvanceProjectionFloor(floor time.Time) error {
	prior, err := s.ProjectionFloor()
	if err != nil {
		return err
	}
	if !floor.After(prior) {
		return nil
	}
	data, err := json.Marshal(floor)
	if err != nil {
		return err
	}
	if err = os.MkdirAll(filepath.Dir(s.dir), 0700); err != nil {
		return err
	}
	return localfs.AtomicWrite(s.projectionFloorFile(), ".projection-*", data, localfs.SyncData|localfs.SyncDirectory)
}
