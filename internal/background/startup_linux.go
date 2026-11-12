//go:build linux

package background

import (
	"context"
	"errors"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"syscall"
)

// The user runtime directory is shared with the daemon even when systemd gives
// it a private /tmp. No environment-dependent path or account name is exposed.
func startupSocketPath(create bool) (string, error) {
	runtime := filepath.Join("/run/user", strconv.Itoa(os.Geteuid()))
	root, err := os.Lstat(runtime)
	if err != nil || !root.IsDir() || root.Mode().Perm() != 0700 || !startupOwned(root) {
		return "", errStartupUnavailable
	}
	return privateStartupPath(filepath.Join(runtime, "poste-startup"), create)
}

func privateStartupPath(dir string, create bool) (string, error) {
	if create {
		if err := os.Mkdir(dir, 0700); err != nil && !errors.Is(err, os.ErrExist) {
			return "", err
		}
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return "", err
	}
	if !info.IsDir() || info.Mode().Perm() != 0700 || !startupOwned(info) {
		return "", errStartupUnavailable
	}
	return filepath.Join(dir, "inbox.sock"), nil
}

func startupOwned(info os.FileInfo) bool {
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && stat.Uid == uint32(os.Geteuid())
}

func startStartupBroker(ctx context.Context) (*startupBroker, error) {
	path, err := startupSocketPath(true)
	if err != nil {
		return nil, err
	}
	return startStartupBrokerAt(ctx, path)
}

func startStartupBrokerAt(ctx context.Context, path string) (*startupBroker, error) {
	if _, err := privateStartupPath(filepath.Dir(path), false); err != nil {
		return nil, err
	}
	// The advisory lock survives a stale socket and is never unlinked. Holding
	// it across unlink/listen/close prevents duplicate daemons stealing a socket.
	fd, err := syscall.Open(filepath.Join(filepath.Dir(path), "broker.lock"), syscall.O_CREAT|syscall.O_RDWR|syscall.O_CLOEXEC|syscall.O_NOFOLLOW, 0600)
	if err != nil {
		return nil, err
	}
	lock := os.NewFile(uintptr(fd), "startup broker lock")
	info, err := lock.Stat()
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm() != 0600 || !startupOwned(info) {
		_ = lock.Close()
		return nil, errStartupUnavailable
	}
	if err := syscall.Flock(fd, syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		_ = lock.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) {
			return nil, errStartupRunning
		}
		return nil, err
	}
	unlock := func() {
		_ = syscall.Flock(fd, syscall.LOCK_UN)
		_ = lock.Close()
	}
	if info, err := os.Lstat(path); err == nil {
		if info.Mode()&os.ModeSocket == 0 || !startupOwned(info) {
			unlock()
			return nil, errStartupUnavailable
		}
		// A live listener from another implementation must not be displaced.
		conn, dialErr := net.DialTimeout("unix", path, startupTimeout)
		if dialErr == nil {
			_ = conn.Close()
			unlock()
			return nil, errStartupRunning
		}
		if !errors.Is(dialErr, syscall.ECONNREFUSED) && !errors.Is(dialErr, os.ErrNotExist) {
			unlock()
			return nil, dialErr
		}
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			unlock()
			return nil, err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		unlock()
		return nil, err
	}
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		unlock()
		return nil, err
	}
	if err := os.Chmod(path, 0600); err != nil {
		_ = listener.Close()
		unlock()
		return nil, err
	}
	ctx, cancel := context.WithCancel(ctx)
	broker := &startupBroker{accounts: make(map[string]*startupAccount), listener: listener, cleanup: func() {
		cancel()
		unlock()
	}}
	go broker.serve(ctx)
	go func() {
		<-ctx.Done()
		broker.close()
	}()
	return broker, nil
}

func startupPeerAllowed(conn net.Conn) bool {
	unix, ok := conn.(*net.UnixConn)
	if !ok {
		return false
	}
	raw, err := unix.SyscallConn()
	if err != nil {
		return false
	}
	var credential *syscall.Ucred
	var credentialErr error
	if err := raw.Control(func(fd uintptr) {
		credential, credentialErr = syscall.GetsockoptUcred(int(fd), syscall.SOL_SOCKET, syscall.SO_PEERCRED)
	}); err != nil || credentialErr != nil || credential == nil {
		return false
	}
	return credential.Uid == uint32(os.Geteuid())
}
