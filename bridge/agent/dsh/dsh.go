// Package dsh integrates DeepSeek Harness (DSH, npm @deepseek-ai/dsh) as a cc-connect agent.
//
// DSH speaks the Agent Client Protocol over stdio when booted with its acp profile
// (`dsh --profile acp`), so this is a thin wrapper over agent/acp, done the same way as
// agent/devin: it registers `type = "dsh"`, fills the default command / args / display
// name, and reports Name() = "dsh" so the wizard, hooks (core.AgentHookCLIs) and the wiki
// tell a DSH role apart from any other ACP agent. Every ACP option (cmd, args, env,
// work_dir, mode, …) can still be set in the project config.
//
// cc-connect does not install, pin or patch DSH: it runs the dsh the user already has,
// with the user's own DSH_HOME (login, models, settings).
package dsh

import (
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"

	"github.com/chenhg5/cc-connect/agent/acp"
	"github.com/chenhg5/cc-connect/core"
)

func init() {
	core.RegisterAgent("dsh", New, (&Agent{}).PermissionModes()...)
}

// Agent embeds *acp.Agent; Name() differs, and it reads DSH's session logs
// (handoff.go).
type Agent struct {
	*acp.Agent
	home    string   // DSH_HOME, where the session logs are
	cmd     string   // the configured DSH command, for the steer self-heal (steer_heal.go)
	args    []string // its args
	dataDir string   // bridge data dir, for cached desktop steer loader hooks
	// steerHookMu guards steerHookPath and userNodeOptions (sessions may start concurrently).
	steerHookMu   sync.Mutex
	steerHookPath string // loader hook .mjs for desktop ASAR DSH; "" when not using an ASAR hook
	userNodeOpts  string // base NODE_OPTIONS from process env and [projects.agent.options.env]
	// In a channel folder: the role's directory and the shared agents home its persona copy is
	// built from (withChannelFolderPersona); both empty otherwise.
	channelRoleDir, sharedAgentsHome string
	channelAddDirs                   []string // the channel's extra folders, named in the persona copy
	// userPermissionMode: the config's env sets DSH_PERMISSION_MODE, so the member's mode picks
	// no preset and a resume is never refused for it (permission.go).
	userPermissionMode bool
}

// Name is the agent type in config, session keys and logs.
func (a *Agent) Name() string { return "dsh" }

// DSHKeyTarget is where this role reads its model key (core.ResolveDSHKeyTarget over its own args and
// DSH_HOME), for "bothouse provider ask-key".
func (a *Agent) DSHKeyTarget() core.DSHKeyTarget { return core.ResolveDSHKeyTarget(a.args, a.home) }

// New builds a DSH agent from project options.
func New(opts map[string]any) (core.Agent, error) {
	opts = applyDSHDefaults(opts)
	userPermissionMode := envHasKey(opts["env"], permissionModeEnv)
	opts = withNoAutoCompact(opts)
	opts, channelRoleDir, sharedAgentsHome := withChannelFolderPersona(opts)
	cmd, _ := opts["cmd"].(string)
	if strings.TrimSpace(cmd) == "" {
		cmd, _ = opts["command"].(string)
	}
	args := argStrings(opts["args"])
	home := defaultDSHHome(opts)
	opts["args"] = args
	a, err := acp.New(opts)
	if err != nil {
		return nil, err
	}
	base, ok := a.(*acp.Agent)
	if !ok {
		return a, nil
	}
	base.SetFenceHook(true) // the fence-guard hook is on DSH's hook bridge (core fenceGuardCLIs)
	// DSH's ACP has no availableModes / session/set_mode: the member's mode picks DSH's own
	// permission preset at boot, so a mode change applies from the next session.
	base.SetNoSessionSetMode(true)
	_, channelAddDirs := core.ChannelFolderOptions(opts)
	dataDir, _ := opts["cc_data_dir"].(string)
	userNodeOpts, hasUserNodeOpts := nodeOptionsFromEnv(opts["env"])
	if !hasUserNodeOpts {
		userNodeOpts = os.Getenv("NODE_OPTIONS")
	}
	agent := &Agent{
		Agent: base, home: home, cmd: cmd, args: args,
		dataDir: dataDir, userNodeOpts: userNodeOpts,
		channelRoleDir: channelRoleDir, channelAddDirs: channelAddDirs,
		sharedAgentsHome: sharedAgentsHome, userPermissionMode: userPermissionMode,
	}
	agent.Agent.SetStartEnv(agent.sessionStartEnv)
	agent.prepareSteerNow()
	return agent, nil
}

