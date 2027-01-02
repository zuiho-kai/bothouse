package main

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/chenhg5/cc-connect/daemon"
)

type logCloserGroup struct {
	closers []func() error
}

func (g *logCloserGroup) Close() error {
	var firstErr error
	for _, fn := range g.closers {
		if err := fn(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

func sameLogFile(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	if filepath.Clean(a) == filepath.Clean(b) {
		return true
	}
	ia, errA := os.Stat(a)
	ib, errB := os.Stat(b)
	return errA == nil && errB == nil && os.SameFile(ia, ib)
}

// setupDaemonLogRotation enables size-based log rotation with retained backup caps
// for both the primary log (CC_LOG_FILE or a redirected regular-file stdout) and
// the error log (CC_ERR_LOG_FILE or a redirected regular-file stderr).
func setupDaemonLogRotation(args []string) (io.Writer, io.Closer) {
	maxSize, maxSizeSrc := resolveLogMaxSize(preScanLogMaxSizeFlag(args))
	maxBackups, maxBackupsSrc := resolveLogMaxBackups(preScanLogMaxBackupsFlag(args))

	explicitMain := strings.TrimSpace(os.Getenv("CC_LOG_FILE"))
	stdoutPath := daemon.RegularFilePathOfFD(os.Stdout)
	mainPath := explicitMain
	bindStdout := false
	if mainPath == "" && stdoutPath != "" {
		mainPath = stdoutPath
		bindStdout = true
	} else if mainPath != "" && sameLogFile(mainPath, stdoutPath) {
		bindStdout = true
	}

	explicitErr := strings.TrimSpace(os.Getenv("CC_ERR_LOG_FILE"))
	stderrPath := daemon.RegularFilePathOfFD(os.Stderr)
	errPath := explicitErr
	if errPath == "" {
		errPath = stderrPath
	}

	var logWriter io.Writer
	var mainRotator *daemon.RotatingWriter
	group := &logCloserGroup{}

	if mainPath != "" {
		w, err := daemon.NewRotatingWriter(mainPath, maxSize, maxBackups)
		if err != nil {
			if explicitMain != "" {
				fmt.Fprintf(os.Stderr, "failed to open log file %s: %v\n", mainPath, err)
				os.Exit(1)
			}
			fmt.Fprintf(os.Stderr, "warning: could not attach log rotation to %s: %v\n", mainPath, err)
		} else {
			if bindStdout {
				w.BindFD(int(os.Stdout.Fd()))
			}
			w.RotateIfOversize()
			if explicitMain != "" {
				fmt.Fprintf(os.Stderr, "log: redirecting to %s with max_size=%d bytes (source: %s), max_backups=%d (source: %s)\n", mainPath, maxSize, maxSizeSrc, maxBackups, maxBackupsSrc)
			}
			logWriter = w
			mainRotator = w
			group.closers = append(group.closers, w.Close)
			slog.SetDefault(slog.New(slog.NewTextHandler(w, &slog.HandlerOptions{Level: slog.LevelInfo})))
		}
	}

	if errPath != "" {
		if mainRotator != nil && sameLogFile(mainPath, errPath) {
			if sameLogFile(errPath, stderrPath) {
				mainRotator.BindFD(int(os.Stderr.Fd()))
			}
		} else {
			targetFD := -1
			if sameLogFile(errPath, stderrPath) {
				targetFD = int(os.Stderr.Fd())
			}
			stop := daemon.WatchFileRotation(context.Background(), errPath, targetFD, maxSize, maxBackups, 30*time.Second)
			group.closers = append(group.closers, func() error {
				stop()
				return nil
			})
		}
	}

	if len(group.closers) == 0 {
		return logWriter, nil
	}
	return logWriter, group
}
