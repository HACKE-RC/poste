//go:build linux

package background

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"net"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hacke-rc/poste/internal/mailbox"
)

type startupTestService struct {
	mailbox.Service
	calls       atomic.Int32
	folderCalls atomic.Int32
	notice      string
	failure     error
	list        func(context.Context) (mailbox.Page, error)
}

func (s *startupTestService) Folders() ([]mailbox.Folder, error) {
	s.folderCalls.Add(1)
	return startupTestFolders(), nil
}

func startupTestFolders() []mailbox.Folder {
	return []mailbox.Folder{{Name: "Inbox", Path: "INBOX", Role: mailbox.FolderInbox}}
}

func (s *startupTestService) ListPage(ctx context.Context, folder, query string, before, validity uint32, limit int) (mailbox.Page, error) {
	call := s.calls.Add(1)
	if folder != "INBOX" || query != "" || before != 0 || validity != 0 || limit != mailbox.PageSize {
		return mailbox.Page{}, errors.New("not an initial Inbox request")
	}
	if s.list != nil {
		return s.list(ctx)
	}
	return mailbox.Page{Messages: []mailbox.Message{{UID: uint32(call), Subject: "Synthetic live message"}}, Total: int(call), Notice: s.notice}, s.failure
}

func startupTestPath(t *testing.T) string {
	t.Helper()
	// A short path avoids the Unix sockaddr limit in long Go test names.
	dir, err := os.MkdirTemp("", "poste-ipc-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	path, err := privateStartupPath(dir, false)
	if err != nil {
		t.Fatal(err)
	}
	return path
}

func startupTestBroker(t *testing.T) (*startupBroker, string) {
	t.Helper()
	path := startupTestPath(t)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	broker, err := startStartupBrokerAt(ctx, path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(broker.close)
	return broker, path
}

func TestStartupBrokerFetchesEachInitialPageLive(t *testing.T) {
	broker, path := startupTestBroker(t)
	provider := &startupTestService{}
	folders := startupTestFolders()
	unregister := broker.register(context.Background(), "synthetic@example.invalid", folders, "INBOX", provider)
	folders[0].Path = "changed after registration"
	defer unregister()
	for want := uint32(1); want <= 2; want++ {
		snapshot, err := loadStartupAt(context.Background(), path, "SYNTHETIC@example.invalid")
		if err != nil {
			t.Fatal(err)
		}
		if snapshot.Inbox != "INBOX" || len(snapshot.Folders) != 1 || len(snapshot.Page.Messages) != 1 || snapshot.Page.Messages[0].UID != want {
			t.Fatal("broker reused a page instead of fetching a fresh provider page")
		}
	}
	if provider.calls.Load() != 2 || provider.folderCalls.Load() != 0 {
		t.Fatal("broker did not request exactly one page and zero folder listings per startup")
	}
}

func TestStartupBrokerRefusesOfflineAndFallbackPages(t *testing.T) {
	for _, tc := range []struct {
		name   string
		notice string
		err    error
	}{
		{name: "offline", err: mailbox.ErrOffline},
		{name: "cached", notice: "Cached page · provider unavailable"},
		{name: "queued", notice: "local queued changes"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			broker, path := startupTestBroker(t)
			provider := &startupTestService{notice: tc.notice, failure: tc.err}
			defer broker.register(context.Background(), "synthetic", startupTestFolders(), "INBOX", provider)()
			if _, err := loadStartupAt(context.Background(), path, "synthetic"); err == nil {
				t.Fatal("non-live page accepted as a live connection")
			}
		})
	}
}

func TestStartupBrokerAccountLifecycle(t *testing.T) {
	broker, path := startupTestBroker(t)
	provider := &startupTestService{}
	checkMissing := func(account string) {
		t.Helper()
		if _, err := loadStartupAt(context.Background(), path, account); !errors.Is(err, errStartupUnavailable) {
			t.Fatalf("unregistered account: %v", err)
		}
	}
	checkMissing("synthetic")
	ctx, cancel := context.WithCancel(context.Background())
	old := broker.register(ctx, "synthetic", startupTestFolders(), "INBOX", provider)
	cancel()
	checkMissing("synthetic")
	fresh := broker.register(context.Background(), "synthetic", startupTestFolders(), "INBOX", provider)
	defer fresh()
	old() // Finishing an old session must not remove its replacement.
	if _, err := loadStartupAt(context.Background(), path, "synthetic"); err != nil {
		t.Fatal(err)
	}
	checkMissing("another-account")
	fresh()
	checkMissing("synthetic")
	if provider.calls.Load() != 1 {
		t.Fatal("removed or unknown account reached a provider")
	}
}

func TestStartupBrokerCancellationStopsProvider(t *testing.T) {
	for _, accountCancellation := range []bool{false, true} {
		t.Run(map[bool]string{false: "client", true: "account"}[accountCancellation], func(t *testing.T) {
			broker, path := startupTestBroker(t)
			started, stopped := make(chan struct{}), make(chan struct{})
			provider := &startupTestService{list: func(ctx context.Context) (mailbox.Page, error) {
				close(started)
				<-ctx.Done()
				close(stopped)
				return mailbox.Page{}, ctx.Err()
			}}
			accountCtx, cancelAccount := context.WithCancel(context.Background())
			defer cancelAccount()
			defer broker.register(accountCtx, "synthetic", startupTestFolders(), "INBOX", provider)()
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			result := make(chan error, 1)
			go func() { _, err := loadStartupAt(ctx, path, "synthetic"); result <- err }()
			select {
			case <-started:
			case <-time.After(3 * time.Second):
				t.Fatal("provider did not start")
			}
			if accountCancellation {
				cancelAccount()
			} else {
				cancel()
			}
			select {
			case err := <-result:
				if err == nil {
					t.Fatal("canceled startup returned a page")
				}
			case <-time.After(3 * time.Second):
				t.Fatal("startup ignored cancellation")
			}
			select {
			case <-stopped:
			case <-time.After(3 * time.Second):
				t.Fatal("provider ignored cancellation")
			}
		})
	}
}

func TestStartupBrokerPermissionsAndDuplicate(t *testing.T) {
	broker, path := startupTestBroker(t)
	for name, mode := range map[string]os.FileMode{filepath.Dir(path): 0700, path: 0600, filepath.Join(filepath.Dir(path), "broker.lock"): 0600} {
		info, err := os.Lstat(name)
		if err != nil || info.Mode().Perm() != mode || !startupOwned(info) {
			t.Fatal("broker path was not private and user-owned")
		}
	}
	if second, err := startStartupBrokerAt(context.Background(), path); !errors.Is(err, errStartupRunning) {
		if second != nil {
			second.close()
		}
		t.Fatalf("duplicate broker: %v", err)
	}
	provider := &startupTestService{}
	defer broker.register(context.Background(), "synthetic", startupTestFolders(), "INBOX", provider)()
	if _, err := loadStartupAt(context.Background(), path, "synthetic"); err != nil {
		t.Fatal("duplicate startup displaced the original broker")
	}
	broker.close()
	if _, err := os.Lstat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("shutdown left its socket behind")
	}
	replacement, err := startStartupBrokerAt(context.Background(), path)
	if err != nil {
		t.Fatal("shutdown retained broker lock")
	}
	replacement.close()
}