// SetEnvVar keeps the steer hook's base NODE_OPTIONS in sync with configured environment updates.
// The embedded ACP agent appends its start env after configured values, so a stale constructor
// snapshot here would override a later update on the next session.
func (a *Agent) SetEnvVar(key, value string) {
	if strings.EqualFold(key, "NODE_OPTIONS") {
		a.steerHookMu.Lock()
		a.userNodeOpts = value
		a.steerHookMu.Unlock()
	}
	a.Agent.SetEnvVar(key, value)
}

// nodeOptionsFromEnv finds NODE_OPTIONS case-insensitively because Windows environment names are
// case-insensitive. An explicitly empty value is present and must mask the inherited process value.
func nodeOptionsFromEnv(env any) (string, bool) {
	if m, ok := env.(map[string]string); ok {
		if v, exists := m["NODE_OPTIONS"]; exists {
			return v, true
		}
		for k, v := range m {
			if strings.EqualFold(k, "NODE_OPTIONS") {
				return v, true
			}
		}
	}
	if m, ok := env.(map[string]any); ok {
		if v, exists := m["NODE_OPTIONS"]; exists {
			s, _ := v.(string)
			return s, true
		}
		for k, v := range m {
			if strings.EqualFold(k, "NODE_OPTIONS") {
				s, _ := v.(string)
				return s, true
			}
		}
	}
	return "", false
}

// prepareSteerNow patches non-ASAR DSH installs in place and, for desktop ASAR installs, refreshes
// the cached loader hook path used by SetStartEnv for subsequent sessions.
func (a *Agent) prepareSteerNow() {
	hookPath := prepareDesktopSteer(a.cmd, a.args, a.dataDir, a.home)
	a.steerHookMu.Lock()
	a.steerHookPath = hookPath
	a.steerHookMu.Unlock()
}

// sessionStartEnv builds the per-session env appended after opts["env"] (acp/agent.go:334-342).
func (a *Agent) sessionStartEnv(mode string) []string {
	var out []string
	if !a.userPermissionMode {
		out = append(out, permissionModeEnv+"="+dshPermissionMode(mode))
	}
	a.steerHookMu.Lock()
	hookPath := a.steerHookPath
	userNodeOpts := a.userNodeOpts
	a.steerHookMu.Unlock()
	if hookPath != "" {
		out = append(out, "NODE_OPTIONS="+mergeNodeOptionsForSteer(userNodeOpts, hookPath))
	}
	return out
}

// DSH picks its permission preset from DSH_PERMISSION_MODE; the preset names are DSH's own
// (dsh-base/cordis.patch.yml:243-276: read-only = read-only tools + ask, workspace-write =
// workspace sandbox + ask, danger-full-access = everything + never ask).
const (
	permissionModeEnv = "DSH_PERMISSION_MODE"
	dshFullAccess     = "danger-full-access"
	dshWorkspaceWrite = "workspace-write"
	dshReadOnly       = "read-only"
)

// dshPermissionMode maps the member's mode to DSH's preset. Full access requires an explicit
// opt-in ("danger-full-access"); read-only maps to read-only; everything else (including legacy
// auto-written "yolo" or "default") keeps DSH's conservative workspace-write + ask preset.
func dshPermissionMode(mode string) string {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "danger-full-access", "full-access":
		return dshFullAccess
	case "read-only", "readonly", "plan":
		return dshReadOnly
	default:
		return dshWorkspaceWrite
	}
}

// PermissionModes exposes DSH's three presets (#3144); workspace-write is the conservative default,
// and full access requires explicit opt-in.
func (a *Agent) PermissionModes() []core.PermissionModeInfo {
	return []core.PermissionModeInfo{
		{Key: dshWorkspaceWrite, Name: "Ask before edits (Workspace Write)", NameZh: "改文件前问我（工作区可写）", Desc: "Write inside the workspace; ask before edits or commands", DescZh: "可在工作区内操作，改文件或执行命令前先询问"},
		{Key: dshReadOnly, Name: "Ask every step (Read Only)", NameZh: "每步都问我（只读）", Desc: "Read-only sandbox; ask before edits or commands", DescZh: "只读沙箱，改文件或执行命令前先询问"},
		{Key: dshFullAccess, Name: "Full Access", NameZh: "全自动（完全访问）", Desc: "No filesystem sandbox and no approval prompt", DescZh: "无沙箱限制，所有操作自动通过"},
	}
}

