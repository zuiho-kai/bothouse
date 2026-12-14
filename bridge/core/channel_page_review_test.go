package core

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"testing"
	"time"
)

// channelPageTestHome: an empty HOME with the channel data in it (no BOTHOUSE_DATA_DIR, no bridge data dir).
func channelPageTestHome(t *testing.T) (home, collab string) {
	t.Helper()
	home = t.TempDir()
	collab = filepath.Join(home, "collab")
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("BOTHOUSE_DATA_DIR", "")
	t.Setenv("CC_DATA_DIR", "")
	t.Setenv("CONEST_COLLAB_DATA", collab)
	SetBridgeDataDir("")
	t.Cleanup(func() { SetBridgeDataDir("") })
	if err := os.MkdirAll(collab, 0o700); err != nil {
		t.Fatal(err)
	}
	return home, collab
}

func writeChannelPageState(t *testing.T, collab string, p ChannelPage) {
	t.Helper()
	b, _ := json.Marshal(p)
	writeTestFile(t, filepath.Join(collab, channelPageState), string(b))
}

func closedPort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := l.Addr().(*net.TCPAddr).Port
	l.Close()
	return port
}

func TestChannelPageHealthUsesPrivateOwnerCredential(t *testing.T) {
	channelPageTestHome(t)
	page := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/collab/api/state" || r.Header.Get("X-Collab-Local") != "local-secret" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
		}
	}))
	t.Cleanup(page.Close)
	port := page.Listener.Addr().(*net.TCPAddr).Port
	if channelPageAnswers(port) {
		t.Fatal("health request without an owner credential was accepted")
	}
	writeDSHLocalOwner(t, page.URL, "local-secret", os.Getpid())
	if !channelPageAnswers(port) {
		t.Fatal("health request with the recorded owner credential was rejected")
	}
}

// #2190 审查 10: a page that never answered leaves no marker (KeepChannelPage would retry it for good).
func TestChannelPageMarkerOnlyAfterAnswer(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("fake node is a shell script")
	}
	home, collab := channelPageTestHome(t)
	// an installed plugin (same-version stamp), so the start reaches node with or without a bundle in this build
	dsh := filepath.Join(home, ".bothouse", "dsh")
	writeTestFile(t, filepath.Join(dsh, "install.sh"), "#!/bin/sh\n")
	writeTestFile(t, filepath.Join(dsh, "collab", "standalone.mjs"), "// installed\n")
	if err := writeDSHStamp(filepath.Join(dsh, dshVersionFile), dshStampFor(CurrentVersion, readBuildVCS())); err != nil {
		t.Fatal(err)
	}
	fake := filepath.Join(home, ".local", "bin", "node")
	writeTestFile(t, fake, "#!/bin/sh\nif [ \"$1\" = --version ]; then echo v22.9.0; exit 0; fi\nexit 1\n")
	if err := os.Chmod(fake, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", "/usr/bin:/bin")
	_, err := StartChannelPage(context.Background(), "")
	if err == nil {
		t.Fatal("a page whose node exits at once must not start")
	}
	if ChannelPageWanted() {
		t.Fatalf("marker written for a page that never answered (err %v)", err)
	}
	if _, err := os.Stat(filepath.Join(collab, channelPageMarker)); !os.IsNotExist(err) {
		t.Fatalf("marker file: %v", err)
	}
}

// #2190 审查 11: a live PID whose port never answers is started again, after the start wait, not before.
func TestChannelPageDownLivePIDNotAnswering(t *testing.T) {
	_, collab := channelPageTestHome(t)
	writeChannelPageState(t, collab, ChannelPage{PID: os.Getpid(), Port: closedPort(t)})
	var miss time.Time
	now := time.Now()
	if channelPageDown(&miss, now) {
		t.Fatal("first unanswered check: a starting page must not be started twice")
	}
	if channelPageDown(&miss, now.Add(channelPageStartWait-time.Second)) {
		t.Fatal("still inside the start wait: must not restart")
	}
	if !channelPageDown(&miss, now.Add(channelPageStartWait)) {
		t.Fatal("live PID that never answered must count as down after the start wait")
	}
}

