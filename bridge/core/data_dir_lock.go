package core

import (
	"fmt"
	"os"
	"path/filepath"
)

// DataDirLock owns the shared runtime state, independently of the config filename.
// The lock file stays in place so every contender locks the same inode.
type DataDirLock struct {
	file *os.File
}

// AcquireDataDirLock must precede shared-state initialization. Opening the lock
// inside the directory also makes relative paths and symlink aliases contend.
func AcquireDataDirLock(dataDir string) (*DataDirLock, error) {
	if err := os.MkdirAll(dataDir, 0o755); err != nil {
		return nil, fmt.Errorf("create data directory: %w", err)
	}
	path := filepath.Join(dataDir, ".instance.lock")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open data directory lock: %w", err)
	}
	if !tryLockFile(f) {
		f.Close()
		return nil, fmt.Errorf("data directory is already in use: %s", dataDir)
	}
	lock := &DataDirLock{file: f}
	// Older binaries hold only a config lock. Refuse their live management
	// sockets too, before migrating or rewriting any shared runtime state.
	for _, name := range []string{"api.sock", "identity.sock", "member.sock"} {
		if err := checkUnixSocketOwner(filepath.Join(dataDir, "run", name)); err != nil {
			lock.Release()
			return nil, err
		}
	}
	return lock, nil
}

func (l *DataDirLock) Release() {
	if l == nil || l.file == nil {
		return
	}
	unlockFile(l.file)
	l.file.Close()
	l.file = nil
}
