package core

// #2185 装好就能聊：a fresh install (no bots configured) is offered the channel page first in the setup wizard
// (#2590, management_channel_page.go). The page is the DSH Channels plugin (dsh/collab) run by its own small host
// (dsh/collab/standalone.mjs) under node, without DSH. The plugin then does what it does inside DSH: it adds
// one member per local CLI (Claude Code / Codex / Gemini) and writes them as bothouse roles through
// `bothouse setup apply`, which restarts this bridge with the roles on the page.
//
//   wizard 直接在这里用 ─▶ StartChannelPage ─▶ node standalone.mjs ─▶ http://127.0.0.1:<port>/collab (browser)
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
	// the last port: a page that closed cleanly (a reboot) removed standalone.json, and a page back on another
	// port changes every role's address, which restarts the bridge and closes the desktop window (#2590)
	// It also says this machine chatted on the page (restoreChannelPage).
	channelPagePort = "standalone.port"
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
	// 来源：沿用 gate_proc.go 的 gateMaxBackoff（方案「退出后按指数退避重启（上限 60s）」）：起不来时
	// 复查间隔从 channelPageKeepEvery 翻倍到这个上限，不再每 5 秒重试刷日志（#2190 审查 10）。
	channelPageKeepMax = 60 * time.Second
)

// ChannelPage is a running standalone page.
type ChannelPage struct {
	PID  int    `json:"pid"`
	Port int    `json:"port"`
	URL  string `json:"url"`
	// Plugin: the installed plugin's .version the page process loaded (standalone.mjs pluginStamp).
	Plugin string `json:"plugin,omitempty"`
}

