package core

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

const (
	// CuaDriverVersion pins the embedded cua-driver release tested with Bothouse.
	CuaDriverVersion = "0.73.7"

	cuaDriverBinaryName         = "cua-driver"
	cuaDriverWinBinaryName      = "cua-driver.exe"
	cuaDriverVendorTeamID       = "YCK386LBJ7"
	cuaDriverArchiveBaseURL     = "https://github.com/trycua/cua/releases/download/cua-driver-rs-v" + CuaDriverVersion + "/"
	cuaDriverDarwinArchiveName  = "cua-driver-rs-0.73.7-darwin-universal-binary.tar.gz"
	cuaDriverDarwinArchiveSHA   = "5a20e20d1decb87a411edbc9bacc5da3496761abd09033a50fba56fe5876c9b9"
	cuaDriverDarwinBinarySHA    = "3bca0ed6c628c17e58d0d4fdb14b9a73defdc573994da4aac02513b80e773b05"
	cuaDriverWinAMD64Archive    = "cua-driver-rs-0.73.7-windows-x86_64-binary.zip"
	cuaDriverWinAMD64ArchiveSHA = "6c631eabe1504c613d16567a2df245c441a7f37f11ca7818416e5085f9b2d8c3"
	cuaDriverWinAMD64BinarySHA  = "343d6e7667e2851e3c914c43bbdc9589220c9369e686665595c49f868e185042"
	cuaDriverWinARM64Archive    = "cua-driver-rs-0.73.7-windows-arm64-binary.zip"
	cuaDriverWinARM64ArchiveSHA = "61699be20963de8b535d60717da7c5205e416656da2d4e112dd13ccf46590190"
	cuaDriverWinARM64BinarySHA  = "a5347f729c59f60bce890511d5f0a8bda6864a66c130a554d1d4e75b742640d8"
	cuaDriverPathEnv            = "BOTHOUSE_CUA_DRIVER_PATH"
	cuaDriverMaxSunPath         = 100 // Source: macOS sockaddr_un.sun_path limit is 104 bytes
	cuaDriverStartTimeout       = 15 * time.Second
	cuaDriverMaxBackoff         = 30 * time.Second // Source: matches gateMaxBackoff in embed_proc.go
	cuaDriverQuickExit          = 5 * time.Second
	cuaDriverPollInterval       = 50 * time.Millisecond
	// 来源：沿用原 cua_driver.go stopChild 的 stdin 关闭/SIGTERM 宽限等待时长。
	cuaDriverStopGrace = 1500 * time.Millisecond
)

var (
	cuaDriverInstallMu sync.Mutex
	cuaDownloadFn      = func(url string) ([]byte, error) { return Download(url, 0) }
	cuaVerifyVendorFn  = verifyCuaVendorSignature
	cuaSpecFor         = defaultCuaDriverSpec

	globalCuaHostMu sync.RWMutex
	globalCuaHost   *CuaDriverHost
)

type cuaDriverSpec struct {
	version       string
	binaryName    string
	archiveName   string
	archiveURL    string
	archiveSHA256 string
	binarySHA256  string
}

