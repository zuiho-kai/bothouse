package scope

import (
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/chenhg5/cc-connect/core"
)

// The folder fence (#3204): a session in a channel folder, in a mode that is not full access,
// may change files only inside the channel's folders. What is shared by every OS and every CLI
// is here: the levels, the decision "this CLI + this Scope → the level that really holds", the
// folders a fenced session may write, and the path check. Each CLI adapter renders the fence in
// its own agent/<cli>/scope.go. What differs per OS is one function, osShellFence, in
// fence_<os>.go.

// FenceLevel says how much of the fence really holds for a session.
type FenceLevel int

const (
	// FenceOff: nothing is held back. The session is outside a channel folder, or its mode is
	// full access.
	FenceOff FenceLevel = iota
	// FenceRemind: the folders are only named in the prompt; nothing stops a write outside.
	FenceRemind
	// FenceHalf: the CLI's file-writing tools are refused outside the folders; shell commands
	// are not held.
	FenceHalf
	// FenceFull: an OS sandbox holds the CLI's shell commands too.
	FenceFull
)

// String is the level's stable name ("off", "remind", "half", "full"), for status fields.
func (l FenceLevel) String() string {
	switch l {
	case FenceRemind:
		return "remind"
	case FenceHalf:
		return "half"
	case FenceFull:
		return "full"
	}
	return "off"
}

// cliFence is what a CLI's adapter has wired, whatever the OS.
type cliFence struct {
	// toolCheck: the CLI's file-writing tools run the path check before they write.
	toolCheck bool
	// hook: toolCheck is the fence-guard hook (core agent_hooks.go), so it holds only while the role has that
	// hook on. A role that switched it off gets no more than "remind".
	hook bool
	// sandbox: the adapter passes the folders to a sandbox that also holds shell commands.
	// It counts only where osShellFence says this OS has that sandbox.
	sandbox bool
}

// cliFences lists the CLIs (bridge agent types) whose adapter enforces the fence. A CLI that is
// not listed only gets the folders in its prompt. An adapter adds its line here in the change
// that wires its fence, so the level shown to the user is never ahead of the code.
var cliFences = map[string]cliFence{
	// agent/claudecode/scope.go: sandbox settings + blockWritesOutsideWorkingDirectories.
	"claudecode": {toolCheck: true, sandbox: true},
	// agent/codex/scope.go: sandbox_workspace_write.writable_roots. Codex writes files through
	// its sandbox only, so without one nothing is checked.
	"codex": {sandbox: true},
	// The fence-guard hook (core agent_hooks.go, contrib/hooks/fence-guard.py) refuses writes outside the folders.
	// Each adapter below loads the role's hook although it runs in the channel folder, and gives the hook the
	// folders through FenceEnv.
	// agent/dsh + agent/acp/scope.go: DSH's own hook bridge (the role's --patch file); no flag for extra folders.
	"dsh": {toolCheck: true, hook: true},
	// agent/pi/scope.go: the role's extension is passed with --extension.
	"pi": {toolCheck: true, hook: true},
	// OpenCode is wired (agent/opencode/scope.go names the role's .opencode with OPENCODE_CONFIG_DIR) but
	// not listed: that the plugin loads this way has not been run on a real OpenCode yet.
}

// Level is the fence level that really holds for a session of this CLI (bridge agent type, e.g.
// "claudecode", "codex", "dsh") with this Scope on this OS. The UI shows this value and does not
// work it out again.
func Level(cli string, sc Scope) FenceLevel {
	name := strings.ToLower(strings.TrimSpace(cli))
	// On Windows the file-tool block of Claude Code is a setting that older CLIs ignore; it is
	// the whole "half" claim there, so ask the installed CLI before claiming it.
	claudeOK := true
	if runtime.GOOS == "windows" && name == "claudecode" {
		claudeOK = claudeToolCheck()
	}
	return levelOn(name, sc, runtime.GOOS, claudeOK)
}

// levelOn is Level with the OS and Claude Code's file-tool support given, so the Windows answer
// can be tested on any machine.
func levelOn(name string, sc Scope, goos string, claudeOK bool) FenceLevel {
	if !sc.Fenced() {
		return FenceOff
	}
	f := cliFences[name]
	switch {
	case f.sandbox && osShellFenceOn(name, goos):
		return FenceFull
	case f.toolCheck && !(f.hook && fenceHookOff(sc)) && (goos != "windows" || name != "claudecode" || claudeOK):
		return FenceHalf
	}
	return FenceRemind
}

// ShellFence reports whether this OS has a sandbox that holds cli's shell commands (osShellFence).
// An adapter turns its CLI's sandbox on only where this is true: asking for a sandbox the OS does
// not have would stop every command.
func ShellFence(cli string) bool {
	return osShellFence(cli)
}

