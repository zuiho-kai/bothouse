package core

import (
	"errors"
	"fmt"
	"net"
	"os"
	"sync"
	"syscall"
	"time"
)

// wsaeConnRefused is Winsock WSAECONNREFUSED (10061). Go's Windows syscall.ECONNREFUSED
// is a synthetic APPLICATION_ERROR constant, so net.DialTimeout returns WSAECONNREFUSED instead.
// Source: golang.org/x/sys/windows.WSAECONNREFUSED.
const wsaeConnRefused = syscall.Errno(10061)

func isSocketConnRefused(err error) bool {
	return errors.Is(err, syscall.ECONNREFUSED) || errors.Is(err, wsaeConnRefused)
}

// checkUnixSocketOwner accepts only absent sockets or refused connections as
// evidence of no listener. Permission errors and timeouts do not grant ownership.
func checkUnixSocketOwner(path string) error {
	info, err := os.Lstat(path)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	if info.Mode()&os.ModeSocket == 0 {
		return fmt.Errorf("management socket path is not a socket: %s", path)
	}
	conn, err := net.DialTimeout("unix", path, time.Second)
	if err == nil {
		conn.Close()
		return fmt.Errorf("management socket is already in use: %s", path)
	}
	if errors.Is(err, os.ErrNotExist) || isSocketConnRefused(err) {
		return nil
	}
	return fmt.Errorf("check management socket %s: %w", path, err)
}

// listenOwnedUnixSocket never unlinks a live endpoint. The data directory lock
// serializes current binaries; this check also respects older socket owners.
func listenOwnedUnixSocket(path string) (net.Listener, error) {
	if err := checkUnixSocketOwner(path); err != nil {
		return nil, err
	}
	info, err := os.Lstat(path)
	if err == nil {
		if info.Mode()&os.ModeSocket == 0 {
			return nil, fmt.Errorf("management socket path is not a socket: %s", path)
		}
		if err := os.Remove(path); err != nil {
			return nil, fmt.Errorf("remove stale socket: %w", err)
		}
	} else if !os.IsNotExist(err) {
		return nil, err
	}
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		return nil, err
	}
	info, err = os.Stat(path)
	if err != nil {
		ln.Close()
		return nil, err
	}
	ln.SetUnlinkOnClose(false)
	return &ownedUnixListener{UnixListener: ln, path: path, info: info}, nil
}

type ownedUnixListener struct {
	*net.UnixListener
	path string
	info os.FileInfo
	once sync.Once
}

func (l *ownedUnixListener) Close() error {
	err := l.UnixListener.Close()
	l.once.Do(func() {
		if current, statErr := os.Stat(l.path); statErr == nil && os.SameFile(l.info, current) {
			if removeErr := os.Remove(l.path); removeErr != nil && !os.IsNotExist(removeErr) {
				err = errors.Join(err, removeErr)
			}
		}
	})
	return err
}