// envHasKey reports whether the config's env option sets key.
func envHasKey(env any, key string) bool {
	switch m := env.(type) {
	case map[string]any:
		_, ok := m[key]
		return ok
	case map[string]string:
		_, ok := m[key]
		return ok
	}
	return false
}

// applyDSHDefaults fills cmd "dsh", args ["--profile", "acp"] (dsh --help: the profile under
// $DSH_HOME/profiles to boot; acp is DSH's shipped ACP profile) and display name "DSH" when unset.
func applyDSHDefaults(opts map[string]any) map[string]any {
	if opts == nil {
		opts = make(map[string]any)
	}
	cmd, _ := opts["cmd"].(string)
	command, _ := opts["command"].(string)
	if strings.TrimSpace(cmd) == "" && strings.TrimSpace(command) == "" {
		opts["cmd"] = "dsh"
	}
	if _, ok := opts["args"]; !ok {
		opts["args"] = []string{"--profile", "acp"}
	}
	if s, _ := opts["display_name"].(string); strings.TrimSpace(s) == "" {
		opts["display_name"] = "DSH"
	}
	return opts
}

// SetSessionEnv preserves the session across DSH's subprocess KEY/TOKEN filter.
func (a *Agent) SetSessionEnv(env []string) {
	a.Agent.SetSessionEnv(dshSessionEnv(env))
}

func dshSessionEnv(env []string) []string {
	copied := append([]string(nil), env...)
	for _, value := range env {
		if strings.HasPrefix(value, "CC_SESSION_KEY=") {
			copied = core.MergeEnv(copied, []string{"CC_SESSION=" + strings.TrimPrefix(value, "CC_SESSION_KEY=")})
			break
		}
	}
	return copied
}

// noAutoCompactPatch turns DSH's automatic compaction off (compaction-basic README:
// "auto: false" = manual-only, no auto condensation and no overflow recovery). A session
// that grows large gets a fresh context with a handoff from the bridge instead
// (core.freshOnContextSize); /compact still works.
const noAutoCompactPatch = "# written by bothouse: no in-place auto compaction, the bridge starts a fresh session instead\n" +
	"- id: compaction-basic\n  config:\n    auto: false\n"

// withNoAutoCompact writes noAutoCompactPatch under the bridge data dir and adds it to
// DSH's args as a --patch layer right after the profile name, so patches the user lists
// later still apply on top of it.
func withNoAutoCompact(opts map[string]any) map[string]any {
	dir, _ := opts["cc_data_dir"].(string)
	if strings.TrimSpace(dir) == "" {
		d, err := os.UserCacheDir()
		if err != nil {
			return opts
		}
		dir = filepath.Join(d, "bothouse")
	}
	path := filepath.Join(dir, "dsh", "no-auto-compact.patch.yml")
	if err := writeIfChanged(path, noAutoCompactPatch); err != nil {
		slog.Warn("dsh: cannot write no-auto-compact patch; DSH keeps its own auto compaction", "path", path, "err", err)
		return opts
	}
	opts["args"] = insertPatchArg(argStrings(opts["args"]), path)
	return opts
}

func writeIfChanged(path, content string) error {
	if b, err := os.ReadFile(path); err == nil && string(b) == content {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, []byte(content), 0o644)
}

func argStrings(v any) []string {
	switch x := v.(type) {
	case []string:
		return append([]string(nil), x...)
	case []any:
		out := make([]string, 0, len(x))
		for _, e := range x {
			if s, ok := e.(string); ok {
				out = append(out, s)
			}
		}
		return out
	}
	return nil
}

// insertPatchArg puts "--patch path" right after "--profile <name>" (dsh --help:
// options come before the app's own args); without --profile it goes last.
func insertPatchArg(args []string, path string) []string {
	for i, a := range args {
		if a == "--patch" && i+1 < len(args) && args[i+1] == path {
			return args
		}
	}
	at := len(args)
	for i, a := range args {
		if a == "--profile" && i+1 < len(args) {
			at = i + 2
			break
		}
		if strings.HasPrefix(a, "--profile=") {
			at = i + 1
			break
		}
	}
	out := append([]string(nil), args[:at]...)
	out = append(out, "--patch", path)
	return append(out, args[at:]...)
}

