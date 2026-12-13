package core

// Computer use driver host (#3205 B): the bridge starts and watches one resident cua-driver
// (https://github.com/trycua/cua, MIT) and forwards the computer tool's calls to it.
//
//   - Off until installed. The driver is not in the release bundle. `bothouse computer install`
//     downloads the pinned release, checks its SHA-256 and unpacks it under the bridge's data
//     folder; until then the computer tool is not listed and nothing starts.
//   - Desktop only (IsDesktopApp). The bridge program itself starts the driver with --embedded
//     (never through `open`), so macOS counts Accessibility and Screen Recording against
//     Bothouse (ai.bothouse.desktop): the user grants them to Bothouse once, and a reinstall or
//     update of Bothouse or of the driver keeps them.
//   - The vendor's signature is kept: the files are unpacked as released and never re-signed.
//   - Telemetry and update checks are off, and the driver's data folder is the bridge's own
//     (HOME and CUA_* point there), so a driver the user installed on their own is not touched.
//   - The driver runs one action at a time itself; the bridge keeps no queue of its own.

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

// ComputerDriverVersion is the pinned cua-driver release (GitHub tag cua-driver-rs-v<version>).
const ComputerDriverVersion = "0.73.7"

// computerDriverHostBundleID is reported to the driver as its host (check_permissions shows it).
const computerDriverHostBundleID = "ai.bothouse.desktop"

type computerDriverPackage struct {
	URL    string
	SHA256 string
}

// computerDriverPackages are the pinned release archives by GOARCH (macOS only). The checksums
// are the release's published asset digests.
var computerDriverPackages = map[string]computerDriverPackage{
	"arm64": {
		URL:    "https://github.com/trycua/cua/releases/download/cua-driver-rs-v0.73.7/cua-driver-rs-0.73.7-darwin-arm64.tar.gz",
		SHA256: "6606a4c3fc9915f704f72d930ec4282851ebf0478a9ae786371d180e96e3f417",
	},
	"amd64": {
		URL:    "https://github.com/trycua/cua/releases/download/cua-driver-rs-v0.73.7/cua-driver-rs-0.73.7-darwin-x86_64.tar.gz",
		SHA256: "636ba400da679d391abb5434bb58381e179b5829a493b4ee56834f70b275eb2e",
	},
}

// errComputerNeedsDesktop is what a command-line bridge answers: it has no app identity that
// macOS could grant the permissions to.
var errComputerNeedsDesktop = errors.New("computer use needs the Bothouse desktop app on macOS; " +
	"a bridge installed from the command line cannot get the system permissions it needs")

// ComputerDriverRoot is <data dir>/tools/cua-driver: the installed driver and its data folder.
// Deleting it (the uninstaller deletes the whole data folder) removes everything the driver left.
func ComputerDriverRoot(dataDir string) string {
	return filepath.Join(dataDir, "tools", "cua-driver")
}

func computerDriverDir(dataDir string) string {
	return filepath.Join(ComputerDriverRoot(dataDir), ComputerDriverVersion)
}

// computerDriverHome is the driver's own data folder (config, caches, telemetry id).
func computerDriverHome(dataDir string) string {
	return filepath.Join(ComputerDriverRoot(dataDir), "home")
}

func computerDriverBin(dataDir string) string {
	return filepath.Join(computerDriverDir(dataDir), "cua-driver")
}

// computerDriverMarker holds the checksum of the archive the installed files came from.
func computerDriverMarker(dataDir string) string {
	return filepath.Join(computerDriverDir(dataDir), ".bothouse-sha256")
}

// computerDriverSocket is the resident driver's socket. It is short on purpose: a unix socket
// path is limited to 104 bytes on macOS.
func computerDriverSocket(dataDir string) string {
	return filepath.Join(dataDir, "run", "cua.sock")
}

// ComputerDriverInstalled reports whether the pinned driver is installed under dataDir.
func ComputerDriverInstalled(dataDir string) bool {
	if dataDir == "" {
		return false
	}
	pkg, ok := computerDriverPackages[runtime.GOARCH]
	if !ok {
		return false
	}
	mark, err := os.ReadFile(computerDriverMarker(dataDir))
	if err != nil || strings.TrimSpace(string(mark)) != pkg.SHA256 {
		return false
	}
	st, err := os.Stat(computerDriverBin(dataDir))
	return err == nil && st.Mode().IsRegular()
}

