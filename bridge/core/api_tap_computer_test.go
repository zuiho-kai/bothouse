package core

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestComputerParse(t *testing.T) {
	cases := []struct {
		args    string
		kind    computerActionKind
		wantErr string
	}{
		{`{"action":"list_apps"}`, computerRead, ""},
		{`{"action":"click","args":{"pid":12,"element_token":"s00000001:3"}}`, computerApp, ""},
		{`{"action":"click","args":{"pid":12,"delivery_mode":"foreground"}}`, computerFronted, ""},
		{`{"action":"click","args":{"x":1,"y":2,"scope":"desktop","pid":3}}`, computerFronted, ""},
		{`{"action":"bring_to_front","args":{"pid":12}}`, computerFronted, ""},
		{`{"action":"launch_app","args":{"name":"Calculator"}}`, computerApp, ""},
		{`{"action":"click","args":{"element_token":"s00000001:3"}}`, computerApp, "pid"},
		{`{"action":"launch_app","args":{}}`, computerApp, "name or bundle_id"},
		{`{"action":"browser_click","args":{"pid":1}}`, 0, "unknown action"},
		{`{"action":"kill_app","args":{"pid":1}}`, 0, "unknown action"},
		{`{"action":"run_script","args":{}}`, 0, "unknown action"},
	}
	for _, c := range cases {
		_, kind, _, err := parseComputerCall(json.RawMessage(c.args))
		if c.wantErr != "" {
			if err == nil || !strings.Contains(err.Error(), c.wantErr) {
				t.Errorf("%s: err = %v, want %q", c.args, err, c.wantErr)
			}
			continue
		}
		if err != nil || kind != c.kind {
			t.Errorf("%s: kind %v err %v, want %v", c.args, kind, err, c.kind)
		}
	}
}

func TestComputerAskOncePerAppAndAlwaysForFront(t *testing.T) {
	old := computerAppName
	computerAppName = func(_ context.Context, t computerTarget) string { return "Calculator" }
	t.Cleanup(func() { computerAppName = old })
	call := TapCall{Caller: TapResult{SessionKey: "desktop:general:u1"}, Tool: ComputerTool,
		Args: json.RawMessage(`{"action":"click","args":{"pid":5,"element_token":"s00000001:1"}}`)}
	t.Cleanup(func() { computerAllowed.Delete(computerAllowKey("desktop:general:u1", "Calculator")) })

	if what, ask, _ := computerAsk(TapCall{Caller: call.Caller, Args: json.RawMessage(`{"action":"list_apps"}`)}); ask {
		t.Fatalf("list_apps asked: %q", what)
	}
	what, ask, insist := computerAsk(call)
	if !ask || insist != TapInsistOverMode || !strings.Contains(what, `"Calculator"`) {
		t.Fatalf("first action: what=%q ask=%v insist=%v", what, ask, insist)
	}
	computerAllowed.Store(computerAllowKey("desktop:general:u1", "Calculator"), true) // as Handle does after "allow"
	if _, ask, _ := computerAsk(call); ask {
		t.Fatal("asked again for an allowed app")
	}
	other := call
	other.Caller.SessionKey = "desktop:other:u1"
	if _, ask, _ := computerAsk(other); !ask {
		t.Fatal("another session did not ask")
	}
	front := call
	front.Args = json.RawMessage(`{"action":"click","args":{"pid":5,"x":1,"y":1,"delivery_mode":"foreground"}}`)
	what, ask, insist = computerAsk(front)
	if !ask || insist != TapInsistAlways || !strings.Contains(what, "front") {
		t.Fatalf("foreground: what=%q ask=%v insist=%v", what, ask, insist)
	}
}

