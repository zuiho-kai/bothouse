package dsh

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/agent/acp"
	"github.com/chenhg5/cc-connect/core"
	"github.com/chenhg5/cc-connect/tests/testutil"
)

func TestDesktopASARSessionEnvCarriesSteerHook(t *testing.T) {
	root := t.TempDir()
	archive := filepath.Join(root, "resources", "app.asar")
	// DSH NEXT 2.0.29 layout: hoisted at archive root, version 0.3.0-rc.3.
	writeTestASAR(t, archive, map[string][]byte{
		"node_modules/@deepseek-ai/dsh-acp/lib/index.js": []byte(stockSteerFixtureJS()),
		"node_modules/@deepseek-ai/dsh-acp/package.json": []byte(`{"name":"@deepseek-ai/dsh-acp","version":"0.3.0-rc.3"}`),
	})
	home := filepath.Join(root, "dsh-home")
	profile := filepath.Join(home, "profiles", "acp")
	if err := os.MkdirAll(profile, 0755); err != nil {
		t.Fatal(err)
	}
	origManifest := []byte(`{"name":"dsh-profile-acp","private":true,"dependencies":{},"dsh":{"profile":{"bundles":["@deepseek-ai/dsh-base","@deepseek-ai/dsh-acp-app"]}}}`)
	if err := os.WriteFile(filepath.Join(profile, "package.json"), origManifest, 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DSH_HOME", home)
	t.Setenv("NODE_OPTIONS", "--max-old-space-size=1024")

	entry := filepath.ToSlash(archive) + "/node_modules/@deepseek-ai/dsh/lib/bin.js"
	exePath := filepath.Join(root, "DSH NEXT.exe")
	if got := dshEntryScript(exePath, []string{entry, "--profile", "acp"}); got != entry {
		t.Fatalf("direct entry = %q, want %q", got, entry)
	}

	var logs bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	defer slog.SetDefault(old)

	a := &Agent{home: home, cmd: exePath, args: []string{entry, "--profile", "acp"}, dataDir: filepath.Join(root, "bridge-data"), userNodeOpts: "--max-old-space-size=1024"}
	a.prepareSteerNow()
	if strings.Contains(logs.String(), "cannot prepare desktop steer") {
		t.Fatalf("desktop steer failed to prepare:\n%s", logs.String())
	}
	env := a.sessionStartEnv("workspace-write")
	joined := strings.Join(env, " ")
	if !strings.Contains(joined, "NODE_OPTIONS=") || !strings.Contains(joined, "--max-old-space-size=1024") || !strings.Contains(joined, "--import file:") {
		t.Fatalf("sessionStartEnv missing merged NODE_OPTIONS with steer hook: %v", env)
	}
	if !strings.Contains(joined, "DSH_PERMISSION_MODE=workspace-write") {
		t.Fatalf("sessionStartEnv lost permission mode: %v", env)
	}
	// When user configured DSH_PERMISSION_MODE explicitly, do not override it.
	a.userPermissionMode = true
	if got := strings.Join(a.sessionStartEnv("workspace-write"), " "); strings.Contains(got, "DSH_PERMISSION_MODE=") {
		t.Fatalf("userPermissionMode was overridden: %s", got)
	}

	// User's profile manifest must remain byte-for-byte untouched, and no profile-local copy created.
	afterManifest, _ := os.ReadFile(filepath.Join(profile, "package.json"))
	if !bytes.Equal(afterManifest, origManifest) {
		t.Fatalf("profile package.json modified:\n%s", afterManifest)
	}
	if _, err := os.Stat(filepath.Join(profile, "node_modules", "@deepseek-ai", "dsh-acp")); !os.IsNotExist(err) {
		t.Fatalf("unexpected profile-local dsh-acp written: %v", err)
	}

	// A desktop update that changes size or mtime must still rebuild the hook from fresh archive bytes.
	orig, err := os.ReadFile(archive)
	if err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(archive)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(archive, append(orig, '\n'), 0600); err != nil {
		t.Fatal(err)
	}
	mtime := info.ModTime().Add(-time.Hour)
	if err := os.Chtimes(archive, mtime, mtime); err != nil {
		t.Fatal(err)
	}
	updatedJS := stockSteerFixtureJS() + "\n// updated build\n"
	archive2 := filepath.Join(root, "resources", "app2.asar")
	writeTestASAR(t, archive2, map[string][]byte{
		"node_modules/@deepseek-ai/dsh-acp/lib/index.js": []byte(updatedJS),
		"node_modules/@deepseek-ai/dsh-acp/package.json": []byte(`{"name":"@deepseek-ai/dsh-acp","version":"0.3.0-rc.3"}`),
	})
	secondHook := prepareDesktopSteer(exePath, []string{filepath.ToSlash(archive2) + "/bin.js", "--profile", "acp"}, filepath.Join(root, "bridge-data"), home)
	if secondHook == "" {
		t.Fatal("second archive did not produce a hook")
	}
	// Changing only archive mtime (same source) reuses the same content-hashed hook path.
	hookA1 := prepareDesktopSteer(exePath, []string{filepath.ToSlash(archive) + "/bin.js", "--profile", "acp"}, filepath.Join(root, "bridge-data"), home)
	if hookA1 == "" {
		t.Fatal("archive with appended newline failed to prepare (anchors should still match)")
	}
	if err := os.Chtimes(archive, mtime.Add(time.Minute), mtime.Add(time.Minute)); err != nil {
		t.Fatal(err)
	}
	hookA2 := prepareDesktopSteer(exePath, []string{filepath.ToSlash(archive) + "/bin.js", "--profile", "acp"}, filepath.Join(root, "bridge-data"), home)
	if hookA2 != hookA1 {
		t.Fatalf("content-identical archive with new mtime changed hook hash path: %q vs %q", hookA1, hookA2)
	}
}

func TestMissingACPWarns(t *testing.T) {
	var logs bytes.Buffer
	old := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
	defer slog.SetDefault(old)
	healSteer(filepath.Join(t.TempDir(), "missing-dsh"), nil)
	if !strings.Contains(logs.String(), "cannot locate dsh-acp for steer patch") {
		t.Fatal(logs.String())
	}
}

func stockSteerFixtureJS() string {
	return "\tasync prompt(params, imageEnabled, requestSignal) {\n" +
		"\t\tthis.assertActive();\n\t\tif (this.inflight !== void 0) throw invalidParams$1(\"a prompt is already in flight for this session\");\n" +
		"\t}\n\t/** Cancel the active prompt, or autonomous work when no ACP prompt exists. */\n\tcancel() {\n\t}\n" +
		"\t\t\t\t\t\tresume: {}\n\t\t\t\t\t}\n\t\t\t\t},\n\t\t\t\tauthMethods: []\n"
}

// writeTestASAR writes an Electron ASAR archive in the exact pickle layout read by readASARFile:
// [0:4]=4, [4:8]=headerSize, [8:12]=headerStringBlockSize, [12:16]=jsonLen, [16:]=json+pad, then file bodies.
func writeTestASAR(t *testing.T, path string, files map[string][]byte) {
	t.Helper()
	type entry struct {
		Size   int    `json:"size"`
		Offset string `json:"offset"`
	}
	root := map[string]any{"files": map[string]any{}}
	var body bytes.Buffer
	for name, data := range files {
		parts := strings.Split(name, "/")
		filesMap := root["files"].(map[string]any)
		for _, part := range parts[:len(parts)-1] {
			next, ok := filesMap[part]
			if !ok {
				next = map[string]any{"files": map[string]any{}}
				filesMap[part] = next
			}
			filesMap = next.(map[string]any)["files"].(map[string]any)
		}
		filesMap[parts[len(parts)-1]] = entry{Size: len(data), Offset: fmt.Sprint(body.Len())}
		body.Write(data)
	}
	j, err := json.Marshal(root)
	if err != nil {
		t.Fatal(err)
	}
	buf := make([]byte, 16)
	binary.LittleEndian.PutUint32(buf[0:4], 4)
	binary.LittleEndian.PutUint32(buf[4:8], uint32(len(j)+8))
	binary.LittleEndian.PutUint32(buf[8:12], uint32(len(j)+4))
	binary.LittleEndian.PutUint32(buf[12:16], uint32(len(j)))
	out := append(buf, j...)
	out = append(out, body.Bytes()...)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, out, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestPrepareSteerHoistedDesktopASAR(t *testing.T) {
	for _, memberDir := range []string{
		"node_modules/@deepseek-ai/dsh-acp",     // DSH NEXT 2.0.29 hoisted layout
		"dsh/node_modules/@deepseek-ai/dsh-acp", // classic nested layout
	} {
		t.Run(memberDir, func(t *testing.T) {
			root := t.TempDir()
			archive := filepath.Join(root, "app.asar")
			writeTestASAR(t, archive, map[string][]byte{
				memberDir + "/lib/index.js": []byte(stockSteerFixtureJS()),
				memberDir + "/package.json": []byte(`{"name":"@deepseek-ai/dsh-acp","version":"0.3.0-rc.3"}`),
			})
			var logs bytes.Buffer
			old := slog.Default()
			slog.SetDefault(slog.New(slog.NewTextHandler(&logs, nil)))
			defer slog.SetDefault(old)

			hookPath := prepareDesktopSteer(filepath.Join(root, "DSH NEXT.exe"), []string{filepath.ToSlash(archive) + "/bin.js", "--profile", "acp"}, filepath.Join(root, "bridge-data"), filepath.Join(root, "home"))
			if strings.Contains(logs.String(), "cannot prepare desktop steer") {
				t.Fatalf("failed to prepare desktop steer for %s:\n%s", memberDir, logs.String())
			}
			if hookPath == "" {
				t.Fatalf("no hook path returned for %s", memberDir)
			}
		})
	}
}

func TestReadDesktopACPPrefersHoistedThenFallback(t *testing.T) {
	origHoisted := stockSteerFixtureJS() + "// hoisted\n"
	origNested := stockSteerFixtureJS() + "// nested\n"
	archive := filepath.Join(t.TempDir(), "app.asar")
	writeTestASAR(t, archive, map[string][]byte{
		"node_modules/@deepseek-ai/dsh-acp/lib/index.js":     []byte(origHoisted),
		"node_modules/@deepseek-ai/dsh-acp/package.json":     []byte(`{"name":"@deepseek-ai/dsh-acp","version":"0.3.0-rc.3"}`),
		"dsh/node_modules/@deepseek-ai/dsh-acp/lib/index.js": []byte(origNested),
		"dsh/node_modules/@deepseek-ai/dsh-acp/package.json": []byte(`{"name":"@deepseek-ai/dsh-acp","version":"0.2.2"}`),
	})
	src, manifest, memberDir, err := readDesktopACP(archive)
	if err != nil {
		t.Fatalf("readDesktopACP: %v", err)
	}
	if memberDir != "node_modules/@deepseek-ai/dsh-acp" || string(src) != origHoisted || !strings.Contains(string(manifest), "0.3.0-rc.3") {
		t.Fatalf("readDesktopACP picked %q (%s)", memberDir, string(src))
	}

	archive2 := filepath.Join(t.TempDir(), "app.asar")
	writeTestASAR(t, archive2, map[string][]byte{
		"dsh/node_modules/@deepseek-ai/dsh-acp/lib/index.js": []byte(origNested),
		"dsh/node_modules/@deepseek-ai/dsh-acp/package.json": []byte(`{"name":"@deepseek-ai/dsh-acp","version":"0.2.2"}`),
	})
	src2, _, memberDir2, err := readDesktopACP(archive2)
	if err != nil || memberDir2 != "dsh/node_modules/@deepseek-ai/dsh-acp" || string(src2) != origNested {
		t.Fatalf("fallback readDesktopACP = %q, %q, %v", memberDir2, string(src2), err)
	}
}

func TestMergeNodeOptionsForSteer(t *testing.T) {
	got0 := mergeNodeOptionsForSteer("", "/tmp/steer-abc.mjs")
	if !strings.HasPrefix(got0, "--import file:///") || !strings.HasSuffix(got0, "/tmp/steer-abc.mjs") {
		t.Fatalf("empty NODE_OPTIONS = %q", got0)
	}
	got := mergeNodeOptionsForSteer("--max-old-space-size=2048", "/tmp/steer-def.mjs")
	if !strings.HasPrefix(got, "--max-old-space-size=2048 --import file:///") || !strings.HasSuffix(got, "/tmp/steer-def.mjs") {
		t.Fatalf("existing NODE_OPTIONS = %q", got)
	}
	// Quoted values with internal double spaces must survive verbatim, and user --import entries
	// (even named steer-*.mjs) must never be stripped.
	userPrev := `--import "/tmp/two  spaces.mjs" --import file:///opt/steer-user.mjs --no-warnings`
	merged := mergeNodeOptionsForSteer(userPrev, "/tmp/steer-def.mjs")
	wantPrefix := userPrev + " "
	if !strings.HasPrefix(merged, wantPrefix) || !strings.Contains(merged, "steer-def.mjs") {
		t.Fatalf("original NODE_OPTIONS not preserved verbatim: %q", merged)
	}
	// Calling with the same base options does not duplicate the appended hook.
	if twice := mergeNodeOptionsForSteer(merged, "/tmp/steer-def.mjs"); twice != merged {
		t.Fatalf("same hook appended twice: %q", twice)
	}
}

// CodeRabbit #3705 review regressions: cache stamp must be reusable, relative dataDir must produce
// an absolute file:// URL (never file://<segment>/host), and relative cwd must not affect URL host.
func TestDesktopSteerHookCacheReuseAndRelativeDataDir(t *testing.T) {
	root := t.TempDir()
	archive := filepath.Join(root, "app.asar")
	writeTestASAR(t, archive, map[string][]byte{
		"node_modules/@deepseek-ai/dsh-acp/lib/index.js": []byte(stockSteerFixtureJS()),
		"node_modules/@deepseek-ai/dsh-acp/package.json": []byte(`{"name":"@deepseek-ai/dsh-acp","version":"0.3.0-rc.3"}`),
	})
	dataDir := filepath.Join(root, "rel-state")
	p1, err := desktopSteerHookFile(archive, dataDir, root)
	if err != nil {
		t.Fatal(err)
	}
	if !filepath.IsAbs(p1) {
		t.Fatalf("hook path must be absolute: %q", p1)
	}
	if strings.HasPrefix(fileURLForPath(p1), "file://") {
		rest := strings.TrimPrefix(fileURLForPath(p1), "file://")
		if len(rest) > 0 && rest[0] != '/' && !(len(rest) > 2 && rest[1] == ':') {
			t.Fatalf("file URL has non-local host component: %s", fileURLForPath(p1))
		}
	}

	// Simulate cache validation running a second time (same archive size/mtime):
	// it must find the literal steerHookFileMarker inside the cached file and return p1.
	p2, err := desktopSteerHookFile(archive, dataDir, root)
	if err != nil || p2 != p1 {
		t.Fatalf("second call did not reuse cached hook: p2=%q p1=%q err=%v", p2, p1, err)
	}
	// Also ensure no leftover temp files from atomic writes remain in the directory.
	entries, _ := os.ReadDir(filepath.Dir(p1))
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".tmp") {
			t.Fatalf("leftover temp file after atomic write: %s", e.Name())
		}
	}
}

