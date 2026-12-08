package mailbox

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	bolt "go.etcd.io/bbolt"
)

const maxCachedGraphUIDs = 16384

// Microsoft adapts Graph's immutable message IDs and opaque continuation URLs
// to the existing cache/paging interface. The tiny index survives cache clearing
// and is transactionally shared by the TUI and background worker.
type Microsoft struct {
	Email       string
	client      *http.Client
	base, index string
	validity    uint32

	mu      sync.RWMutex
	uids    map[string]uint32
	baseRaw string
	baseURL *url.URL
}

type graphAPIError struct {
	status int
	code   string
}

func (e *graphAPIError) Error() string {
	return fmt.Sprintf("Microsoft request failed (%d %s)", e.status, e.code)
}

func NewMicrosoft(client *http.Client, email, index string) (*Microsoft, error) {
	g := &Microsoft{Email: email, client: client, base: "https://graph.microsoft.com/v1.0", index: index}
	err := g.withIndex(func(tx *bolt.Tx) error {
		b, err := tx.CreateBucketIfNotExists([]byte("meta"))
		if err != nil {
			return err
		}
		if v := b.Get([]byte("validity")); v != nil {
			g.validity = binary.BigEndian.Uint32(v)
			return nil
		}
		g.validity = uint32(time.Now().UnixNano())
		if g.validity == 0 {
			g.validity = 1
		}
		return b.Put([]byte("validity"), graphNumber(g.validity))
	})
	return g, err
}

func graphNumber(v uint32) []byte {
	b := make([]byte, 4)
	binary.BigEndian.PutUint32(b, v)
	return b
}

func (g *Microsoft) withIndex(fn func(*bolt.Tx) error) error {
	if err := os.MkdirAll(filepath.Dir(g.index), 0700); err != nil {
		return err
	}
	db, err := bolt.Open(g.index, 0600, &bolt.Options{Timeout: 5 * time.Second})
	if err != nil {
		return fmt.Errorf("open Microsoft index: %w", err)
	}
	defer db.Close()
	return db.Update(fn)
}

func (g *Microsoft) withIndexView(fn func(*bolt.Tx) error) error {
	db, err := bolt.Open(g.index, 0600, &bolt.Options{Timeout: 5 * time.Second})
	if err != nil {
		if os.IsNotExist(err) {
			return ErrMailboxChanged
		}
		return fmt.Errorf("open Microsoft index: %w", err)
	}
	defer db.Close()
	return db.View(fn)
}

func (g *Microsoft) cachedUID(value string) (uint32, bool) {
	g.mu.RLock()
	id, ok := g.uids[value]
	g.mu.RUnlock()
	return id, ok
}

func (g *Microsoft) rememberUIDs(pairs map[string]uint32) {
	if len(pairs) == 0 {
		return
	}
	g.mu.Lock()
	if g.uids == nil || len(g.uids)+len(pairs) > maxCachedGraphUIDs {
		g.uids = make(map[string]uint32, len(pairs))
	}
	for k, v := range pairs {
		g.uids[k] = v
	}
	g.mu.Unlock()
}

func internInTx(tx *bolt.Tx, bucket, value string) (uint32, error) {
	b, err := tx.CreateBucketIfNotExists([]byte(bucket))
	if err != nil {
		return 0, err
	}
	if v := b.Get([]byte(value)); v != nil {
		return binary.BigEndian.Uint32(v), nil
	}
	n, err := b.NextSequence()
	if err != nil {
		return 0, err
	}
	if n > math.MaxUint32 {
		return 0, errors.New("Microsoft index is full")
	}
	id := uint32(n)
	if err = b.Put([]byte(value), graphNumber(id)); err != nil {
		return 0, err
	}
	return id, nil
}

func saveCursorInTx(tx *bolt.Tx, scope, next string) (uint32, error) {
	b, e := tx.CreateBucketIfNotExists([]byte("cursors"))
	if e != nil {
		return 0, e
	}
	keys, e := tx.CreateBucketIfNotExists([]byte("cursor-keys"))
	if e != nil {
		return 0, e
	}
	key := []byte(scope + "\x00" + next)
	if existing := keys.Get(key); existing != nil {
		return binary.BigEndian.Uint32(existing), nil
	}
	n, e := b.NextSequence()
	if e != nil {
		return 0, e
	}
	if n > math.MaxUint32 {
		return 0, errors.New("Microsoft cursor index is full")
	}
	id := uint32(n)
	v, e := json.Marshal(graphCursor{scope, next})
	if e != nil {
		return 0, e
	}
	if e = b.Put(graphNumber(id), v); e != nil {
		return 0, e
	}
	if e = keys.Put(key, graphNumber(id)); e != nil {
		return 0, e
	}
	return id, nil
}

