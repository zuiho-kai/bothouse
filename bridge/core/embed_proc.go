package core

// The model service behind the memory push's vector search and rerank ([gate] vector / [gate] rerank, #2447):
// contrib/gate/embed_svc.py needs torch, transformers and two HuggingFace models. Before this file it ran only where
// someone had installed all that by hand and started it (on the author's Mac: a launchd job), so on any other
// machine turning the switches on changed nothing: the push stayed keyword-only. Now bothouse does it itself,
// the way it runs the gate (gate_proc.go):
//
//  1. a venv of its own in <data_dir>/tools/embed/venv, made with uv from ProductPython (python_env.go), packages
//     pinned to the versions the author's service runs with;
//  2. the models into <data_dir>/tools/embed/hf (HF_HOME), only those the switches need;
//  3. embed_svc.py as a child process (exits when bothouse closes its stdin, like the gate), restarted when it
//     exits, models loaded right away;
//  4. whether the models stay loaded or are dropped after 5 idle minutes follows the machine's memory (embedResident).
//
// Its state (installing / downloading / starting / ready / failed) is shown next to the two switches on the
// features page (EmbedStatusNow). A service already answering on the port (started by hand or by launchd) is used
// as it is and left alone. Every message a role gets asks it to load its models (WarmEmbed), so the first turn of a
// session does not pay the model load.

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// Embed service states (EmbedStatus.State).
const (
	EmbedStateOff         = "off"
	EmbedStateInstalling  = "installing"  // making the venv, installing torch & co.
	EmbedStateDownloading = "downloading" // fetching the models
	EmbedStateStarting    = "starting"    // embed_svc.py started, not answering yet
	EmbedStateReady       = "ready"
	EmbedStateFailed      = "failed"
)

// EmbedStatus is what the features page shows next to the vector / rerank switches.
type EmbedStatus struct {
	State  string `json:"state"`
	Detail string `json:"detail,omitempty"` // downloaded size, the error, "external"
	// Resident: the models stay loaded (embedResident); false = dropped after embedIdle idle.
	Resident bool `json:"resident"`
	// External: a service bothouse did not start answers on the port; bothouse uses it and leaves it alone.
	External bool `json:"external,omitempty"`
}

// embedPackages: what embed_svc.py imports, pinned. 来源：作者本机在跑的服务的 venv（~/.bothouse/gate-exp/embed/venv，
// 2026-12-07 实查 python 3.12.15、torch 2.13.0、transformers 5.24.1、numpy 2.5.5、huggingface_hub 2.5.0）。
var embedPackages = []string{"torch==2.13.0", "transformers==5.24.1", "numpy==2.5.5", "huggingface_hub==2.5.0"}

// The models embed_svc.py loads by default (EMBED_MODEL / EMBED_RERANK_MODEL there).
const (
	embedModelRepo  = "Qwen/Qwen3-Embedding-0.6B"
	rerankModelRepo = "BAAI/bge-reranker-v2-m3"
)

// Timings; vars so tests can shorten them.
var (
	// 装 torch 一次约 1 GB（Linux 带 CUDA 的更大），慢网要十几分钟；30 分钟兜底
	embedInstallTimeout = 30 * time.Minute
	// 两个模型合计约 3.4 GB（Qwen3-Embedding-0.6B 1.2 GB + bge-reranker-v2-m3 2.3 GB）；慢网按 2 MB/s 约半小时，给一小时
	embedDownloadTimeout = time.Hour
	// 装依赖或下模型失败后多久再试：同 productPythonRetry
	embedRetry = 10 * time.Minute
	// 起来后多久还不答话算没起来：MPS 上 import torch + transformers 约 10 秒，给三倍
	embedStartWait = 30 * time.Second
	// 起来不到这么久就退出算启动失败（同 gateQuickExit）；连着三次就停在 failed，等 embedRetry
	embedQuickExit = 10 * time.Second
	embedCheck     = 30 * time.Second // 跑着的时候多久看一次（外部服务还在不在）
	embedWarmGap   = 30 * time.Second // WarmEmbed 最多这么久叫一次
)

