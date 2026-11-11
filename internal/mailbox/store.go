package mailbox

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
)

const diskBudget = 128 << 20

// Store is an account-scoped, bounded cache. Credentials never enter this store.
// Files are private to the OS user, but mail content is plaintext on disk.
type Store struct {
	budget  int64
	dir     string
	mu      sync.Mutex
	lastErr error
}
type pageSnapshot struct {
	Page  Page
	Saved time.Time
}

func OpenStore(email string) (*Store, error) {
	root, err := os.UserCacheDir()
	if err != nil {
		return nil, err
	}
	return &Store{dir: filepath.Join(root, "poste", cacheHash(strings.ToLower(email)))}, nil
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
	s.mu.Lock()
	defer s.mu.Unlock()
	b, e := os.ReadFile(filepath.Join(s.dir, name))
	if e != nil {
		return e
	}
	return json.Unmarshal(b, value)
}

func (s *Store) write(name string, value any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lastErr = s.writeLocked(name, value)
}

func (s *Store) writeLocked(name string, value any) error {
	data, err := json.Marshal(value)
	if err != nil {
		return err
	}
	if len(data) > 40<<20 {
		return fmt.Errorf("message too large for local cache")
	}
	if err = replaceFile(s.dir, ".write-", filepath.Join(s.dir, name), data, false); err != nil {
		return err
	}
	return s.pruneLocked()
}

// replaceFile renames a finished temporary file over target, so a reader finds
// the old content or the new, never a partial write. Cache files can be fetched
// again; only durable writes pay to sync the file and its directory.
func replaceFile(directory, pattern, target string, data []byte, durable bool) error {
	if err := os.MkdirAll(directory, 0700); err != nil {
		return err
	}
	file, err := os.CreateTemp(directory, pattern)
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	if _, err = file.Write(data); err != nil {
		file.Close()
		return err
	}
	if durable {
		if err = file.Sync(); err != nil {
			file.Close()
			return err
		}
	}
	if err = file.Close(); err != nil {
		return err
	}
	if err = os.Rename(file.Name(), target); err != nil {
		return err
	}
	if !durable {
		return nil
	}
	dir, err := os.Open(directory)
	if err != nil {
		return err
	}
	defer dir.Close()
	return dir.Sync()
}

func (s *Store) pruneLocked() error {
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return err
	}
	var files []os.FileInfo
	var size int64
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".json") {
			continue
		}
		info, err := e.Info()
		if err != nil {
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
	count := len(files)
	for _, f := range files {
		if size <= budget && count <= 512 {
			break
		}
		if f.Name() == "folders.json" || f.Name() == pageFile("INBOX", "", 0) {
			continue
		}
		if err = os.Remove(filepath.Join(s.dir, f.Name())); err != nil {
			return err
		}
		size -= f.Size()
		count--
	}
	return nil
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
	s.write(pageFile(folder, query, before), pageSnapshot{p, time.Now()})
}
func (s *Store) Letter(folder string, m Message) (Letter, error) {
	var l Letter
	err := s.read(letterFile(folder, m), &l)
	if err == nil {
		l.Message = m
	}
	return l, err
}
func (s *Store) SaveLetter(folder string, l Letter) { s.write(letterFile(folder, l.Message), l) }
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
	return os.RemoveAll(s.dir)
}

func (s *Store) SetBudget(megabytes int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if megabytes >= 32 && megabytes <= 1024 {
		s.budget = int64(megabytes) << 20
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
	return replaceFile(filepath.Dir(s.dir), ".projection-*", s.projectionFloorFile(), data, true)
}