func (g *Microsoft) intern(bucket, value string) (uint32, error) {
	if bucket == "messages" {
		if id, ok := g.cachedUID(value); ok {
			return id, nil
		}
	}
	var id uint32
	err := g.withIndex(func(tx *bolt.Tx) error {
		var e error
		id, e = internInTx(tx, bucket, value)
		return e
	})
	if err == nil && bucket == "messages" {
		g.rememberUIDs(map[string]uint32{value: id})
	}
	return id, err
}

// internMessagesAndCursor resolves UIDs for all message IDs and persists next
// (when non-empty) in at most one bbolt transaction, avoiding per-message DB
// opens and fsyncs on ListPage and Thread.
func (g *Microsoft) internMessagesAndCursor(ids []string, scope, next string) ([]uint32, uint32, error) {
	if next != "" {
		if _, err := g.safeURL(next); err != nil {
			return nil, 0, err
		}
	}
	out := make([]uint32, len(ids))
	missing := 0
	g.mu.RLock()
	for i, id := range ids {
		if uid, ok := g.uids[id]; ok {
			out[i] = uid
		} else {
			missing++
		}
	}
	g.mu.RUnlock()
	if missing == 0 && next == "" {
		return out, 0, nil
	}
	var nextID uint32
	resolved := make(map[string]uint32, missing)
	err := g.withIndex(func(tx *bolt.Tx) error {
		if missing > 0 {
			for i, id := range ids {
				if out[i] != 0 {
					continue
				}
				uid, e := internInTx(tx, "messages", id)
				if e != nil {
					return e
				}
				out[i] = uid
				resolved[id] = uid
			}
		}
		if next != "" {
			var e error
			nextID, e = saveCursorInTx(tx, scope, next)
			return e
		}
		return nil
	})
	if err != nil {
		return nil, 0, err
	}
	g.rememberUIDs(resolved)
	return out, nextID, nil
}

type graphCursor struct{ Scope, URL string }

func (g *Microsoft) saveCursor(scope, next string) (uint32, error) {
	if next == "" {
		return 0, nil
	}
	if _, err := g.safeURL(next); err != nil {
		return 0, err
	}
	var id uint32
	err := g.withIndex(func(tx *bolt.Tx) error {
		var e error
		id, e = saveCursorInTx(tx, scope, next)
		return e
	})
	return id, err
}
func (g *Microsoft) cursor(scope string, id, validity uint32) (string, error) {
	if validity != g.validity {
		return "", ErrMailboxChanged
	}
	var c graphCursor
	err := g.withIndexView(func(tx *bolt.Tx) error {
		b := tx.Bucket([]byte("cursors"))
		if b == nil {
			return ErrMailboxChanged
		}
		v := b.Get(graphNumber(id))
		if v == nil {
			return ErrMailboxChanged
		}
		return json.Unmarshal(v, &c)
	})
	if err != nil {
		return "", err
	}
	if c.Scope != scope {
		return "", ErrMailboxChanged
	}
	return c.URL, nil
}
func (g *Microsoft) parsedBase() *url.URL {
	g.mu.RLock()
	if g.baseURL != nil && g.baseRaw == g.base {
		base := g.baseURL
		g.mu.RUnlock()
		return base
	}
	g.mu.RUnlock()
	base, _ := url.Parse(g.base)
	g.mu.Lock()
	g.baseRaw = g.base
	g.baseURL = base
	g.mu.Unlock()
	return base
}
func hasPathTraversal(rawPath, decodedPath string) bool {
	for _, candidate := range []string{rawPath, decodedPath} {
		if candidate == "" {
			continue
		}
		if strings.Contains(candidate, "\\") {
			return true
		}
		for seg := range strings.SplitSeq(candidate, "/") {
			if seg == "." || seg == ".." {
				return true
			}
			lower := strings.ToLower(seg)
			if strings.Contains(lower, "%2f") || strings.Contains(lower, "%5c") || lower == "%2e" || lower == "%2e%2e" || lower == ".%2e" || lower == "%2e." {
				return true
			}
		}
	}
	return false
}

func (g *Microsoft) safeURL(path string) (string, error) {
	if strings.HasPrefix(path, "/") {
		path = g.base + path
	}
	u, err := url.Parse(path)
	if err != nil {
		return "", errors.New("invalid Microsoft URL")
	}
	base := g.parsedBase()
	if base == nil || u.Scheme != base.Scheme || u.Host != base.Host || u.User != nil || !strings.HasPrefix(u.Path, base.Path+"/") || hasPathTraversal(u.RawPath, u.Path) {
		return "", errors.New("Microsoft returned an unexpected URL")
	}
	return u.String(), nil
}

