//go:build windows

package antigravityhook

import (
	"os"
	"path/filepath"

	"golang.org/x/sys/windows"
)

const lockSupported = true

// lockDir takes an exclusive byte-range lock on <dir>/.lock (bridge and hook processes share it).
func lockDir(dir string) (func(), error) {
	f, err := os.OpenFile(filepath.Join(dir, inboxLock), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if err := windows.LockFileEx(windows.Handle(f.Fd()), windows.LOCKFILE_EXCLUSIVE_LOCK, 0, 1, 0, new(windows.Overlapped)); err != nil {
		f.Close()
		return nil, err
	}
	return func() {
		_ = windows.UnlockFileEx(windows.Handle(f.Fd()), 0, 1, 0, new(windows.Overlapped))
		f.Close()
	}, nil
}