// computerSupported is the platform half of "computer use is offered": macOS desktop app.
var computerSupported = func() bool { return runtime.GOOS == "darwin" && IsDesktopApp() }

// computerDriverEnv is the driver's environment: the bridge's, with the driver's data folder as
// HOME and telemetry and update checks off.
func computerDriverEnv(dataDir string) []string {
	home := computerDriverHome(dataDir)
	return MergeEnv(os.Environ(), []string{
		"HOME=" + home,
		"CUA_HOME=" + home,
		"CUA_DRIVER_RS_HOME=" + home,
		"XDG_CONFIG_HOME=" + filepath.Join(home, ".config"),
		"XDG_CACHE_HOME=" + filepath.Join(home, ".cache"),
		"XDG_DATA_HOME=" + filepath.Join(home, ".local", "share"),
		"CUA_DRIVER_EMBEDDED=1",
		"CUA_DRIVER_RS_TELEMETRY_ENABLED=false",
		"CUA_TELEMETRY_ENABLED=false",
		"CUA_DRIVER_RS_UPDATE_CHECK=false",
		"DO_NOT_TRACK=1",
	})
}

// computerDownload fetches url into w; a variable so tests serve the archive locally.
var computerDownload = func(ctx context.Context, url string, w io.Writer) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("download %s: HTTP %d", url, resp.StatusCode)
	}
	_, err = io.Copy(w, resp.Body)
	return err
}

// InstallComputerDriver downloads the pinned driver, checks its SHA-256 and unpacks it under
// dataDir. Installing again over a good install does nothing. The desktop check is the caller's
// (the command refuses on a command-line bridge before calling this).
func InstallComputerDriver(ctx context.Context, dataDir string, log io.Writer) error {
	if runtime.GOOS != "darwin" {
		return errComputerNeedsDesktop
	}
	pkg, ok := computerDriverPackages[runtime.GOARCH]
	if !ok {
		return fmt.Errorf("no cua-driver %s package for %s", ComputerDriverVersion, runtime.GOARCH)
	}
	if ComputerDriverInstalled(dataDir) {
		fmt.Fprintf(log, "cua-driver %s is already installed: %s\n", ComputerDriverVersion, computerDriverDir(dataDir))
		return nil
	}
	root := ComputerDriverRoot(dataDir)
	if err := os.MkdirAll(root, 0o755); err != nil {
		return err
	}
	fmt.Fprintf(log, "Downloading cua-driver %s ...\n", ComputerDriverVersion)
	var buf bytes.Buffer
	if err := computerDownload(ctx, pkg.URL, &buf); err != nil {
		return err
	}
	sum := sha256.Sum256(buf.Bytes())
	if got := hex.EncodeToString(sum[:]); got != pkg.SHA256 {
		return fmt.Errorf("cua-driver archive checksum mismatch: got %s, want %s; nothing installed", got, pkg.SHA256)
	}
	stage, err := os.MkdirTemp(root, ".install-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	if err := untarStripFirst(bytes.NewReader(buf.Bytes()), stage); err != nil {
		return fmt.Errorf("unpack cua-driver: %w", err)
	}
	if st, err := os.Stat(filepath.Join(stage, "cua-driver")); err != nil || !st.Mode().IsRegular() {
		return errors.New("unpack cua-driver: the archive has no cua-driver program")
	}
	if err := os.WriteFile(filepath.Join(stage, ".bothouse-sha256"), []byte(pkg.SHA256+"\n"), 0o644); err != nil {
		return err
	}
	dest := computerDriverDir(dataDir)
	_ = os.RemoveAll(dest)
	if err := os.Rename(stage, dest); err != nil {
		return err
	}
	if err := os.MkdirAll(computerDriverHome(dataDir), 0o700); err != nil {
		return err
	}
	fmt.Fprintf(log, "Installed cua-driver %s (sha256 %s) in %s\n", ComputerDriverVersion, pkg.SHA256, dest)
	return nil
}

// UninstallComputerDriver stops the driver and deletes it with its data folder.
func UninstallComputerDriver(dataDir string) error {
	computerHost.stop()
	stopStaleComputerDriver(dataDir)
	return os.RemoveAll(ComputerDriverRoot(dataDir))
}