func defaultCuaDriverSpec(goos, goarch string) (cuaDriverSpec, bool) {
	switch goos {
	case "darwin":
		return cuaDriverSpec{
			version:       CuaDriverVersion,
			binaryName:    cuaDriverBinaryName,
			archiveName:   cuaDriverDarwinArchiveName,
			archiveURL:    cuaDriverArchiveBaseURL + cuaDriverDarwinArchiveName,
			archiveSHA256: cuaDriverDarwinArchiveSHA,
			binarySHA256:  cuaDriverDarwinBinarySHA,
		}, true
	case "windows":
		switch goarch {
		case "amd64":
			return cuaDriverSpec{
				version:       CuaDriverVersion,
				binaryName:    cuaDriverWinBinaryName,
				archiveName:   cuaDriverWinAMD64Archive,
				archiveURL:    cuaDriverArchiveBaseURL + cuaDriverWinAMD64Archive,
				archiveSHA256: cuaDriverWinAMD64ArchiveSHA,
				binarySHA256:  cuaDriverWinAMD64BinarySHA,
			}, true
		case "arm64":
			return cuaDriverSpec{
				version:       CuaDriverVersion,
				binaryName:    cuaDriverWinBinaryName,
				archiveName:   cuaDriverWinARM64Archive,
				archiveURL:    cuaDriverArchiveBaseURL + cuaDriverWinARM64Archive,
				archiveSHA256: cuaDriverWinARM64ArchiveSHA,
				binarySHA256:  cuaDriverWinARM64BinarySHA,
			}, true
		}
	}
	return cuaDriverSpec{}, false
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
type CuaMCPContent = MCPContent

// CuaMCPResult is the decoded response from a cua-driver MCP tools/call invocation.
type CuaMCPResult = MCPToolResult

// EnsureCuaDriver returns the verified cua-driver executable path for dataDir, installing it
// from the pinned release archive when missing or damaged. Vendor signatures are preserved.
func EnsureCuaDriver(dataDir string) (string, error) {
	if p := strings.TrimSpace(os.Getenv(cuaDriverPathEnv)); p != "" {
		if fileExists(p) {
			return p, nil
		}
		return "", fmt.Errorf("%s=%q does not exist", cuaDriverPathEnv, p)
	}
	spec, ok := cuaSpecFor(runtime.GOOS, runtime.GOARCH)
	if !ok {
		return "", fmt.Errorf("embedded cua-driver is not supported on %s/%s yet", runtime.GOOS, runtime.GOARCH)
	}
	if runtime.GOOS == "darwin" {
		if exe, err := installedProgramPath(); err == nil {
			if app, ok := appBundleOf(exe); ok {
				bundled := filepath.Join(app, "Contents", "Helpers", spec.binaryName)
				if fileExists(bundled) {
					if err := verifyCuaBinaryFile(bundled, spec.binarySHA256); err != nil {
						return "", fmt.Errorf("bundled cua-driver failed verification: %w", err)
					}
					return bundled, nil
				}
			}
		}
	}
	if strings.TrimSpace(dataDir) == "" {
		return "", errors.New("cua-driver: dataDir is required")
	}

	cuaDriverInstallMu.Lock()
	defer cuaDriverInstallMu.Unlock()

	dst := cuaDriverBinPath(dataDir, spec.version, spec.binaryName)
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
	if err := extractCuaArchive(archive, spec.archiveName, filepath.Dir(dst), spec.binaryName, spec.binarySHA256); err != nil {
		return "", err
	}
	if runtime.GOOS == "darwin" {
		if err := cuaVerifyVendorFn(dst); err != nil {
			_ = os.Remove(dst)
			return "", err
		}
	}
	return dst, nil
}

func cuaDriverBinPath(dataDir, version, binaryName string) string {
	return filepath.Join(AgentToolsDir(dataDir), cuaDriverBinaryName, version, binaryName)
}

func extractCuaArchive(archive []byte, archiveName, dstDir, mainBinName, mainBinSHA256 string) error {
	files, err := readArchiveFiles(archive, archiveName)
	if err != nil {
		return fmt.Errorf("extract %s: %w", mainBinName, err)
	}
	mainRel := ""
	for rel := range files {
		if rel == mainBinName {
			mainRel = rel
			break
		}
		if mainRel == "" && filepath.Base(rel) == mainBinName {
			mainRel = rel
		}
	}
	if mainRel == "" {
		return fmt.Errorf("extract %s: %s not found in %s", mainBinName, mainBinName, archiveName)
	}
	mainData := files[mainRel]
	if err := verifySHA256Bytes(mainData, mainBinSHA256, mainBinName); err != nil {
		return err
	}
	if err := os.MkdirAll(dstDir, 0o755); err != nil {
		return err
	}
	for rel, data := range files {
		if rel == mainRel {
			continue
		}
		out := filepath.Join(dstDir, rel)
		if err := os.MkdirAll(filepath.Dir(out), 0o755); err != nil {
			return err
		}
		if err := AtomicWriteFile(out, data, 0o755); err != nil {
			return err
		}
	}
	// Write the main executable last so cache hit implies companion files were extracted.
	return AtomicWriteFile(filepath.Join(dstDir, mainBinName), mainData, 0o755)
}

func readArchiveFiles(data []byte, archiveName string) (map[string][]byte, error) {
	files := map[string][]byte{}
	if strings.HasSuffix(archiveName, ".zip") {
		r, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
		if err != nil {
			return nil, err
		}
		for _, f := range r.File {
			if f.FileInfo().IsDir() {
				continue
			}
			rel, err := cleanArchiveRelPath(f.Name)
			if err != nil {
				return nil, err
			}
			rc, err := f.Open()
			if err != nil {
				return nil, err
			}
			b, err := io.ReadAll(rc)
			_ = rc.Close()
			if err != nil {
				return nil, err
			}
			files[rel] = b
		}
		return files, nil
	}
	gr, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return nil, err
	}
	defer gr.Close()
	tr := tar.NewReader(gr)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			return files, nil
		}
		if err != nil {
			return nil, err
		}
		if hdr.Typeflag != tar.TypeReg {
			continue
		}
		rel, err := cleanArchiveRelPath(hdr.Name)
		if err != nil {
			return nil, err
		}
		b, err := io.ReadAll(tr)
		if err != nil {
			return nil, err
		}
		files[rel] = b
	}
}

