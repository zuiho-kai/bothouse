package core

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

const (
	// CuaDriverVersion pins the embedded cua-driver release tested with Bothouse.
	CuaDriverVersion = "0.73.7"

	cuaDriverBinaryName     = "cua-driver"
	cuaDriverVendorTeamID   = "YCK386LBJ7"
	cuaDriverArchiveName    = "cua-driver-rs-0.73.7-darwin-universal-binary.tar.gz"
	cuaDriverArchiveURL     = "https://github.com/trycua/cua/releases/download/cua-driver-rs-v" + CuaDriverVersion + "/" + cuaDriverArchiveName
	cuaDriverArchiveSHA256  = "5a20e20d1decb87a411edbc9bacc5da3496761abd09033a50fba56fe5876c9b9"
	cuaDriverBinarySHA256   = "3bca0ed6c628c17e58d0d4fdb14b9a73defdc573994da4aac02513b80e773b05"
	cuaDriverPathEnv        = "BOTHOUSE_CUA_DRIVER_PATH"
	cuaDriverMaxSunPath     = 100 // 来源：macOS sockaddr_un.sun_path 上限为 104 字节，留 4 字节余量避免越界
	cuaDriverStartTimeout   = 15 * time.Second
	cuaDriverMaxBackoff     = 30 * time.Second // 来源：沿用 embed_proc.go / gateMaxBackoff 退避上限
	cuaDriverQuickExit      = 5 * time.Second
	cuaDriverPollInterval   = 50 * time.Millisecond
)

var (
	cuaDriverInstallMu sync.Mutex
	cuaDownloadFn      = downloadFile
	cuaVerifyVendorFn  = verifyCuaVendorSignature
	cuaArchiveSpec     = cuaDriverSpec{
		version:       CuaDriverVersion,
		archiveName:   cuaDriverArchiveName,
		archiveURL:    cuaDriverArchiveURL,
		archiveSHA256: cuaDriverArchiveSHA256,
		binarySHA256:  cuaDriverBinarySHA256,
	}

	globalCuaHostMu sync.RWMutex
	globalCuaHost   *CuaDriverHost
)

type cuaDriverSpec struct {
	version       string
	archiveName   string
	archiveURL    string
	archiveSHA256 string
	binarySHA256  string
}

// GlobalCuaDriverHost returns the running process's cua-driver host (nil when not started).
func GlobalCuaDriverHost() *CuaDriverHost {
	globalCuaHostMu.RLock()
	defer globalCuaHostMu.RUnlock()
	return globalCuaHost
}

// SetGlobalCuaDriverHost registers the process-wide cua-driver host.
func SetGlobalCuaDriverHost(h *CuaDriverHost) {
	globalCuaHostMu.Lock()
	globalCuaHost = h
	globalCuaHostMu.Unlock()
}

// CuaDriverEndpoint describes a running embedded cua-driver daemon that MCP clients connect to.
type CuaDriverEndpoint struct {
	BinaryPath string
	SocketPath string
	Env        []string
	Generation uint64
}

// CuaMCPContent is one content block returned by a cua-driver MCP tool call.
type CuaMCPContent struct {
	Type     string `json:"type"`
	Text     string `json:"text,omitempty"`
	Data     string `json:"data,omitempty"`
	MimeType string `json:"mimeType,omitempty"`
}

// CuaMCPResult is the decoded response from a cua-driver MCP tools/call invocation.
type CuaMCPResult struct {
	Content           []CuaMCPContent `json:"content"`
	StructuredContent map[string]any  `json:"structuredContent,omitempty"`
	IsError           bool            `json:"isError,omitempty"`
	Text              string          `json:"-"`
}