// osShellFenceOn is osShellFence for the named OS. The compiled per-OS file answers for its own
// OS; the only other OS this package knows is macOS (Seatbelt). Keeping this here lets the Windows
// answer be tested on a Mac without pretending that a Windows sandbox exists.
func osShellFenceOn(cli, goos string) bool {
	if goos == runtime.GOOS {
		return osShellFence(cli)
	}
	return goos == "darwin" && (cli == "codex" || cli == "claudecode")
}

// fullAccessModes are the permission modes in which a CLI asks nothing and holds nothing back
// (lower case). The same list as dsh/collab/folders.mjs MODE_LEVEL "full".
var fullAccessModes = map[string]bool{
	"bypasspermissions": true, "yolo": true, "force": true, "bypass": true,
	"dangerously-skip-permissions": true, "danger-full-access": true, "full-access": true,
}

// FullAccess reports whether mode is a full-access permission mode.
func FullAccess(mode string) bool {
	return fullAccessModes[strings.ToLower(strings.TrimSpace(mode))]
}

// Fenced reports whether the fence applies to the session: it runs in a channel folder and its
// mode is not full access.
func (s Scope) Fenced() bool {
	return s.InChannel() && !FullAccess(s.Mode)
}

// WriteDirs are the folders a fenced session may change: the channel's folder, its extra
// folders, and the role's own directory (persona, memory, notes). Temp directories are left to
// each sandbox's own default.
func (s Scope) WriteDirs() []string {
	var out []string
	for _, d := range append([]string{s.WorkDir}, append(append([]string(nil), s.AddDirs...), s.RoleDir)...) {
		if d != "" {
			out = append(out, d)
		}
	}
	return out
}

// SelfUse is what a fenced session must still reach outside its folders to keep working, read
// from the session's env (core/role_env.go): the folders it writes besides WriteDirs (the task
// board, BOARD_DIR) and the local sockets it talks to (the bridge's API socket under
// CC_DATA_DIR, used by `bothouse send`, mcp-tap and the other subcommands).
func SelfUse(env []string) (dirs, sockets []string) {
	if d, ok := envValue(env, "BOARD_DIR"); ok && filepath.IsAbs(d) {
		dirs = append(dirs, filepath.Clean(d))
	}
	if d, ok := envValue(env, "CC_DATA_DIR"); ok && filepath.IsAbs(d) {
		sockets = append(sockets, filepath.Join(d, "run", "api.sock"))
	}
	return dirs, sockets
}

// protectedRoleFiles are the files of the role directory a fenced session must not change: the
// persona and the hook configuration, which carry the fence itself.
var protectedRoleFiles = []string{
	"CLAUDE.md", "AGENTS.md", "GEMINI.md",
	filepath.Join(".claude", "settings.json"), filepath.Join(".claude", "settings.local.json"),
	filepath.Join(".claude", "conest-dsh-hooks.json"), filepath.Join(".codex", "hooks.json"),
	filepath.Join(".bothouse", "conest-hooks.json"),
}

// ProtectedFiles are the files inside WriteDirs that stay read-only for a fenced session.
func (s Scope) ProtectedFiles() []string {
	if s.RoleDir == "" {
		return nil
	}
	out := make([]string, 0, len(protectedRoleFiles))
	for _, f := range protectedRoleFiles {
		out = append(out, filepath.Join(s.RoleDir, f))
	}
	return out
}

// AllowsWrite reports whether a fenced session may write path: it is inside WriteDirs and is not
// one of ProtectedFiles. A path that cannot be resolved is refused.
func (s Scope) AllowsWrite(path string) bool {
	return allowsWrite(path, s.ProtectedFiles(), s.WriteDirs())
}

func allowsWrite(path string, protected, dirs []string) bool {
	if in, err := Inside(path, protected); err != nil || in {
		return false
	}
	in, err := Inside(path, dirs)
	return err == nil && in
}

// The fence as environment variables, for a CLI whose pre-tool hook runs the path check (hook
// fence-guard, which calls `bothouse fence-check`). The hook is a child of the CLI and inherits
// them; a session without them is not fenced. None of the names holds KEY, TOKEN, SECRET or
// PASSWORD, which DSH scrubs from a hook's environment.
const (
	// EnvFenceDirs: the folders the session may write (a path list, os.PathListSeparator).
	EnvFenceDirs = "BOTHOUSE_FENCE_DIRS"
	// EnvFenceProtected: the files inside those folders that stay read-only (a path list).
	EnvFenceProtected = "BOTHOUSE_FENCE_PROTECTED"
	// EnvFenceCwd: the session's working folder, which a relative path in a tool call is
	// relative to.
	EnvFenceCwd = "BOTHOUSE_FENCE_CWD"
	// EnvFenceBin: the bridge binary that answers the check.
	EnvFenceBin = "BOTHOUSE_FENCE_BIN"
	// FenceCheckArg is the bridge subcommand that answers it (cmd/cc-connect/fence_check.go).
	FenceCheckArg = "fence-check"
)

