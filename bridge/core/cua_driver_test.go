package core

import (
	"archive/tar"
	"archive/zip"
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func buildTestTarGz(t *testing.T, name string, data []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	gw := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gw)
	if err := tw.WriteHeader(&tar.Header{
		Name:     name,
		Mode:     0o755,
		Size:     int64(len(data)),
		Typeflag: tar.TypeReg,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := tw.Write(data); err != nil {
		t.Fatal(err)
	}
	if err := tw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := gw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func buildTestZip(t *testing.T, files map[string][]byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, data := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func shaHex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func TestCuaDriverSpecFor(t *testing.T) {
	if s, ok := defaultCuaDriverSpec("darwin", "arm64"); !ok || s.binaryName != "cua-driver" || !strings.HasSuffix(s.archiveName, ".tar.gz") {
		t.Fatalf("unexpected darwin spec: ok=%v spec=%+v", ok, s)
	}
	if s, ok := defaultCuaDriverSpec("windows", "amd64"); !ok || s.binaryName != "cua-driver.exe" || s.archiveName != cuaDriverWinAMD64Archive || s.archiveSHA256 == "" || s.binarySHA256 == "" {
		t.Fatalf("unexpected windows/amd64 spec: ok=%v spec=%+v", ok, s)
	}
	if s, ok := defaultCuaDriverSpec("windows", "arm64"); !ok || s.binaryName != "cua-driver.exe" || s.archiveName != cuaDriverWinARM64Archive || s.archiveSHA256 == "" || s.binarySHA256 == "" {
		t.Fatalf("unexpected windows/arm64 spec: ok=%v spec=%+v", ok, s)
	}
	if _, ok := defaultCuaDriverSpec("linux", "amd64"); ok {
		t.Fatal("expected linux/amd64 to be unsupported")
	}
}

func TestCuaDriverSocketPathFor(t *testing.T) {
	p := cuaDriverSocketPathFor("windows", filepath.Join("C:", "Users", "alice", "very-long-bothouse-data-dir-name"))
	if !strings.HasPrefix(p, `\\.\pipe\bh-cua-`) || !isWindowsNamedPipe(p) {
		t.Fatalf("expected windows named pipe path, got %q", p)
	}
	unixP := cuaDriverSocketPathFor("darwin", "/tmp/bh")
	if isWindowsNamedPipe(unixP) || !strings.HasSuffix(unixP, "cua-driver.sock") {
		t.Fatalf("unexpected unix socket path: %q", unixP)
	}
}

func TestEnsureCuaDriver_DownloadsVerifiesAndReusesCache(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("darwin-only binary verification")
	}
	dir := t.TempDir()
	fakeBin := []byte("#!/bin/sh\necho fake-cua\n")
	archive := buildTestTarGz(t, "cua-driver", fakeBin)

	prevDownload := cuaDownloadFn
	prevVerify := cuaVerifyVendorFn
	prevSpec := cuaSpecFor
	t.Cleanup(func() {
		cuaDownloadFn = prevDownload
		cuaVerifyVendorFn = prevVerify
		cuaSpecFor = prevSpec
	})

	downloads := 0
	spec := cuaDriverSpec{
		version:       "0.73.7-test",
		binaryName:    "cua-driver",
		archiveName:   "test.tar.gz",
		archiveURL:    "https://example.invalid/test.tar.gz",
		archiveSHA256: shaHex(archive),
		binarySHA256:  shaHex(fakeBin),
	}
	cuaSpecFor = func(string, string) (cuaDriverSpec, bool) { return spec, true }
	cuaDownloadFn = func(string) ([]byte, error) {
		downloads++
		return archive, nil
	}
	cuaVerifyVendorFn = func(string) error { return nil }

	p1, err := EnsureCuaDriver(dir)
	if err != nil {
		t.Fatalf("EnsureCuaDriver first call: %v", err)
	}
	if downloads != 1 {
		t.Fatalf("downloads = %d, want 1", downloads)
	}
	p2, err := EnsureCuaDriver(dir)
	if err != nil || p2 != p1 {
		t.Fatalf("EnsureCuaDriver cached call: p2=%q err=%v", p2, err)
	}
	if downloads != 1 {
		t.Fatalf("expected cached binary reuse, got downloads=%d", downloads)
	}

	// Corrupt cached binary: must re-download and restore.
	if err := os.WriteFile(p1, []byte("corrupt"), 0o755); err != nil {
		t.Fatal(err)
	}
	p3, err := EnsureCuaDriver(dir)
	if err != nil || p3 != p1 {
		t.Fatalf("EnsureCuaDriver after corrupt cache: p3=%q err=%v", p3, err)
	}
	if downloads != 2 {
		t.Fatalf("expected reinstall on checksum mismatch, downloads=%d", downloads)
	}

	// Archive checksum mismatch must fail without writing binary.
	spec.archiveSHA256 = strings.Repeat("0", 64)
	_ = os.Remove(p1)
	if _, err := EnsureCuaDriver(dir); !errors.Is(err, ErrUpdateChecksum) {
		t.Fatalf("expected ErrUpdateChecksum, got %v", err)
	}
	if fileExists(p1) {
		t.Fatalf("corrupt download must not leave binary at %s", p1)
	}
}

func TestEnsureCuaDriver_WindowsZipExtractsFullDirectory(t *testing.T) {
	dir := t.TempDir()
	exeBytes := []byte("MZ-fake-cua-driver")
	uiaBytes := []byte("MZ-fake-cua-driver-uia")
	dllBytes := []byte("MZ-fake-cua-sdk-dll")
	archive := buildTestZip(t, map[string][]byte{
		"cua-driver.exe":     exeBytes,
		"cua-driver-uia.exe": uiaBytes,
		"cua_driver_sdk.dll": dllBytes,
	})

	prevDownload := cuaDownloadFn
	prevVerify := cuaVerifyVendorFn
	prevSpec := cuaSpecFor
	t.Cleanup(func() {
		cuaDownloadFn = prevDownload
		cuaVerifyVendorFn = prevVerify
		cuaSpecFor = prevSpec
	})

	codesignCalled := false
	spec := cuaDriverSpec{
		version:       "0.73.7-win-test",
		binaryName:    "cua-driver.exe",
		archiveName:   "cua-driver-rs-0.73.7-windows-x86_64-binary.zip",
		archiveURL:    "https://example.invalid/win.zip",
		archiveSHA256: shaHex(archive),
		binarySHA256:  shaHex(exeBytes),
	}
	cuaSpecFor = func(string, string) (cuaDriverSpec, bool) { return spec, true }
	cuaDownloadFn = func(string) ([]byte, error) { return archive, nil }
	cuaVerifyVendorFn = func(p string) error {
		if runtime.GOOS == "windows" {
			codesignCalled = true
			return verifyCuaVendorSignature(p)
		}
		return nil
	}

	dst, err := EnsureCuaDriver(dir)
	if err != nil {
		t.Fatalf("EnsureCuaDriver windows zip: %v", err)
	}
	if codesignCalled {
		t.Fatal("codesign verification must be skipped on Windows")
	}
	if filepath.Base(dst) != "cua-driver.exe" {
		t.Fatalf("unexpected dst: %s", dst)
	}
	binDir := filepath.Dir(dst)
	for name, want := range map[string][]byte{
		"cua-driver.exe":     exeBytes,
		"cua-driver-uia.exe": uiaBytes,
		"cua_driver_sdk.dll": dllBytes,
	} {
		got, err := os.ReadFile(filepath.Join(binDir, name))
		if err != nil {
			t.Fatalf("missing extracted companion %s: %v", name, err)
		}
		if !bytes.Equal(got, want) {
			t.Fatalf("%s content mismatch", name)
		}
	}

	// Reject zip-slip traversal entry.
	badZip := buildTestZip(t, map[string][]byte{
		"cua-driver.exe": exeBytes,
		"../evil.dll":    []byte("bad"),
	})
	if err := extractCuaArchive(badZip, "bad.zip", filepath.Join(dir, "bad"), "cua-driver.exe", shaHex(exeBytes)); err == nil || !strings.Contains(err.Error(), "unsafe archive path") {
		t.Fatalf("expected unsafe archive path error, got %v", err)
	}
}

func TestCuaDriverEnv_IsolatedAndTelemetryOff(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "data")
	env := cuaDriverEnv(dir, true)
	want := map[string]string{
		"CUA_DRIVER_EMBEDDED":              "1",
		"CUA_DRIVER_HOST_BUNDLE_ID":        DesktopAppID,
		"CUA_DRIVER_PARENT_LIVENESS_STDIN": "1",
		"HOME":                             filepath.Join(dir, "cua-driver"),
		"USERPROFILE":                      filepath.Join(dir, "cua-driver"),
		"CUA_DRIVER_RS_HOME":               filepath.Join(dir, "cua-driver"),
		"CUA_DRIVER_RS_TELEMETRY_ENABLED":  "false",
		"CUA_TELEMETRY_ENABLED":            "false",
		"DO_NOT_TRACK":                     "1",
		"CUA_DRIVER_RS_UPDATE_CHECK":       "false",
	}
	got := map[string]string{}
	for _, kv := range env {
		if k, v, ok := strings.Cut(kv, "="); ok {
			got[k] = v
		}
	}
	for k, w := range want {
		if got[k] != w {
			t.Fatalf("%s = %q, want %q", k, got[k], w)
		}
	}
}

func init() {
	if os.Getenv("BOTHOUSE_FAKE_CUA_MODE") == "1" && len(os.Args) >= 2 && (os.Args[1] == "serve" || os.Args[1] == "mcp") {
		runFakeCuaDriverProcess()
	}
}

func TestCuaDriverHost_SupervisionAndMCPToolCall(t *testing.T) {
	dir := t.TempDir()
	if runtime.GOOS != "windows" && len(cuaDriverSocketPath(dir)) >= cuaDriverMaxSunPath {
		shortDir, err := os.MkdirTemp("/tmp", "cua-host-")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.RemoveAll(shortDir) })
		dir = shortDir
	}

	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("BOTHOUSE_FAKE_CUA_MODE", "1")

	h := newCuaDriverHost(dir, true, func(string) (string, error) { return exe, nil }, dialCuaEndpointReady)
	defer h.Stop()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	ep, err := h.EnsureReady(ctx)
	if err != nil {
		t.Fatalf("EnsureReady: %v", err)
	}
	if !h.Running() {
		t.Fatal("expected Running() == true after EnsureReady")
	}
	if ep.SocketPath == "" || ep.Generation == 0 {
		t.Fatalf("unexpected endpoint: %+v", ep)
	}

	res, err := h.CallTool(ctx, "check_permissions", map[string]any{})
	if err != nil {
		t.Fatalf("CallTool: %v", err)
	}
	if res.IsError || res.Text != "host=ai.bothouse.desktop" {
		t.Fatalf("unexpected tool result: %+v", res)
	}

	h.Stop()
	if h.Running() {
		t.Fatal("expected Running() == false after Stop")
	}
	if _, ok := h.Endpoint(); ok {
		t.Fatal("expected Endpoint() false after Stop")
	}
}

