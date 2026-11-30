package core

// #2185 装好就能聊：a fresh install (no bots configured) opens the channel page in the browser instead of
// the setup wizard. The page is the DSH Channels plugin (dsh/collab) run by its own small host
// (dsh/collab/standalone.mjs) under node, without DSH. The plugin then does what it does inside DSH: it adds
// one member per local CLI (Claude Code / Codex / Gemini) and writes them as bothouse roles through
// `bothouse setup apply`, which restarts this bridge with the roles on the page.
//
//   bothouse (no bots) ─▶ StartChannelPage ─▶ node standalone.mjs ─▶ http://127.0.0.1:<port>/collab (browser)
//                                                   └▶ bothouse setup apply (roles = cloud_web bots of this page)
//
// The page keeps running after that: KeepChannelPage starts it again (after a reboot, a crash) for as long
// as the marker file says this machine uses it.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	channelPageState  = "standalone.json" // written by standalone.mjs: { pid, port, url }
	channelPageMarker = "standalone.on"   // this machine's page is the standalone one (bothouse keeps it up)
	channelPageLog    = "standalone.log"
	// 来源：管理接口默认 9820（main.go），频道页取其后的 9830；被占就换空闲端口并记下（实现者定）。
	channelPageDefaultPort = 9830
	// 来源：Node 文档，node:sqlite（dsh/collab/store.mjs 用）自 v22.5.0 起有。
	channelPageNodeMajor = 22
	channelPageNodeMinor = 5 // 来源：同上一行
)

var (
	channelPageMu sync.Mutex
	// 来源：沿用 localHubStartWait（自建平台起服务的等待上限）。
	channelPageStartWait = localHubStartWait
	// 来源：沿用 setup_dsh_configure.go 等 dsh web 就绪的轮询间隔 200ms。
	channelPagePoll = 200 * time.Millisecond
	// 来源：沿用 dsh_web_supervisor.go 的 5 秒复查间隔。
	channelPageKeepEvery = 5 * time.Second
)

// ChannelPage is a running standalone page.
type ChannelPage struct {
	PID  int    `json:"pid"`
	Port int    `json:"port"`
	URL  string `json:"url"`
}

func channelPagePath(name string) string { return filepath.Join(collabDataDir(), name) }

// ChannelPageWanted: this machine's channel page is the standalone one.
func ChannelPageWanted() bool {
	_, err := os.Stat(channelPagePath(channelPageMarker))
	return err == nil
}

// runningChannelPage: the recorded page, when its process is alive and the page answers.
func runningChannelPage() (ChannelPage, bool) {
	var p ChannelPage
	b, err := os.ReadFile(channelPagePath(channelPageState))
	if err != nil || json.Unmarshal(b, &p) != nil || p.PID <= 0 || p.Port <= 0 || !processAlive(p.PID) {
		return ChannelPage{}, false
	}
	return p, channelPageAnswers(p.Port)
}

// channelPageAlive: the recorded page's process is there (answering or not: a busy page is not started twice).
func channelPageAlive() bool {
	var p ChannelPage
	b, err := os.ReadFile(channelPagePath(channelPageState))
	return err == nil && json.Unmarshal(b, &p) == nil && p.PID > 0 && processAlive(p.PID)
}

func channelPageAnswers(port int) bool {
	c := http.Client{Timeout: cloudWebTestTimeout}
	resp, err := c.Get(fmt.Sprintf("http://127.0.0.1:%d/collab/api/state", port))
	if err != nil {
		return false
	}
	resp.Body.Close()
	return resp.StatusCode == http.StatusOK
}

var nodeVersionRe = regexp.MustCompile(`^v(\d+)\.(\d+)`)

// channelPageNode finds a node that can run the page.
func channelPageNode() (string, error) {
	path, err := ResolveCLI("node") // an app opened from Finder has a short PATH: also the usual install places
	if err != nil {
		return "", errors.New("no Node.js on this machine (the channel page needs 22.5 or later)")
	}
	out, err := exec.Command(path, "--version").Output()
	if err != nil {
		return "", fmt.Errorf("node --version: %w", err)
	}
	v := strings.TrimSpace(string(out))
	m := nodeVersionRe.FindStringSubmatch(v)
	if m == nil {
		return "", fmt.Errorf("node --version: %q", v)
	}
	major, _ := strconv.Atoi(m[1])
	minor, _ := strconv.Atoi(m[2])
	if major < channelPageNodeMajor || (major == channelPageNodeMajor && minor < channelPageNodeMinor) {
		return "", fmt.Errorf("Node.js %s is too old (the channel page needs 22.5 or later)", v)
	}
	return path, nil
}