func TestPermissionAutoApprovesInsist(t *testing.T) {
	cases := []struct {
		session, mode bool
		insist        TapInsist
		want          bool
	}{
		{false, true, TapInsistNone, true},
		{true, false, TapInsistNone, true},
		{false, false, TapInsistNone, false},
		{false, true, TapInsistOverMode, false}, // approve-all mode still shows the card
		{true, true, TapInsistOverMode, true},   // the user's "allow all" answers it
		{true, true, TapInsistAlways, false},    // bringing to the front always asks
	}
	for _, c := range cases {
		if got := permissionAutoApproves(c.session, c.mode, c.insist); got != c.want {
			t.Errorf("session=%v mode=%v insist=%v: got %v", c.session, c.mode, c.insist, got)
		}
	}
}

func TestComputerToolNotForCodex(t *testing.T) {
	tool, ok := tapTool(ComputerTool)
	if !ok {
		t.Fatal("computer tool not registered")
	}
	if tapToolFor(tool, "codex") {
		t.Fatal("computer tool offered to codex, which has its own")
	}
	if !tapToolFor(tool, "claudecode") || !tapToolFor(tool, "dsh") || !tapToolFor(tool, "acp") {
		t.Fatal("computer tool not offered to CLIs without their own")
	}
}

func TestComputerToolOffUntilInstalled(t *testing.T) {
	oldSup := computerSupported
	computerSupported = func() bool { return true }
	t.Cleanup(func() { computerSupported = oldSup })
	dir := t.TempDir()
	computerHost.mu.Lock()
	oldDir := computerHost.dataDir
	computerHost.dataDir = dir
	computerHost.mu.Unlock()
	t.Cleanup(func() { computerHost.mu.Lock(); computerHost.dataDir = oldDir; computerHost.mu.Unlock() })
	for _, tl := range TapToolsEnabled() {
		if tl.Name == ComputerTool {
			t.Fatal("computer tool listed with no driver installed")
		}
	}
	if runtime.GOOS != "darwin" {
		return
	}
	pkg := computerDriverPackages[runtime.GOARCH]
	bin := computerDriverBin(dir)
	_ = os.MkdirAll(filepath.Dir(bin), 0o755)
	_ = os.WriteFile(bin, []byte("x"), 0o755)
	_ = os.WriteFile(computerDriverMarker(dir), []byte(pkg.SHA256+"\n"), 0o644)
	found := false
	for _, tl := range TapToolsEnabled() {
		found = found || tl.Name == ComputerTool
	}
	if !found {
		t.Fatal("computer tool not listed with the driver installed")
	}
	computerSupported = func() bool { return false }
	for _, tl := range TapToolsEnabled() {
		if tl.Name == ComputerTool {
			t.Fatal("computer tool listed on a command-line bridge")
		}
	}
}

func testDriverArchive(t *testing.T) []byte {
	var buf bytes.Buffer
	gz := gzip.NewWriter(&buf)
	tw := tar.NewWriter(gz)
	add := func(name string, mode int64, body string) {
		_ = tw.WriteHeader(&tar.Header{Name: name, Mode: mode, Size: int64(len(body)), Typeflag: tar.TypeReg})
		_, _ = tw.Write([]byte(body))
	}
	_ = tw.WriteHeader(&tar.Header{Name: "cua-driver-rs-x/", Mode: 0o755, Typeflag: tar.TypeDir})
	add("cua-driver-rs-x/cua-driver", 0o755, "#!/bin/sh\n")
	add("cua-driver-rs-x/LICENSE", 0o644, "MIT")
	_ = tw.Close()
	_ = gz.Close()
	return buf.Bytes()
}

