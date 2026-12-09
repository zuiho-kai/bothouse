package core

// The Python bothouse runs its own Python programs with: the gate (gate_proc.go), the role wikis
// (rolewiki.go) and the lead scripts on a role's PATH (ProductPythonBinDir). One place finds it, so all of
// them use the same interpreter. 来源：contrib/gate/gate.py 文件头 requires-python = ">=3.12"。
//
// Order (方案第2版 K3，~/.claude/reviews/k597-K3.md):
//  1. a Python ≥3.12 already on PATH;
//  2. uv already on PATH: a Python it manages, else `uv python install 3.12` into <data_dir>/tools/python;
//  3. uv downloaded (its standalone binary, sha256 checked) into <data_dir>/tools/uv, then the same as 2.
//
// Only when that fails too is the user told to install Python (warnGatePython). A clean Mac has
// /usr/bin/python3 3.9 with the Command Line Tools and only a stub without them, which opens an install
// dialog when run: the stub is never run (isMacCLTStub).

import (
	"archive/tar"
	"archive/zip"
	"bytes"
	"compress/gzip"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/rand/v2"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// uvVersion is the uv bothouse downloads when there is none; pinned so the download and its .sha256
// are always the same files. 来源：本机 uv --version（2026-10-26）0.12.24，GitHub release 有各平台独立二进制。
var (
	uvVersion      = "0.12.24"
	uvDownloadBase = "https://github.com/astral-sh/uv/releases/download/"
)

// productPythonRetry: after a failed download / install, how long before trying again. The gate looks every
// gateRecheck (60s); downloading every minute on a machine with no network would be pointless.
var productPythonRetry = 10 * time.Minute

// productPythonTimeout bounds one `uv python install` (a ~20 MB download); downloadFile has its own idle timeout.
var productPythonTimeout = 5 * time.Minute

var (
	productPythonMu     sync.Mutex
	productPythonCache  = map[string]string{} // data dir → interpreter that passed the version check
	productPythonFailed = map[string]productPythonFailure{}
	productPythonLast   string // last interpreter found, for callers without a data dir (wikiPython)
)

type productPythonFailure struct {
	at  time.Time
	err error
}

// productPythonResolving is true while ProductPython is looking for (and maybe downloading) the Python.
var productPythonResolving atomic.Bool

// ProductPythonResolving reports whether ProductPython is fetching the Python right now (the first-run download):
// a caller that must answer quickly says "downloading" instead of waiting on productPythonMu.
func ProductPythonResolving() bool { return productPythonResolving.Load() }

// ErrPythonTooOld: a Python is on PATH but older than 3.12, and none could be fetched.
var ErrPythonTooOld = errors.New("python on PATH is older than 3.12")

// ProductPython returns the Python ≥3.12 bothouse runs the gate, the wiki programs and the lead scripts with,
// fetching one into <dataDir>/tools when the machine has none (see the order at the top of this file). The
// first call may take a minute (downloads); later calls are cached. Errors wrap ErrPythonTooOld when the
// only Python found is too old.
func ProductPython(dataDir string) (string, error) {
	productPythonMu.Lock()
	defer productPythonMu.Unlock()
	if p, ok := productPythonCache[dataDir]; ok {
		if _, err := os.Stat(p); err == nil {
			return p, nil
		}
		delete(productPythonCache, dataDir)
	}
	f, failed := productPythonFailed[dataDir]
	cooling := failed && time.Since(f.at) < productPythonRetry
	productPythonResolving.Store(true)
	p, err := resolveProductPython(dataDir)
	productPythonResolving.Store(false)
	if err != nil {
		if !cooling { // once per failure, not on every cached retry inside the cool-down
			slog.Warn("python: no Python >= 3.12 for gate / role wikis; memory and board injection stay off until it is there",
				"error", err, "retry_in", productPythonRetry)
		}
		return "", err
	}
	slog.Info("python: using interpreter for gate / role wikis", "path", p)
	productPythonCache[dataDir] = p
	productPythonLast = p
	delete(productPythonFailed, dataDir)
	return p, nil
}

// productPythonLink makes <dataDir>/tools/bin/python3 point at py (on Windows: py's own directory, nothing
// is written) and returns that directory.
func productPythonLink(dataDir, py string) (string, error) {
	if runtime.GOOS == "windows" {
		return filepath.Dir(py), nil
	}
	dir := filepath.Join(AgentToolsDir(dataDir), "bin")
	link := filepath.Join(dir, "python3")
	if cur, err := os.Readlink(link); err == nil && cur == py {
		return dir, nil
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", err
	}
	// A tmp name of its own each call, then one atomic rename over link (POSIX rename replaces an existing
	// symlink atomically; link is never removed first). A fixed "python3.tmp" collided: productPythonLink
	// runs outside productPythonMu (ProductPythonBinDir calls it after ProductPython returns), so two engines
	// of one process starting together did Remove(tmp) / Symlink(tmp) against each other and got EEXIST or
	// lost the rename; two bothouse processes on one data dir collide the same way. A file lock would cover
	// only part of that. If our symlink or rename still fails but link already points at py, someone else
	// did the work: that is success.
	tmp := fmt.Sprintf("%s.tmp.%d.%d.%08x", link, os.Getpid(), productPythonTmpSeq.Add(1), rand.Uint32())
	err := os.Symlink(py, tmp)
	if err == nil {
		if err = os.Rename(tmp, link); err == nil {
			return dir, nil
		}
	}
	_ = os.Remove(tmp)
	if cur, rerr := os.Readlink(link); rerr == nil && cur == py {
		return dir, nil
	}
	return "", err
}

// ErrPythonPending: no Python >= 3.12 is there yet and fetching one would mean a download. Callers on the
// setup apply path (prepareRoleWikis) must not wait for it: the channel page gives apply 120 s, a slow
// first download takes longer (#2353). The first-run prefetch (PrefetchFirstRunTools) fetches it meanwhile.
var ErrPythonPending = errors.New("Python 3.12+ is still downloading in the background")

// ProductPythonReady is ProductPython without any download: PATH, the cache, or a Python uv already has
// (its own uv: PATH, else <dataDir>/tools/uv when that exists). ErrPythonPending when only a download
// would give one.
func ProductPythonReady(dataDir string) (string, error) {
	if linkedProductPython(dataDir) != "" || pathPython312() != "" {
		return ProductPython(dataDir)
	}
	productPythonMu.Lock()
	p, ok := productPythonCache[dataDir]
	productPythonMu.Unlock()
	if ok {
		if _, err := os.Stat(p); err == nil {
			return p, nil
		}
	}
	uv := FindUV()
	if uv == "" {
		if own := ownUV(dataDir); fileExists(own) {
			uv = own
		}
	}
	if uv != "" {
		if uvFind(uv, dataDir, uvBaseEnv) != "" || uvFind(uv, dataDir, uvOwnEnv(dataDir)) != "" {
			return ProductPython(dataDir) // found without downloading: quick
		}
	}
	return "", ErrPythonPending
}

// productPythonTmpSeq makes productPythonLink's tmp names unique within this process (the pid covers other
// live processes; the random part keeps a stale tmp left by a crashed process with a reused pid out of the way).
var productPythonTmpSeq atomic.Uint64

// lastProductPython: the interpreter ProductPython found last in this process ("" = none yet).
func lastProductPython() string {
	productPythonMu.Lock()
	defer productPythonMu.Unlock()
	return productPythonLast
}

func resolveProductPython(dataDir string) (string, error) {
	// The interpreter the shared link already points at wins while it still runs and is ≥3.12: the venvs
	// built on <dataDir>/tools/bin/python3 are tied to that minor version. Without this, a start with a
	// shorter PATH (the app opened from Finder / a "Quit & Reopen" by System Settings gets /usr/bin:/bin:…)
	// found no python3.12, let uv fetch the newest and moved the link to 3.14 — every such venv broke (#2539).
	if p := linkedProductPython(dataDir); p != "" {
		return p, nil
	}
	if p := pathPython312(); p != "" {
		return p, nil
	}
	tooOld := func(err error) error {
		if _, e := FindPython(); e == nil {
			return fmt.Errorf("%w; %v", ErrPythonTooOld, err)
		}
		return err
	}
	if f, ok := productPythonFailed[dataDir]; ok && time.Since(f.at) < productPythonRetry {
		return "", f.err
	}
	p, err := uvPython(dataDir)
	if err != nil {
		err = tooOld(err)
		productPythonFailed[dataDir] = productPythonFailure{time.Now(), err}
		return "", err
	}
	return p, nil
}

// linkedProductPython: the target of <dataDir>/tools/bin/python3 when it still runs and is ≥3.12, else "".
// Windows keeps no link.
func linkedProductPython(dataDir string) string {
	if runtime.GOOS == "windows" || dataDir == "" {
		return ""
	}
	cur, err := os.Readlink(filepath.Join(AgentToolsDir(dataDir), "bin", "python3"))
	if err != nil || !filepath.IsAbs(cur) || isPythonStub(cur) {
		return ""
	}
	if _, err := os.Stat(cur); err != nil || !python312(cur) {
		return ""
	}
	return cur
}

// pathPython312 is the first Python ≥3.12 on PATH ("" = none). Swappable in tests.
var pathPython312 = func() string {
	seen := map[string]bool{}
	for _, name := range []string{"python3.14", "python3.13", "python3.12", "python3", "python"} {
		p, err := exec.LookPath(name)
		if err != nil {
			continue
		}
		if abs, err := filepath.Abs(p); err == nil {
			p = abs
		}
		if seen[p] || isPythonStub(p) {
			continue
		}
		seen[p] = true
		if python312(p) {
			return p
		}
	}
	return ""
}

// isPythonStub: an interpreter that is not one: the Microsoft Store stub (opens the store) and, on a Mac
// without the Command Line Tools, /usr/bin/python3 (opens the "install the tools" dialog).
func isPythonStub(p string) bool {
	if runtime.GOOS == "windows" && strings.Contains(strings.ToLower(p), `\windowsapps\`) {
		return true
	}
	return isMacCLTStub(p)
}

// isMacCLTStub: on macOS, /usr/bin/<tool> for a tool the Command Line Tools provide (python3, git) is a stub
// that opens an install dialog until the tools are installed. `xcode-select -p` tells without running it.
func isMacCLTStub(p string) bool {
	if runtime.GOOS != "darwin" || filepath.Dir(p) != "/usr/bin" {
		return false
	}
	return !macCLTInstalled()
}

// macCLTInstalled is swappable in tests.
var macCLTInstalled = func() bool {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return exec.CommandContext(ctx, "/usr/bin/xcode-select", "-p").Run() == nil
}

// python312 reports whether p runs and is ≥3.12, cached per path.
func python312(p string) bool {
	if ok, cached := gatePythonOK.Load(p); cached {
		return ok.(bool)
	}
	// 10s：首次运行的 python 可能要编译缓存，足够；只是一次版本检查
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	cmd := exec.CommandContext(ctx, p, "-c", gatePythonCheck)
	hideWindow(cmd)
	ok := cmd.Run() == nil
	cancel()
	gatePythonOK.Store(p, ok)
	return ok
}

// uvMu: one uv download at a time in this process (the gate's ProductPython and the hub's first start can
// ask together; the second waits and then finds the first one's file).
var uvMu sync.Mutex

// ownUV is where bothouse keeps the uv it downloaded.
func ownUV(dataDir string) string { return filepath.Join(AgentToolsDir(dataDir), "uv", uvExe()) }

// ensureUV: uv on PATH, else the one in <dataDir>/tools/uv, else downloaded there.
func ensureUV(dataDir string) (string, error) {
	if uv := FindUV(); uv != "" {
		return uv, nil
	}
	uvMu.Lock()
	defer uvMu.Unlock()
	own := ownUV(dataDir)
	if _, err := os.Stat(own); err != nil {
		if err := downloadUV(own); err != nil {
			return "", fmt.Errorf("no uv on PATH; downloading uv %s failed: %w", uvVersion, err)
		}
	}
	linkOwnUV(dataDir, own)
	return own, nil
}

// linkOwnUV puts `uv` next to the product python3 in <dataDir>/tools/bin, which is on every role's PATH
// (roleSessionEnv): the agent tools and personas run plain `uv`, and a machine without uv on PATH (a container
// without sudo, a fresh Mac) otherwise has it only inside the data dir. Best effort; Windows has no link.
func linkOwnUV(dataDir, own string) {
	if runtime.GOOS == "windows" {
		return
	}
	dir := filepath.Join(AgentToolsDir(dataDir), "bin")
	link := filepath.Join(dir, "uv")
	if cur, err := os.Readlink(link); err == nil && cur == own {
		return
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return
	}
	tmp := fmt.Sprintf("%s.tmp.%d.%08x", link, os.Getpid(), rand.Uint32())
	if err := os.Symlink(own, tmp); err != nil {
		return
	}
	if err := os.Rename(tmp, link); err != nil {
		_ = os.Remove(tmp)
	}
}

// uvBaseEnv: only-managed: uv never runs the interpreters on PATH (so never the macOS stub, which opens the
// "install the developer tools" dialog).
var uvBaseEnv = []string{"UV_PYTHON_PREFERENCE=only-managed", "UV_NO_CONFIG=1"}

// uvOwnEnv: uvBaseEnv, with uv's Pythons kept in <dataDir>/tools/python (shared by the gate and the hub).
func uvOwnEnv(dataDir string) []string {
	return append(append([]string{}, uvBaseEnv...), "UV_PYTHON_INSTALL_DIR="+filepath.Join(AgentToolsDir(dataDir), "python"))
}

// uvPython: a Python ≥3.12 through uv (ensureUV).
func uvPython(dataDir string) (string, error) {
	uv, err := ensureUV(dataDir)
	if err != nil {
		return "", fmt.Errorf("no Python 3.12+: %w", err)
	}
	// 3.12+ on PATH was already looked for (resolveProductPython).
	base := append([]string{}, uvBaseEnv...)
	own := uvOwnEnv(dataDir)
	if p := uvFind(uv, dataDir, base); p != "" { // one uv already installed for this user
		return p, nil
	}
	if p := uvFind(uv, dataDir, own); p != "" { // one bothouse installed before
		return p, nil
	}
	// GitHub or npmmirror first (pythonInstallSources), the other when that fails
	var errs []error
	sources := pythonInstallSources()
	for i, src := range sources {
		limit := productPythonTimeout
		if i < len(sources)-1 { // a source that passed the probe and then crawls gives way to the next one
			limit = pythonFirstTryLimit
		}
		out, err := uvRun(limit, uv, dataDir, append(append([]string{}, own...), src...), "python", "install", "3.12")
		if err == nil {
			errs = nil
			break
		}
		errs = append(errs, fmt.Errorf("uv python install 3.12: %w: %s", err, lastLines(out, 400)))
	}
	if len(errs) > 0 {
		return "", errors.Join(errs...)
	}
	if p := uvFind(uv, dataDir, own); p != "" {
		return p, nil
	}
	return "", errors.New("uv installed Python 3.12 but `uv python find` does not see it")
}

func uvFind(uv, dir string, env []string) string {
	out, err := uvRun(30*time.Second, uv, dir, env, "python", "find", "--no-project", ">=3.12")
	if err != nil {
		return ""
	}
	p := strings.TrimSpace(out)
	if i := strings.LastIndexByte(p, '\n'); i >= 0 {
		p = strings.TrimSpace(p[i+1:])
	}
	if p == "" || !python312(p) {
		return ""
	}
	return p
}

// uvRun is swappable in tests.
var uvRun = func(timeout time.Duration, uv, dir string, env []string, args ...string) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, uv, args...)
	if st, err := os.Stat(dir); err == nil && st.IsDir() {
		cmd.Dir = dir
	}
	cmd.Env = MergeEnv(os.Environ(), env)
	hideWindow(cmd)
	var out bytes.Buffer
	cmd.Stdout, cmd.Stderr = &out, &out
	err := cmd.Run()
	return out.String(), err
}

func lastLines(s string, n int) string {
	s = strings.TrimSpace(s)
	if len(s) > n {
		s = s[len(s)-n:]
	}
	return s
}

func uvExe() string {
	if runtime.GOOS == "windows" {
		return "uv.exe"
	}
	return "uv"
}

// uvAsset: the uv release file for this machine ("" = none).
func uvAsset(goos, goarch string) string {
	arch := map[string]string{"amd64": "x86_64", "arm64": "aarch64"}[goarch]
	if arch == "" {
		return ""
	}
	switch goos {
	case "darwin":
		return "uv-" + arch + "-apple-darwin.tar.gz"
	case "linux":
		return "uv-" + arch + "-unknown-linux-gnu.tar.gz"
	case "windows":
		return "uv-" + arch + "-pc-windows-msvc.zip"
	}
	return ""
}

// fetchUV is swappable in tests: the release file and its .sha256.
var fetchUV = func(url string) ([]byte, error) { return downloadFile(url) }

// downloadUV puts uv's standalone binary at dst: from its GitHub release (checked against the release's
// .sha256) or its wheel on a PyPI mirror (checked against the index's sha256), whichever side goes first
// here (mirrorsFirst, download_mirror.go), the other when that fails.
func downloadUV(dst string) error {
	asset := uvAsset(runtime.GOOS, runtime.GOARCH)
	if asset == "" {
		return fmt.Errorf("no uv build for %s/%s", runtime.GOOS, runtime.GOARCH)
	}
	first, second := func() ([]byte, error) { return uvFromGitHub(asset) }, uvFromPyPIMirrors
	if mirrorsFirst() {
		first, second = second, first
	}
	bin, err := hedged(first, second, uvHedgeAfter)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	return AtomicWriteFile(dst, bin, 0o755)
}

// extractNamed returns the file called name (base name) from a .tar.gz or .zip.
func extractNamed(data []byte, archive, name string) ([]byte, error) {
	if strings.HasSuffix(archive, ".zip") {
		r, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
		if err != nil {
			return nil, err
		}
		for _, f := range r.File {
			if filepath.Base(f.Name) == name && !f.FileInfo().IsDir() {
				rc, err := f.Open()
				if err != nil {
					return nil, err
				}
				defer rc.Close()
				return io.ReadAll(rc)
			}
		}
		return nil, fmt.Errorf("%s not found in %s", name, archive)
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
			return nil, fmt.Errorf("%s not found in %s", name, archive)
		}
		if err != nil {
			return nil, err
		}
		if filepath.Base(hdr.Name) == name && hdr.Typeflag == tar.TypeReg {
			return io.ReadAll(tr)
		}
	}
}

// ProductPythonBinDir returns a directory holding `python3` = ProductPython, for a role's PATH: the lead
// scripts (contrib/lead) run `python3` by name. On Windows it is the interpreter's own directory.
func ProductPythonBinDir(dataDir string) (string, error) {
	py, err := ProductPython(dataDir)
	if err != nil {
		return "", err
	}
	return productPythonLink(dataDir, py)
}