// StartChannelPage starts the standalone channel page (or finds the running one) and marks this machine as
// using it. configPath is the bridge config the page's members are written into.
func StartChannelPage(ctx context.Context, configPath string) (ChannelPage, error) {
	channelPageMu.Lock()
	defer channelPageMu.Unlock()
	if p, ok := runningChannelPage(); ok {
		return p, nil
	}
	node, err := channelPageNode()
	if err != nil {
		return ChannelPage{}, err
	}
	script, err := ExtractEmbeddedDSH("")
	if err != nil {
		return ChannelPage{}, err
	}
	host := filepath.Join(filepath.Dir(script), "collab", "standalone.mjs")
	data := collabDataDir()
	if err := os.MkdirAll(data, 0o700); err != nil {
		return ChannelPage{}, err
	}
	port := channelPageDefaultPort
	var prev ChannelPage
	if b, err := os.ReadFile(channelPagePath(channelPageState)); err == nil && json.Unmarshal(b, &prev) == nil && prev.Port > 0 {
		port = prev.Port // the roles dial this address: keep it
	}
	port = PickFreePort(port)
	home, _ := os.UserHomeDir()
	cmd := exec.Command(node, host, "--data", data, "--port", strconv.Itoa(port), "--workspace", home)
	cmd.Env = channelPageEnv(configPath)
	logf, err := os.OpenFile(channelPagePath(channelPageLog), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		return ChannelPage{}, err
	}
	defer logf.Close()
	cmd.Stdout, cmd.Stderr = logf, logf
	detach(cmd) // outlives this bridge: the first setup apply restarts it
	if err := cmd.Start(); err != nil {
		return ChannelPage{}, fmt.Errorf("start the channel page: %w", err)
	}
	exited := make(chan struct{})
	go func() { _ = cmd.Wait(); close(exited) }()
	if err := os.WriteFile(channelPagePath(channelPageMarker), []byte(time.Now().Format(time.RFC3339)+"\n"), 0o600); err != nil {
		slog.Warn("channel page: marker not written", "error", err)
	}
	deadline := time.NewTimer(channelPageStartWait)
	defer deadline.Stop()
	tick := time.NewTicker(channelPagePoll)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return ChannelPage{}, ctx.Err()
		case <-exited:
			return ChannelPage{}, fmt.Errorf("the channel page stopped at start (log %s)", channelPagePath(channelPageLog))
		case <-deadline.C:
			_ = cmd.Process.Kill() // not left running beside the next try
			return ChannelPage{}, fmt.Errorf("the channel page did not answer in time (log %s)", channelPagePath(channelPageLog))
		case <-tick.C:
			if p, ok := runningChannelPage(); ok {
				slog.Info("channel page started", "url", p.URL, "pid", p.PID)
				return p, nil
			}
		}
	}
}

// channelPageEnv: the page's `bothouse setup apply` must reach this bridge and its config, also when
// bothouse is not on PATH (run by its full path).
func channelPageEnv(configPath string) []string {
	env := os.Environ()
	// the page looks for claude / codex / gemini with `which`: give it the usual install places too
	path := AppendPathDirs(os.Getenv("PATH"), ExtraBinDirs()...)
	if exe, err := os.Executable(); err == nil {
		path = filepath.Dir(exe) + string(os.PathListSeparator) + path
	}
	env = append(env, "PATH="+path)
	if abs, err := filepath.Abs(configPath); err == nil && configPath != "" {
		env = append(env, "BOTHOUSE_CONFIG="+abs)
	}
	return env
}

// KeepChannelPage starts the standalone page again whenever it is down, while this machine uses it.
// The returned stop leaves the page running.
func KeepChannelPage(configPath string) func() {
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		t := time.NewTimer(0)
		defer t.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				if ChannelPageWanted() {
					if !channelPageAlive() {
						if _, err := StartChannelPage(ctx, configPath); err != nil && ctx.Err() == nil {
							slog.Warn("channel page: start again failed", "error", err)
						}
					}
				}
				t.Reset(channelPageKeepEvery)
			}
		}
	}()
	return func() { cancel(); <-done }
}