// embedIdle: models unloaded after this long unused on a machine that does not keep them resident.
// 来源：embed_svc.py 自己的默认 EMBED_IDLE（Ollama keep_alive 默认 5 分钟）。
const embedIdle = "300"

// embedResidentMB: from this much RAM up, the models stay loaded. 来源：#2442 实测两个模型都加载后进程 4.2–4.4 GB；
// 32 GB 的机器占不到七分之一，常驻换来每轮不冷加载；16 GB 的机器占四分之一以上，空闲就还回去。
const embedResidentMB = 32 * 1024

// totalMemoryMB is swappable in tests; 0 = unknown (then not resident).
var totalMemoryMB = func() uint64 {
	switch runtime.GOOS {
	case "darwin":
		out, err := exec.Command("/usr/sbin/sysctl", "-n", "hw.memsize").Output()
		if err != nil {
			return 0
		}
		var b uint64
		_, _ = fmt.Sscanf(strings.TrimSpace(string(out)), "%d", &b)
		return b >> 20
	case "linux":
		data, err := os.ReadFile("/proc/meminfo")
		if err != nil {
			return 0
		}
		for _, line := range strings.Split(string(data), "\n") {
			var kb uint64
			if n, _ := fmt.Sscanf(line, "MemTotal: %d kB", &kb); n == 1 {
				return kb >> 10
			}
		}
	}
	return 0
}

func embedResident() bool { return totalMemoryMB() >= embedResidentMB }

// EmbedSupervisor installs, starts and watches embed_svc.py for one data dir.
type EmbedSupervisor struct {
	dataDir string
	base    string // http://127.0.0.1:<port>
	port    string
	local   bool // base is on this machine: bothouse may start the service there
	vector  bool
	rerank  bool

	mu        sync.Mutex
	status    EmbedStatus
	cmd       *exec.Cmd
	stdin     io.Closer
	exited    chan struct{}
	started   time.Time
	quick     int // quick exits in a row
	backoff   time.Duration
	lastWarm  time.Time
	done      chan struct{}
	loopDone  chan struct{}   // closed when loop returns
	ctx       context.Context // cancelled by Stop: a running install / download is killed
	cancel    context.CancelFunc
	kick      chan struct{}
	stopOnce  sync.Once
	running   atomic.Bool
	installed bool
}

var (
	activeEmbedMu sync.Mutex
	activeEmbed   *EmbedSupervisor
)

// NewEmbedSupervisor: base is the service address ([gate] vector_url, config.DefaultGateVectorURL by default);
// vector / rerank are the two switches. Neither on = nothing to do.
func NewEmbedSupervisor(dataDir, base string, vector, rerank bool) *EmbedSupervisor {
	e := &EmbedSupervisor{dataDir: dataDir, base: strings.TrimRight(base, "/"), vector: vector, rerank: rerank,
		done: make(chan struct{}), loopDone: make(chan struct{}), kick: make(chan struct{}, 1)}
	e.ctx, e.cancel = context.WithCancel(context.Background())
	e.status = EmbedStatus{State: EmbedStateOff, Resident: embedResident()}
	if u, err := url.Parse(e.base); err == nil {
		h := u.Hostname()
		e.local = h == "127.0.0.1" || h == "localhost" || h == "::1"
		e.port = u.Port()
	}
	if e.port == "" {
		e.port = "9931"
	}
	return e
}

// Run starts the loop (nothing when both switches are off) and makes e the one WarmEmbed / EmbedStatusNow use.
func (e *EmbedSupervisor) Run() {
	activeEmbedMu.Lock()
	activeEmbed = e
	activeEmbedMu.Unlock()
	if !e.vector && !e.rerank {
		close(e.loopDone)
		return
	}
	e.running.Store(true)
	go func() {
		defer close(e.loopDone)
		e.loop()
	}()
}

