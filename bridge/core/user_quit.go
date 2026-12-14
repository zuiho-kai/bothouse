package core

import (
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"time"
)

// UserQuitMarker is the file a tray 退出 leaves next to the bridge config. The channel plugin's revive
// (dsh/collab/bridge.mjs, #1884 "后台挂了插件自己拉起来") reads it: a bridge the user quit is not started
// again. Before, the page that outlives the bridge saw it stop answering and ran `bothouse --headless`
// five seconds after the user quit (#3061). A crash, a restart or a keeper handover writes no marker, so
// those are still revived. The next bridge start removes it (ClearUserQuit).
const UserQuitMarker = "quit-by-user"

func userQuitPath(configPath string) string {
	if abs, err := filepath.Abs(configPath); err == nil {
		configPath = abs
	}
	return filepath.Join(filepath.Dir(configPath), UserQuitMarker)
}

// MarkUserQuit records that the user quit the bridge from the tray.
func MarkUserQuit(configPath string) {
	if configPath == "" {
		return
	}
	if err := os.WriteFile(userQuitPath(configPath), []byte(time.Now().Format(time.RFC3339)+"\n"), 0o600); err != nil {
		slog.Warn("user quit: marker not written", "error", err)
	}
}

// UserQuit reports whether the user quit the bridge from the tray and it has not started since.
func UserQuit(configPath string) bool {
	if configPath == "" {
		return false
	}
	_, err := os.Stat(userQuitPath(configPath))
	return err == nil
}

// ClearUserQuit: a bridge starts again, so revive may bring it back after a crash once more.
func ClearUserQuit(configPath string) {
	if configPath == "" {
		return
	}
	if err := os.Remove(userQuitPath(configPath)); err != nil && !errors.Is(err, os.ErrNotExist) {
		slog.Warn("user quit: marker not removed", "error", err)
	}
}

// StopChannelPageOnQuit stops the standalone channel page with a tray 退出: the user quit Bothouse, and the
// page (started by this bridge, kept running across restarts) stayed behind with its port open (#3061). The
// marker that says "this machine uses the page" is kept, so the next start brings the page up again. Like
// stopStaleChannelPage, only the recorded owner of the channel data is stopped: a recorded PID alone may be
// another process by now. A DSH that serves the channels itself is not the standalone page and is left alone.
func StopChannelPageOnQuit() {
	p, ok := channelPageHoldsChannels()
	if !ok {
		return
	}
	stopProcess(p.PID)
	for deadline := time.Now().Add(dshWebStopWait); processAlive(p.PID); time.Sleep(100 * time.Millisecond) {
		if time.Now().After(deadline) {
			slog.Warn("channel page: did not exit with the tray quit", "pid", p.PID)
			return
		}
	}
	slog.Info("channel page: stopped with the tray quit", "pid", p.PID)
}