// EnsureCuaDriver returns the verified cua-driver executable path for dataDir, installing it
// from the pinned release archive when missing or damaged. Vendor signatures are preserved.
func EnsureCuaDriver(dataDir string) (string, error) {
	if p := strings.TrimSpace(os.Getenv(cuaDriverPathEnv)); p != "" {
		if fileExists(p) {
			return p, nil
		}
		return "", fmt.Errorf("%s=%q does not exist", cuaDriverPathEnv, p)
	}
	if runtime.GOOS != "darwin" {
		return "", fmt.Errorf("embedded cua-driver is not supported on %s yet", runtime.GOOS)
	}
	if exe, err := installedProgramPath(); err == nil {
		if app, ok := AppBundleOf(exe); ok {
			bundled := filepath.Join(app, "Contents", "Helpers", cuaDriverBinaryName)
			if fileExists(bundled) {
				if err := verifyCuaBinaryFile(bundled, cuaArchiveSpec.binarySHA256); err != nil {
					return "", fmt.Errorf("bundled cua-driver failed verification: %w", err)
				}
				return bundled, nil
			}
		}
	}
	if strings.TrimSpace(dataDir) == "" {
		return "", errors.New("cua-driver: dataDir is required")
	}

	cuaDriverInstallMu.Lock()
	defer cuaDriverInstallMu.Unlock()

	spec := cuaArchiveSpec
	dst := cuaDriverBinPath(dataDir, spec.version)
	if fileExists(dst) {
		if err := verifyCuaBinaryFile(dst, spec.binarySHA256); err == nil {
			return dst, nil
		} else {
			slog.Warn("cua-driver: cached binary failed verification, reinstalling", "path", dst, "error", err)
			_ = os.Remove(dst)
		}
	}

	archive, err := cuaDownloadFn(spec.archiveURL)
	if err != nil {
		return "", fmt.Errorf("download cua-driver %s: %w", spec.version, err)
	}
	if err := verifySHA256Bytes(archive, spec.archiveSHA256, spec.archiveName); err != nil {
		return "", err
	}
	bin, err := extractNamed(archive, spec.archiveName, cuaDriverBinaryName)
	if err != nil {
		return "", fmt.Errorf("extract %s: %w", cuaDriverBinaryName, err)
	}
	if err := verifySHA256Bytes(bin, spec.binarySHA256, cuaDriverBinaryName); err != nil {
		return "", err
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return "", err
	}
	if err := AtomicWriteFile(dst, bin, 0o755); err != nil {
		return "", err
	}
	if err := cuaVerifyVendorFn(dst); err != nil {
		_ = os.Remove(dst)
		return "", err
	}
	return dst, nil
}

func cuaDriverBinPath(dataDir, version string) string {
	return filepath.Join(AgentToolsDir(dataDir), cuaDriverBinaryName, version, cuaDriverBinaryName)
}

func cuaDriverDataDir(dataDir string) string {
	return filepath.Join(dataDir, cuaDriverBinaryName)
}

func cuaDriverSocketPath(dataDir string) string {
	p := filepath.Join(dataDir, "run", "cua-driver.sock")
	if len(p) < cuaDriverMaxSunPath {
		return p
	}
	sum := sha256.Sum256([]byte(filepath.Clean(dataDir)))
	return filepath.Join(os.TempDir(), "bh-cua-"+hex.EncodeToString(sum[:6])+".sock")
}

func cuaDriverPIDPath(dataDir string) string {
	return filepath.Join(dataDir, "run", "cua-driver.pid")
}

func cuaDriverLogPath(dataDir string) string {
	return filepath.Join(dataDir, "logs", "cua-driver.log")
}

func verifySHA256Bytes(data []byte, wantHex, label string) error {
	sum := sha256.Sum256(data)
	got := hex.EncodeToString(sum[:])
	if !strings.EqualFold(got, wantHex) {
		return fmt.Errorf("%w for %s (got %s, want %s)", ErrUpdateChecksum, label, got, wantHex)
	}
	return nil
}

func verifyCuaBinaryFile(path, wantSHA256 string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if err := verifySHA256Bytes(data, wantSHA256, filepath.Base(path)); err != nil {
		return err
	}
	return cuaVerifyVendorFn(path)
}