// Stop stops the loop and the service bothouse started.
func (e *EmbedSupervisor) Stop() {
	e.stopOnce.Do(func() { close(e.done); e.cancel() })
	select { // the loop sees done between steps; a step that started the service just before is stopped below
	case <-e.loopDone:
	case <-time.After(gateStopWait):
	}
	e.stopChild()
}

// EmbedStatusNow: the state of this process's embed service, nil when neither switch was on at start.
func EmbedStatusNow() *EmbedStatus {
	activeEmbedMu.Lock()
	e := activeEmbed
	activeEmbedMu.Unlock()
	if e == nil || !e.running.Load() {
		return nil
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	s := e.status
	return &s
}

// WarmEmbed asks the service to load its models now (POST /warm, wait=false: it answers at once and loads in the
// background). Called for every message a role gets (applyGate), at most once per embedWarmGap, so the model load
// falls on the message's arrival and not on the push of its turn. Never blocks the caller.
func WarmEmbed() {
	activeEmbedMu.Lock()
	e := activeEmbed
	activeEmbedMu.Unlock()
	if e == nil || !e.running.Load() {
		return
	}
	e.mu.Lock()
	if e.status.State != EmbedStateReady || time.Since(e.lastWarm) < embedWarmGap {
		e.mu.Unlock()
		return
	}
	e.lastWarm = time.Now()
	e.mu.Unlock()
	go func() { _, _ = e.warm(false, 2*time.Second) }()
}

// warm posts /warm; ok = the service answered.
func (e *EmbedSupervisor) warm(probe bool, timeout time.Duration) (bool, error) {
	body := map[string]any{"embed": e.vector && !probe, "rerank": e.rerank && !probe, "wait": false}
	b, _ := json.Marshal(body)
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, e.base+"/warm", bytes.NewReader(b))
	if err != nil {
		return false, err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return false, err
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 1<<16))
	if resp.StatusCode != http.StatusOK {
		return false, fmt.Errorf("/warm: %d", resp.StatusCode)
	}
	return true, nil
}

func (e *EmbedSupervisor) set(state, detail string, external bool) {
	e.mu.Lock()
	changed := e.status.State != state || e.status.External != external
	e.status.State, e.status.Detail, e.status.External = state, detail, external
	e.mu.Unlock()
	if changed {
		slog.Info("embed: "+state, "detail", detail, "external", external)
	}
}

func (e *EmbedSupervisor) stopped() bool {
	select {
	case <-e.done:
		return true
	default:
		return false
	}
}

func (e *EmbedSupervisor) loop() {
	for {
		wait := e.step()
		e.mu.Lock()
		exited := e.exited
		e.mu.Unlock()
		select {
		case <-e.done:
			return
		case <-e.kick:
		case <-time.After(wait):
		case <-exitedOrNever(exited):
		}
	}
}

// step looks once and returns when to look again.
func (e *EmbedSupervisor) step() time.Duration {
	e.mu.Lock()
	cmd, exited := e.cmd, e.exited
	e.mu.Unlock()
	if cmd != nil {
		select {
		case <-exited:
			return e.afterExit()
		default:
		}
		if ok, _ := e.warm(true, 2*time.Second); ok {
			e.set(EmbedStateReady, "", false)
		}
		return embedCheck
	}
	// not ours: someone else's service on the port, or a remote vector_url
	if ok, _ := e.warm(true, 2*time.Second); ok {
		e.set(EmbedStateReady, "external", true)
		return embedCheck
	}
	if !e.local {
		e.set(EmbedStateFailed, "vector_url "+e.base+" does not answer", true)
		return embedCheck
	}
	if p, _ := strconv.Atoi(e.port); !portFree(p) {
		e.set(EmbedStateFailed, "port "+e.port+" is taken by something that is not the embed service", false)
		return embedCheck
	}
	if err := e.install(); err != nil {
		if e.stopped() {
			return embedCheck
		}
		slog.Warn("embed: setup failed; retrying later", "error", err, "in", embedRetry)
		e.set(EmbedStateFailed, lastLines(err.Error(), 300), false)
		return embedRetry
	}
	if err := e.start(); err != nil {
		slog.Warn("embed: start failed", "error", err)
		e.set(EmbedStateFailed, lastLines(err.Error(), 300), false)
		return embedRetry
	}
	return e.waitUp()
}

