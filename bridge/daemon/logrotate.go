package daemon

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"time"
)

// RotatingWriter is a thread-safe io.Writer that appends to a log file
// and rotates it when the file exceeds maxSize. Up to maxBackups rotated
// copies are kept (cc-connect.log.1 .. cc-connect.log.N); the oldest is
// discarded on each rotation. The maximum disk usage is therefore
// (1 + maxBackups) × maxSize.
//
// maxBackups must be >= 1; passing a smaller value silently falls back
// to DefaultLogMaxBackups in NewRotatingWriter. A value of 1 reproduces
// the legacy "one backup" behaviour from before #1222.
type RotatingWriter struct {
	mu         sync.Mutex
	file       *os.File
	path       string
	maxSize    int64
	maxBackups int
	curSize    int64
	boundFDs   []int
}

// NewRotatingWriter opens (or creates) path for append and returns a
// writer that rotates the file when it grows past maxSize bytes. The
// number of retained backup copies is maxBackups; if maxBackups < 1 the
// caller almost certainly passed an unparsed env var and we fall back
// to DefaultLogMaxBackups so the daemon never silently disables the
// post-mortem trail.
func NewRotatingWriter(path string, maxSize int64, maxBackups int) (*RotatingWriter, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0644)
	if err != nil {
		return nil, err
	}
	info, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, err
	}
	if maxBackups < 1 {
		maxBackups = DefaultLogMaxBackups
	}
	return &RotatingWriter{
		file:       f,
		path:       path,
		maxSize:    maxSize,
		maxBackups: maxBackups,
		curSize:    info.Size(),
	}, nil
}

// MaxBackups returns the configured number of retained backup copies.
// Exposed so callers (and tests) can confirm the resolved value.
func (w *RotatingWriter) MaxBackups() int {
	return w.maxBackups
}

// BindFD binds a process file descriptor (such as os.Stdout.Fd()) to this writer
// so each rotation duplicates the freshly reopened active file onto fd. Direct
// writes to fd then follow the rotated file instead of appending to the renamed
// backup forever.
func (w *RotatingWriter) BindFD(fd int) {
	if fd < 0 {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	if !slices.Contains(w.boundFDs, fd) {
		w.boundFDs = append(w.boundFDs, fd)
	}
	if w.file != nil {
		_ = dup2FD(int(w.file.Fd()), fd)
	}
}

// RotateIfOversize rotates immediately if the active log file is already larger
// than maxSize (for example when a daemon restarts on an existing large log).
func (w *RotatingWriter) RotateIfOversize() {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.file == nil || w.maxSize <= 0 {
		return
	}
	if info, err := w.file.Stat(); err == nil && info.Size() > w.curSize {
		w.curSize = info.Size()
	}
	if w.curSize > w.maxSize {
		w.rotateLocked()
	}
}

func (w *RotatingWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()

	if w.file == nil {
		return 0, os.ErrClosed
	}

	n, err := w.file.Write(p)
	w.curSize += int64(n)

	if w.curSize > w.maxSize {
		w.rotateLocked()
	}
	return n, err
}

// Rotate forces a rotation regardless of the current size. Useful for
// tests and for SIGHUP-style "start a new log file" hooks. Errors are
// logged via slog but never returned, because Write cannot surface
// rotation errors to its caller and the alternative (dropping log
// data) is worse than a missed rotation.
func (w *RotatingWriter) Rotate() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.file == nil {
		return os.ErrClosed
	}
	w.rotateLocked()
	if w.file == nil {
		return fmt.Errorf("logrotate: reopen after rotation failed for %s", w.path)
	}
	return nil
}

// backupPath returns the rotated-file name for the i-th backup.
// .1 is the most recent, .N is the oldest.
func (w *RotatingWriter) backupPath(i int) string {
	return fmt.Sprintf("%s.%d", w.path, i)
}

// rotateLocked performs the chain rotation: delete the oldest (.N),
// shift .(N-1) -> .N, ... .1 -> .2, rename active -> .1, reopen.
//
// Caller must hold w.mu.
func (w *RotatingWriter) rotateLocked() {
	w.file.Close()
	f, err := RotateFileNow(w.path, w.maxBackups)
	if err != nil {
		w.file = nil
		w.curSize = 0
		return
	}
	w.file = f
	w.curSize = 0
	for _, fd := range w.boundFDs {
		if err := dup2FD(int(f.Fd()), fd); err != nil {
			slog.Warn("logrotate: dup2 bound fd failed", "fd", fd, "error", err)
		}
	}
}

// RotateFileNow shifts backups (.N-1 -> .N ... active -> .1) and opens a fresh
// active log file at path. maxBackups < 1 falls back to DefaultLogMaxBackups.
func RotateFileNow(path string, maxBackups int) (*os.File, error) {
	if maxBackups < 1 {
		maxBackups = DefaultLogMaxBackups
	}
	backupPath := func(i int) string { return fmt.Sprintf("%s.%d", path, i) }

	oldest := backupPath(maxBackups)
	if err := os.Remove(oldest); err != nil && !os.IsNotExist(err) {
		slog.Warn("logrotate: remove oldest failed", "error", err, "path", oldest)
	}
	for i := maxBackups - 1; i >= 1; i-- {
		src := backupPath(i)
		dst := backupPath(i + 1)
		if err := os.Rename(src, dst); err != nil {
			if os.IsNotExist(err) {
				continue
			}
			slog.Warn("logrotate: shift failed", "error", err, "src", src, "dst", dst)
		}
	}
	backup := backupPath(1)
	if err := os.Rename(path, backup); err != nil && !os.IsNotExist(err) {
		slog.Warn("logrotate: rename failed", "error", err, "path", path, "backup", backup)
	}
	return os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0644)
}

// WatchFileRotation periodically checks path (such as a LaunchAgent-redirected
// stderr log file) and rotates it whenever its size exceeds maxSize, rebinding
// targetFD (if >= 0) to the fresh active file via dup2. Returns a stop function.
func WatchFileRotation(ctx context.Context, path string, targetFD int, maxSize int64, maxBackups int, interval time.Duration) func() {
	if path == "" || maxSize <= 0 {
		return func() {}
	}
	if maxBackups < 1 {
		maxBackups = DefaultLogMaxBackups
	}
	if interval <= 0 {
		interval = 30 * time.Second
	}
	checkOnce := func() {
		info, err := os.Stat(path)
		if err != nil || info.Size() <= maxSize {
			return
		}
		f, err := RotateFileNow(path, maxBackups)
		if err != nil {
			slog.Warn("logrotate: reopen watched log failed", "path", path, "error", err)
			return
		}
		if targetFD >= 0 {
			if err := dup2FD(int(f.Fd()), targetFD); err != nil {
				slog.Warn("logrotate: dup2 watched fd failed", "fd", targetFD, "path", path, "error", err)
			}
		}
		_ = f.Close()
	}
	checkOnce()

	watchCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		t := time.NewTicker(interval)
		defer t.Stop()
		for {
			select {
			case <-watchCtx.Done():
				return
			case <-t.C:
				checkOnce()
			}
		}
	}()
	var once sync.Once
	return func() {
		once.Do(func() {
			cancel()
			<-done
		})
	}
}

func (w *RotatingWriter) Close() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.file != nil {
		return w.file.Close()
	}
	return nil
}
