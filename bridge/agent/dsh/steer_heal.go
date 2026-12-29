package dsh

// Steer self-heal (#1570). The bridge folds a message sent while a turn runs into that turn only
// when dsh-acp advertises "dsh/steer" (agent/acp/session_steer.go). Stock DSH does not; the patch
// lives in dsh/runtime-patches/dsh-acp-steer.patch and dsh/install.sh applies it, but any npm
// reinstall or upgrade of DSH drops it and nothing said so: 10-28 (new install path) and again
// 11-12 (agentm moved to hw190, DSH reinstalled), each time the busy bot only answered
// 「将在当前任务完成后处理」. Now every DSH session start checks the installed dsh-acp and puts the
// same three edits back when they are missing; when it cannot (unknown version, read-only
// install) it logs a warning that says busy messages will queue.

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"

	"github.com/chenhg5/cc-connect/core"
)

const steerHealMarker = `"dsh/steer"`

// The steer's admission call. The model route is read the way the installed dsh-acp reads it for
// an ordinary prompt: 0.2.1 has modelControl.snapshot(), 0.2.2 dropped it for agent.model.current().
// steerAdmitOld is what the patch wrote until #882; on 0.2.2 it threw "this.modelControl.snapshot is
// not a function", the steer was refused and every busy message queued behind the running turn.
const (
	steerAdmitOld = "admitAcpPrompt(this.ctx, this.modelControl.snapshot(), params.prompt, imageEnabled, controller.signal)"
	steerAdmit    = "admitAcpPrompt(this.ctx, this.modelControl.snapshot?.() ?? this.agent.model.current(), params.prompt, imageEnabled, controller.signal)"
)

// steerEdit is one hunk of dsh-acp-steer.patch: anchor (found exactly once) is replaced by text,
// or, with before, text goes in front of it.
type steerEdit struct {
	anchor string
	text   string
	before bool
}

var steerEdits = []steerEdit{
	{
		anchor: "\t\tthis.assertActive();\n\t\tif (this.inflight !== void 0) throw invalidParams$1(\"a prompt is already in flight for this session\");",
		text: "\t\tthis.assertActive();\n" +
			"\t\t// [bothouse patch] Only a request that asks to steer (_meta \"dsh/steer\") joins a running prompt;\n" +
			"\t\t// any other busy prompt keeps the stock rejection.\n" +
			"\t\tif (params._meta?.[\"dsh/steer\"] === true) return this.steerPrompt(params, imageEnabled, requestSignal);\n" +
			"\t\tif (this.inflight !== void 0) throw invalidParams$1(\"a prompt is already in flight for this session\");",
	},
	{
		anchor: "\t/** Cancel the active prompt, or autonomous work when no ACP prompt exists. */\n\tcancel() {",
		text: "\t/**\n" +
			"\t* [bothouse patch] Busy-session prompt: hand the message to the running turn as\n" +
			"\t* agent.steer (consumed at the next model step, after the current tool call),\n" +
			"\t* and answer at once. Output keeps flowing through the in-flight prompt, which\n" +
			"\t* settles only after the steered work goes idle.\n" +
			"\t*/\n" +
			"\tasync steerPrompt(params, imageEnabled, requestSignal) {\n" +
			"\t\t// Steerable: a prompt whose own message is already queued and which is not being cancelled.\n" +
			"\t\t// Anything else is refused so the client queues the message; a steer never starts a turn.\n" +
			"\t\tconst steerable = () => {\n" +
			"\t\t\tconst inflight = this.inflight;\n" +
			"\t\t\treturn inflight !== void 0 && inflight.messageQueued && !inflight.admissionController.signal.aborted;\n" +
			"\t\t};\n" +
			"\t\tif (!steerable()) throw invalidParams$1(\"no running prompt to steer\");\n" +
			"\t\tconst controller = new AbortController();\n" +
			"\t\tconst onAbort = () => controller.abort(new Error(\"ACP steer request cancelled\"));\n" +
			"\t\trequestSignal?.addEventListener(\"abort\", onAbort, { once: true });\n" +
			"\t\ttry {\n" +
			"\t\t\tconst content = await " + steerAdmit + ";\n" +
			"\t\t\tcontroller.signal.throwIfAborted();\n" +
			"\t\t\tif (!steerable()) throw invalidParams$1(\"no running prompt to steer\");\n" +
			"\t\t\tthis.agent.steer(createUserMessage({\n" +
			"\t\t\t\tcontent,\n" +
			"\t\t\t\tsource: { kind: \"user\" }\n" +
			"\t\t\t}));\n" +
			"\t\t\treturn {\n" +
			"\t\t\t\tstopReason: \"end_turn\",\n" +
			"\t\t\t\t_meta: { \"dsh/steered\": true }\n" +
			"\t\t\t};\n" +
			"\t\t} catch (error) {\n" +
			"\t\t\tif (error instanceof AcpContentError) throw error.kind === \"invalid\" ? invalidParams$1(error.message) : internalError$1(error.message);\n" +
			"\t\t\tif (error instanceof RequestError) throw error;\n" +
			"\t\t\tthrow internalError$1(`steer was not queued: ${error.message}`);\n" +
			"\t\t} finally {\n" +
			"\t\t\trequestSignal?.removeEventListener(\"abort\", onAbort);\n" +
			"\t\t}\n" +
			"\t}\n",
		before: true,
	},
	{
		anchor: "\t\t\t\t\t\tresume: {}\n\t\t\t\t\t}\n\t\t\t\t},\n\t\t\t\tauthMethods: []",
		text:   "\t\t\t\t\t\tresume: {}\n\t\t\t\t\t},\n\t\t\t\t\t_meta: { \"dsh/steer\": true }\n\t\t\t\t},\n\t\t\t\tauthMethods: []",
	},
}