// untarStripFirst unpacks a .tar.gz into dir, dropping the archive's top folder. Entries that
// would land outside dir are refused. Modes are kept, so the vendor's signed files stay intact.
func untarStripFirst(r io.Reader, dir string) error {
	gz, err := gzip.NewReader(r)
	if err != nil {
		return err
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	for {
		h, err := tr.Next()
		if err == io.EOF {
			return nil
		}
		if err != nil {
			return err
		}
		name := filepath.ToSlash(h.Name)
		_, rest, ok := strings.Cut(strings.TrimPrefix(name, "./"), "/")
		if !ok || rest == "" {
			continue
		}
		target := filepath.Join(dir, filepath.FromSlash(rest))
		if !strings.HasPrefix(target, filepath.Clean(dir)+string(os.PathSeparator)) {
			return fmt.Errorf("archive entry outside the folder: %s", h.Name)
		}
		switch h.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(target, 0o755); err != nil {
				return err
			}
		case tar.TypeReg:
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return err
			}
			f, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, os.FileMode(h.Mode)&0o777)
			if err != nil {
				return err
			}
			_, cerr := io.Copy(f, tr)
			if err := f.Close(); cerr == nil {
				cerr = err
			}
			if cerr != nil {
				return cerr
			}
		case tar.TypeSymlink:
			if filepath.IsAbs(h.Linkname) || strings.Contains(filepath.ToSlash(h.Linkname), "../..") {
				return fmt.Errorf("archive link outside the folder: %s", h.Name)
			}
			if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
				return err
			}
			if err := os.Symlink(h.Linkname, target); err != nil {
				return err
			}
		}
	}
}

// ── the resident driver ──────────────────────────────────────────────────────────────────────

type computerDriverHost struct {
	mu      sync.Mutex
	dataDir string
	cmd     *exec.Cmd
	exited  chan struct{}
	stopped bool
	starts  []time.Time // recent starts, to stop restarting a driver that keeps crashing
}

var computerHost = &computerDriverHost{}

// StartComputerDriver sets the bridge's data folder for computer use and, on the desktop app
// with the driver installed, starts the resident driver. Nothing happens otherwise.
func StartComputerDriver(dataDir string) {
	computerHost.mu.Lock()
	computerHost.dataDir = dataDir
	computerHost.stopped = false
	computerHost.mu.Unlock()
	if !computerAvailable() {
		return
	}
	go func() {
		if _, err := computerHost.ensure(context.Background()); err != nil {
			slog.Warn("computer use: driver did not start", "error", err)
		}
	}()
}

// StopComputerDriver stops the resident driver (bridge shutdown).
func StopComputerDriver() { computerHost.stop() }

// computerAvailable: the computer tool is offered (desktop app on macOS, driver installed).
func computerAvailable() bool {
	computerHost.mu.Lock()
	dataDir := computerHost.dataDir
	computerHost.mu.Unlock()
	return computerSupported() && ComputerDriverInstalled(dataDir)
}

// ComputerDriverStatus says, in one line each, whether computer use is offered and why not.
func ComputerDriverStatus(dataDir string) []string {
	var out []string
	if computerSupported() {
		out = append(out, "desktop app: yes")
	} else {
		out = append(out, "desktop app: no ("+errComputerNeedsDesktop.Error()+")")
	}
	if ComputerDriverInstalled(dataDir) {
		out = append(out, fmt.Sprintf("driver: cua-driver %s installed in %s", ComputerDriverVersion, computerDriverDir(dataDir)))
	} else {
		out = append(out, "driver: not installed (run `bothouse computer install`)")
	}
	return out
}