// installedPluginStamp: the installed plugin's .version as the refresh last wrote it ("" = none).
func installedPluginStamp() string {
	b, err := os.ReadFile(installedPluginStampPath())
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

func installedPluginStampPath() string {
	dir, err := embeddedDSHDir()
	if err != nil {
		return ""
	}
	return filepath.Join(dir, dshVersionFile)
}

// channelPageStale: the page process runs plugin code that a refresh has replaced on disk since it started.
// The page is detached and outlives the bridge, and node keeps the modules it loaded, so a refresh alone
// changed only the files: the page went on with the old member and avatar code (after a refresh to the
// #3061/#3062 fixes, uploads were still named after the member and the dialog behaved as before).
// A page that records the stamp it loaded is compared by stamp. One that records none (its standalone.mjs
// predates the stamp) is stale when the stamp was written after the page wrote its state file at start; a
// restarted page writes that file again, so an installed standalone.mjs that still records no stamp is
// restarted once, not over and over.
func channelPageStale(p ChannelPage) bool {
	if channelPageRuntimeChanged() {
		return true // started with another team runtime scope (team_runtime_hub.go)
	}
	if strings.TrimSpace(p.Plugin) != "" {
		return strings.TrimSpace(p.Plugin) != installedPluginStamp()
	}
	stamp, err := os.Stat(installedPluginStampPath())
	if err != nil {
		return false
	}
	started, err := os.Stat(channelPagePath(channelPageState))
	return err == nil && stamp.ModTime().After(started.ModTime())
}

// stopStaleChannelPage stops a page that runs replaced plugin code, so it can be started on the new code.
// Like StopChannelPageForDSH, only the recorded owner of the channel data is stopped (a recorded PID alone may
// be another process by now). Reports whether it is gone.
func stopStaleChannelPage(p ChannelPage) bool {
	if owner, ok := channelPageHoldsChannels(); !ok || owner.PID != p.PID {
		return false
	}
	if channelPageRuntimeChanged() {
		slog.Info("channel page: the team runtime scope changed since it started, restarting it on the new scope",
			"pid", p.PID)
	} else {
		slog.Info("channel page: the plugin was updated since it started, restarting it on the new code",
			"pid", p.PID, "running", p.Plugin, "installed", installedPluginStamp())
	}
	stopProcess(p.PID)
	for deadline := time.Now().Add(dshWebStopWait); processAlive(p.PID); time.Sleep(100 * time.Millisecond) {
		if time.Now().After(deadline) {
			slog.Warn("channel page: the old page did not exit, keeping it", "pid", p.PID)
			return false
		}
	}
	return true
}

func channelPagePath(name string) string { return filepath.Join(collabDataDir(), name) }

// ChannelPageWanted: this machine's channel page is the standalone one.
func ChannelPageWanted() bool {
	_, err := os.Stat(channelPagePath(channelPageMarker))
	return err == nil
}

// recordedChannelPage: what standalone.mjs last wrote (the process may be gone).
func recordedChannelPage() (ChannelPage, bool) {
	var p ChannelPage
	b, err := os.ReadFile(channelPagePath(channelPageState))
	if err != nil || json.Unmarshal(b, &p) != nil || p.PID <= 0 || p.Port <= 0 {
		return ChannelPage{}, false
	}
	return p, true
}

// runningChannelPage: the recorded page, when its process is alive and the page answers.
func runningChannelPage() (ChannelPage, bool) {
	p, ok := recordedChannelPage()
	if !ok || !processAlive(p.PID) {
		return ChannelPage{}, false
	}
	return p, channelPageAnswers(p.Port)
}

// channelPageDown: KeepChannelPage should start the page again. A live PID alone does not keep the page
// up: after a crash or a reboot the recorded PID can belong to another process (#2190 审查 11). A live
// PID whose port does not answer gets the same time a page gets to start (channelPageStartWait), so a
// page that is still starting, or busy for a moment, is not started a second time. missSince carries
// the first unanswered check between calls. The old PID is not killed: it may not be the page.
func channelPageDown(missSince *time.Time, now time.Time) bool {
	p, ok := recordedChannelPage()
	if !ok || !processAlive(p.PID) {
		*missSince = time.Time{}
		return true
	}
	if channelPageAnswers(p.Port) {
		*missSince = time.Time{}
		return false
	}
	if missSince.IsZero() {
		*missSince = now
		return false
	}
	if now.Sub(*missSince) < channelPageStartWait {
		return false
	}
	slog.Warn("channel page: the recorded process is there but the page has not answered, starting it again",
		"pid", p.PID, "port", p.Port, "for", now.Sub(*missSince).Round(time.Second))
	*missSince = time.Time{}
	return true
}

func channelPageAnswers(port int) bool {
	c := http.Client{Timeout: cloudWebTestTimeout}
	target := fmt.Sprintf("127.0.0.1:%d", port)
	req, err := http.NewRequest(http.MethodGet, "http://"+target+"/collab/api/state", nil)
	if err != nil {
		return false
	}
	if host, ok := FindLocalDSHHost(); ok && host.target == target {
		req.Header.Set("X-Collab-Local", host.ownerToken)
	}
	resp, err := c.Do(req)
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
	if p, ok := runningChannelPage(); ok && (!channelPageStale(p) || !stopStaleChannelPage(p)) {
		markChannelPage()
		return p, nil
	}
	node, err := channelPageNode()
	if err != nil {
		return ChannelPage{}, err
	}
	host, err := channelPageHost()
	if err != nil {
		return ChannelPage{}, err
	}
	data := collabDataDir()
	if err := os.MkdirAll(data, 0o700); err != nil {
		return ChannelPage{}, err
	}
	port := channelPageDefaultPort
	var prev ChannelPage
	if b, err := os.ReadFile(channelPagePath(channelPageState)); err == nil && json.Unmarshal(b, &prev) == nil && prev.Port > 0 {
		port = prev.Port // the roles dial this address: keep it
	} else if b, err := os.ReadFile(channelPagePath(channelPagePort)); err == nil {
		if n, err := strconv.Atoi(strings.TrimSpace(string(b))); err == nil && n > 0 {
			port = n
		}
	}
	port = PickFreePort(port)
	home, _ := os.UserHomeDir()
	cmd := exec.Command(node, host, "--data", data, "--port", strconv.Itoa(port), "--workspace", home)
	cmd.Env = channelPageEnv(configPath)
	if err := recordChannelPageRuntime(); err != nil {
		slog.Warn("channel page: runtime scope not recorded", "error", err)
	}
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
				// The marker only once the page answers: a page that never came up must not make
				// KeepChannelPage retry it for good, or win over DSH later (#2190 审查 10).
				markChannelPage()
				if err := os.WriteFile(channelPagePath(channelPagePort), []byte(strconv.Itoa(p.Port)+"\n"), 0o600); err != nil {
					slog.Warn("channel page: port not remembered", "error", err)
				}
				slog.Info("channel page started", "url", p.URL, "pid", p.PID)
				return p, nil
			}
		}
	}
}

// markChannelPage: this machine uses the standalone page (KeepChannelPage keeps it up).
func markChannelPage() {
	if err := os.WriteFile(channelPagePath(channelPageMarker), []byte(time.Now().Format(time.RFC3339)+"\n"), 0o600); err != nil {
		slog.Warn("channel page: marker not written", "error", err)
	}
}

// WantChannelPage marks this machine as using the page, for KeepChannelPage to start it, unless DSH serves the
// channels or there is no node to run it (it would be retried for good).
func WantChannelPage() {
	if ChannelPageWanted() || ChannelPageYieldsToDSH() {
		return
	}
	if _, err := channelPageNode(); err != nil {
		slog.Info("channel page: not kept up", "why", err)
		return
	}
	if err := os.MkdirAll(collabDataDir(), 0o700); err != nil {
		slog.Warn("channel page: marker not written", "error", err)
		return
	}
	markChannelPage()
}