// waitUp: after a start, poll until the service answers, then ask it to load the models.
func (e *EmbedSupervisor) waitUp() time.Duration {
	deadline := time.Now().Add(embedStartWait)
	for time.Now().Before(deadline) {
		e.mu.Lock()
		exited := e.exited
		e.mu.Unlock()
		select {
		case <-e.done:
			return embedCheck
		case <-exitedOrNever(exited):
			return 0 // step sees the exit
		case <-time.After(500 * time.Millisecond):
		}
		if ok, _ := e.warm(false, 2*time.Second); ok { // answers: load the models in the background right away
			e.mu.Lock()
			e.quick, e.backoff = 0, 0
			e.mu.Unlock()
			e.set(EmbedStateReady, "", false)
			return embedCheck
		}
	}
	return embedCheck // still not answering; step keeps looking (and sees an exit)
}

func (e *EmbedSupervisor) afterExit() time.Duration {
	e.mu.Lock()
	ran := time.Since(e.started)
	e.cmd, e.stdin, e.exited = nil, nil, nil
	if ran < embedQuickExit {
		e.quick++
	} else {
		e.quick = 0
	}
	quick := e.quick
	if e.backoff == 0 {
		e.backoff = time.Second
	} else if e.backoff *= 2; e.backoff > gateMaxBackoff {
		e.backoff = gateMaxBackoff
	}
	backoff := e.backoff
	e.mu.Unlock()
	if quick >= 3 {
		e.set(EmbedStateFailed, "embed_svc.py exits right after start: "+embedLogTail(e.logPath()), false)
		e.mu.Lock()
		e.quick = 0
		e.mu.Unlock()
		return embedRetry
	}
	slog.Warn("embed: exited; restarting", "ran", ran.Round(time.Second), "in", backoff, "log", e.logPath())
	e.set(EmbedStateStarting, "", false)
	return backoff
}

func (e *EmbedSupervisor) home() string    { return filepath.Join(AgentToolsDir(e.dataDir), "embed") }
func (e *EmbedSupervisor) venv() string    { return filepath.Join(e.home(), "venv") }
func (e *EmbedSupervisor) hfHome() string  { return filepath.Join(e.home(), "hf") }
func (e *EmbedSupervisor) logPath() string { return filepath.Join(e.dataDir, "logs", "embed.log") }

func (e *EmbedSupervisor) venvPython() string {
	if runtime.GOOS == "windows" {
		return filepath.Join(e.venv(), "Scripts", "python.exe")
	}
	return filepath.Join(e.venv(), "bin", "python")
}

// install makes sure the venv has embedPackages and the models the switches need are downloaded.
func (e *EmbedSupervisor) install() error {
	if !e.installed {
		if err := e.installPackages(); err != nil {
			return err
		}
	}
	if err := e.download(); err != nil {
		return err
	}
	e.installed = true
	return nil
}

// embedMirrorIndex: the PyPI mirror used when GitHub is slow here (mirrorsFirst); same mirror as uvPyPIMirrors.
const embedMirrorIndex = "https://pypi.tuna.tsinghua.edu.cn/simple"

// embedHFMirror: the HuggingFace mirror used when GitHub is slow here (mirrorsFirst). 来源：hf-mirror.com 是
// huggingface_hub 文档里 HF_ENDPOINT 的常用国内镜像。
const embedHFMirror = "https://hf-mirror.com"