func TestStartupBrokerReclaimsOnlyStaleSockets(t *testing.T) {
	path := startupTestPath(t)
	stale, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	stale.SetUnlinkOnClose(false)
	_ = stale.Close()
	broker, err := startStartupBrokerAt(context.Background(), path)
	if err != nil {
		t.Fatal(err)
	}
	broker.close()
	if err := os.WriteFile(path, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	if other, err := startStartupBrokerAt(context.Background(), path); err == nil {
		other.close()
		t.Fatal("broker replaced a non-socket file")
	}
	body, err := os.ReadFile(path)
	if err != nil || string(body) != "keep" {
		t.Fatal("non-socket file was changed")
	}
}

func TestStartupBrokerRejectsUnsafePathsAndPeers(t *testing.T) {
	path := startupTestPath(t)
	if err := os.Chmod(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	if _, err := privateStartupPath(filepath.Dir(path), false); err == nil {
		t.Fatal("public directory accepted")
	}
	link := filepath.Join(t.TempDir(), "link")
	if err := os.Symlink(filepath.Dir(path), link); err != nil {
		t.Fatal(err)
	}
	if _, err := privateStartupPath(link, false); err == nil {
		t.Fatal("symlink directory accepted")
	}
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()
	if startupPeerAllowed(client) {
		t.Fatal("connection without Unix peer credentials accepted")
	}
}

func TestStartupProtocolBoundsAndValidation(t *testing.T) {
	var frame bytes.Buffer
	var header [4]byte
	binary.BigEndian.PutUint32(header[:], startupRequestLimit+1)
	frame.Write(header[:])
	var request startupRequest
	if err := readStartupFrame(&frame, &request, startupRequestLimit); err == nil {
		t.Fatal("oversized request accepted")
	}
	if err := writeStartupFrame(&frame, string(make([]byte, startupRequestLimit)), startupRequestLimit); err == nil {
		t.Fatal("oversized response accepted")
	}
	if validStartupPage(StartupPage{Inbox: "INBOX", Folders: []mailbox.Folder{{Path: "elsewhere", Role: mailbox.FolderInbox}}}) {
		t.Fatal("page without matching Inbox accepted")
	}
	broker, path := startupTestBroker(t)
	provider := &startupTestService{}
	defer broker.register(context.Background(), "synthetic", startupTestFolders(), "INBOX", provider)()
	conn, err := net.Dial("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(time.Second))
	if err := writeStartupFrame(conn, startupRequest{Version: 2, Account: "synthetic"}, startupRequestLimit); err != nil {
		t.Fatal(err)
	}
	var response startupResponse
	if err := readStartupFrame(conn, &response, startupResponseLimit); err == nil || provider.calls.Load() != 0 {
		t.Fatal("unsupported protocol reached a provider")
	}
}

func TestStartupBrokerUnavailableFallsBackImmediately(t *testing.T) {
	path := startupTestPath(t)
	if _, err := loadStartupAt(context.Background(), path, "synthetic"); err == nil {
		t.Fatal("missing daemon returned a page")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := loadStartupAt(ctx, path, "synthetic"); err == nil {
		t.Fatal("canceled request returned a page")
	}
}

func TestStartupBrokerClientDeadlineBoundsSilentSocket(t *testing.T) {
	path := startupTestPath(t)
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	accepted := make(chan net.Conn, 1)
	go func() {
		conn, err := listener.Accept()
		if err == nil {
			accepted <- conn
		}
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	done := make(chan error, 1)
	go func() { _, err := loadStartupAt(ctx, path, "synthetic"); done <- err }()
	select {
	case conn := <-accepted:
		defer conn.Close()
	case <-time.After(3 * time.Second):
		t.Fatal("client never connected")
	}
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("silent broker returned a page")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("silent socket ignored the client deadline")
	}
}

func TestStartupBrokerRejectsRegistrationWithoutMatchingInbox(t *testing.T) {
	broker, path := startupTestBroker(t)
	provider := &startupTestService{}
	for _, folders := range [][]mailbox.Folder{
		nil,
		{{Path: "other", Role: mailbox.FolderInbox}},
		{{Path: "INBOX", Role: mailbox.FolderSent}},
	} {
		unregister := broker.register(context.Background(), "synthetic", folders, "INBOX", provider)
		if _, err := loadStartupAt(context.Background(), path, "synthetic"); err == nil {
			t.Fatal("invalid folder registration served a page")
		}
		unregister()
	}
	if provider.calls.Load() != 0 || provider.folderCalls.Load() != 0 {
		t.Fatal("invalid registration reached the provider")
	}
}
