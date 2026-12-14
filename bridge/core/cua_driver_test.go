package core

import (
	"archive/tar"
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
	"net"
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

func shaHex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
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
	prevSpec := cuaArchiveSpec
	t.Cleanup(func() {
		cuaDownloadFn = prevDownload
		cuaVerifyVendorFn = prevVerify
		cuaArchiveSpec = prevSpec
	})

	downloads := 0
	cuaArchiveSpec = cuaDriverSpec{
		version:       "0.73.7-test",
		archiveName:   "test.tar.gz",
		archiveURL:    "https://example.invalid/test.tar.gz",
		archiveSHA256: shaHex(archive),
		binarySHA256:  shaHex(fakeBin),
	}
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
	cuaArchiveSpec.archiveSHA256 = strings.Repeat("0", 64)
	_ = os.Remove(p1)
	if _, err := EnsureCuaDriver(dir); !errors.Is(err, ErrUpdateChecksum) {
		t.Fatalf("expected ErrUpdateChecksum, got %v", err)
	}
	if fileExists(p1) {
		t.Fatalf("corrupt download must not leave binary at %s", p1)
	}
}

func TestCuaDriverEnv_IsolatedAndTelemetryOff(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "data")
	env := cuaDriverEnv(dir, true)
	want := map[string]string{
		"CUA_DRIVER_EMBEDDED":             "1",
		"CUA_DRIVER_HOST_BUNDLE_ID":       DesktopAppID,
		"CUA_DRIVER_PARENT_LIVENESS_STDIN": "1",
		"CUA_DRIVER_RS_HOME":              filepath.Join(dir, "cua-driver"),
		"CUA_DRIVER_RS_TELEMETRY_ENABLED": "false",
		"CUA_TELEMETRY_ENABLED":           "false",
		"DO_NOT_TRACK":                    "1",
		"CUA_DRIVER_RS_UPDATE_CHECK":      "false",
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
	dir, err := os.MkdirTemp("/tmp", "cua-host-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })

	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("BOTHOUSE_FAKE_CUA_MODE", "1")

	h := newCuaDriverHost(dir, true, func(string) (string, error) { return exe, nil }, dialUnixSocketReady)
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
		_ = os.Remove(sock)
		ln, err := net.Listen("unix", sock)
		if err != nil {
			os.Exit(4)
		}
		defer ln.Close()
		go func() {
			for {
				c, err := ln.Accept()
				if err != nil {
					return
				}
				_ = c.Close()
			}
		}()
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