func TestInstallComputerDriverChecksum(t *testing.T) {
	if runtime.GOOS != "darwin" {
		t.Skip("macOS only")
	}
	archive := testDriverArchive(t)
	oldDl, oldPkgs := computerDownload, computerDriverPackages
	t.Cleanup(func() { computerDownload, computerDriverPackages = oldDl, oldPkgs })
	computerDownload = func(_ context.Context, _ string, w io.Writer) error { _, err := w.Write(archive); return err }

	dir := t.TempDir()
	computerDriverPackages = map[string]computerDriverPackage{runtime.GOARCH: {URL: "x", SHA256: strings.Repeat("0", 64)}}
	if err := InstallComputerDriver(context.Background(), dir, io.Discard); err == nil || !strings.Contains(err.Error(), "checksum") {
		t.Fatalf("bad checksum: err = %v", err)
	}
	if ComputerDriverInstalled(dir) {
		t.Fatal("installed despite a bad checksum")
	}
	if _, err := os.Stat(computerDriverDir(dir)); err == nil {
		t.Fatal("left files despite a bad checksum")
	}

	sum := sha256.Sum256(archive)
	computerDriverPackages = map[string]computerDriverPackage{runtime.GOARCH: {URL: "x", SHA256: hex.EncodeToString(sum[:])}}
	if err := InstallComputerDriver(context.Background(), dir, io.Discard); err != nil {
		t.Fatal(err)
	}
	if !ComputerDriverInstalled(dir) {
		t.Fatal("not installed")
	}
	st, err := os.Stat(computerDriverBin(dir))
	if err != nil || st.Mode()&0o111 == 0 {
		t.Fatalf("driver program: %v %v", st, err)
	}
	if !strings.HasPrefix(computerDriverHome(dir), ComputerDriverRoot(dir)) {
		t.Fatal("driver data folder is not under the bridge's own folder")
	}
	if err := UninstallComputerDriver(dir); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(ComputerDriverRoot(dir)); !os.IsNotExist(err) {
		t.Fatal("uninstall left the driver folder")
	}
}

func TestComputerDriverEnvOwnHomeNoTelemetry(t *testing.T) {
	env := computerDriverEnv("/data")
	want := map[string]string{
		"HOME": "/data/tools/cua-driver/home", "CUA_DRIVER_RS_HOME": "/data/tools/cua-driver/home",
		"CUA_DRIVER_RS_TELEMETRY_ENABLED": "false", "CUA_TELEMETRY_ENABLED": "false",
		"CUA_DRIVER_RS_UPDATE_CHECK": "false", "CUA_DRIVER_EMBEDDED": "1",
	}
	got := map[string]string{}
	for _, kv := range env {
		if k, v, ok := strings.Cut(kv, "="); ok {
			got[k] = v
		}
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("%s = %q, want %q", k, got[k], v)
		}
	}
}

func TestIsDesktopApp(t *testing.T) {
	old := desktopExecutable
	t.Cleanup(func() { desktopExecutable = old; desktopMarked.Store(false) })
	t.Setenv("XPC_SERVICE_NAME", "")
	desktopExecutable = func() (string, error) { return "/Applications/Bothouse.app/Contents/MacOS/bothouse", nil }
	if got := IsDesktopApp(); got != (runtime.GOOS == "darwin") {
		t.Fatalf("app bundle program: %v", got)
	}
	desktopExecutable = func() (string, error) { return "/Users/u/.local/bin/bothouse", nil }
	if IsDesktopApp() {
		t.Fatal("bare program counted as the desktop app")
	}
	MarkDesktopApp()
	if !IsDesktopApp() {
		t.Fatal("tray-marked process not the desktop app")
	}
}

func TestComputerSaveImages(t *testing.T) {
	dir := t.TempDir()
	computerHost.mu.Lock()
	oldDir := computerHost.dataDir
	computerHost.dataDir = dir
	computerHost.mu.Unlock()
	t.Cleanup(func() { computerHost.mu.Lock(); computerHost.dataDir = oldDir; computerHost.mu.Unlock() })
	img := strings.Repeat("A", 100)
	out := computerSaveImages(`{"pid":1,"screenshot_png_b64":"` + img + `","screenshot_mime_type":"image/png"}`)
	if strings.Contains(out, img) || !strings.Contains(out, "screenshot_png_file") {
		t.Fatalf("image not replaced: %s", out)
	}
}
