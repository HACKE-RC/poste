package background

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/hacke-rc/poste/internal/mailbox"
)

const (
	startupTimeout       = 1500 * time.Millisecond
	startupRequestLimit  = 4096
	startupResponseLimit = 4 << 20
)

var errStartupUnavailable = errors.New("startup broker unavailable")
var errStartupRunning = errors.New("startup broker already running")

// StartupPage is a live first Inbox page, never a disk-cache fallback. The
// broker has no endpoint for credentials, arbitrary queries, bodies or writes.
type StartupPage struct {
	Folders []mailbox.Folder // remembered by the daemon; refresh after the page
	Inbox   string
	Page    mailbox.Page
}

type startupRequest struct {
	Version int
	Account string
}

type startupResponse struct {
	Ready    bool
	Snapshot StartupPage
}

type startupAccount struct {
	ctx     context.Context
	folders []mailbox.Folder
	inbox   string
	pager   mailbox.Service
}

type startupBroker struct {
	mu        sync.RWMutex
	accounts  map[string]*startupAccount
	listener  net.Listener
	cleanup   func()
	closeOnce sync.Once
}

// LoadStartup asks the user's daemon for one new provider listing. Failure is
// deliberately indistinguishable from an absent account: callers connect their
// own provider instead. Unsupported platforms take that same direct path.
func LoadStartup(ctx context.Context, account string) (StartupPage, error) {
	path, err := startupSocketPath(false)
	if err != nil {
		return StartupPage{}, errStartupUnavailable
	}
	return loadStartupAt(ctx, path, account)
}

func loadStartupAt(ctx context.Context, path, account string) (StartupPage, error) {
	ctx, cancel := context.WithTimeout(ctx, startupTimeout)
	defer cancel()
	conn, err := (&net.Dialer{}).DialContext(ctx, "unix", path)
	if err != nil {
		return StartupPage{}, err
	}
	defer conn.Close()
	if !startupPeerAllowed(conn) {
		return StartupPage{}, errStartupUnavailable
	}
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	deadline, _ := ctx.Deadline()
	_ = conn.SetDeadline(deadline)
	if err := writeStartupFrame(conn, startupRequest{Version: 1, Account: account}, startupRequestLimit); err != nil {
		return StartupPage{}, err
	}
	var response startupResponse
	if err := readStartupFrame(conn, &response, startupResponseLimit); err != nil {
		return StartupPage{}, err
	}
	if ctx.Err() != nil {
		return StartupPage{}, ctx.Err()
	}
	if !response.Ready || !validStartupPage(response.Snapshot) {
		return StartupPage{}, errStartupUnavailable
	}
	return response.Snapshot, nil
}

func validStartupPage(snapshot StartupPage) bool {
	if snapshot.Inbox == "" || snapshot.Page.Notice != "" || len(snapshot.Page.Messages) > mailbox.PageSize {
		return false
	}
	for _, folder := range snapshot.Folders {
		if folder.Role == mailbox.FolderInbox && folder.Path == snapshot.Inbox {
			return true
		}
	}
	return false
}

func (b *startupBroker) register(ctx context.Context, account string, folders []mailbox.Folder, inbox string, pager mailbox.Service) func() {
	if b == nil || inbox == "" || !slices.ContainsFunc(folders, func(folder mailbox.Folder) bool {
		return folder.Role == mailbox.FolderInbox && folder.Path == inbox
	}) {
		return func() {}
	}
	ctx, cancel := context.WithCancel(ctx)
	key := strings.ToLower(account)
	entry := &startupAccount{ctx: ctx, folders: slices.Clone(folders), inbox: inbox, pager: pager}
	b.mu.Lock()
	b.accounts[key] = entry
	b.mu.Unlock()
	remove := func() {
		b.mu.Lock()
		if b.accounts[key] == entry {
			delete(b.accounts, key)
		}
		b.mu.Unlock()
	}
	stop := context.AfterFunc(ctx, remove)
	return func() {
		cancel()
		stop()
		remove()
	}
}

func (b *startupBroker) snapshot(ctx context.Context, account string) (StartupPage, error) {
	b.mu.RLock()
	entry := b.accounts[strings.ToLower(account)]
	b.mu.RUnlock()
	if entry == nil || entry.ctx.Err() != nil || ctx.Err() != nil {
		return StartupPage{}, errStartupUnavailable
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stop := context.AfterFunc(entry.ctx, cancel)
	defer stop()
	// Only the page must be fetched now. Remembered folders locate its Inbox;
	// the TUI lists folders again after displaying this live response.
	page, err := entry.pager.ListPage(ctx, entry.inbox, "", 0, 0, mailbox.PageSize)
	snapshot := StartupPage{Folders: entry.folders, Inbox: entry.inbox, Page: page}
	if err != nil || ctx.Err() != nil || entry.ctx.Err() != nil || !validStartupPage(snapshot) {
		return StartupPage{}, errStartupUnavailable
	}
	return snapshot, nil
}

func (b *startupBroker) serve(ctx context.Context) {
	slots := make(chan struct{}, 8)
	for {
		conn, err := b.listener.Accept()
		if err != nil {
			return
		}
		select {
		case slots <- struct{}{}:
			go func() {
				defer func() { <-slots }()
				b.serveConnection(ctx, conn)
			}()
		default:
			_ = conn.Close()
		}
	}
}

func (b *startupBroker) serveConnection(parent context.Context, conn net.Conn) {
	defer conn.Close()
	if !startupPeerAllowed(conn) {
		return
	}
	ctx, cancel := context.WithTimeout(parent, startupTimeout)
	defer cancel()
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()
	deadline, _ := ctx.Deadline()
	_ = conn.SetDeadline(deadline)
	var request startupRequest
	if readStartupFrame(conn, &request, startupRequestLimit) != nil || request.Version != 1 || request.Account == "" {
		return
	}
	// There is exactly one request per connection. Disconnects and extra input
	// cancel provider work instead of leaving abandoned first-page listings.
	go func() {
		var extra [1]byte
		_, _ = conn.Read(extra[:])
		cancel()
	}()
	snapshot, err := b.snapshot(ctx, request.Account)
	if ctx.Err() == nil {
		_ = writeStartupFrame(conn, startupResponse{Ready: err == nil, Snapshot: snapshot}, startupResponseLimit)
	}
}

func (b *startupBroker) close() {
	if b == nil {
		return
	}
	b.closeOnce.Do(func() {
		_ = b.listener.Close()
		b.cleanup()
	})
}

func readStartupFrame(reader io.Reader, value any, limit uint32) error {
	var size [4]byte
	if _, err := io.ReadFull(reader, size[:]); err != nil {
		return err
	}
	n := binary.BigEndian.Uint32(size[:])
	if n == 0 || n > limit {
		return errStartupUnavailable
	}
	body := make([]byte, n)
	if _, err := io.ReadFull(reader, body); err != nil {
		return err
	}
	return json.Unmarshal(body, value)
}

func writeStartupFrame(writer io.Writer, value any, limit uint32) error {
	body, err := json.Marshal(value)
	if err != nil {
		return err
	}
	if len(body) > int(limit) {
		return errStartupUnavailable
	}
	var size [4]byte
	binary.BigEndian.PutUint32(size[:], uint32(len(body)))
	if _, err := writer.Write(size[:]); err != nil {
		return err
	}
	_, err = writer.Write(body)
	return err
}
