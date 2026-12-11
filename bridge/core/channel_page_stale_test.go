package core

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// The channel page is a detached node process that keeps the plugin modules it loaded: after the startup
// refresh replaced the plugin files it went on serving the old member/avatar code (uploads named after the
// member, the old dialog), so a fixed build changed nothing on the page. A page whose recorded stamp is not
// the installed one is stale and gets restarted.
func TestChannelPageStaleAfterPluginRefresh(t *testing.T) {
	home, _ := channelPageTestHome(t)
	dir := filepath.Join(home, ".bothouse", "dsh")
	stamp := `{"version":"dev","commit":"3d0df1462","built":"2026-12-10T08:54:48Z"}`
	writeTestFile(t, filepath.Join(dir, dshVersionFile), stamp+"\n")

	if channelPageStale(ChannelPage{PID: 1, Port: 9830, Plugin: stamp}) {
		t.Fatal("a page started on the installed plugin is current")
	}
	if !channelPageStale(ChannelPage{PID: 1, Port: 9830, Plugin: `{"version":"dev","commit":"a85d6bd9f"}`}) {
		t.Fatal("a page started on the plugin before the refresh must be restarted")
	}
}

// A page whose standalone.mjs records no stamp: stale only when the plugin was refreshed after it started,
// so restarting it (it writes standalone.json again) ends the restarts instead of looping every check.
func TestChannelPageWithoutStampStaleByTime(t *testing.T) {
	home, _ := channelPageTestHome(t)
	version := filepath.Join(home, ".bothouse", "dsh", dshVersionFile)
	state := channelPagePath(channelPageState)
	writeTestFile(t, state, `{"pid":1,"port":9830}`+"\n")
	writeTestFile(t, version, `{"version":"dev"}`+"\n")
	old, now := time.Now().Add(-time.Hour), time.Now()
	if err := os.Chtimes(state, old, old); err != nil {
		t.Fatal(err)
	}
	if err := os.Chtimes(version, now, now); err != nil {
		t.Fatal(err)
	}
	if !channelPageStale(ChannelPage{PID: 1, Port: 9830}) {
		t.Fatal("refreshed after the page started: restart it")
	}
	if err := os.Chtimes(state, now.Add(time.Minute), now.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if channelPageStale(ChannelPage{PID: 1, Port: 9830}) {
		t.Fatal("started after the refresh: current, no restart loop")
	}
}

// A checkout run without any stamp (no .version) is never restarted for it.
func TestChannelPageWithoutStampsIsNotStale(t *testing.T) {
	channelPageTestHome(t)
	writeTestFile(t, channelPagePath(channelPageState), `{"pid":1,"port":9830}`+"\n")
	if channelPageStale(ChannelPage{PID: 1, Port: 9830}) {
		t.Fatal("no stamp on either side: nothing to restart for")
	}
}