func cleanArchiveRelPath(name string) (string, error) {
	slashed := strings.ReplaceAll(strings.TrimSpace(name), "\\", "/")
	if strings.HasPrefix(slashed, "/") || (len(slashed) >= 2 && slashed[1] == ':') {
		return "", fmt.Errorf("unsafe archive path %q", name)
	}
	clean := filepath.Clean(filepath.FromSlash(slashed))
	if clean == "." || clean == ".." || filepath.IsAbs(clean) || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("unsafe archive path %q", name)
	}
	return clean, nil
}

func cuaDriverDataDir(dataDir string) string {
	return filepath.Join(dataDir, cuaDriverBinaryName)
}

func cuaDriverSocketPath(dataDir string) string {
	return cuaDriverSocketPathFor(runtime.GOOS, dataDir)
}

func cuaDriverSocketPathFor(goos, dataDir string) string {
	sum := sha256.Sum256([]byte(filepath.Clean(dataDir)))
	if goos == "windows" {
		return `\\.\pipe\bh-cua-` + hex.EncodeToString(sum[:6])
	}
	p := filepath.Join(dataDir, "run", "cua-driver.sock")
	if len(p) < cuaDriverMaxSunPath {
		return p
	}
	return filepath.Join(os.TempDir(), "bh-cua-"+hex.EncodeToString(sum[:6])+".sock")
}