func verifyCuaVendorSignature(path string) error {
	if runtime.GOOS != "darwin" {
		return nil
	}
	req := fmt.Sprintf(`identifier "%s" and certificate leaf[subject.OU] = "%s"`, cuaDriverBinaryName, cuaDriverVendorTeamID)
	out, err := exec.Command("/usr/bin/codesign", "--verify", "-R="+req, path).CombinedOutput()
	if err != nil {
		return fmt.Errorf("cua-driver signature verification failed: %w: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// cuaDriverEnv builds an isolated environment for Bothouse's embedded cua-driver processes:
// telemetry and update checks off, data directory scoped under dataDir, embedded TCC inheritance on.
func cuaDriverEnv(dataDir string, livenessStdin bool) []string {
	home := cuaDriverDataDir(dataDir)
	extra := []string{
		"CUA_DRIVER_EMBEDDED=1",
		"CUA_DRIVER_HOST_BUNDLE_ID=" + DesktopAppID,
		"CUA_DRIVER_RS_HOME=" + home,
		"XDG_CONFIG_HOME=" + filepath.Join(home, "config"),
		"XDG_DATA_HOME=" + filepath.Join(home, "data"),
		"XDG_CACHE_HOME=" + filepath.Join(home, "cache"),
		"CUA_DRIVER_RS_TELEMETRY_ENABLED=false",
		"CUA_TELEMETRY_ENABLED=false",
		"DO_NOT_TRACK=1",
		"CUA_DRIVER_RS_UPDATE_CHECK=false",
		"CUA_DRIVER_DISABLE_SCREENCAPTURE=1",
	}
	if livenessStdin {
		extra = append(extra, "CUA_DRIVER_PARENT_LIVENESS_STDIN=1")
	}
	return MergeEnv(os.Environ(), extra)
}

// CuaDriverHost supervises Bothouse's embedded `cua-driver serve --embedded` daemon and exposes
// a persistent MCP client for bridge computer-use and browser tools (#3205, #3206).
type CuaDriverHost struct {
	dataDir          string
	sockPath         string
	pidPath          string
	logPath          string
	skipDesktopCheck bool
	ensureBinFn      func(string) (string, error)
	probeSocketFn    func(string) bool

	stopOnce sync.Once
	done     chan struct{}
	loopDone chan struct{}

	mu         sync.Mutex
	cmd        *exec.Cmd
	stdin      io.WriteCloser
	exited     chan struct{}
	binPath    string
	env        []string
	generation uint64
	ready      bool
	lastErr    error
	readyCond  *sync.Cond

	mcpMu     sync.Mutex
	mcpClient *cuaMCPClient
}

// StartCuaDriverHost starts the background supervisor for the embedded cua-driver daemon.
// It returns immediately; binary download/verification and daemon startup happen asynchronously.
func StartCuaDriverHost(dataDir string) *CuaDriverHost {
	return newCuaDriverHost(dataDir, false, EnsureCuaDriver, dialUnixSocketReady)
}

func newCuaDriverHost(dataDir string, skipDesktopCheck bool, ensureBinFn func(string) (string, error), probeSocketFn func(string) bool) *CuaDriverHost {
	h := &CuaDriverHost{
		dataDir:          dataDir,
		sockPath:         cuaDriverSocketPath(dataDir),
		pidPath:          cuaDriverPIDPath(dataDir),
		logPath:          cuaDriverLogPath(dataDir),
		skipDesktopCheck: skipDesktopCheck,
		ensureBinFn:      ensureBinFn,
		probeSocketFn:    probeSocketFn,
		done:             make(chan struct{}),
		loopDone:         make(chan struct{}),
	}
	h.readyCond = sync.NewCond(&h.mu)
	go h.supervise()
	return h
}

func dialUnixSocketReady(sockPath string) bool {
	c, err := net.DialTimeout("unix", sockPath, 300*time.Millisecond)
	if err != nil {
		return false
	}
	_ = c.Close()
	return true
}

// Running reports whether the embedded cua-driver daemon is alive and accepting connections.
func (h *CuaDriverHost) Running() bool {
	if h == nil {
		return false
	}
	h.mu.Lock()
	ready := h.ready
	exited := h.exited
	sock := h.sockPath
	h.mu.Unlock()
	if !ready || exited == nil {
		return false
	}
	select {
	case <-exited:
		return false
	default:
	}
	return h.probeSocketFn(sock)
}

// Endpoint returns the active daemon endpoint if it is currently running.
func (h *CuaDriverHost) Endpoint() (CuaDriverEndpoint, bool) {
	if !h.Running() {
		return CuaDriverEndpoint{}, false
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	return CuaDriverEndpoint{
		BinaryPath: h.binPath,
		SocketPath: h.sockPath,
		Env:        append([]string(nil), h.env...),
		Generation: h.generation,
	}, true
}

// EnsureReady waits until the embedded cua-driver daemon is accepting connections or ctx expires.
func (h *CuaDriverHost) EnsureReady(ctx context.Context) (CuaDriverEndpoint, error) {
	if h == nil {
		if !IsDesktop() {
			return CuaDriverEndpoint{}, ErrDesktopRequired
		}
		return CuaDriverEndpoint{}, errors.New("cua-driver host is not started")
	}
	if !h.skipDesktopCheck && !IsDesktop() {
		return CuaDriverEndpoint{}, ErrDesktopRequired
	}
	if !h.skipDesktopCheck && runtime.GOOS != "darwin" {
		return CuaDriverEndpoint{}, fmt.Errorf("embedded cua-driver is not supported on %s yet", runtime.GOOS)
	}

	stopWatch := context.AfterFunc(ctx, func() {
		h.mu.Lock()
		h.readyCond.Broadcast()
		h.mu.Unlock()
	})
	defer stopWatch()

	h.mu.Lock()
	for {
		if h.ready && h.exited != nil {
			select {
			case <-h.exited:
			default:
				ep := CuaDriverEndpoint{
					BinaryPath: h.binPath,
					SocketPath: h.sockPath,
					Env:        append([]string(nil), h.env...),
					Generation: h.generation,
				}
				h.mu.Unlock()
				if h.probeSocketFn(ep.SocketPath) {
					return ep, nil
				}
				h.mu.Lock()
			}
		}
		select {
		case <-h.done:
			h.mu.Unlock()
			return CuaDriverEndpoint{}, errors.New("cua-driver host stopped")
		default:
		}
		if err := ctx.Err(); err != nil {
			last := h.lastErr
			h.mu.Unlock()
			if last != nil {
				return CuaDriverEndpoint{}, fmt.Errorf("cua-driver not ready (%w): %v", err, last)
			}
			return CuaDriverEndpoint{}, fmt.Errorf("cua-driver not ready: %w", err)
		}
		h.readyCond.Wait()
	}
}

// Stop terminates the MCP proxy and embedded cua-driver daemon cleanly.
func (h *CuaDriverHost) Stop() {
	if h == nil {
		return
	}
	h.stopOnce.Do(func() {
		close(h.done)
		h.closeMCPClient()
		h.mu.Lock()
		h.readyCond.Broadcast()
		h.mu.Unlock()
		<-h.loopDone
	})
}

func (h *CuaDriverHost) supervise() {
	defer close(h.loopDone)
	var backoff time.Duration
	for {
		select {
		case <-h.done:
			h.stopChild()
			return
		default:
		}
		if !h.skipDesktopCheck && (!IsDesktop() || runtime.GOOS != "darwin") {
			h.setError(ErrDesktopRequired)
			return
		}

		bin, err := h.ensureBinFn(h.dataDir)
		if err != nil {
			h.setError(err)
			slog.Warn("cua-driver: prepare binary failed", "error", err)
			backoff = nextBackoff(backoff)
			if !h.sleepDone(backoff) {
				return
			}
			continue
		}

		startedAt := time.Now()
		exited, err := h.startChild(bin)
		if err != nil {
			h.setError(err)
			slog.Warn("cua-driver: start failed", "error", err)
			backoff = nextBackoff(backoff)
			if !h.sleepDone(backoff) {
				return
			}
			continue
		}

		if h.waitSocketReady(exited) {
			backoff = 0
			h.mu.Lock()
			h.ready = true
			h.lastErr = nil
			h.readyCond.Broadcast()
			h.mu.Unlock()
			slog.Info("cua-driver: embedded host ready", "socket", h.sockPath, "generation", h.generation)
		}

		select {
		case <-h.done:
			h.stopChild()
			return
		case <-exited:
			h.closeMCPClient()
			h.mu.Lock()
			h.ready = false
			if h.lastErr == nil {
				h.lastErr = errors.New("cua-driver daemon exited unexpectedly")
			}
			h.readyCond.Broadcast()
			h.mu.Unlock()
			if time.Since(startedAt) >= cuaDriverQuickExit {
				backoff = time.Second
			} else {
				backoff = nextBackoff(backoff)
			}
			slog.Warn("cua-driver: daemon exited; restarting", "in", backoff, "log", h.logPath)
			if !h.sleepDone(backoff) {
				return
			}
		}
	}
}

func nextBackoff(cur time.Duration) time.Duration {
	if cur <= 0 {
		return time.Second
	}
	cur *= 2
	if cur > cuaDriverMaxBackoff {
		return cuaDriverMaxBackoff
	}
	return cur
}

func (h *CuaDriverHost) sleepDone(d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-h.done:
		return false
	case <-t.C:
		return true
	}
}

func (h *CuaDriverHost) setError(err error) {
	h.mu.Lock()
	h.ready = false
	h.lastErr = err
	h.readyCond.Broadcast()
	h.mu.Unlock()
}

func (h *CuaDriverHost) startChild(bin string) (chan struct{}, error) {
	if err := os.MkdirAll(filepath.Dir(h.sockPath), 0o755); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(h.pidPath), 0o755); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(filepath.Dir(h.logPath), 0o755); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(cuaDriverDataDir(h.dataDir), 0o755); err != nil {
		return nil, err
	}
	_ = os.Remove(h.sockPath)

	logf, err := os.OpenFile(h.logPath, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return nil, err
	}
	args := []string{
		"serve",
		"--embedded",
		"--socket", h.sockPath,
		"--pid-file", h.pidPath,
		"--host-bundle-id", DesktopAppID,
		"--no-permissions-gate",
	}
	cmd := exec.Command(bin, args...)
	cmd.Env = cuaDriverEnv(h.dataDir, true)
	cmd.Stdout = logf
	cmd.Stderr = logf
	hideWindow(cmd)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		_ = logf.Close()
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		_ = logf.Close()
		return nil, err
	}
	_ = logf.Close() // child holds its own descriptor

	exited := make(chan struct{})
	h.mu.Lock()
	h.cmd = cmd
	h.stdin = stdin
	h.exited = exited
	h.binPath = bin
	h.env = cuaDriverEnv(h.dataDir, false)
	h.generation++
	h.ready = false
	h.mu.Unlock()

	go func() {
		waitErr := cmd.Wait()
		h.mu.Lock()
		if waitErr != nil {
			h.lastErr = fmt.Errorf("cua-driver exited: %w", waitErr)
		}
		h.ready = false
		h.readyCond.Broadcast()
		h.mu.Unlock()
		close(exited)
	}()
	return exited, nil
}

func (h *CuaDriverHost) waitSocketReady(exited chan struct{}) bool {
	deadline := time.Now().Add(cuaDriverStartTimeout)
	for time.Now().Before(deadline) {
		select {
		case <-h.done:
			return false
		case <-exited:
			return false
		default:
		}
		if h.probeSocketFn(h.sockPath) {
			return true
		}
		if !h.sleepDone(cuaDriverPollInterval) {
			return false
		}
	}
	h.setError(fmt.Errorf("cua-driver socket %s did not become ready within %s", h.sockPath, cuaDriverStartTimeout))
	h.stopChild()
	return false
}

func (h *CuaDriverHost) stopChild() {
	h.mu.Lock()
	cmd := h.cmd
	stdin := h.stdin
	exited := h.exited
	h.cmd = nil
	h.stdin = nil
	h.ready = false
	h.readyCond.Broadcast()
	h.mu.Unlock()

	if stdin != nil {
		_ = stdin.Close()
	}
	if cmd != nil && cmd.Process != nil && exited != nil {
		select {
		case <-exited:
		case <-time.After(1500 * time.Millisecond):
			_ = cmd.Process.Signal(syscall.SIGTERM)
			select {
			case <-exited:
			case <-time.After(1500 * time.Millisecond):
				_ = cmd.Process.Kill()
				<-exited
			}
		}
	}
	_ = os.Remove(h.sockPath)
	_ = os.Remove(h.pidPath)
}

// CallTool executes one cua-driver MCP tool through the host's persistent embedded MCP proxy.
func (h *CuaDriverHost) CallTool(ctx context.Context, tool string, args any) (CuaMCPResult, error) {
	ep, err := h.EnsureReady(ctx)
	if err != nil {
		return CuaMCPResult{}, err
	}
	client, err := h.getOrCreateMCPClient(ctx, ep)
	if err != nil {
		return CuaMCPResult{}, err
	}
	return client.callTool(ctx, tool, args)
}

func (h *CuaDriverHost) getOrCreateMCPClient(ctx context.Context, ep CuaDriverEndpoint) (*cuaMCPClient, error) {
	h.mcpMu.Lock()
	defer h.mcpMu.Unlock()
	if h.mcpClient != nil && h.mcpClient.generation == ep.Generation && h.mcpClient.alive() {
		return h.mcpClient, nil
	}
	if h.mcpClient != nil {
		h.mcpClient.close()
		h.mcpClient = nil
	}
	client, err := startCuaMCPClient(ctx, ep)
	if err != nil {
		return nil, err
	}
	h.mcpClient = client
	return client, nil
}

func (h *CuaDriverHost) closeMCPClient() {
	h.mcpMu.Lock()
	c := h.mcpClient
	h.mcpClient = nil
	h.mcpMu.Unlock()
	if c != nil {
		c.close()
	}
}

// cuaMCPClient holds one persistent `cua-driver mcp --embedded --socket <sock>` stdio JSON-RPC session.
type cuaMCPClient struct {
	generation uint64
	cmd        *exec.Cmd
	stdin      io.WriteCloser
	writeMu    sync.Mutex
	pendingMu  sync.Mutex
	pending    map[int64]chan cuaRPCResponse
	nextID     atomic.Int64
	done       chan struct{}
	closeOnce  sync.Once
}

type cuaRPCResponse struct {
	ID     json.RawMessage `json:"id"`
	Result json.RawMessage `json:"result,omitempty"`
	Error  *struct {
		Code    int    `json:"code"`
		Message string `json:"message"`
	} `json:"error,omitempty"`
}

func startCuaMCPClient(ctx context.Context, ep CuaDriverEndpoint) (*cuaMCPClient, error) {
	args := []string{
		"mcp",
		"--embedded",
		"--socket", ep.SocketPath,
		"--host-bundle-id", DesktopAppID,
	}
	cmd := exec.Command(ep.BinaryPath, args...)
	cmd.Env = ep.Env
	hideWindow(cmd)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return nil, err
	}
	var stderrBuf bytes.Buffer
	cmd.Stderr = &stderrBuf
	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		return nil, fmt.Errorf("start cua-driver mcp: %w", err)
	}
	c := &cuaMCPClient{
		generation: ep.Generation,
		cmd:        cmd,
		stdin:      stdin,
		pending:    make(map[int64]chan cuaRPCResponse),
		done:       make(chan struct{}),
	}
	go c.readLoop(stdout)
	go func() {
		_ = cmd.Wait()
		c.close()
	}()

	if _, err := c.rpc(ctx, "initialize", map[string]any{
		"protocolVersion": "2025-06-18",
		"capabilities":    map[string]any{},
		"clientInfo":      map[string]any{"name": "bothouse", "version": CurrentVersion},
	}); err != nil {
		c.close()
		msg := strings.TrimSpace(stderrBuf.String())
		if msg != "" {
			return nil, fmt.Errorf("cua-driver mcp initialize: %w: %s", err, msg)
		}
		return nil, fmt.Errorf("cua-driver mcp initialize: %w", err)
	}
	_ = c.notify("notifications/initialized")
	return c, nil
}