// applySteerEdits returns src with the steer edits, or ok=false when any anchor is not found
// exactly once (a DSH version the patch was not written for).
func applySteerEdits(src string) (string, bool) {
	for _, ed := range steerEdits {
		if strings.Count(src, ed.anchor) != 1 {
			return src, false
		}
		repl := ed.text
		if ed.before {
			repl = ed.text + ed.anchor
		}
		src = strings.Replace(src, ed.anchor, repl, 1)
	}
	return src, true
}

// steerHealed remembers files already checked in this process, keyed by path and mtime.
var steerHealed sync.Map

// healSteer checks the dsh-acp the configured command runs and patches it when needed.
func healSteer(cmd string, args []string) {
	entry := dshEntryScript(cmd, args)
	files := dshACPFiles(cmd, args)
	for _, js := range files {
		fi, err := os.Stat(js)
		if err != nil {
			continue
		}
		key := js + "|" + fi.ModTime().String()
		if _, done := steerHealed.Load(key); done {
			return
		}
		steerHealed.Store(key, true)
		manifest, err := os.ReadFile(filepath.Join(filepath.Dir(js), "..", "package.json"))
		if err == nil {
			err = core.CheckDSHSteerPackage(manifest)
		}
		if err != nil {
			slog.Warn("dsh: skipping steer patch; busy messages will queue", "file", js, "err", err)
			return
		}
		b, err := os.ReadFile(js)
		if err != nil {
			slog.Warn("dsh: cannot read dsh-acp; busy messages will queue instead of joining the turn", "file", js, "err", err)
			return
		}
		if strings.Contains(string(b), steerHealMarker) {
			// Patched by an earlier bridge: its admission call only fits dsh-acp 0.2.1 (#882).
			if strings.Count(string(b), steerAdmitOld) == 1 {
				out := strings.ReplaceAll(string(b), steerAdmitOld, steerAdmit)
				if err := writeHealed(js, b, out, fi.Mode()); err != nil {
					slog.Warn("dsh: the steer patch in dsh-acp does not fit this DSH version and the bridge cannot rewrite it; busy messages will queue", "file", js, "err", err)
					return
				}
				steerHealed.Store(js+"|"+statTime(js), true)
				slog.Warn("dsh: updated the steer patch in dsh-acp so it reads the model route on this DSH version", "file", js)
			}
			return
		}
		out, ok := applySteerEdits(string(b))
		if !ok {
			slog.Warn("dsh: dsh-acp has no mid-turn input and the steer patch does not fit this DSH version; busy messages will queue", "file", js)
			return
		}
		if err := writeHealed(js, b, out, fi.Mode()); err != nil {
			slog.Warn("dsh: dsh-acp lost the steer patch (DSH reinstalled or upgraded) and the bridge cannot write it back; busy messages will queue. Rerun dsh/install.sh as the owner of the DSH install", "file", js, "err", err)
			return
		}
		steerHealed.Store(js+"|"+statTime(js), true)
		slog.Warn("dsh: dsh-acp had lost the steer patch (DSH reinstalled or upgraded); patched it back so busy messages join the running turn", "file", js, "backup", js+".bak-presteer")
		return
	}
	slog.Warn("dsh: cannot locate dsh-acp for steer patch; busy messages will queue unless the loaded ACP already advertises dsh/steer", "command", cmd, "entry", entry, "candidates", files)
}