// Only idempotent reads are retried. Sending and moves must never be replayed
// after an uncertain response, since that can duplicate mail or undo a later move.
func (g *Microsoft) request(ctx context.Context, method, path, contentType string, body []byte) ([]byte, error) {
	target, err := g.safeURL(path)
	if err != nil {
		return nil, err
	}
	for attempt := 0; attempt < 4; attempt++ {
		req, err := http.NewRequestWithContext(ctx, method, target, bytes.NewReader(body))
		if err != nil {
			return nil, err
		}
		req.Header.Set("Prefer", `IdType="ImmutableId"`)
		if text, _ := ctx.Value(graphDraftTextKey{}).(bool); text && method == http.MethodGet {
			req.Header.Set("Prefer", `IdType="ImmutableId", outlook.body-content-type="text"`)
		}
		if revision, ok := ctx.Value(graphDraftMatchKey{}).(string); ok {
			req.Header.Set("If-Match", revision)
		}
		if contentType != "" {
			req.Header.Set("Content-Type", contentType)
		}
		res, err := g.client.Do(req)
		if err != nil {
			return nil, err
		}
		data, readErr := io.ReadAll(io.LimitReader(res.Body, maxMessage+1))
		res.Body.Close()
		if len(data) > maxMessage {
			return nil, errors.New("Microsoft response exceeds 25 MB")
		}
		if res.StatusCode >= 200 && res.StatusCode < 300 {
			return data, readErr
		}
		if res.StatusCode == 401 {
			return nil, fmt.Errorf("%w: sign in to Microsoft again: %w", ErrAuthentication, &graphAPIError{status: res.StatusCode})
		}
		busy := res.StatusCode == 429 || res.StatusCode == 503 || res.StatusCode == 504
		if method != http.MethodGet || !busy || attempt == 3 {
			return nil, graphFailure(res.StatusCode, data)
		}
		if err = graphRetryWait(ctx, res.Header.Get("Retry-After"), attempt); err != nil {
			return nil, err
		}
	}
	return nil, errors.New("Microsoft request retry limit reached")
}

// graphRetryWait honors Retry-After, otherwise backs off exponentially, and
// refuses outright to sleep for more than a minute.
func graphRetryWait(ctx context.Context, retryAfter string, attempt int) error {
	delay := time.Second * time.Duration(1<<attempt)
	if n, err := strconv.Atoi(retryAfter); err == nil && n > 0 {
		delay = time.Duration(n) * time.Second
	}
	if delay > 60*time.Second {
		return fmt.Errorf("Microsoft is busy; retry after %s", delay)
	}
	timer := time.NewTimer(delay)
	select {
	case <-ctx.Done():
		timer.Stop()
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func graphFailure(status int, data []byte) error {
	var problem struct{ Error struct{ Code string } }
	_ = json.Unmarshal(data, &problem)
	code := Clean(problem.Error.Code)
	if len(code) > 100 {
		code = ""
	}
	failure := &graphAPIError{status: status, code: code}
	if status == 403 {
		return fmt.Errorf("Microsoft denied access (%s); check mail permissions or your organization's consent policy: %w", code, failure)
	}
	return failure
}

const graphTimeout = 90 * time.Second

// call is request under the deadline every ordinary Graph exchange uses.
func (g *Microsoft) call(method, path, contentType string, body []byte) ([]byte, error) {
	return g.callContext(context.Background(), method, path, contentType, body)
}

// callContext is call for an exchange the caller may abandon through ctx.
func (g *Microsoft) callContext(ctx context.Context, method, path, contentType string, body []byte) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, graphTimeout)
	defer cancel()
	return g.request(ctx, method, path, contentType, body)
}

func (g *Microsoft) json(method, path string, body, out any) error {
	var data []byte
	var err error
	if body != nil {
		data, err = json.Marshal(body)
		if err != nil {
			return err
		}
	}
	data, err = g.call(method, path, "application/json", data)
	if err != nil {
		return err
	}
	if out != nil {
		return json.Unmarshal(data, out)
	}
	return nil
}

func (g *Microsoft) Close() error        { return nil }
func (g *Microsoft) opaqueCursors() bool { return true }

// Graph subscriptions require a publicly reachable webhook; a local terminal
// instead polls in its background worker without opening a listening server.
func (g *Microsoft) WaitForMailboxUpdate(ctx context.Context, _ string, maxWait time.Duration) error {
	if maxWait <= 0 {
		maxWait = time.Minute
	}
	timer := time.NewTimer(min(maxWait, time.Minute))
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