func (c *cuaMCPClient) alive() bool {
	select {
	case <-c.done:
		return false
	default:
		return true
	}
}

func (c *cuaMCPClient) close() {
	c.closeOnce.Do(func() {
		close(c.done)
		_ = c.stdin.Close()
		if c.cmd.Process != nil {
			_ = c.cmd.Process.Kill()
		}
		c.pendingMu.Lock()
		for id, ch := range c.pending {
			close(ch)
			delete(c.pending, id)
		}
		c.pendingMu.Unlock()
	})
}

func (c *cuaMCPClient) readLoop(r io.Reader) {
	defer c.close()
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64*1024), 16*1024*1024)
	for sc.Scan() {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		var resp cuaRPCResponse
		if json.Unmarshal(line, &resp) != nil || len(resp.ID) == 0 {
			continue
		}
		var id int64
		if json.Unmarshal(resp.ID, &id) != nil {
			continue
		}
		c.pendingMu.Lock()
		ch := c.pending[id]
		delete(c.pending, id)
		c.pendingMu.Unlock()
		if ch != nil {
			ch <- resp
		}
	}
}

func (c *cuaMCPClient) writeJSON(v any) error {
	b, err := json.Marshal(v)
	if err != nil {
		return err
	}
	b = append(b, '\n')
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	_, err = c.stdin.Write(b)
	return err
}