func (e *EmbedSupervisor) installPackages() error {
	mark := filepath.Join(e.venv(), ".bothouse-packages")
	want := strings.Join(embedPackages, " ")
	if b, err := os.ReadFile(mark); err == nil && string(b) == want && fileExists(e.venvPython()) {
		return nil
	}
	e.set(EmbedStateInstalling, "", false)
	py, err := embedPython(e.dataDir)
	if err != nil {
		return fmt.Errorf("no Python 3.12+: %w", err)
	}
	uv, err := embedUV(e.dataDir)
	if err != nil {
		return err
	}
	env := uvOwnEnv(e.dataDir)
	if out, err := embedRun(e.ctx, 5*time.Minute, uv, e.home(), env, "venv", "--allow-existing", "--python", py, e.venv()); err != nil {
		return fmt.Errorf("uv venv: %w: %s", err, lastLines(out, 300))
	}
	args := []string{"pip", "install", "--python", e.venvPython(), "--torch-backend", "auto"}
	if mirrorsFirst() {
		args = append(args, "--default-index", embedMirrorIndex)
	}
	if out, err := embedRun(e.ctx, embedInstallTimeout, uv, e.home(), env, append(args, embedPackages...)...); err != nil {
		return fmt.Errorf("uv pip install: %w: %s", err, lastLines(out, 300))
	}
	if err := os.MkdirAll(e.venv(), 0o755); err != nil {
		return err
	}
	return AtomicWriteFile(mark, []byte(want), 0o644)
}

// embedModels: what to download for the switches: the vector search needs the whole embedding model; embed_svc.py
// loads that model's tokenizer even for the rerank alone, so then only its tokenizer files.
func (e *EmbedSupervisor) embedModels() [][2]string {
	var m [][2]string // repo, allow pattern ("" = all)
	if e.vector {
		m = append(m, [2]string{embedModelRepo, ""})
	} else {
		m = append(m, [2]string{embedModelRepo, "tok"})
	}
	if e.rerank {
		m = append(m, [2]string{rerankModelRepo, ""})
	}
	return m
}

// embedDownloadScript downloads one repo (argv[1]); argv[2] == "tok" = tokenizer files only.
const embedDownloadScript = `import sys
from huggingface_hub import snapshot_download
pat = ["*.json", "*.txt", "*.model", "tokenizer*"] if sys.argv[2] == "tok" else None
snapshot_download(sys.argv[1], allow_patterns=pat)`

func (e *EmbedSupervisor) download() error {
	for _, m := range e.embedModels() {
		mark := filepath.Join(e.hfHome(), ".bothouse-"+strings.ReplaceAll(m[0], "/", "--")+"-"+map[bool]string{true: "tok", false: "all"}[m[1] == "tok"])
		full := filepath.Join(e.hfHome(), ".bothouse-"+strings.ReplaceAll(m[0], "/", "--")+"-all")
		if fileExists(mark) || fileExists(full) {
			continue
		}
		e.set(EmbedStateDownloading, m[0], false)
		stop := make(chan struct{})
		go e.reportSize(m[0], stop)
		out, err := embedRun(e.ctx, embedDownloadTimeout, e.venvPython(), e.home(), e.hfEnv(false), "-c", embedDownloadScript, m[0], m[1])
		close(stop)
		if err != nil {
			return fmt.Errorf("download %s: %w: %s", m[0], err, lastLines(out, 300))
		}
		if err := os.MkdirAll(e.hfHome(), 0o755); err != nil {
			return err
		}
		if err := AtomicWriteFile(mark, []byte(time.Now().Format(time.RFC3339)), 0o644); err != nil {
			return err
		}
	}
	return nil
}

// reportSize puts the size downloaded so far into the status every few seconds.
func (e *EmbedSupervisor) reportSize(repo string, stop chan struct{}) {
	t := time.NewTicker(3 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-stop:
			return
		case <-e.done:
			return
		case <-t.C:
			e.set(EmbedStateDownloading, fmt.Sprintf("%s %.1f GB", repo, float64(dirSize(e.hfHome()))/(1<<30)), false)
		}
	}
}