// ChannelPageYieldsToDSH: DSH serves this machine's channels, so the standalone page is not started:
// the wizard set up DSH members, or a process other than the standalone page holds the channel data
// (standalone.mjs records itself as the owner too, so its own record does not count).
func ChannelPageYieldsToDSH() bool {
	if DSHRouteConfigured() {
		return true
	}
	if _, ok := FindLocalDSHHost(); !ok {
		return false
	}
	var owner struct {
		PID int `json:"pid"`
	}
	b, err := os.ReadFile(filepath.Join(collabDataDir(), "collab.owner.json"))
	if err != nil || json.Unmarshal(b, &owner) != nil {
		return false
	}
	p, ok := recordedChannelPage()
	return !ok || owner.PID != p.PID
}

// channelPageHoldsChannels: the standalone page is alive and is the recorded owner of the channel data, so it
// serves the channels even while a `dsh web` runs beside it (#2811).
func channelPageHoldsChannels() (ChannelPage, bool) {
	p, ok := recordedChannelPage()
	if !ok || !processAlive(p.PID) {
		return ChannelPage{}, false
	}
	var owner struct {
		PID int `json:"pid"`
	}
	b, err := os.ReadFile(filepath.Join(collabDataDir(), "collab.owner.json"))
	if err != nil || json.Unmarshal(b, &owner) != nil || owner.PID != p.PID {
		return ChannelPage{}, false
	}
	return p, true
}

// restoreChannelPage puts the marker back on a machine that lost its page to a DSH that does not serve the
// channels (#2811: before, opening DSH for anything stopped the page, and the chat stayed blank for good).
// The recorded port says the page was used here. A DSH with the channel plugin is left alone: it serves them.
func restoreChannelPage() {
	if ChannelPageWanted() || ChannelPageYieldsToDSH() || dshDesktopPluginInstalled() {
		return
	}
	if _, err := os.Stat(channelPagePath(channelPagePort)); err != nil {
		return
	}
	if m, _, err := readPluginManifest(dshProfileDir()); err != nil || hasDSHChannelPlugin(m.Dependencies) {
		return
	}
	slog.Info("channel page: kept up again, DSH does not serve the channels")
	markChannelPage()
}

func hasDSHChannelPlugin(dependencies map[string]string) bool {
	for name := range dependencies {
		if dshPluginName(name) {
			return true
		}
	}
	return false
}

// DropChannelPage removes the marker: this machine no longer uses the standalone page, so
// KeepChannelPage stops starting it. Before, nothing ever removed it, and a machine that once had the
// page kept it over a DSH set up later (#2190 审查 10). A running page is left alone here; it is
// stopped when DSH itself starts (StopChannelPageForDSH), and not started again once it stops.
func DropChannelPage(why string) {
	err := os.Remove(channelPagePath(channelPageMarker))
	if err == nil {
		slog.Info("channel page: no longer kept up", "why", why)
	} else if !errors.Is(err, os.ErrNotExist) {
		slog.Warn("channel page: marker not removed", "error", err)
	}
}

// StopChannelPageForDSH stops the running standalone page before DSH starts on this machine. The page
// holds the channel data (collab.owner.json), so the dsh web started beside it could not own the data
// and never imported the wizard's roles: openDSHWeb then saw them still waiting and started dsh web
// over and over (windows-e2e run 46436925904). DSH serves the same channel data, so no conversation is
// lost. Only a page that answers on its recorded port and is the recorded owner of the data is stopped:
// a recorded PID alone may belong to another process by now (#2190 审查 11). And only where the wizard set up
// DSH members: any other DSH (opened for its plugins or models) does not serve the channels, and stopping the
// page left the chat blank (#2811).
func StopChannelPageForDSH() error {
	if !DSHRouteConfigured() {
		return nil
	}
	p, ok := runningChannelPage()
	if !ok {
		return nil
	}
	if _, ok := channelPageHoldsChannels(); !ok {
		return nil
	}
	DropChannelPage("DSH starts on this machine")
	stopProcess(p.PID)
	for deadline := time.Now().Add(dshWebStopWait); processAlive(p.PID); time.Sleep(100 * time.Millisecond) {
		if time.Now().After(deadline) {
			return fmt.Errorf("频道页（pid %d）没有退出，DSH 拿不到频道数据：结束它后再打开一次", p.PID)
		}
	}
	slog.Info("channel page: stopped, DSH serves the channels now", "pid", p.PID)
	return nil
}