// ensure starts the driver if it is not running and returns its socket.
func (h *computerDriverHost) ensure(ctx context.Context) (string, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.dataDir == "" {
		return "", errors.New("computer use: the bridge has no data folder")
	}
	sock := computerDriverSocket(h.dataDir)
	if h.cmd != nil {
		select {
		case <-h.exited:
			h.cmd = nil
		default:
			return sock, nil
		}
	}
	now := time.Now()
	recent := h.starts[:0]
	for _, t := range h.starts {
		if now.Sub(t) < time.Minute {
			recent = append(recent, t)
		}
	}
	h.starts = recent
	if len(h.starts) >= 5 {
		return "", errors.New("computer use: the driver exited 5 times in a minute; not starting it again for now")
	}
	h.starts = append(h.starts, now)

	stopStaleComputerDriver(h.dataDir)
	if err := os.MkdirAll(computerDriverHome(h.dataDir), 0o700); err != nil {
		return "", err
	}
	logf, err := os.OpenFile(filepath.Join(ComputerDriverRoot(h.dataDir), "driver.log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
	if err != nil {
		return "", err
	}
	// Started by the bridge program itself (not `open`), so macOS attributes the driver's
	// permission checks to Bothouse; --embedded makes the driver use them and never prompt.
	cmd := exec.Command(computerDriverBin(h.dataDir), "serve", "--embedded",
		"--socket", sock,
		"--pid-file", filepath.Join(ComputerDriverRoot(h.dataDir), "driver.pid"),
		"--host-bundle-id", computerDriverHostBundleID,
		"--no-permissions-gate")
	cmd.Env = computerDriverEnv(h.dataDir)
	cmd.Dir = computerDriverHome(h.dataDir)
	cmd.Stdout, cmd.Stderr = logf, logf
	if err := cmd.Start(); err != nil {
		logf.Close()
		return "", fmt.Errorf("computer use: start driver: %w", err)
	}
	exited := make(chan struct{})
	h.cmd, h.exited = cmd, exited
	go func() {
		err := cmd.Wait()
		logf.Close()
		close(exited)
		slog.Info("computer use: driver exited", "error", err)
	}()
	// Wait for the socket (the driver answers `status` once it listens).
	deadline := time.Now().Add(15 * time.Second)
	for {
		if computerDriverUp(ctx, h.dataDir, sock) {
			slog.Info("computer use: driver started", "pid", cmd.Process.Pid, "version", ComputerDriverVersion, "socket", sock)
			return sock, nil
		}
		select {
		case <-exited:
			return "", errors.New("computer use: the driver exited at start; see " + filepath.Join(ComputerDriverRoot(h.dataDir), "driver.log"))
		case <-ctx.Done():
			return "", ctx.Err()
		case <-time.After(200 * time.Millisecond):
		}
		if time.Now().After(deadline) {
			_ = cmd.Process.Kill()
			return "", errors.New("computer use: the driver did not answer within 15 s")
		}
	}
}

func computerDriverUp(ctx context.Context, dataDir, sock string) bool {
	if _, err := os.Stat(sock); err != nil {
		return false
	}
	c, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	cmd := exec.CommandContext(c, computerDriverBin(dataDir), "status", "--socket", sock)
	cmd.Env = computerDriverEnv(dataDir)
	return cmd.Run() == nil
}

// stopStaleComputerDriver asks a driver left on the bridge's socket (a bridge that crashed) to exit.
func stopStaleComputerDriver(dataDir string) {
	sock := computerDriverSocket(dataDir)
	if _, err := os.Stat(sock); err != nil {
		return
	}
	if _, err := os.Stat(computerDriverBin(dataDir)); err == nil {
		c, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		cmd := exec.CommandContext(c, computerDriverBin(dataDir), "stop", "--socket", sock)
		cmd.Env = computerDriverEnv(dataDir)
		_ = cmd.Run()
		cancel()
	}
	_ = os.Remove(sock)
}

func (h *computerDriverHost) stop() {
	h.mu.Lock()
	cmd, exited, dataDir := h.cmd, h.exited, h.dataDir
	h.cmd, h.stopped = nil, true
	h.mu.Unlock()
	if cmd == nil {
		return
	}
	stopStaleComputerDriver(dataDir) // graceful: `cua-driver stop`
	select {
	case <-exited:
	case <-time.After(5 * time.Second):
		_ = cmd.Process.Kill()
	}
}

// callComputerDriver runs one driver tool through the resident driver (`cua-driver call`).
// Cancelling ctx (the CLI's call ended, e.g. /stop) kills the call.
var callComputerDriver = func(ctx context.Context, tool string, args []byte) (string, error) {
	sock, err := computerHost.ensure(ctx)
	if err != nil {
		return "", err
	}
	computerHost.mu.Lock()
	dataDir := computerHost.dataDir
	computerHost.mu.Unlock()
	if len(args) == 0 {
		args = []byte("{}")
	}
	cmd := exec.CommandContext(ctx, computerDriverBin(dataDir), "call", "--socket", sock, tool, string(args))
	cmd.Env = computerDriverEnv(dataDir)
	var out, errb bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &errb
	err = cmd.Run()
	if ctx.Err() != nil {
		return "", fmt.Errorf("stopped: %w", ctx.Err())
	}
	text := strings.TrimSpace(out.String())
	if err != nil {
		msg := strings.TrimSpace(text + "\n" + errb.String())
		if msg == "" {
			msg = err.Error()
		}
		return "", errors.New(msg)
	}
	return text, nil
}