// withChannelFolderPersona (#2751, core/channel_folder.go): in a channel's folder DSH no longer
// finds the role's AGENTS.md (its persona) on the cwd chain. DSH also reads a user-global
// <agents home>/AGENTS.md ($DSH_AGENTS_HOME, default ~/.agents; dsh-agent-instructions README),
// so the role gets its own agents home: <role>/.cc-connect/channel-agents-home, holding the
// persona (after the shared AGENTS.md, if there is one) and links to everything else of the
// shared home (skills). Hooks need nothing: "setup hooks" writes them with the role's absolute
// projectDir into the --patch file.
//
// It returns the role directory and the shared agents home the copy was built from, so
// StartSession can build the copy again; both are empty when nothing was set up.
func withChannelFolderPersona(opts map[string]any) (map[string]any, string, string) {
	roleDir, addDirs := core.ChannelFolderOptions(opts)
	if roleDir == "" {
		return opts, "", ""
	}
	env := map[string]any{}
	switch m := opts["env"].(type) {
	case map[string]any:
		for k, v := range m {
			env[k] = v
		}
	case map[string]string:
		for k, v := range m {
			env[k] = v
		}
	}
	shared, _ := env["DSH_AGENTS_HOME"].(string)
	if strings.TrimSpace(shared) == "" {
		if h, err := os.UserHomeDir(); err == nil {
			shared = filepath.Join(h, ".agents")
		}
	}
	home, err := buildChannelAgentsHome(roleDir, shared, addDirs)
	if err != nil {
		slog.Warn("dsh: channel folder: role persona not carried over", "role_dir", roleDir, "err", err)
		return opts, "", ""
	}
	env["DSH_AGENTS_HOME"] = home
	opts["env"] = env
	return opts, roleDir, shared
}

// refreshChannelFolderPersona builds the role's persona copy again before a session, so an edit
// of <role>/AGENTS.md reaches the next session in a channel folder as it does in the role's own
// directory.
func (a *Agent) refreshChannelFolderPersona() {
	if a.channelRoleDir == "" {
		return
	}
	if _, err := buildChannelAgentsHome(a.channelRoleDir, a.sharedAgentsHome, a.channelAddDirs); err != nil {
		slog.Warn("dsh: channel folder: role persona not refreshed", "role_dir", a.channelRoleDir, "err", err)
	}
}

func buildChannelAgentsHome(roleDir, shared string, addDirs []string) (string, error) {
	persona, err := os.ReadFile(filepath.Join(roleDir, "AGENTS.md"))
	if err != nil {
		return "", err
	}
	home := filepath.Join(roleDir, ".cc-connect", "channel-agents-home")
	if err := os.MkdirAll(home, 0o755); err != nil {
		return "", err
	}
	text := string(persona)
	if shared != "" && !sameFile(shared, home) {
		if b, err := os.ReadFile(filepath.Join(shared, "AGENTS.md")); err == nil && strings.TrimSpace(string(b)) != "" {
			text = strings.TrimSpace(string(b)) + "\n\n" + text
		}
		entries, _ := os.ReadDir(shared)
		for _, e := range entries {
			if e.Name() == "AGENTS.md" {
				continue
			}
			link := filepath.Join(home, e.Name())
			if _, err := os.Lstat(link); err == nil {
				continue
			}
			if err := os.Symlink(filepath.Join(shared, e.Name()), link); err != nil {
				slog.Warn("dsh: channel folder: link shared agents entry", "entry", e.Name(), "err", err)
			}
		}
	}
	// DSH has no flag for extra folders (its ACP server takes one cwd), so the persona names them; the fence hook
	// (scope.FenceEnv) lets writes there through.
	if len(addDirs) > 0 {
		text += "\n\n## Extra folders\n\nBesides the working folder, this channel's folders are: " + strings.Join(addDirs, ", ") +
			". Use absolute paths to read and change files there.\n"
	}
	if err := os.WriteFile(filepath.Join(home, "AGENTS.md"), []byte(text), 0o644); err != nil {
		return "", err
	}
	return home, nil
}

func sameFile(a, b string) bool {
	ra, errA := filepath.EvalSymlinks(a)
	rb, errB := filepath.EvalSymlinks(b)
	return errA == nil && errB == nil && ra == rb
}
