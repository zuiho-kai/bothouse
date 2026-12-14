package core

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log/slog"
	"os"
	"runtime"
	"strings"
	"sync/atomic"
)

// Computer use is off until the user installs the driver (#2989, user's word for #3205: "默认关着").
// "Installed" means: the pinned cua-driver binary is in the data directory and passes its
// SHA-256 (and, on macOS, vendor signature) check. There is no separate flag or marker file. A
// fresh install never gets the binary unless `bothouse computer install` runs, so the bridge
// never downloads it, never starts it and never lists the computer tools. Users whose bridge
// already downloaded it keep it working.

// CuaDriverInstallInfo describes an installed cua-driver.
type CuaDriverInstallInfo struct {
	Version string
	Path    string
	SHA256  string
}

var cuaStartHostFn = StartCuaDriverHost

// cuaDriverInstalledBin is the one place that knows where `computer install` puts the binary.
func cuaDriverInstalledBin(dataDir string) (path, version, wantSHA256 string) {
	spec, ok := cuaSpecFor(runtime.GOOS, runtime.GOARCH)
	if !ok {
		return "", CuaDriverVersion, ""
	}
	return cuaDriverBinPath(dataDir, spec.version, spec.binaryName), spec.version, spec.binarySHA256
}

// CuaDriverInstalled reports the installed driver when the binary in dataDir passes verification.
// It reads only local files: no network, no process start, no permission prompt.
func CuaDriverInstalled(dataDir string) (CuaDriverInstallInfo, bool) {
	if p := strings.TrimSpace(os.Getenv(cuaDriverPathEnv)); p != "" {
		// developer override: whoever set it chose this binary explicitly
		if fileExists(p) {
			return CuaDriverInstallInfo{Version: "custom", Path: p, SHA256: fileSHA256(p)}, true
		}
		return CuaDriverInstallInfo{}, false
	}
	if strings.TrimSpace(dataDir) == "" {
		return CuaDriverInstallInfo{}, false
	}
	p, ver, want := cuaDriverInstalledBin(dataDir)
	if p == "" || !fileExists(p) {
		return CuaDriverInstallInfo{}, false
	}
	if err := verifyCuaBinaryFile(p, want); err != nil {
		slog.Warn("cua-driver: installed binary failed verification; computer use stays off", "path", p, "error", err)
		return CuaDriverInstallInfo{}, false
	}
	return CuaDriverInstallInfo{Version: ver, Path: p, SHA256: want}, true
}

// InstallCuaDriver downloads the pinned cua-driver release, checks its SHA-256 and installs it
// into dataDir. Nothing is written when a checksum does not match.
func InstallCuaDriver(dataDir string) (CuaDriverInstallInfo, error) {
	if strings.TrimSpace(dataDir) == "" {
		return CuaDriverInstallInfo{}, fmt.Errorf("cua-driver: dataDir is required")
	}
	// install always targets the data directory: an override path or an app-bundled helper is not an install
	prev, had := os.LookupEnv(cuaDriverPathEnv)
	if had {
		_ = os.Unsetenv(cuaDriverPathEnv)
		defer os.Setenv(cuaDriverPathEnv, prev)
	}
	if _, err := EnsureCuaDriver(dataDir); err != nil {
		return CuaDriverInstallInfo{}, err
	}
	info, ok := CuaDriverInstalled(dataDir)
	if !ok {
		p, _, _ := cuaDriverInstalledBin(dataDir)
		return CuaDriverInstallInfo{}, fmt.Errorf("cua-driver: %s missing or failed verification after install", p)
	}
	info.SHA256 = fileSHA256(info.Path)
	slog.Info("cua-driver: installed", "version", info.Version, "sha256", info.SHA256, "path", info.Path)
	return info, nil
}

// StartCuaDriverHostIfInstalled starts the embedded driver host only when the driver is installed.
// Without it, it returns nil and does nothing: no download, no process, no computer tools.
func StartCuaDriverHostIfInstalled(dataDir string) *CuaDriverHost {
	info, ok := CuaDriverInstalled(dataDir)
	if !ok {
		slog.Info("cua-driver: not installed; computer use is off (run `bothouse computer install` to turn it on)")
		return nil
	}
	slog.Info("cua-driver: installed; starting host", "version", info.Version, "path", info.Path)
	return cuaStartHostFn(dataDir)
}

var computerUseOn atomic.Bool

// ComputerUseEnabled gates the bothouse_computer_* tools: true in the bridge once the installed
// driver's host is started, and in the `mcp-tap` child when the bridge mounted it with --computer.
func ComputerUseEnabled() bool {
	return computerUseOn.Load() || GlobalCuaDriverHost() != nil
}

// SetComputerUseEnabled is for the `mcp-tap` child, which learns from its mount args that the
// bridge started the driver host.
func SetComputerUseEnabled(on bool) {
	computerUseOn.Store(on)
}

func fileSHA256(path string) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}