func dirSize(dir string) int64 {
	var n int64
	_ = filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			if info, err := d.Info(); err == nil {
				n += info.Size()
			}
		}
		return nil
	})
	return n
}

func (e *EmbedSupervisor) hfEnv(offline bool) []string {
	env := []string{"HF_HOME=" + e.hfHome(), "PYTHONUNBUFFERED=1", "PYTHONIOENCODING=utf-8"}
	if mirrorsFirst() && os.Getenv("HF_ENDPOINT") == "" {
		env = append(env, "HF_ENDPOINT="+embedHFMirror)
	}
	if offline { // the models are there (download): no network check on each start
		env = append(env, "HF_HUB_OFFLINE=1")
	}
	return env
}

// embedPython / embedUV: the interpreter the venv is made from and the uv that makes it; swappable in tests.
var (
	embedPython = ProductPython
	embedUV     = ensureUV
)

// embedRun runs a setup command (uv / the venv's python) and returns its output; swappable in tests.
var embedRun = func(parent context.Context, timeout time.Duration, name, dir string, env []string, args ...string) (string, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	cmd.Env = MergeEnv(os.Environ(), env)
	hideWindow(cmd)
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	err := cmd.Run()
	return out.String(), err
}

// embedLauncher runs embed_svc.py and exits when bothouse closes its stdin (same as gateLauncher).
const embedLauncher = `import os, runpy, sys, threading
threading.Thread(target=lambda: (sys.stdin.read(), os._exit(0)), daemon=True).start()
sys.argv = ["embed_svc.py"]
runpy.run_path("embed_svc.py", run_name="__main__")`

func (e *EmbedSupervisor) start() error {
	dir := filepath.Join(e.dataDir, "gate") // embed_svc.py is one of the gate scripts
	if err := installGateScripts(dir); err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(e.logPath()), 0o755); err != nil {
		return err
	}
	logf, err := os.OpenFile(e.logPath(), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return err
	}
	idle := embedIdle
	if embedResident() {
		idle = "0" // embed_svc.py: EMBED_IDLE 0 = never unload for idleness
	}
	cmd := exec.Command(e.venvPython(), "-c", embedLauncher)
	cmd.Dir = dir
	cmd.Env = MergeEnv(os.Environ(), append(e.hfEnv(true),
		"EMBED_PORT="+e.port,
		"EMBED_DIR="+filepath.Join(e.home(), "vec"),
		"EMBED_IDLE="+idle))
	cmd.Stdout, cmd.Stderr = logf, logf
	hideWindow(cmd)
	in, err := cmd.StdinPipe()
	if err != nil {
		logf.Close()
		return err
	}
	if err := cmd.Start(); err != nil {
		logf.Close()
		return err
	}
	exited := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		logf.Close()
		close(exited)
	}()
	e.mu.Lock()
	e.cmd, e.stdin, e.exited, e.started = cmd, in, exited, time.Now()
	e.mu.Unlock()
	e.set(EmbedStateStarting, "", false)
	slog.Info("embed: started", "pid", cmd.Process.Pid, "port", e.port, "idle", idle, "log", e.logPath())
	return nil
}

func (e *EmbedSupervisor) stopChild() {
	e.mu.Lock()
	cmd, in, exited := e.cmd, e.stdin, e.exited
	e.cmd, e.stdin, e.exited = nil, nil, nil
	e.mu.Unlock()
	if cmd == nil {
		return
	}
	_ = in.Close()
	select {
	case <-exited:
	case <-time.After(gateStopWait):
		_ = cmd.Process.Kill()
		<-exited
	}
	slog.Info("embed: stopped", "pid", cmd.Process.Pid)
}

// embedLogTail: the end of embed.log, for the failed state.
func embedLogTail(path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return lastLines(string(b), 300)
}