func TestCuaDriverHost_EnsureReadyRequiresDesktop(t *testing.T) {
	prevHeadless := desktopHeadless.Swap(true)
	defer desktopHeadless.Store(prevHeadless)

	var h *CuaDriverHost
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if _, err := h.EnsureReady(ctx); !errors.Is(err, ErrDesktopRequired) {
		t.Fatalf("expected ErrDesktopRequired, got %v", err)
	}
}

func runFakeCuaDriverProcess() {
	if len(os.Args) < 2 {
		os.Exit(2)
	}
	switch os.Args[1] {
	case "serve":
		var sock string
		for i := 2; i+1 < len(os.Args); i++ {
			if os.Args[i] == "--socket" {
				sock = os.Args[i+1]
			}
		}
		if sock == "" || os.Getenv("CUA_DRIVER_EMBEDDED") != "1" {
			os.Exit(3)
		}
		ln, err := listenFakeCuaEndpoint(sock)
		if err != nil {
			os.Exit(4)
		}
		defer ln.Close()
		_, _ = io.Copy(io.Discard, os.Stdin)
		os.Exit(0)

	case "mcp":
		sc := bufio.NewScanner(os.Stdin)
		for sc.Scan() {
			var req struct {
				ID     json.RawMessage `json:"id"`
				Method string          `json:"method"`
			}
			if json.Unmarshal(sc.Bytes(), &req) != nil || len(req.ID) == 0 {
				continue
			}
			var result any
			switch req.Method {
			case "initialize":
				result = map[string]any{"protocolVersion": "2025-06-18", "capabilities": map[string]any{}}
			case "tools/call":
				result = map[string]any{
					"content": []map[string]any{{"type": "text", "text": "host=" + os.Getenv("CUA_DRIVER_HOST_BUNDLE_ID")}},
				}
			default:
				result = map[string]any{}
			}
			out, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result})
			fmt.Println(string(out))
		}
		os.Exit(0)

	default:
		os.Exit(2)
	}
}