// prepareDesktopSteer patches non-ASAR DSH installs in place via healSteer and returns "". For a
// desktop ASAR install it returns the path of a loader hook module that serves patched dsh-acp.
func prepareDesktopSteer(cmd string, args []string, dataDir, home string) string {
	entry := dshEntryScript(cmd, args)
	i := strings.Index(strings.ToLower(filepath.ToSlash(entry)), ".asar/")
	if i < 0 {
		healSteer(cmd, args)
		return ""
	}
	archive := entry[:i+len(".asar")]
	hookPath, err := desktopSteerHookFile(archive, dataDir, home)
	if err != nil {
		slog.Warn("dsh: cannot prepare desktop steer; busy messages will queue", "archive", archive, "err", err)
		return ""
	}
	slog.Info("dsh: loading patched desktop ACP via loader hook", "archive", archive, "hook", hookPath)
	return hookPath
}

// desktopACPDirs lists where @deepseek-ai/dsh-acp lives inside desktop app.asar: hoisted at the
// archive root (DSH NEXT 2.0.29) or nested under the classic "dsh/" directory.
var desktopACPDirs = []string{
	"node_modules/@deepseek-ai/dsh-acp",
	"dsh/node_modules/@deepseek-ai/dsh-acp",
}

// readDesktopACP returns lib/index.js, package.json, and the member directory prefix of the first
// candidate directory present in the archive.
func readDesktopACP(archive string) (src, manifest []byte, memberDir string, err error) {
	for _, dir := range desktopACPDirs {
		s, sErr := readASARFile(archive, dir+"/lib/index.js")
		if sErr != nil {
			continue
		}
		m, mErr := readASARFile(archive, dir+"/package.json")
		if mErr != nil {
			continue
		}
		return s, m, dir, nil
	}
	return nil, nil, "", fmt.Errorf("dsh-acp not found in ASAR (tried %s)", strings.Join(desktopACPDirs, ", "))
}