// channelPageHost: standalone.mjs of the installed plugin. An existing install is only refreshed the
// way startup refreshes it (RefreshEmbeddedDSH: only over a provably older version, keeping the
// user's cordis.patch.yml / .env); before, every start unpacked over it (#2190 审查 13). Only a machine
// with no install at all gets one unpacked.
func channelPageHost() (string, error) {
	dir, err := embeddedDSHDir()
	if err != nil {
		return "", err
	}
	host := filepath.Join(dir, "collab", "standalone.mjs")
	if _, err := os.Stat(filepath.Join(dir, "install.sh")); err == nil {
		if _, err := RefreshEmbeddedDSH(dir, CurrentVersion); err != nil {
			slog.Warn("channel page: plugin refresh failed, using the installed one", "dir", dir, "error", err)
		}
		if _, err := os.Stat(host); err != nil {
			return "", fmt.Errorf("the installed DSH plugin at %s has no collab/standalone.mjs (an older version; update bothouse)", dir)
		}
		return host, nil
	}
	if _, err := ExtractEmbeddedDSH(dir); err != nil {
		return "", err
	}
	return host, nil
}

// channelPageEnv: the page's `bothouse setup apply` must reach this bridge and its config, also when
// bothouse is not on PATH (run by its full path).
func channelPageEnv(configPath string) []string {
	env := os.Environ()
	// the page looks for claude / codex / gemini with `which`: give it the usual install places too
	// (Windows: also the PATH saved in the registry, like detectCLIs; #2190 审查 13)
	path := AppendPathDirs(os.Getenv("PATH"), append(savedPathDirs(), ExtraBinDirs()...)...)
	if exe, err := os.Executable(); err == nil {
		path = filepath.Dir(exe) + string(os.PathListSeparator) + path
	}
	env = append(env, "PATH="+path)
	env = append(env, channelBridgeBinEnv()...)
	env = append(env, hubTeamRuntimeEnv()...)
	if abs, err := filepath.Abs(configPath); err == nil && configPath != "" {
		env = append(env, "BOTHOUSE_CONFIG="+abs)
	}
	return env
}

// channelBridgeBinEnv: BOTHOUSE_BIN = this bridge's own executable. The channel plugin runs its `bothouse setup …`
// commands (the supported CLI list, CLI detection, 安装) with it, not with whichever bothouse PATH finds first: a
// build run under another name (a CI artifact, bh) or an older bothouse in ~/.local/bin left the plugin asking an
// old bridge that has no `setup supported`, so DSH CLI showed 安装 though installed and 安装 said
// "cli must be one of claude, codex, antigravity, gemini" (#2366).
func channelBridgeBinEnv() []string {
	exe, err := os.Executable()
	if err != nil || exe == "" {
		return nil
	}
	return []string{"BOTHOUSE_BIN=" + exe}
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
		var missSince time.Time
		wait := channelPageKeepEvery
		failing := false
		for {
			select {
			case <-ctx.Done():
				return
			case <-t.C:
				err := keepChannelPageOnce(ctx, configPath, &missSince)
				if ctx.Err() != nil {
					return
				}
				if err == nil {
					if failing {
						slog.Info("channel page: running again")
					}
					failing, wait = false, channelPageKeepEvery
				} else {
					wait = nextChannelPageWait(wait, failing)
					// said when it starts failing and when the retries reach the slowest pace, not on every try
					if !failing || wait == channelPageKeepMax {
						slog.Warn("channel page: start again failed", "error", err, "next_try_in", wait)
					}
					failing = true
				}
				t.Reset(wait)
			}
		}
	}()
	return func() { cancel(); <-done }
}

// keepChannelPageOnce is one KeepChannelPage check: nil when there is nothing to do or the page runs.
func keepChannelPageOnce(ctx context.Context, configPath string, missSince *time.Time) error {
	if UserQuit(configPath) {
		return nil // #3061: a tray 退出 stopped the page; the bridge is on its way out, do not start it again
	}
	restoreChannelPage()
	if !ChannelPageWanted() {
		return nil
	}
	if ChannelPageYieldsToDSH() {
		DropChannelPage("DSH serves this machine's channels now")
		return nil
	}
	if !channelPageDown(missSince, time.Now()) {
		// Up, but maybe on plugin code the startup refresh has replaced: StartChannelPage restarts it then.
		if p, ok := recordedChannelPage(); !ok || !channelPageStale(p) {
			return nil
		}
	}
	_, err := StartChannelPage(ctx, configPath)
	return err
}

// nextChannelPageWait: after a failed start the next check waits twice as long, up to channelPageKeepMax.
func nextChannelPageWait(wait time.Duration, failing bool) time.Duration {
	if !failing {
		wait = channelPageKeepEvery
	}
	if wait*2 > channelPageKeepMax {
		return channelPageKeepMax
	}
	return wait * 2
}