func (c *cuaMCPClient) notify(method string) error {
	return c.writeJSON(map[string]any{
		"jsonrpc": "2.0",
		"method":  method,
	})
}

func (c *cuaMCPClient) rpc(ctx context.Context, method string, params any) (json.RawMessage, error) {
	id := c.nextID.Add(1)
	ch := make(chan cuaRPCResponse, 1)
	c.pendingMu.Lock()
	if !c.alive() {
		c.pendingMu.Unlock()
		return nil, errors.New("cua-driver mcp connection closed")
	}
	c.pending[id] = ch
	c.pendingMu.Unlock()

	if err := c.writeJSON(map[string]any{
		"jsonrpc": "2.0",
		"id":      id,
		"method":  method,
		"params":  params,
	}); err != nil {
		c.pendingMu.Lock()
		delete(c.pending, id)
		c.pendingMu.Unlock()
		return nil, err
	}

	select {
	case resp, ok := <-ch:
		if !ok {
			return nil, errors.New("cua-driver mcp exited before answering")
		}
		if resp.Error != nil {
			return nil, fmt.Errorf("cua-driver mcp error (%d): %s", resp.Error.Code, resp.Error.Message)
		}
		return resp.Result, nil
	case <-c.done:
		return nil, errors.New("cua-driver mcp connection closed")
	case <-ctx.Done():
		c.pendingMu.Lock()
		delete(c.pending, id)
		c.pendingMu.Unlock()
		return nil, ctx.Err()
	}
}

func (c *cuaMCPClient) callTool(ctx context.Context, tool string, args any) (CuaMCPResult, error) {
	if args == nil {
		args = map[string]any{}
	}
	raw, err := c.rpc(ctx, "tools/call", map[string]any{
		"name":      tool,
		"arguments": args,
	})
	if err != nil {
		return CuaMCPResult{}, err
	}
	var res CuaMCPResult
	if err := json.Unmarshal(raw, &res); err != nil {
		return CuaMCPResult{}, fmt.Errorf("decode cua-driver tool result: %w", err)
	}
	var texts []string
	for _, block := range res.Content {
		if block.Type == "text" && strings.TrimSpace(block.Text) != "" {
			texts = append(texts, block.Text)
		}
	}
	res.Text = strings.Join(texts, "\n")
	return res, nil
}