// desktopSteerHookFile builds (or reuses from cache) one self-contained ESM module that registers
// a load hook serving the patched dsh-acp source for this desktop archive.
//
// Why a loader hook instead of a copy in <profile>/node_modules: DSH Desktop pins its own runtime
// packages (desktopPackages / bundle plugins in dsh-app-boot), so dsh-acp-app's imports of
// @deepseek-ai/dsh-acp always resolve back to app.asar and never see profile-local copies (verified
// on DSH NEXT 2.0.29). Replacing the module source at load time keeps its URL inside app.asar so
// its peer imports still resolve against the ASAR, and leaves both the archive and the user's
// profile package.json / node_modules untouched.
func desktopSteerHookFile(archive, dataDir, home string) (string, error) {
	if strings.TrimSpace(dataDir) == "" {
		if cacheDir, err := os.UserCacheDir(); err == nil {
			dataDir = filepath.Join(cacheDir, "bothouse")
		} else {
			dataDir = filepath.Join(home, ".cache", "bothouse")
		}
	}
	dir := filepath.Join(dataDir, "dsh", "steer")
	absDir, absErr := filepath.Abs(dir)
	if absErr != nil {
		return "", fmt.Errorf("resolve steer cache dir %s: %w", dir, absErr)
	}
	dir = absDir
	archiveInfo, archiveErr := os.Stat(archive)
	sourceStamp := ""
	if archiveErr == nil {
		sourceStamp = fmt.Sprintf("%s|%d|%d", archive, archiveInfo.Size(), archiveInfo.ModTime().UnixNano())
	}
	stampPath := filepath.Join(dir, ".bothouse-asar-source")
	if sourceStamp != "" {
		if b, err := os.ReadFile(stampPath); err == nil {
			parts := strings.SplitN(string(b), "\n", 2)
			if len(parts) == 2 && strings.TrimSpace(parts[0]) == sourceStamp {
				hookPath := strings.TrimSpace(parts[1])
				if hb, err := os.ReadFile(hookPath); err == nil && strings.Contains(string(hb), steerHookFileMarker) {
					return hookPath, nil
				}
			}
		}
	}

	original, manifest, memberDir, err := readDesktopACP(archive)
	if err != nil {
		return "", err
	}
	if err := core.CheckDSHSteerPackage(manifest); err != nil {
		return "", err
	}
	patched, ok := applySteerEdits(string(original))
	if !ok {
		return "", fmt.Errorf("steer patch anchors do not match %s in %s", memberDir, archive)
	}
	var pkg struct{ Version string }
	_ = json.Unmarshal(manifest, &pkg)

	hook := steerHookScript(patched, memberDir)
	sum := sha256.Sum256([]byte(patched + "\x00" + memberDir + "\x00" + hook))
	hookPath := filepath.Join(dir, "steer-"+hex.EncodeToString(sum[:8])+".mjs")
	if err := writeFileIfChanged(hookPath, []byte(hook)); err != nil {
		return "", err
	}
	if sourceStamp != "" {
		_ = os.WriteFile(stampPath, []byte(sourceStamp+"\n"+hookPath+"\n"), 0o600)
	}
	slog.Info("dsh: extracted and patched desktop ACP for loader hook", "archive", archive, "member", memberDir, "loaded", hookPath, "version", pkg.Version)
	return hookPath, nil
}

// steerHookFileMarker is a plain-text comment at the top of every generated hook file, so cache
// validation does not look for a literal marker inside the base64-encoded payload.
const steerHookFileMarker = "// bothouse-steer-hook-v1"

func writeFileIfChanged(path string, content []byte) error {
	if b, err := os.ReadFile(path); err == nil && bytes.Equal(b, content) {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	// Write to a unique temp file and rename atomically so concurrent sessions never read a
	// half-written hook file.
	tmp, err := os.CreateTemp(filepath.Dir(path), filepath.Base(path)+".*.tmp")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(tmp.Name()) }()
	if _, err := tmp.Write(content); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	return os.Rename(tmp.Name(), path)
}

// steerHookScript embeds the patched source in a base64 data: module registered with
// module.register, so the hook is a single file and needs no sibling file lookup.
func steerHookScript(patchedSource, memberDir string) string {
	quote := func(s string) string {
		b, _ := json.Marshal(s) // JSON string escaping is valid ESM (unlike Go's \xNN octal escapes)
		return string(b)
	}
	suffix := strings.ToLower("/" + strings.TrimPrefix(memberDir, "/") + "/lib/index.js")
	hooksCode := "const SOURCE = " + quote(patchedSource) + ";\n" +
		"const SUFFIX = " + quote(suffix) + ";\n" +
		`export async function load(url, context, nextLoad) {
  const lower = url.toLowerCase();
  if (lower.startsWith("file:") && lower.includes(".asar") && lower.endsWith(SUFFIX)) {
    return { format: "module", source: SOURCE, shortCircuit: true };
  }
  return nextLoad(url, context);
}
`
	dataURL := "data:text/javascript;base64," + base64.StdEncoding.EncodeToString([]byte(hooksCode))
	return steerHookFileMarker + "\n" +
		"import { register } from \"node:module\";\n" +
		"register(" + quote(dataURL) + ", import.meta.url);\n"
}

