package core

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// #3061: a tray 退出 leaves the marker beside the config; the next start removes it.
func TestUserQuitMarkerRoundTrip(t *testing.T) {
	dir := t.TempDir()
	cfg := filepath.Join(dir, "config.toml")
	if UserQuit(cfg) {
		t.Fatal("no quit yet")
	}
	MarkUserQuit(cfg)
	if _, err := os.Stat(filepath.Join(dir, UserQuitMarker)); err != nil {
		t.Fatalf("marker not beside the config: %v", err)
	}
	if !UserQuit(cfg) {
		t.Fatal("quit not seen")
	}
	ClearUserQuit(cfg)
	ClearUserQuit(cfg) // twice: no marker is fine
	if UserQuit(cfg) {
		t.Fatal("marker left after the next start")
	}
}

// #3061: the channel plugin reads the same file name (dsh/collab/bridge.mjs USER_QUIT_MARKER).
func TestUserQuitMarkerNameMatchesChannelPlugin(t *testing.T) {
	b, err := os.ReadFile(filepath.Join("..", "..", "dsh", "collab", "bridge.mjs"))
	if err != nil {
		t.Skipf("channel plugin source not here: %v", err)
	}
	if !strings.Contains(string(b), "USER_QUIT_MARKER = '"+UserQuitMarker+"'") {
		t.Fatalf("bridge.mjs USER_QUIT_MARKER is not %q", UserQuitMarker)
	}
}

// #3061: after a tray 退出 the keeper does not start the page it just stopped.
func TestKeepChannelPageOnceSkipsAfterUserQuit(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	collab := filepath.Join(home, "collab")
	t.Setenv("CONEST_COLLAB_DATA", collab)
	if err := os.MkdirAll(collab, 0o700); err != nil {
		t.Fatal(err)
	}
	markChannelPage() // this machine uses the page, and none runs: the keeper would start one
	cfg := filepath.Join(home, "config.toml")
	MarkUserQuit(cfg)
	var miss time.Time
	if err := keepChannelPageOnce(context.Background(), cfg, &miss); err != nil {
		t.Fatalf("keeper after a user quit: %v", err)
	}
	if _, err := os.Stat(channelPagePath(channelPageState)); err == nil {
		t.Fatal("a page was started after the user quit")
	}
}