func TestChannelPageDownDeadOrAnswering(t *testing.T) {
	_, collab := channelPageTestHome(t)
	var miss time.Time
	if !channelPageDown(&miss, time.Now()) {
		t.Fatal("no state file: down")
	}
	writeChannelPageState(t, collab, ChannelPage{PID: 1 << 30, Port: closedPort(t)})
	if !channelPageDown(&miss, time.Now()) {
		t.Fatal("dead PID: down")
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/collab/api/state" {
			w.WriteHeader(http.StatusOK)
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()
	port, _ := strconv.Atoi(srv.URL[len("http://127.0.0.1:"):])
	writeChannelPageState(t, collab, ChannelPage{PID: os.Getpid(), Port: port})
	miss = time.Now().Add(-time.Hour)
	if channelPageDown(&miss, time.Now()) {
		t.Fatal("answering page: not down")
	}
	if !miss.IsZero() {
		t.Fatal("an answer clears the unanswered time")
	}
}

// #2190 审查 10: DSH set up after the page wins; the marker goes, nothing is started.
func TestKeepChannelPageYieldsToDSH(t *testing.T) {
	_, collab := channelPageTestHome(t)
	writeTestFile(t, filepath.Join(collab, channelPageMarker), "x\n")
	writeTestFile(t, filepath.Join(collab, "wizard-members.json"), "[]\n")
	var miss time.Time
	if err := keepChannelPageOnce(context.Background(), "", &miss); err != nil {
		t.Fatal(err)
	}
	if ChannelPageWanted() {
		t.Fatal("marker kept although DSH serves the channels")
	}
}

func TestChannelPageOwnOwnerRecordDoesNotYield(t *testing.T) {
	_, collab := channelPageTestHome(t)
	owner := func(pid int) {
		writeTestFile(t, filepath.Join(collab, "collab.owner.json"),
			fmt.Sprintf(`{"pid":%d,"local":{"origin":"http://127.0.0.1:%d","token":"t"}}`, pid, closedPort(t)))
	}
	writeChannelPageState(t, collab, ChannelPage{PID: os.Getpid(), Port: closedPort(t)})
	owner(os.Getpid())
	if ChannelPageYieldsToDSH() {
		t.Fatal("the standalone page's own owner record must not make it yield")
	}
	owner(os.Getppid())
	if !ChannelPageYieldsToDSH() {
		t.Fatal("another live process holding the channel data is DSH: yield")
	}
}

func TestNextChannelPageWait(t *testing.T) {
	want := []time.Duration{10 * time.Second, 20 * time.Second, 40 * time.Second, 60 * time.Second, 60 * time.Second}
	wait, failing := channelPageKeepEvery, false
	for i, w := range want {
		wait = nextChannelPageWait(wait, failing)
		failing = true
		if wait != w {
			t.Fatalf("try %d: %v, want %v", i, wait, w)
		}
	}
	if got := nextChannelPageWait(channelPageKeepMax, false); got != 2*channelPageKeepEvery {
		t.Fatalf("after a success the backoff starts over: %v", got)
	}
}

// #2190 审查 13: the channel data follows the bridge's data_dir from its config, not only the environment.
func TestCollabDataDirFollowsBridgeDataDir(t *testing.T) {
	home, _ := channelPageTestHome(t)
	t.Setenv("CONEST_COLLAB_DATA", "")
	if got, want := collabDataDir(), filepath.Join(home, ".conest-collab"); got != want {
		t.Fatalf("default: %s, want %s", got, want)
	}
	custom := filepath.Join(home, "custom-data")
	SetBridgeDataDir(custom)
	if got, want := collabDataDir(), filepath.Join(custom, "conest-collab"); got != want {
		t.Fatalf("config data_dir: %s, want %s", got, want)
	}
	SetBridgeDataDir(filepath.Join(home, ".bothouse"))
	if got, want := collabDataDir(), filepath.Join(home, ".conest-collab"); got != want {
		t.Fatalf("data_dir = the default: %s, want %s", got, want)
	}
}

// #2190 审查 13: an installed plugin is not unpacked over at every start (same-version stamp: kept as is).
func TestChannelPageHostKeepsInstalledPlugin(t *testing.T) {
	home, _ := channelPageTestHome(t)
	dir := filepath.Join(home, ".bothouse", "dsh")
	writeTestFile(t, filepath.Join(dir, "install.sh"), "#!/bin/sh\n")
	host := filepath.Join(dir, "collab", "standalone.mjs")
	writeTestFile(t, host, "// installed\n")
	// a newer installed plugin (a dirty test build never counts as "same", #274): kept, not unpacked over
	if err := writeDSHStamp(filepath.Join(dir, dshVersionFile), dshStampFor("v99.0.0", readBuildVCS())); err != nil {
		t.Fatal(err)
	}
	got, err := channelPageHost()
	if err != nil || got != host {
		t.Fatalf("host %q err %v, want %q", got, err, host)
	}
	if b, _ := os.ReadFile(host); string(b) != "// installed\n" {
		t.Fatalf("the installed plugin was unpacked over: %q", b)
	}
	if err := os.Remove(host); err != nil {
		t.Fatal(err)
	}
	if _, err := channelPageHost(); err == nil {
		t.Fatal("an install without standalone.mjs must be an error, not unpacked over")
	}
}

func TestChannelPageHostUnpacksWhenNotInstalled(t *testing.T) {
	if !embeddedDSHReady() {
		t.Skip("no embedded DSH bundle in this build")
	}
	home, _ := channelPageTestHome(t)
	got, err := channelPageHost()
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(home, ".bothouse", "dsh", "collab", "standalone.mjs"); got != want {
		t.Fatalf("host %s, want %s", got, want)
	}
	if _, err := os.Stat(got); err != nil {
		t.Fatal(err)
	}
}

// windows-e2e run 46436925904: the page held the channel data, so the dsh web started beside it never
// imported the wizard's roles and openDSHWeb restarted it forever. DSH starting stops the page, but
// only a page that answers and is the recorded owner of the data.
func TestStopChannelPageForDSH(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("the stand-in page is sleep")
	}
	_, collab := channelPageTestHome(t)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/collab/api/state" {
			w.WriteHeader(http.StatusOK)
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()
	port, _ := strconv.Atoi(srv.URL[len("http://127.0.0.1:"):])
	page := exec.Command("sleep", "60")
	if err := page.Start(); err != nil {
		t.Fatal(err)
	}
	exited := make(chan struct{})
	go func() { _ = page.Wait(); close(exited) }()
	t.Cleanup(func() { _ = page.Process.Kill() })
	pid := page.Process.Pid
	writeChannelPageState(t, collab, ChannelPage{PID: pid, Port: port})
	writeTestFile(t, filepath.Join(collab, channelPageMarker), "x\n")
	owner := func(pid int) {
		writeTestFile(t, filepath.Join(collab, "collab.owner.json"), fmt.Sprintf(`{"pid":%d}`, pid))
	}

	owner(os.Getpid()) // someone else holds the data: the page is not the one in the way
	if err := StopChannelPageForDSH(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-exited:
		t.Fatal("a page that does not hold the channel data was stopped")
	case <-time.After(200 * time.Millisecond):
	}

	owner(pid) // a DSH nobody set up for chatting does not take the page's place (#2811)
	if err := StopChannelPageForDSH(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-exited:
		t.Fatal("the page was stopped for a DSH that does not serve the channels")
	case <-time.After(200 * time.Millisecond):
	}

	writeTestFile(t, filepath.Join(collab, "wizard-members.json"), "[]\n")
	if err := StopChannelPageForDSH(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-exited:
	case <-time.After(5 * time.Second):
		t.Fatal("the page holding the channel data was not stopped")
	}
	if ChannelPageWanted() {
		t.Fatal("marker kept: KeepChannelPage would start the page again beside DSH")
	}
}