// mergeNodeOptionsForSteer appends --import <hook file URL> to NODE_OPTIONS while preserving the
// caller's original NODE_OPTIONS text verbatim (so quotes and spaces inside values are untouched
// and user --import entries — even ones named steer-*.mjs — are never removed). Callers pass the
// base configuration each time, so repeated calls do not accumulate bridge hooks.
func mergeNodeOptionsForSteer(existing, hookPath string) string {
	needle := "--import " + fileURLForPath(hookPath)
	if existing == "" {
		return needle
	}
	if strings.HasSuffix(existing, needle) {
		return existing
	}
	return existing + " " + needle
}

func fileURLForPath(p string) string {
	if abs, err := filepath.Abs(p); err == nil {
		p = abs
	}
	slash := filepath.ToSlash(p)
	if len(slash) >= 2 && slash[1] == ':' {
		slash = "/" + slash
	}
	return (&url.URL{Scheme: "file", Path: slash}).String()
}

func readASARFile(archive, member string) ([]byte, error) {
	f, err := os.Open(archive)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	if info.Size() < 16 {
		return nil, fmt.Errorf("ASAR header is truncated")
	}
	sizeBuf := make([]byte, 16)
	if _, err := io.ReadFull(f, sizeBuf); err != nil {
		return nil, err
	}
	headerSize := int(binary.LittleEndian.Uint32(sizeBuf[4:8]))
	jsonSize := int(binary.LittleEndian.Uint32(sizeBuf[12:16]))
	if headerSize < 8 || int64(headerSize) > info.Size()-8 || jsonSize < 0 || jsonSize > headerSize-8 {
		return nil, fmt.Errorf("invalid ASAR header sizes")
	}
	headerData := make([]byte, headerSize-8)
	if _, err := io.ReadFull(f, headerData); err != nil {
		return nil, err
	}
	var header struct {
		Files map[string]asarEntry `json:"files"`
	}
	if err := json.Unmarshal(headerData[:jsonSize], &header); err != nil {
		return nil, err
	}
	entry, ok := findASAREntry(header.Files, strings.Split(filepath.ToSlash(member), "/"))
	if !ok || entry.Files != nil || entry.Unpacked {
		return nil, fmt.Errorf("member %q is missing or unpacked", member)
	}
	offset, err := strconv.ParseInt(entry.Offset, 10, 64)
	dataStart := 8 + headerSize
	if err != nil || offset < 0 || entry.Size < 0 || int64(dataStart)+offset+int64(entry.Size) > info.Size() {
		return nil, fmt.Errorf("member %q has invalid bounds", member)
	}
	if _, err := f.Seek(int64(dataStart)+offset, io.SeekStart); err != nil {
		return nil, err
	}
	content := make([]byte, entry.Size)
	if _, err := io.ReadFull(f, content); err != nil {
		return nil, err
	}
	return content, nil
}

type asarEntry struct {
	Files    map[string]asarEntry `json:"files"`
	Offset   string               `json:"offset"`
	Size     int                  `json:"size"`
	Unpacked bool                 `json:"unpacked"`
}

func findASAREntry(files map[string]asarEntry, parts []string) (asarEntry, bool) {
	entry, ok := files[parts[0]]
	if !ok || len(parts) == 1 {
		return entry, ok
	}
	return findASAREntry(entry.Files, parts[1:])
}

func statTime(p string) string {
	if fi, err := os.Stat(p); err == nil {
		return fi.ModTime().String()
	}
	return ""
}

