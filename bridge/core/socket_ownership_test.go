package core

import (
	"errors"
	"net"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

func TestSocketOwner(t *testing.T) {
	dir := t.TempDir()
	first, err := NewAPIServer(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Stop()
	before, err := os.Stat(first.socketPath)
	if err != nil {
		t.Fatal(err)
	}
	second, err := NewAPIServer(dir)
	if err == nil {
		second.Stop()
		t.Fatal("second API server replaced a live socket owner")
	}
	after, err := os.Stat(first.socketPath)
	if err != nil || !os.SameFile(before, after) {
		t.Fatalf("rejected server changed the original socket: %v", err)
	}
}

func TestAuxOwner(t *testing.T) {
	for _, name := range []string{"identity", "member"} {
		t.Run(name, func(t *testing.T) {
			if name == "member" && !memberSocketSupported {
				t.Skip("peer credentials unavailable")
			}
			dir := t.TempDir()
			if err := os.MkdirAll(filepath.Join(dir, "run"), 0o755); err != nil {
				t.Fatal(err)
			}
			path := filepath.Join(dir, "run", name+".sock")
			owner, err := net.Listen("unix", path)
			if err != nil {
				t.Fatal(err)
			}
			defer owner.Close()
			before, err := os.Stat(path)
			if err != nil {
				t.Fatal(err)
			}
			s := &APIServer{dataDir: dir}
			if name == "identity" {
				s.startIdentitySocket()
				defer s.stopIdentitySocket()
			} else {
				s.startMemberSocket()
				defer s.stopMemberSocket()
			}
			after, err := os.Stat(path)
			if err != nil || !os.SameFile(before, after) {
				t.Fatalf("%s replaced a live socket owner: %v", name, err)
			}
		})
	}
}

func TestSocketClose(t *testing.T) {
	path := filepath.Join(t.TempDir(), "api.sock")
	first, err := listenOwnedUnixSocket(path)
	if err != nil {
		t.Fatal(err)
	}
	defer first.Close()
	// Moving the old name models a legacy process replacing the path while
	// this process still holds the original listener.
	if err := os.Rename(path, path+".old"); err != nil {
		t.Fatal(err)
	}
	replacement, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer replacement.Close()
	first.Close()
	conn, err := net.Dial("unix", path)
	if err != nil {
		t.Fatalf("closing the old listener removed its replacement: %v", err)
	}
	conn.Close()
}

func TestStaleSocket(t *testing.T) {
	path := filepath.Join(t.TempDir(), "api.sock")
	stale, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	stale.SetUnlinkOnClose(false)
	stale.Close()
	current, err := listenOwnedUnixSocket(path)
	if err != nil {
		t.Fatal(err)
	}
	current.Close()
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatalf("owned socket remained after close: %v", err)
	}
	if err := os.WriteFile(path, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	if ln, err := listenOwnedUnixSocket(path); err == nil {
		ln.Close()
		t.Fatal("ordinary file replaced by socket")
	}
	if raw, err := os.ReadFile(path); err != nil || string(raw) != "keep" {
		t.Fatalf("ordinary file changed: %q, %v", raw, err)
	}
}

func TestUnixSocketConnRefused(t *testing.T) {
	refusedCases := []struct {
		name string
		err  error
		want bool
	}{
		{name: "unix_econnrefused", err: syscall.ECONNREFUSED, want: true},
		{name: "unix_wrapped_operror", err: &net.OpError{Op: "dial", Net: "unix", Err: os.NewSyscallError("connect", syscall.ECONNREFUSED)}, want: true},
		{name: "windows_wsaeconnrefused", err: wsaeConnRefused, want: true},
		{name: "windows_wrapped_operror", err: &net.OpError{Op: "dial", Net: "unix", Err: os.NewSyscallError("connectex", syscall.Errno(10061))}, want: true},
		{name: "permission_denied", err: os.ErrPermission, want: false},
		{name: "timed_out", err: &net.OpError{Op: "dial", Net: "unix", Err: syscall.ETIMEDOUT}, want: false},
		{name: "other_error", err: errors.New("unexpected dial error"), want: false},
	}
	for _, tc := range refusedCases {
		t.Run(tc.name, func(t *testing.T) {
			if got := isSocketConnRefused(tc.err); got != tc.want {
				t.Fatalf("isSocketConnRefused(%v) = %v, want %v", tc.err, got, tc.want)
			}
		})
	}
}