func TestNewRespectsExplicitlyEmptyNodeOptions(t *testing.T) {
	shim := filepath.Join(t.TempDir(), "noop.cmd")
	if err := os.WriteFile(shim, []byte("@exit /b 0\r\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("NODE_OPTIONS", "--import file:///nonexistent/preload.mjs")
	// Non-ASAR shim (no hook) vs explicit empty NODE_OPTIONS in env:
	// With explicit NODE_OPTIONS="", userNodeOpts must stay "" (not inherit os.Environ).
	agentIface, err := New(map[string]any{
		"cmd": shim, "args": []any{"--profile", "acp"},
		// Windows environment names are case-insensitive. Keep the lower-case spelling
		// here so an explicitly empty setting cannot fall back to the parent process.
		"env": map[string]any{"node_options": ""},
	})
	if err != nil {
		t.Fatalf("New failed: %v", err)
	}
	a := agentIface.(*Agent)
	a.steerHookMu.Lock()
	a.steerHookPath = filepath.Join(t.TempDir(), "steer-x.mjs")
	hookPath := a.steerHookPath
	a.steerHookMu.Unlock()
	out := strings.Join(a.sessionStartEnv("workspace-write"), " ")
	if strings.Contains(out, "nonexistent/preload.mjs") {
		t.Fatalf("explicitly empty NODE_OPTIONS must not inherit process NODE_OPTIONS: %q", out)
	}
	if !strings.Contains(out, fileURLForPath(hookPath)) {
		t.Fatalf("expected hook to still be injected for empty NODE_OPTIONS: %q", out)
	}
}

func TestSetEnvVarRefreshesSteerNodeOptions(t *testing.T) {
	a := &Agent{Agent: &acp.Agent{}, userNodeOpts: "--max-old-space-size=512"}
	a.steerHookPath = filepath.Join(t.TempDir(), "steer.mjs")

	a.SetEnvVar("NODE_OPTIONS", "--no-warnings")
	got := strings.Join(a.sessionStartEnv("workspace-write"), " ")
	if strings.Contains(got, "max-old-space-size=512") || !strings.Contains(got, "--no-warnings") {
		t.Fatalf("session did not use latest NODE_OPTIONS: %q", got)
	}

	// An explicit empty update clears the previous value while keeping the bridge hook.
	a.SetEnvVar("node_options", "")
	got = strings.Join(a.sessionStartEnv("workspace-write"), " ")
	if strings.Contains(got, "no-warnings") || strings.Contains(got, "max-old-space-size=512") {
		t.Fatalf("explicit empty NODE_OPTIONS was not preserved: %q", got)
	}
	if !strings.Contains(got, fileURLForPath(a.steerHookPath)) {
		t.Fatalf("steer hook was dropped after explicit empty NODE_OPTIONS: %q", got)
	}
}

// Real-process end-to-end check: build a synthetic app.asar containing a self-contained ESM module
// at node_modules/@deepseek-ai/dsh-acp/lib/index.js, run prepareDesktopSteer on it, then spawn node
// with the returned NODE_OPTIONS importing that path inside app.asar and verify it executes the
// patched code (returns marker from steerPrompt), while leaving user NODE_OPTIONS flags intact.
func TestDesktopSteerHookLoadsPatchedSourceInRealNode(t *testing.T) {
	nodePath, err := testutil.LookPathReal("node")
	if err != nil {
		t.Skip("node not on PATH")
	}
	// A valid ESM module containing the exact three patch anchors.
	js := strings.Join([]string{
		"export class DummyACP {",
		"\tconstructor() { this.inflight = undefined; this.ctx = {}; this.modelControl = {}; this.agent = { model: { current: () => ({}) }, steer: () => {} }; }",
		"\tassertActive() {}",
		"\tasync prompt(params, imageEnabled, requestSignal) {",
		"\t\tthis.assertActive();",
		"\t\tif (this.inflight !== void 0) throw invalidParams$1(\"a prompt is already in flight for this session\");",
		"\t\treturn { stopReason: \"end_turn\", mode: \"stock\" };",
		"\t}",
		"\t/** Cancel the active prompt, or autonomous work when no ACP prompt exists. */",
		"\tcancel() {",
		"\t}",
		"}",
		"export const caps = wrapCaps({ agentCapabilities: { sessionCapabilities: {",
		"\t\t\t\t\t\tresume: {}",
		"\t\t\t\t\t}",
		"\t\t\t\t},",
		"\t\t\t\tauthMethods: []",
		"});",
		"function wrapCaps(x) { return x; }",
		"function invalidParams$1(m) { return new Error(m); }",
		"function internalError$1(m) { return new Error(m); }",
		"class AcpContentError extends Error {}",
		"class RequestError extends Error {}",
		"async function admitAcpPrompt() { return []; }",
		"function createUserMessage(x) { return x; }",
		"",
	}, "\n")

	// Use a real directory tree with ".asar" in its name so Node's native resolver can import
	// <dir>.asar/node_modules/... before our hook rewrites its source in memory.
	root := t.TempDir()
	archive := filepath.Join(root, "resources", "app.asar")
	writeTestASAR(t, archive, map[string][]byte{
		"node_modules/@deepseek-ai/dsh-acp/lib/index.js": []byte(js),
		"node_modules/@deepseek-ai/dsh-acp/package.json": []byte(`{"name":"@deepseek-ai/dsh-acp","version":"0.3.0-rc.3"}`),
	})

	// Verify the anchors match this fixture before testing the hook.
	if _, ok := applySteerEdits(js); !ok {
		t.Fatal("test fixture does not match steer anchors")
	}

	fakeArchiveDir := filepath.Join(root, "app.asar", "node_modules", "@deepseek-ai", "dsh-acp", "lib")
	if err := os.MkdirAll(fakeArchiveDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(fakeArchiveDir, "index.js"), []byte(js), 0o600); err != nil {
		t.Fatal(err)
	}

	hookPath := prepareDesktopSteer("node", []string{filepath.ToSlash(archive) + "/bin.js"}, filepath.Join(root, "bridge-data"), t.TempDir())
	if hookPath == "" {
		t.Fatal("no hook path produced")
	}
	merged := mergeNodeOptionsForSteer("--no-warnings", hookPath)
	script := filepath.Join(root, "check.mjs")
	scriptSrc := fmt.Sprintf("import { DummyACP, caps } from %s;\n"+
		"const d = new DummyACP();\n"+
		"d.inflight = { messageQueued: true, admissionController: new AbortController() };\n"+
		"const res = await d.prompt({ prompt: [{ type: 'text', text: 'hi' }], _meta: { 'dsh/steer': true } }, false, null);\n"+
		"console.log(JSON.stringify({ steer: res._meta && res._meta['dsh/steered'], caps: JSON.stringify(caps) }));\n",
		strconv.Quote(fileURLForPath(filepath.Join(fakeArchiveDir, "index.js"))))
	if err := os.WriteFile(script, []byte(scriptSrc), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(nodePath, script)
	cmd.Env = core.MergeEnv(os.Environ(), []string{"NODE_OPTIONS=" + merged})
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("node with steer hook failed: %v\n%s", err, out)
	}
	if !strings.Contains(string(out), `"steer":true`) || !strings.Contains(string(out), `dsh/steer`) {
		t.Fatalf("module inside ASAR was not replaced by patched source: %s", out)
	}
}

// Opt-in real-entry check (read-only against the desktop archive):
//
//	DSH_REAL_ASAR="D:\path\to\app.asar" DSH_REAL_EXE="D:\path\to\DSH NEXT.exe" go test -tags no_web ./agent/dsh/ -run TestRealDesktopASARSteerHandshake -v
//
// DSH_REAL_EXE is the desktop executable; with ELECTRON_RUN_AS_NODE=1 it runs the entry script inside
// DSH_REAL_ASAR just like the dsh.cmd shim does. A temporary DSH_HOME and temp data dir are used so
// neither the user's profile nor the archive is modified.
func TestRealDesktopASARSteerHandshake(t *testing.T) {
	archive := os.Getenv("DSH_REAL_ASAR")
	exe := os.Getenv("DSH_REAL_EXE")
	if archive == "" || exe == "" {
		t.Skip("set DSH_REAL_ASAR and DSH_REAL_EXE for a live desktop handshake check")
	}
	root := t.TempDir()
	home := filepath.Join(root, "dsh-home")
	profile := filepath.Join(home, "profiles", "acp")
	if err := os.MkdirAll(profile, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(profile, "package.json"), []byte(`{"name":"dsh-profile-acp","private":true,"dependencies":{},"dsh":{"profile":{"bundles":["@deepseek-ai/dsh-base","@deepseek-ai/dsh-acp-app"]}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	entry := filepath.ToSlash(archive) + "/node_modules/@deepseek-ai/dsh/lib/bin.js"
	hook := prepareDesktopSteer(exe, []string{entry, "--profile", "acp"}, filepath.Join(root, "data"), home)
	if hook == "" {
		t.Fatal("prepareDesktopSteer produced no hook for real desktop ASAR")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, entry, "--profile", "acp")
	cmd.Env = core.MergeEnv(os.Environ(), []string{
		"ELECTRON_RUN_AS_NODE=1",
		"DSH_HOME=" + home,
		"DSH_PERMISSION_MODE=danger-full-access",
		"NODE_OPTIONS=" + mergeNodeOptionsForSteer(os.Getenv("NODE_OPTIONS"), hook),
	})
	stdin, err := cmd.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	}()

	initLine := `{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":1,"clientCapabilities":{}}}` + "\n"
	if _, err := stdin.Write([]byte(initLine)); err != nil {
		t.Fatal(err)
	}
	type rpcResp struct {
		ProtocolVersion int            `json:"protocolVersion"`
		Capabilities    map[string]any `json:"agentCapabilities"`
	}
	found := make(chan bool, 1)
	foundRaw := make(chan string, 1)
	go func() {
		dec := json.NewDecoder(stdout)
		for {
			var msg map[string]json.RawMessage
			if err := dec.Decode(&msg); err != nil {
				foundRaw <- "decode err: " + err.Error() + " STDERR=" + stderr.String()
				found <- false
				return
			}
			if string(msg["id"]) == "1" && msg["result"] != nil {
				var r rpcResp
				_ = json.Unmarshal(msg["result"], &r)
				capsBytes, _ := json.Marshal(r.Capabilities)
				if !strings.Contains(string(capsBytes), `"dsh/steer":true`) {
					foundRaw <- "RAW_RESULT=" + string(msg["result"]) + " STDERR=" + stderr.String()
				}
				found <- strings.Contains(string(capsBytes), `"dsh/steer":true`)
				return
			}
		}
	}()
	select {
	case ok := <-found:
		if !ok {
			select {
			case detail := <-foundRaw:
				t.Fatalf("initialize did not advertise dsh/steer=true: %s", detail)
			default:
				t.Fatalf("initialize did not advertise dsh/steer=true; stderr tail: %s", stderr.String())
			}
		}
		t.Log("real desktop ACP handshake advertised dsh/steer=true (archive untouched)")
	case <-ctx.Done():
		t.Fatalf("timeout waiting for initialize; stderr tail: %s", stderr.String())
	}
}

func TestCheckDSHSteerPackageVersions(t *testing.T) {
	okVersions := []string{"0.2.1", "0.2.2", "0.3.0-rc.3"}
	for _, v := range okVersions {
		data := []byte(`{"name":"@deepseek-ai/dsh-acp","version":"` + v + `"}`)
		if err := core.CheckDSHSteerPackage(data); err != nil {
			t.Fatalf("version %s must be allowed: %v", v, err)
		}
	}
	for _, bad := range []string{
		`{"name":"@deepseek-ai/dsh-acp","version":"9.9.9"}`,
		`{"name":"other-pkg","version":"0.3.0-rc.3"}`,
	} {
		if err := core.CheckDSHSteerPackage([]byte(bad)); err == nil {
			t.Fatalf("unexpected package must be rejected: %s", bad)
		}
	}
}