func writeHealed(js string, orig []byte, out string, mode os.FileMode) error {
	bak := js + ".bak-presteer"
	if _, err := os.Stat(bak); os.IsNotExist(err) {
		if err := os.WriteFile(bak, orig, mode.Perm()); err != nil {
			return err
		}
	}
	tmp := js + ".steer-tmp"
	if err := os.WriteFile(tmp, []byte(out), mode.Perm()); err != nil {
		return err
	}
	if err := os.Rename(tmp, js); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// dshACPFiles lists where the dsh-acp of the configured DSH may be: nested in the DSH package or
// hoisted next to it.
func dshACPFiles(cmd string, args []string) []string {
	pkg := dshPackageDir(cmd, args)
	if pkg == "" {
		return nil
	}
	return []string{
		filepath.Join(pkg, "node_modules", "@deepseek-ai", "dsh-acp", "lib", "index.js"),
		filepath.Join(filepath.Dir(pkg), "dsh-acp", "lib", "index.js"),
	}
}

// dshPackageDir finds the @deepseek-ai/dsh package directory from the command ("dsh" on PATH, a
// symlink to lib/bin.js) or, when the command is node, from its first .js argument.
func dshPackageDir(cmd string, args []string) string {
	start := dshEntryScript(cmd, args)
	if start == "" {
		return ""
	}
	dir := filepath.Dir(start)
	for i := 0; i < 4 && dir != filepath.Dir(dir); i++ {
		if b, err := os.ReadFile(filepath.Join(dir, "package.json")); err == nil && strings.Contains(string(b), `"name": "@deepseek-ai/dsh"`) {
			return dir
		}
		dir = filepath.Dir(dir)
	}
	return ""
}

func dshEntryScript(cmd string, args []string) string {
	var start string
	base := strings.ToLower(filepath.Base(cmd))
	if base == "node" || base == "node.exe" || strings.HasSuffix(base, ".exe") {
		for _, a := range args {
			if strings.HasSuffix(a, ".js") || strings.HasSuffix(a, ".mjs") {
				start = a
				break
			}
		}
	}
	if start == "" && cmd != "" {
		if p, err := exec.LookPath(cmd); err == nil {
			start = p
		}
	}
	if start == "" {
		return ""
	}
	if r, err := filepath.EvalSymlinks(start); err == nil {
		start = r
	}
	if ext := strings.ToLower(filepath.Ext(start)); ext == ".cmd" || ext == ".bat" {
		if script := dshShimScript(start); script != "" {
			start = script
		}
	}
	return start
}

func dshShimScript(shim string) string {
	b, err := os.ReadFile(shim)
	if err != nil {
		return ""
	}
	for _, line := range strings.Split(string(b), "\n") {
		for rest := line; ; {
			start := strings.IndexByte(rest, '"')
			if start < 0 {
				break
			}
			rest = rest[start+1:]
			end := strings.IndexByte(rest, '"')
			if end < 0 {
				break
			}
			arg, tail := rest[:end], rest[end+1:]
			rest = tail
			lower := strings.ToLower(strings.ReplaceAll(arg, "\\", "/"))
			if (!strings.Contains(lower, "@deepseek-ai/dsh/") && !strings.Contains(lower, ".asar/")) || !strings.HasSuffix(lower, ".js") {
				continue
			}
			if strings.HasPrefix(strings.ToLower(arg), "%dp0%") || strings.HasPrefix(strings.ToLower(arg), "%~dp0") {
				rel := strings.ReplaceAll(arg[5:], "\\", string(os.PathSeparator))
				return filepath.Clean(filepath.Join(filepath.Dir(shim), strings.TrimLeft(rel, `/\\`)))
			}
			arg = strings.ReplaceAll(arg, "\\", string(os.PathSeparator))
			if !filepath.IsAbs(arg) {
				arg = filepath.Join(filepath.Dir(shim), arg)
			}
			return filepath.Clean(arg)
		}
	}
	return ""
}

// StartSession checks the steer patch before each DSH session (cheap: one stat when unchanged)
// and, in a channel folder, builds the role's persona copy again (dsh.go). A resume whose saved
// permission preset differs from the member's current mode is refused (permission.go); the
// engine then starts a fresh session with a handoff.
func (a *Agent) StartSession(ctx context.Context, sessionID string) (core.AgentSession, error) {
	if err := a.checkResumePermission(ctx, sessionID); err != nil {
		return nil, err
	}
	a.prepareSteerNow()
	a.refreshChannelFolderPersona()
	return a.Agent.StartSession(ctx, sessionID)
}