// #2811: a machine that lost its page to a DSH without the channels gets it back; one whose DSH serves them does not.
func TestRestoreChannelPage(t *testing.T) {
	home, collab := channelPageTestHome(t)
	t.Setenv("DSH_HOME", filepath.Join(home, ".dsh"))
	restoreChannelPage()
	if ChannelPageWanted() {
		t.Fatal("a machine that never had the page got it")
	}
	writeTestFile(t, filepath.Join(collab, channelPagePort), "9830\n")
	manifest := filepath.Join(dshProfileDir(), "package.json")
	writeTestFile(t, manifest, `{"dependencies":{"bothouse-dsh":"1.0.0"}}`)
	restoreChannelPage()
	if ChannelPageWanted() {
		t.Fatal("the page came back over a DSH with the channels")
	}
	writeTestFile(t, manifest, `{"dependencies":{}}`)
	restoreChannelPage()
	if !ChannelPageWanted() {
		t.Fatal("the page did not come back")
	}
}

// #2811: with a dsh web up beside the page, the chat still goes to the page.
func TestChannelPageHoldsChannelsBesideDSHWeb(t *testing.T) {
	_, collab := channelPageTestHome(t)
	page := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { fmt.Fprint(w, "page "+r.URL.Path) }))
	defer page.Close()
	dsh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { http.NotFound(w, r) }))
	defer dsh.Close()
	port, _ := strconv.Atoi(page.URL[len("http://127.0.0.1:"):])
	writeChannelPageState(t, collab, ChannelPage{PID: os.Getpid(), Port: port})
	writeTestFile(t, filepath.Join(collab, "collab.owner.json"), fmt.Sprintf(`{"pid":%d}`, os.Getpid()))
	writeTestFile(t, dshWebStatePath(), fmt.Sprintf(`{"url":"%s/?token=t","pid":%d}`, dsh.URL, os.Getpid()))
	w := httptest.NewRecorder()
	(&ManagementServer{}).handleDSHProxy(w, httptest.NewRequest(http.MethodGet, "http://127.0.0.1/dsh/collab", nil))
	if w.Code != http.StatusOK || w.Body.String() != "page /collab" {
		t.Fatalf("%d %q", w.Code, w.Body.String())
	}
}