func isWindowsNamedPipe(p string) bool {
	return strings.HasPrefix(strings.ToLower(strings.TrimSpace(p)), `\\.\pipe\`)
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
	if runtime.GOOS == "darwin" {
		return cuaVerifyVendorFn(path)
	}
	return nil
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
		"HOME=" + home,
		"USERPROFILE=" + home,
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

	mu sync.Mutex
	supervisedChild
	binPath    string
	env        []string
	generation uint64
	ready      bool
	lastErr    error
	readyCond  *sync.Cond

	mcpMu         sync.Mutex
	mcpClient     *stdioMCPClient
	mcpGeneration uint64
}

// StartCuaDriverHost starts the background supervisor for the embedded cua-driver daemon.
// It returns immediately; binary download/verification and daemon startup happen asynchronously.
func StartCuaDriverHost(dataDir string) *CuaDriverHost {
	return newCuaDriverHost(dataDir, false, EnsureCuaDriver, dialCuaEndpointReady)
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
	if !h.skipDesktopCheck {
		if !IsDesktop() {
			return CuaDriverEndpoint{}, ErrDesktopRequired
		}
		if _, ok := cuaSpecFor(runtime.GOOS, runtime.GOARCH); !ok {
			return CuaDriverEndpoint{}, fmt.Errorf("embedded cua-driver is not supported on %s/%s yet", runtime.GOOS, runtime.GOARCH)
		}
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
	runSupervisedLoop(h.done, nil, func() <-chan struct{} {
		h.mu.Lock()
		exited := h.exited
		h.mu.Unlock()
		return exited
	}, cuaDriverMaxBackoff, func() (time.Duration, bool) {
		h.mu.Lock()
		child := h.supervisedChild
		h.mu.Unlock()
		if child.cmd != nil {
			select {
			case <-child.exited:
				h.closeMCPClient()
				h.mu.Lock()
				h.supervisedChild = supervisedChild{}
				h.ready = false
				if h.lastErr == nil {
					h.lastErr = errors.New("cua-driver daemon exited unexpectedly")
				}
				h.readyCond.Broadcast()
				h.mu.Unlock()
				if time.Since(child.started) >= cuaDriverQuickExit {
					backoff = time.Second
				} else {
					backoff = nextProcBackoff(backoff, cuaDriverMaxBackoff)
				}
				slog.Warn("cua-driver: daemon exited; restarting", "in", backoff, "log", h.logPath)
				return backoff, false
			default:
				return cuaDriverMaxBackoff, false
			}
		}
		if !h.skipDesktopCheck {
			if !IsDesktop() {
				h.setError(ErrDesktopRequired)
				return 0, true
			}
			if _, ok := cuaSpecFor(runtime.GOOS, runtime.GOARCH); !ok {
				h.setError(fmt.Errorf("embedded cua-driver is not supported on %s/%s yet", runtime.GOOS, runtime.GOARCH))
				return 0, true
			}
		}

		bin, err := h.ensureBinFn(h.dataDir)
		if err != nil {
			h.setError(err)
			slog.Warn("cua-driver: prepare binary failed", "error", err)
			backoff = nextProcBackoff(backoff, cuaDriverMaxBackoff)
			return backoff, false
		}

		exited, err := h.startChild(bin)
		if err != nil {
			h.setError(err)
			slog.Warn("cua-driver: start failed", "error", err)
			backoff = nextProcBackoff(backoff, cuaDriverMaxBackoff)
			return backoff, false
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
		return cuaDriverMaxBackoff, false
	})
	h.stopChild()
}

func (h *CuaDriverHost) setError(err error) {
	h.mu.Lock()
	h.ready = false
	h.lastErr = err
	h.readyCond.Broadcast()
	h.mu.Unlock()
}

func (h *CuaDriverHost) startChild(bin string) (chan struct{}, error) {
	dirs := []string{
		filepath.Dir(h.pidPath),
		cuaDriverDataDir(h.dataDir),
	}
	if !isWindowsNamedPipe(h.sockPath) {
		dirs = append(dirs, filepath.Dir(h.sockPath))
		_ = os.Remove(h.sockPath)
	}
	for _, dir := range dirs {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, err
		}
	}

	args := []string{
		"serve",
		"--embedded",
		"--socket", h.sockPath,
		"--pid-file", h.pidPath,
		"--host-bundle-id", DesktopAppID,
		"--no-permissions-gate",
	}
	child, err := startSupervisedChild(bin, args, cuaDriverEnv(h.dataDir, true), "", h.logPath, func(waitErr error) {
		h.mu.Lock()
		if waitErr != nil {
			h.lastErr = fmt.Errorf("cua-driver exited: %w", waitErr)
		}
		h.ready = false
		h.readyCond.Broadcast()
		h.mu.Unlock()
	})
	if err != nil {
		return nil, err
	}

	h.mu.Lock()
	h.supervisedChild = child
	h.binPath = bin
	h.env = cuaDriverEnv(h.dataDir, false)
	h.generation++
	h.ready = false
	h.mu.Unlock()
	return child.exited, nil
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
		if !sleepOrDone(h.done, cuaDriverPollInterval) {
			return false
		}
	}
	h.setError(fmt.Errorf("cua-driver socket %s did not become ready within %s", h.sockPath, cuaDriverStartTimeout))
	h.stopChild()
	return false
}

func (h *CuaDriverHost) stopChild() {
	h.mu.Lock()
	child := h.supervisedChild
	h.supervisedChild = supervisedChild{}
	h.ready = false
	h.readyCond.Broadcast()
	h.mu.Unlock()

	child.stop(cuaDriverStopGrace, cuaDriverStopSignal())
	if !isWindowsNamedPipe(h.sockPath) {
		_ = os.Remove(h.sockPath)
	}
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

func (h *CuaDriverHost) getOrCreateMCPClient(ctx context.Context, ep CuaDriverEndpoint) (*stdioMCPClient, error) {
	h.mcpMu.Lock()
	defer h.mcpMu.Unlock()
	if h.mcpClient != nil && h.mcpGeneration == ep.Generation && h.mcpClient.alive() {
		return h.mcpClient, nil
	}
	if h.mcpClient != nil {
		h.mcpClient.close()
		h.mcpClient = nil
		h.mcpGeneration = 0
	}
	client, err := startStdioMCPClient(ctx, stdioMCPConfig{
		Label: "cua-driver mcp",
		Bin:   ep.BinaryPath,
		Args: []string{
			"mcp",
			"--embedded",
			"--socket", ep.SocketPath,
			"--host-bundle-id", DesktopAppID,
		},
		Env:        ep.Env,
		HideWindow: true,
	})
	if err != nil {
		return nil, err
	}
	h.mcpClient = client
	h.mcpGeneration = ep.Generation
	return client, nil
}

func (h *CuaDriverHost) closeMCPClient() {
	h.mcpMu.Lock()
	c := h.mcpClient
	h.mcpClient = nil
	h.mcpGeneration = 0
	h.mcpMu.Unlock()
	if c != nil {
		c.close()
	}
}