// FenceEnv is the fence for the hook of a CLI that checks its file-writing tools: the env entries
// to add to the session's env. Nil when the session is not fenced, so a session outside a
// channel folder or in full access gets nothing and its hook passes. env is the session's env
// (SelfUse reads the task board from it). The temp directories stay writable.
func FenceEnv(sc Scope, env []string) []string {
	if !sc.Fenced() {
		return nil
	}
	bin, err := executable()
	if err != nil || bin == "" {
		return nil
	}
	selfDirs, _ := SelfUse(env)
	dirs := append(sc.WriteDirs(), selfDirs...)
	dirs = append(dirs, "/tmp", os.TempDir())
	return []string{
		EnvFenceDirs + "=" + strings.Join(dirs, string(os.PathListSeparator)),
		EnvFenceProtected + "=" + strings.Join(sc.ProtectedFiles(), string(os.PathListSeparator)),
		EnvFenceCwd + "=" + sc.WorkDir,
		EnvFenceBin + "=" + bin,
	}
}

// FenceCheckEnv answers a hook's question "may this session write path?" from the variables
// FenceEnv set (getenv is os.Getenv outside tests). active is false when the session is not
// fenced: the caller lets the write pass. A relative path is taken relative to EnvFenceCwd.
// The path judgment is AllowsWrite's: links resolved, unresolvable refused.
func FenceCheckEnv(getenv func(string) string, path string) (active, allowed bool) {
	dirs := splitPaths(getenv(EnvFenceDirs))
	if len(dirs) == 0 {
		return false, true
	}
	if !filepath.IsAbs(path) {
		cwd := getenv(EnvFenceCwd)
		if cwd == "" {
			return true, false
		}
		path = filepath.Join(cwd, path)
	}
	return true, allowsWrite(path, splitPaths(getenv(EnvFenceProtected)), dirs)
}

func splitPaths(list string) []string {
	var out []string
	for _, p := range filepath.SplitList(list) {
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

// ResolvePath returns the absolute path with every symbolic link resolved. A path that does not
// exist yet (a file about to be written) is resolved through its nearest existing parent. It
// fails when the path is relative or a part of it cannot be resolved (a dangling link, a link
// loop, no permission); the caller must then refuse the path.
func ResolvePath(path string) (string, error) {
	if !filepath.IsAbs(path) {
		return "", errors.New("path is not absolute: " + path)
	}
	path = filepath.Clean(path)
	rest := ""
	for cur := path; ; {
		real, err := filepath.EvalSymlinks(cur)
		if err == nil {
			return filepath.Join(real, rest), nil
		}
		// Lstat tells a missing entry from a dangling link: only a truly missing entry may be
		// skipped, a link that points nowhere could be made to point anywhere later.
		if _, lerr := os.Lstat(cur); !errors.Is(lerr, os.ErrNotExist) {
			return "", err
		}
		parent := filepath.Dir(cur)
		if parent == cur {
			return "", err
		}
		rest = filepath.Join(filepath.Base(cur), rest)
		cur = parent
	}
}

// Inside reports whether path is one of dirs or below one of them, after resolving symbolic
// links on both sides (ResolvePath). An unresolvable path is an error, to be treated as outside.
// A dir that cannot be resolved matches nothing.
func Inside(path string, dirs []string) (bool, error) {
	real, err := ResolvePath(path)
	if err != nil {
		return false, err
	}
	for _, d := range dirs {
		realDir, err := ResolvePath(d)
		if err != nil {
			continue
		}
		rel, err := filepath.Rel(foldPath(realDir), foldPath(real))
		if err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && !filepath.IsAbs(rel) {
			return true, nil
		}
	}
	return false, nil
}

// foldPath lower-cases a path where the file system ignores case (macOS, Windows), as
// dsh/collab/folders.mjs canonical does.
func foldPath(p string) string {
	if runtime.GOOS == "darwin" || runtime.GOOS == "windows" {
		return strings.ToLower(p)
	}
	return p
}

// fenceHookOff reports whether the role switched fence-guard off (its own hook switch file, in the role dir).
func fenceHookOff(sc Scope) bool {
	return sc.RoleDir != "" && slices.ContainsFunc(core.AgentHooksSwitchedOff(sc.RoleDir), func(n string) bool { return n == "fence-guard" || n == "all" })
}

func init() {
	// The management API reports the fence level per permission level (core/channel_access.go).
	core.AccessFenceLevel = func(cli, roleDir, mode string) string {
		return Level(cli, Scope{WorkDir: roleDir, RoleDir: roleDir, Mode: mode}).String()
	}
}
