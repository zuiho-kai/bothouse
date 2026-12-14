package main

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/config"
	"github.com/chenhg5/cc-connect/core"
)

// #3218: a first apply adds members only, but the wizard answered its restart the old way — stop the
// management API, then start the roles in this process. The channel page polls that API while the first
// message is being typed, so it got connection refused. The wizard's server now goes with the roles.
func TestSetupRestartHandsOverManagementAPI(t *testing.T) {
	t.Setenv("CC_LOG_FILE", filepath.Join(t.TempDir(), "test.log"))
	oldKeep := continueInProcessFn
	continueInProcessFn = func(string, os.FileInfo) bool { return true }
	oldPage := startChannelPageFn
	startChannelPageFn = func(string) (core.ChannelPage, error) { return core.ChannelPage{}, errChannelPageNotChosen }
	oldBrowser := openBrowserFn
	openBrowserFn = func(string) error { return nil }
	t.Cleanup(func() {
		continueInProcessFn = oldKeep
		startChannelPageFn = oldPage
		openBrowserFn = oldBrowser
	})

	dir := t.TempDir()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	listener.Close()
	cfg := &config.Config{DataDir: dir, Projects: []config.ProjectConfig{{Name: "main"}}}
	cfg.Management.Port = port
	cfg.Management.Host = "127.0.0.1"
	cfg.Management.Token = "test-3218"
	cfg.Gate.Port = core.PickFreePort(0)
	released := make(chan struct{}, 1)
	result := make(chan bool, 1)
	go func() {
		result <- runSetupOnly(cfg, filepath.Join(dir, "config.toml"), func() { released <- struct{}{} })
	}()

	client := &http.Client{Timeout: 500 * time.Millisecond}
	status := fmt.Sprintf("http://127.0.0.1:%d/api/v1/status", port)
	waitFor(t, 8*time.Second, func() bool {
		res, err := client.Get(status + "?token=" + cfg.Management.Token)
		if err != nil {
			return false
		}
		defer res.Body.Close()
		return res.StatusCode == http.StatusOK
	}, "the setup wizard's management API did not come up")

	// The channel page's POST /restart, same body the DSH plugin sends.
	req, err := http.NewRequest(http.MethodPost, fmt.Sprintf("http://127.0.0.1:%d/api/v1/restart?token=%s", port, cfg.Management.Token), nil)
	if err != nil {
		t.Fatal(err)
	}
	res, err := client.Do(req)
	if err != nil {
		t.Fatalf("restart: %v", err)
	}
	res.Body.Close()

	var kept bool
	select {
	case kept = <-result:
	case <-time.After(8 * time.Second):
		t.Fatal("the wizard did not start the roles in place")
	}
	if !kept {
		t.Fatal("the wizard restarted instead of keeping the roles in this process")
	}
	select {
	case <-released:
		t.Fatal("the instance lock was released although the roles run in this process")
	default:
	}

	handed := core.TakeSetupManagementServer()
	if handed == nil {
		t.Fatal("the management server was not handed over: it was stopped while the roles started")
	}
	t.Cleanup(handed.Stop)
	// Adopted rather than listened again: the same listener answers, the page never sees a refusal.
	var live map[string]any
	res, err = client.Get(status + "?token=" + cfg.Management.Token)
	if err != nil {
		t.Fatalf("management API gone after the handover: %v", err)
	}
	defer res.Body.Close()
	if err := json.NewDecoder(res.Body).Decode(&live); err != nil || live["ok"] != true {
		t.Fatalf("management API answered %d %v %v", res.StatusCode, live, err)
	}
}

// #3218: the wizard is the only source of the handover; a plain start takes nothing from it.
func TestSetupManagementHandoverIsTakenOnce(t *testing.T) {
	srv := core.NewManagementServer(0, "t", nil)
	srv.SetHost("127.0.0.1")
	srv.Start()
	t.Cleanup(srv.Stop)
	core.HandOverSetupManagementServer(srv)
	if got := core.TakeSetupManagementServer(); got != srv {
		t.Fatalf("handed-over server = %p, want %p", got, srv)
	}
	if got := core.TakeSetupManagementServer(); got != nil {
		t.Fatalf("second take = %p, want nil (one process adopts it once)", got)
	}
}

func waitFor(t *testing.T, limit time.Duration, cond func() bool, why string) {
	t.Helper()
	for deadline := time.Now().Add(limit); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if cond() {
			return
		}
	}
	t.Fatal(why)
}
