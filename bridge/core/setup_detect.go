package core

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/BurntSushi/toml"

	"github.com/chenhg5/cc-connect/internal/codexhome"
)

// ── Local CLI detection (wizard step 3: "只显示本机装了的") ───────────

// LocalCLI is one agent CLI found on this machine.
type LocalCLI struct {
	AgentType string `json:"agent_type"` // cc-connect agent type ("" = detected but cc-connect can't drive it)
	Label     string `json:"label"`
	Binary    string `json:"binary"`
	Path      string `json:"path"`
	InPath    bool   `json:"in_path"` // false = found in a common install dir outside PATH; the wizard writes Path into the agent's cmd
	Version   string `json:"version,omitempty"`
	// Login: "logged_in" (the CLI's own local login / OAuth found), "not_logged_in", "unknown"
	// (bothouse has no check for this CLI; the wizard says the CLI signs in by itself).
	Login string `json:"login"`
	// LoginEnvOnly: logged in only through an environment variable of this process (Claude Code:
	// ANTHROPIC_API_KEY / CLAUDE_CODE_OAUTH_TOKEN, no credential file). `bothouse daemon install`
	// does not copy these variables into the service, so a daemon-started CLI is not logged in.
	LoginEnvOnly bool   `json:"login_env_only,omitempty"`
	Protocol     string `json:"protocol"` // what a third-party API must speak to be attached ("" = can't attach one)
	Supported    bool   `json:"supported"`
	Note         string `json:"note,omitempty"`
	// Home: the directory the CLI keeps its login and settings in, found the way the CLI itself finds it (Codex:
	// codexhome.Dir; on Windows not under %USERPROFILE%), for whoever needs it outside the bridge — DSH's 添加账号
	// shares it into a new account's directory (#2397). "" = not given for this CLI.
	Home string `json:"home,omitempty"`
}

type cliSpec struct {
	agentType, label string
	bins             []string
	protocol         string
	login            func(home string) string
	note             string
	// install: the official one-line install (shown and run by the channel page's 安装); "" = no one-line install known.
	install string
}

func fileExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

// codexLogin (#2396) asks the Codex CLI itself, as cursorLogin does: `codex login status` exits 0 when it is
// logged in (codex-rs cli/src/login.rs run_login_status), run from the path bothouse found and runs its members
// with, in bothouse's environment. That is the login Codex really uses, wherever it keeps it: on Windows Codex
// looks in the profile folder Windows has on record, not %USERPROFILE%, so a file check under the folder
// bothouse worked out from %USERPROFILE% missed a logged-in Codex and showed 需登录 after 一键登录. A Codex that
// answers "not logged in" can still run on a relay provider of config.toml (#2282); one that cannot be asked
// falls back to the file check (codexFileLogin).
func codexLogin(ctx context.Context, path string) string {
	if os.Getenv("OPENAI_API_KEY") != "" {
		return "logged_in"
	}
	if path != "" {
		tctx, cancel := context.WithTimeout(ctx, 10*time.Second) // 来源：winlocal 实测 codex.cmd login status 约 1 秒，留余量
		err := probeCmd(tctx, path, "login", "status").Run()
		timedOut := tctx.Err() != nil
		cancel()
		if err == nil {
			return "logged_in"
		}
		var exitErr *exec.ExitError
		if errors.As(err, &exitErr) && !timedOut {
			return codexConfigLogin(filepath.Join(codexhome.Dir(), "config.toml"))
		}
	}
	return codexFileLogin()
}

// codexFileLogin: logged in = OPENAI_API_KEY, auth.json in Codex's own directory (codexhome.Dir), or a
// config.toml whose provider in use is the user's own (a relay such as cc-switch, an env_key, a local model):
// codex runs with those without any login (#2278 Windows case B2: `codex exec` answered, bothouse said 没登录 and
// held the messages). A provider whose key variable is not in bothouse's environment is "unknown", not
// "not_logged_in": the message still goes to it.
func codexFileLogin() string {
	dir := codexhome.Dir()
	if os.Getenv("OPENAI_API_KEY") != "" || (dir != "" && fileExists(filepath.Join(dir, "auth.json"))) {
		return "logged_in"
	}
	return codexConfigLogin(filepath.Join(dir, "config.toml"))
}

// codexConfigLogin reads the provider codex would use from config.toml (top-level model_provider, or the one
// of the selected profile) and its [model_providers.<id>] entry. Fields per codex's config docs
// (docs/config.md: model_provider, profile, model_providers.<id>.env_key / requires_openai_auth).
func codexConfigLogin(path string) string {
	var cfg struct {
		ModelProvider string `toml:"model_provider"`
		Profile       string `toml:"profile"`
		Profiles      map[string]struct {
			ModelProvider string `toml:"model_provider"`
		} `toml:"profiles"`
		ModelProviders map[string]struct {
			EnvKey             string `toml:"env_key"`
			RequiresOpenAIAuth bool   `toml:"requires_openai_auth"`
		} `toml:"model_providers"`
	}
	if _, err := toml.DecodeFile(path, &cfg); err != nil {
		if fileExists(path) {
			return "unknown"
		}
		return "not_logged_in"
	}
	id := cfg.ModelProvider
	if p, ok := cfg.Profiles[cfg.Profile]; ok && p.ModelProvider != "" {
		id = p.ModelProvider
	}
	prov, ok := cfg.ModelProviders[id]
	if id == "" || id == "openai" || !ok || prov.RequiresOpenAIAuth {
		// Codex's own OpenAI login (or a built-in provider): needs auth.json, checked above.
		return "not_logged_in"
	}
	if prov.EnvKey != "" && os.Getenv(prov.EnvKey) == "" {
		return "unknown"
	}
	return "logged_in"
}

func loginIf(ok bool) string {
	if ok {
		return "logged_in"
	}
	return "not_logged_in"
}

// jsonHasKey reports whether the JSON object in path has a non-null top-level key.
// Only the key's presence is checked; values are discarded and never logged.
func jsonHasKey(path, key string) bool {
	b, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	var m map[string]json.RawMessage
	if json.Unmarshal(b, &m) != nil {
		return false
	}
	v, ok := m[key]
	return ok && string(v) != "null"
}

// claudeEnvLogin: Claude Code is logged in through this process's environment (API key, a relay's
// bearer token, or the token from `claude setup-token`). Values are never logged or returned.
func claudeEnvLogin() bool {
	return os.Getenv("ANTHROPIC_API_KEY") != "" || os.Getenv("ANTHROPIC_AUTH_TOKEN") != "" ||
		os.Getenv("CLAUDE_CODE_OAUTH_TOKEN") != ""
}

// claudeFileLogin: Claude Code's own login on disk, which a daemon-started claude also sees: the credential
// file, the account in the global config, or a key in the "env" block of the user settings (relay / CC Switch
// setups write ANTHROPIC_AUTH_TOKEN or ANTHROPIC_API_KEY there; claude applies that block itself).
// CLAUDE_CONFIG_DIR moves all three: <dir>/.credentials.json, <dir>/.claude.json, <dir>/settings.json
// (same dir as ClaudeUserDir; agent/claudecode/quota_scope.go reads credentials from it the same way).
func claudeFileLogin(h string) bool {
	dir, global := filepath.Join(h, ".claude"), filepath.Join(h, ".claude.json")
	if d := os.Getenv("CLAUDE_CONFIG_DIR"); d != "" {
		dir, global = d, filepath.Join(d, ".claude.json")
	}
	return fileExists(filepath.Join(dir, ".credentials.json")) || jsonHasKey(global, "oauthAccount") ||
		claudeSettingsEnvLogin(filepath.Join(dir, "settings.json"))
}

// claudeSettingsEnvLogin: the settings file's "env" block sets a non-empty API key or auth token.
func claudeSettingsEnvLogin(path string) bool {
	b, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	var st struct {
		Env map[string]any `json:"env"`
	}
	if json.Unmarshal(b, &st) != nil {
		return false
	}
	for _, k := range []string{"ANTHROPIC_API_KEY", "ANTHROPIC_AUTH_TOKEN", "CLAUDE_CODE_OAUTH_TOKEN"} {
		if v, ok := st.Env[k].(string); ok && strings.TrimSpace(v) != "" {
			return true
		}
	}
	return false
}

// loginEnvOnly: a logged-in Claude Code whose login comes only from this process's environment.
func loginEnvOnly(agentType, login, home string) bool {
	return agentType == "claudecode" && login == "logged_in" && !claudeFileLogin(home)
}

// agyLogin: agy keeps its account login in the system keychain: on macOS service "gemini", account
// "antigravity" (checked 2026-11-17 with agy 1.5.9; only the item's presence is asked, without -w/-g
// the secret is not read and no prompt opens); on Windows the Credential Manager (agy 1.5.25 is built
// with zalando/go-keyring + danieljoos/wincred, #2397), which bothouse cannot look into. Older agy
// versions also wrote a token file (agent/antigravity/usage_cloud.go). Elsewhere agy itself is asked
// (agyAsk, #2401): before, Windows always said "unknown" and the page showed 已连接 for an agy that was
// never signed in.
func agyLogin(ctx context.Context, path, home string) string {
	if fileExists(filepath.Join(home, ".gemini", "antigravity-cli", "antigravity-oauth-token")) {
		return "logged_in"
	}
	if runtime.GOOS == "darwin" {
		kctx, cancel := context.WithTimeout(ctx, 5*time.Second) // 来源：沿用本文件 --version 探测的 5 秒
		defer cancel()
		return loginIf(exec.CommandContext(kctx, "/usr/bin/security", "find-generic-password", "-s", "gemini", "-a", "antigravity").Run() == nil)
	}
	return agyAsk(ctx, path)
}

// agyAsk asks agy itself, as cursorLogin does: agy has no status subcommand (agy 1.5.25 `agy help`), and
// `agy usage --json` only reads the account's quota (two runs: same remaining fractions, 0 tokens). Not signed
// in it answers "Please sign in to view account usage" (winlocal, agy 1.5.25); signed in it exits 0. Offline it
// answers "retrieving quota summary: … connection refused" and exits 1: that, a timeout or any other answer
// stays "unknown" (the page keeps showing it as before; agy asks to sign in in its own window).
func agyAsk(ctx context.Context, path string) string {
	if path == "" {
		return "unknown"
	}
	tctx, cancel := context.WithTimeout(ctx, 15*time.Second) // 来源：Mac 实测登录时约 2 秒、断网报错 7 秒，留余量
	defer cancel()
	b, err := probeCmd(tctx, path, "usage", "--json").CombinedOutput()
	if tctx.Err() != nil {
		return "unknown"
	}
	if err == nil {
		return "logged_in"
	}
	if strings.Contains(strings.ToLower(string(b)), "please sign in") {
		return "not_logged_in"
	}
	return "unknown"
}

// geminiLogin follows Gemini CLI's own auth check (read from @google/gemini-cli 0.63.0, bundle:
// getAuthTypeFromEnv, validateAuthMethod, findEnvFile, fetchCachedCredentialsList, loadApiKey):
//   - the method is settings.json security.auth.selectedType (older CLIs: top-level selectedAuthType),
//     else picked from the environment (GOOGLE_GENAI_USE_GCA / GOOGLE_GENAI_USE_VERTEXAI /
//     GOOGLE_GEMINI_BASE_URL / GEMINI_API_KEY / CLOUD_SHELL, GEMINI_CLI_USE_COMPUTE_ADC);
//   - the environment is this process's, then the home .env the CLI loads (~/.gemini/.env, else ~/.env;
//     a set variable is not overridden by the file);
//   - gemini-api-key: GEMINI_API_KEY, or a key saved by the CLI (keychain "gemini-cli-api-key");
//     vertex-ai: GOOGLE_CLOUD_PROJECT + GOOGLE_CLOUD_LOCATION, or GOOGLE_API_KEY (express mode);
//     oauth-personal: ~/.gemini/oauth_creds.json or GOOGLE_APPLICATION_CREDENTIALS's file; with
//     GEMINI_FORCE_ENCRYPTED_FILE_STORAGE=true the CLI keeps it in the keychain ("gemini-cli-oauth") or,
//     without one, ~/.gemini/gemini-credentials.json; compute ADC / cloud shell / gateway need nothing more.
//
// GEMINI_CLI_HOME replaces the home dir, as in the CLI. No method at all (an API key would have picked one): the OAuth
// file of a CLI that predates selectedType still counts, as before. Keychain items are checked for presence only.
func geminiLogin(h string) string {
	if d := os.Getenv("GEMINI_CLI_HOME"); d != "" {
		h = d
	}
	dir := filepath.Join(h, ".gemini")
	envFile := filepath.Join(dir, ".env")
	if !fileExists(envFile) {
		envFile = filepath.Join(h, ".env")
	}
	env := func(k string) string {
		if v := os.Getenv(k); v != "" {
			return v
		}
		return dotenvValue(envFile, k)
	}
	file := func(p string) bool { return p != "" && fileExists(p) }
	oauthFile := file(filepath.Join(dir, "oauth_creds.json")) || file(env("GOOGLE_APPLICATION_CREDENTIALS"))
	encrypted := env("GEMINI_FORCE_ENCRYPTED_FILE_STORAGE") == "true"
	switch geminiAuthType(dir, env) {
	case "gemini-api-key":
		return loginIf(env("GEMINI_API_KEY") != "" || geminiKeychainHas("gemini-cli-api-key", "default-api-key") ||
			file(filepath.Join(dir, "gemini-credentials.json")))
	case "vertex-ai":
		return loginIf(env("GOOGLE_CLOUD_PROJECT") != "" && env("GOOGLE_CLOUD_LOCATION") != "" || env("GOOGLE_API_KEY") != "")
	case "oauth-personal":
		if encrypted {
			return loginIf(geminiKeychainHas("gemini-cli-oauth", "main-account") ||
				file(filepath.Join(dir, "gemini-credentials.json")) || file(env("GOOGLE_APPLICATION_CREDENTIALS")))
		}
		return loginIf(oauthFile)
	case "compute-default-credentials", "cloud-shell", "gateway":
		return "logged_in"
	case "":
		return loginIf(oauthFile)
	}
	return "unknown" // a method this check does not know: the CLI decides
}

// geminiAuthType: the auth method Gemini CLI uses (see geminiLogin).
func geminiAuthType(dir string, env func(string) string) string {
	if b, err := os.ReadFile(filepath.Join(dir, "settings.json")); err == nil {
		var st struct {
			Security struct {
				Auth struct {
					SelectedType string `json:"selectedType"`
				} `json:"auth"`
			} `json:"security"`
			SelectedAuthType string `json:"selectedAuthType"`
		}
		if json.Unmarshal(b, &st) == nil {
			if t := st.Security.Auth.SelectedType; t != "" {
				return t
			}
			if st.SelectedAuthType != "" {
				return st.SelectedAuthType
			}
		}
	}
	switch {
	case env("GOOGLE_GENAI_USE_GCA") == "true":
		return "oauth-personal"
	case env("GOOGLE_GENAI_USE_VERTEXAI") == "true":
		return "vertex-ai"
	case env("GOOGLE_GEMINI_BASE_URL") != "":
		return "gateway"
	case env("GEMINI_API_KEY") != "":
		return "gemini-api-key"
	case env("CLOUD_SHELL") == "true" || env("GEMINI_CLI_USE_COMPUTE_ADC") == "true":
		return "compute-default-credentials"
	}
	return ""
}

// geminiKeychainHas: the macOS keychain holds Gemini CLI's item (presence only, as agyLogin: the
// secret is not read and no prompt opens). Tests swap it.
var geminiKeychainHas = func(service, account string) bool {
	if runtime.GOOS != "darwin" {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second) // 来源：沿用 agyLogin 的 5 秒
	defer cancel()
	return exec.CommandContext(ctx, "/usr/bin/security", "find-generic-password", "-s", service, "-a", account).Run() == nil
}

// cursorLogin asks the CLI itself: Cursor keeps its login in the system keychain, not in a file.
// `status --format json` answers {"isAuthenticated": false, …} on a machine without a login
// (checked 2026-11-17 with cursor-agent 2026.11.13). An answer that cannot be read stays "unknown".
func cursorLogin(ctx context.Context, path string) string {
	if os.Getenv("CURSOR_API_KEY") != "" {
		return "logged_in"
	}
	tctx, cancel := context.WithTimeout(ctx, 5*time.Second) // 来源：沿用本文件 --version 探测的 5 秒；实测未登录时 0.4 秒
	defer cancel()
	cmd := probeCmd(tctx, path, "status", "--format", "json")
	cmd.Env = MergeEnv(cmd.Env, []string{"CI=1"})
	b, _ := cmd.Output()
	var st struct {
		IsAuthenticated *bool `json:"isAuthenticated"`
	}
	if json.Unmarshal(b, &st) != nil || st.IsAuthenticated == nil {
		return "unknown"
	}
	return loginIf(*st.IsAuthenticated)
}

// Binary names follow each agent's ParseCmdOpts default (agent/*/*.go).
// Login checks look at whether the CLI's own credential file exists. The one exception is
// Claude Code (besides ANTHROPIC_API_KEY / CLAUDE_CODE_OAUTH_TOKEN from `claude setup-token`, both passed
// through to the child process): ~/.claude.json exists for logged-out users too and the OAuth token itself
// lives in the macOS keychain, so the file is parsed and only the presence of the
// "oauthAccount" key is checked; values are discarded and never logged or returned.
var cliSpecs = []cliSpec{
	{"claudecode", "Claude Code", []string{"claude"}, ProtocolAnthropic, func(h string) string {
		return loginIf(claudeEnvLogin() || claudeFileLogin(h))
	}, "", "npm i -g @anthropic-ai/claude-code"},
	{"codex", "Codex", []string{"codex"}, ProtocolResponses, nil, "", "npm i -g @openai/codex"},
	{"gemini", "Gemini CLI", []string{"gemini"}, ProtocolGemini, geminiLogin, "", "npm i -g @google/gemini-cli"},
	// OpenCode keeps auth.json in its data folder, xdg-basedir's xdgData: $XDG_DATA_HOME, else <home>/.local/share
	// (also on Windows) (#2397: the variable was not read, so a moved data folder showed 需登录).
	{"opencode", "OpenCode", []string{"opencode"}, ProtocolOpenAIChat, func(h string) string {
		data := filepath.Join(h, ".local", "share")
		if d := strings.TrimSpace(os.Getenv("XDG_DATA_HOME")); d != "" {
			data = d
		}
		return loginIf(fileExists(filepath.Join(data, "opencode", "auth.json")))
	}, "", "npm i -g opencode-ai"},
	// DSH (npm @deepseek-ai/dsh): logged in = the official key variable, an account login, or the user's own
	// model setup in DSH's config (dshLogin).
	{"dsh", "DSH (DeepSeek Harness)", []string{"dsh"}, ProtocolAnthropic, dshLogin, "", DSHInstallHint},
	// Antigravity's login is asked in DetectLocalCLIs too (agyLogin needs the binary's path off macOS).
	{"antigravity", "Antigravity CLI", []string{"agy"}, "", nil, "", "curl -fsSL https://antigravity.google/cli/install.sh | bash"},
	// Cursor's login is asked from the CLI itself (cursorLogin, in DetectLocalCLIs: it needs the binary's path).
	{"cursor", "Cursor Agent", []string{"cursor-agent", "agent"}, "", nil, "", "curl https://cursor.com/install -fsS | bash"},
	{"copilot", "GitHub Copilot", []string{"copilot"}, "", nil, "", "npm i -g @github/copilot"},
	{"kimi", "Kimi", []string{"kimi"}, "", nil, "", "npm i -g @moonshot-ai/kimi-code"},
	{"qoder", "Qoder", []string{"qodercli"}, "", nil, "", "npm i -g @qoder-ai/qodercli"},
	{"iflow", "iFlow", []string{"iflow"}, "", nil, "", "npm i -g @iflow-ai/iflow-cli"},
	{"pi", "Pi", []string{"pi"}, "", nil, "", "npm i -g @earendil-works/pi-coding-agent"},
	// Devin CLI (agent/devin, `devin acp`); install line: docs.devin.ai/cli.
	{"devin", "Devin CLI", []string{"devin"}, "", nil, "", "curl -fsSL https://cli.devin.ai/install.sh | bash"},
	{"", "WorkBuddy", []string{"workbuddy", "codebuddy"}, "", nil,
		"bothouse 还没有 WorkBuddy 的适配器，装了只能显示，不能选 / no bothouse adapter yet", ""},
}

// extraBinDirs are common install locations that a service (launchd/systemd) PATH
// often lacks; checked after PATH. Sources: claude/codex/gemini installers
// (~/.local/bin), Homebrew (/opt/homebrew/bin, /usr/local/bin), npm -g with a user
// prefix (~/.npm-global/bin), bun (~/.bun/bin), cargo (~/.cargo/bin), go install (~/go/bin).
func extraBinDirs() []string {
	home, _ := os.UserHomeDir()
	if runtime.GOOS == "windows" {
		// npm -g puts claude.cmd / codex.cmd in %APPDATA%\npm; Claude Code's native installer
		// uses %USERPROFILE%\.local\bin.
		dirs := []string{filepath.Join(home, ".local", "bin"), filepath.Join(home, ".bun", "bin"),
			filepath.Join(home, ".cargo", "bin"), filepath.Join(home, "go", "bin")}
		if appData := os.Getenv("APPDATA"); appData != "" {
			dirs = append([]string{filepath.Join(appData, "npm")}, dirs...)
		}
		return dirs
	}
	return []string{
		filepath.Join(home, ".local", "bin"), "/opt/homebrew/bin", "/usr/local/bin",
		filepath.Join(home, ".npm-global", "bin"), filepath.Join(home, ".bun", "bin"),
		filepath.Join(home, ".cargo", "bin"), filepath.Join(home, "go", "bin"),
		filepath.Join(home, ".claude", "local"), // Claude Code's local install (`claude migrate-installer`), Unix only
	}
}

// ExtraBinDirs returns the install dirs searched after PATH (see extraBinDirs). The role session
// env and the daemon's service PATH append them, so an npm-installed CLI also finds node.
func ExtraBinDirs() []string { return extraBinDirs() }

// ErrCLINotFound: an agent's CLI is not installed (not on PATH nor in extraBinDirs). Agents wrap it when
// they are created, so startup can leave that one role out and run the rest (#1662: a DSH roster member
// whose CLI the machine lacks must not stop the whole bridge).
var ErrCLINotFound = errors.New("CLI not found in PATH")

// ResolveCLI returns the command to start for a configured CLI cmd. A cmd found on PATH, or one
// that is already a path, is returned as is. A bare name missing from PATH is looked up in
// extraBinDirs (the same lookup as the setup wizard) and its absolute path returned, so a service
// started with a short PATH still finds claude, codex and the other CLIs.
func ResolveCLI(cmd string) (string, error) {
	if _, err := exec.LookPath(cmd); err == nil {
		return cmd, nil
	}
	if cmd == "" || strings.ContainsAny(cmd, `/\`) {
		return "", exec.ErrNotFound
	}
	p, _, err := lookPath(cmd)
	if err != nil {
		return "", err
	}
	return p, nil
}

// AppendPathDirs appends dirs to the PATH value path, after what is already there, skipping
// empty dirs and dirs path already holds. Earlier entries keep winning.
func AppendPathDirs(path string, dirs ...string) string {
	sep := string(filepath.ListSeparator)
	seen := map[string]bool{}
	var parts []string
	if path != "" {
		parts = strings.Split(path, sep)
	}
	for _, p := range parts {
		seen[p] = true
	}
	for _, d := range dirs {
		if d == "" || seen[d] {
			continue
		}
		seen[d] = true
		parts = append(parts, d)
	}
	return strings.Join(parts, sep)
}

// lookPath finds bin on PATH (inPath = true), then in the saved Windows PATH (savedPathDirs) and
// in extraBinDirs. Replaceable in tests.
var lookPath = func(bin string) (path string, inPath bool, err error) {
	if p, err := exec.LookPath(bin); err == nil {
		if abs, err := filepath.Abs(p); err == nil { // PATH may hold relative dirs; cmd must be absolute
			p = abs
		}
		return p, true, nil
	}
	for _, d := range append(savedPathDirs(), extraBinDirs()...) {
		if d == "" {
			continue
		}
		// LookPath on a full path checks the exec bit on Unix and tries PATHEXT (.exe, .cmd …) on Windows.
		if p, err := exec.LookPath(filepath.Join(d, bin)); err == nil {
			return p, false, nil
		}
	}
	return "", false, exec.ErrNotFound
}

// identityOf: binaries with generic names ("agent", "pi") are only listed when
// they are really that CLI. Checked without running anything first (resolved
// path, the package.json next to an npm-installed script); `--help` only when
// that is inconclusive.
var identityOf = map[string][]string{
	"agent": {"cursor"},
	"pi":    {"pi-coding-agent"},
}

// helpOutput is replaceable in tests.
var helpOutput = func(ctx context.Context, path string) string {
	tctx, cancel := context.WithTimeout(ctx, 5*time.Second) // 来源：沿用本文件 --version 探测的 5 秒
	defer cancel()
	b, _ := probeCmd(tctx, path, "--help").CombinedOutput()
	return string(b)
}

// staticIdentity looks at the resolved path and, for npm installs, the package
// name in the nearest package.json above the script. ok=false means inconclusive.
func staticIdentity(path string, words []string) (match, ok bool) {
	real, err := filepath.EvalSymlinks(path)
	if err != nil {
		real = path
	}
	has := func(hay string) bool {
		hay = strings.ToLower(hay)
		for _, w := range words {
			if strings.Contains(hay, w) {
				return true
			}
		}
		return false
	}
	if has(real) {
		return true, true
	}
	for d, n := filepath.Dir(real), 0; n < 6 && d != filepath.Dir(d); d, n = filepath.Dir(d), n+1 { // 来源：npm 包 bin 脚本离 package.json 通常 1–3 层，6 层只是上限
		var pkg struct {
			Name string `json:"name"`
		}
		if b, err := os.ReadFile(filepath.Join(d, "package.json")); err == nil && json.Unmarshal(b, &pkg) == nil && pkg.Name != "" {
			return has(pkg.Name), true
		}
	}
	return false, false
}

func isGenuine(ctx context.Context, bin, path string) bool {
	words, generic := identityOf[bin]
	if !generic {
		return true
	}
	if match, ok := staticIdentity(path, words); ok {
		return match
	}
	has := func(hay string) bool {
		for _, w := range words {
			if strings.Contains(hay, w) {
				return true
			}
		}
		return false
	}
	// A version line that starts with a program name settles it: Grok also installs its CLI as
	// `agent`, answers "grok 1.0.77 (…)", and its --help mentions Cursor.
	if name := versionName(versionLine(ctx, path)); name != "" {
		return has(name)
	}
	help := strings.ToLower(helpOutput(ctx, path))
	return has(help)
}

// versionLine is the first line of `<path> --version`, at most 80 bytes; empty when the command fails.
func versionLine(ctx context.Context, path string) string {
	tctx, cancel := context.WithTimeout(ctx, 5*time.Second) // 来源：沿用改动前本文件 --version 探测的 5 秒
	defer cancel()
	b, err := probeCmd(tctx, path, "--version").Output()
	if err != nil {
		return ""
	}
	v := strings.TrimSpace(strings.SplitN(string(b), "\n", 2)[0])
	if len(v) > 80 {
		v = v[:80]
	}
	return v
}

// versionName is the program name a version line starts with ("grok" in "grok 1.0.77"), lower
// case; empty when the line starts with the number itself ("2026.11.13-eacade1", "v1.2").
func versionName(line string) string {
	f := strings.Fields(strings.ToLower(line))
	if len(f) < 2 {
		return ""
	}
	for _, r := range f[0] {
		if (r < 'a' || r > 'z') && r != '-' {
			return ""
		}
	}
	return f[0]
}

// lookSpecBin finds the first of bins that is installed (PATH, then the common install dirs) and
// really is that CLI. The CLI list and the ACP agent cards (acp_presets.go) both look this way.
func lookSpecBin(ctx context.Context, bins []string) (bin, path string, inPath bool) {
	for _, b := range bins {
		if p, in, err := lookPath(b); err == nil && isGenuine(ctx, b, p) {
			return b, p, in
		}
	}
	return "", "", false
}

// DetectLocalCLIs lists the agent CLIs installed on this machine (PATH and common
// install dirs, identity check for generic names, `--version`, local login state).
// Each CLI is probed in parallel, every command with a timeout. Not installed = omitted.
func DetectLocalCLIs(ctx context.Context) []LocalCLI {
	home, _ := os.UserHomeDir()
	var wg sync.WaitGroup
	out := make([]*LocalCLI, len(cliSpecs))
	for i, s := range cliSpecs {
		wg.Add(1)
		go func(i int, s cliSpec) {
			defer wg.Done()
			bin, path, inPath := lookSpecBin(ctx, s.bins)
			if path == "" && s.agentType == "dsh" {
				// a Mac that only installed the desktop app has no dsh on PATH; use the one
				// inside the app bundle, the same lookup the DSH module and hooks use (#192)
				if p, err := LookDSH(); err == nil {
					bin, path, inPath = "dsh", p, false
				}
			}
			if path == "" && s.label == "WorkBuddy" && runtime.GOOS == "darwin" && fileExists("/Applications/WorkBuddy.app") {
				bin, path, inPath = "WorkBuddy.app", "/Applications/WorkBuddy.app", true
			}
			if path == "" {
				return
			}
			c := &LocalCLI{AgentType: s.agentType, Label: s.label, Binary: bin, Path: path, InPath: inPath, Protocol: s.protocol,
				Supported: s.agentType != "", Login: "unknown", Note: s.note}
			if s.login != nil {
				c.Login = s.login(home)
			} else if s.agentType == "cursor" {
				c.Login = cursorLogin(ctx, path)
			} else if s.agentType == "antigravity" {
				c.Login = agyLogin(ctx, path, home)
			} else if s.agentType == "codex" {
				c.Login = codexLogin(ctx, path)
				c.Home = codexhome.Dir()
			}
			c.LoginEnvOnly = loginEnvOnly(s.agentType, c.Login, home)
			if !strings.HasSuffix(path, ".app") {
				c.Version = versionLine(ctx, path)
			}
			out[i] = c
		}(i, s)
	}
	wg.Wait()
	res := make([]LocalCLI, 0, len(out))
	for _, c := range out {
		if c != nil {
			res = append(res, *c)
		}
	}
	return res
}

// ── Third-party API vendors × CLI ("几家 × CLI" matrix) ──────────────

// WizardVendor is a third-party API the wizard offers. Endpoints maps a
// protocol to the vendor's native endpoint for it; a protocol that is
// missing is served through the local converter from OpenAIBase.
type WizardVendor struct {
	ID         string            `json:"id"`
	Label      string            `json:"label"`
	OpenAIBase string            `json:"openai_base"` // /chat/completions base
	Endpoints  map[string]string `json:"endpoints"`   // protocol → native base URL
	Model      string            `json:"model,omitempty"`
	Thinking   string            `json:"thinking,omitempty"` // Claude Code thinking rewrite (see providerproxy.go)
	SignupURL  string            `json:"signup_url,omitempty"`
	Source     string            `json:"source"` // where the endpoints come from
}

// WizardVendors: the vendors named by the user (2026-10-20) plus local and custom.
// Sources are the vendors' own docs (checked 2026-10-20) or provider-presets.json.
var WizardVendors = []WizardVendor{
	{ID: "siliconflow", Label: "硅基流动 SiliconFlow", OpenAIBase: "https://api.siliconflow.cn/v1",
		Endpoints: map[string]string{ProtocolOpenAIChat: "https://api.siliconflow.cn/v1", ProtocolAnthropic: "https://api.siliconflow.cn"},
		Thinking:  "disabled", SignupURL: "https://cloud.siliconflow.cn",
		Source: "provider-presets.json siliconflow (claudecode base); providerproxy.go: SiliconFlow rejects adaptive thinking; no documented Responses/Gemini endpoint → converter"},
	{ID: "openrouter", Label: "OpenRouter", OpenAIBase: "https://openrouter.ai/api/v1",
		Endpoints: map[string]string{ProtocolOpenAIChat: "https://openrouter.ai/api/v1", ProtocolAnthropic: "https://openrouter.ai/api",
			ProtocolResponses: "https://openrouter.ai/api/v1"},
		SignupURL: "https://openrouter.ai/keys",
		Source:    "openrouter.ai/docs Claude Code integration (ANTHROPIC_BASE_URL=https://openrouter.ai/api); OpenRouter Responses API"},
	{ID: "deepseek", Label: "DeepSeek", OpenAIBase: "https://api.deepseek.com/v1", Model: "deepseek-chat",
		Endpoints: map[string]string{ProtocolOpenAIChat: "https://api.deepseek.com/v1", ProtocolAnthropic: "https://api.deepseek.com/anthropic",
			ProtocolResponses: "https://api.deepseek.com"},
		SignupURL: "https://platform.deepseek.com/api_keys",
		Source:    "api-docs.deepseek.com guides/anthropic_api and guides/responses_api"},
	{ID: "minimax", Label: "MiniMax（中国站）", OpenAIBase: "https://api.minimaxi.com/v1", Model: "MiniMax-M3",
		Endpoints: map[string]string{ProtocolOpenAIChat: "https://api.minimaxi.com/v1", ProtocolAnthropic: "https://api.minimaxi.com/anthropic",
			ProtocolResponses: "https://api.minimaxi.com/v1"},
		SignupURL: "https://platform.minimaxi.com",
		Source:    "provider-presets.json minimax-cn; platform.minimaxi.com docs token-plan/codex-cli (wire_api=responses)"},
	{ID: "minimax-intl", Label: "MiniMax (international)", OpenAIBase: "https://api.minimax.io/v1", Model: "MiniMax-M3",
		Endpoints: map[string]string{ProtocolOpenAIChat: "https://api.minimax.io/v1", ProtocolAnthropic: "https://api.minimax.io/anthropic",
			ProtocolResponses: "https://api.minimax.io/v1"},
		SignupURL: "https://platform.minimax.io",
		Source:    "provider-presets.json minimax; platform.minimax.io docs m-plan/codex"},
	{ID: "local", Label: "本机模型 Local (Ollama / LM Studio / llama.cpp …)", OpenAIBase: "http://127.0.0.1:11434/v1",
		Endpoints: map[string]string{ProtocolOpenAIChat: "http://127.0.0.1:11434/v1"},
		Source:    "any OpenAI-compatible local server; default port 11434 = Ollama's default. Everything else goes through the converter so it works whatever the server supports"},
	{ID: "custom", Label: "其他 OpenAI 兼容接口 / other OpenAI-compatible", Endpoints: map[string]string{},
		Source: "user-supplied base URL; non-OpenAI CLIs go through the converter"},
}

func wizardVendor(id string) (WizardVendor, bool) {
	for _, v := range WizardVendors {
		if v.ID == id {
			return v, true
		}
	}
	return WizardVendor{}, false
}

// MatrixCell says how vendor × CLI is attached.
type MatrixCell struct {
	Vendor    string `json:"vendor"`
	AgentType string `json:"agent_type"`
	Mode      string `json:"mode"` // "native" | "convert"
	BaseURL   string `json:"base_url"`
}

var protocolOfAgent = map[string]string{
	"claudecode": ProtocolAnthropic, "codex": ProtocolResponses, "gemini": ProtocolGemini, "opencode": ProtocolOpenAIChat,
	"dsh": ProtocolAnthropic, // DSH's llm-deepseek speaks Anthropic Messages only (POST <baseURL>/v1/messages)
}

// AttachableAgents are the CLIs a third-party API can be attached to.
var AttachableAgents = []string{"claudecode", "codex", "gemini", "opencode", "dsh"}

// nativeOnlyAgents take a third-party API only at the vendor's own endpoint for their protocol: DSH has no
// cc-connect provider (the API goes into a DSH config layer), so the local converter cannot sit in between.
var nativeOnlyAgents = map[string]bool{"dsh": true}

// VendorServes: vendor × agentType works (natively, or through the converter where the agent allows it).
func VendorServes(vendorID, agentType string) bool {
	v, ok := wizardVendor(vendorID)
	if !ok {
		return false
	}
	if !nativeOnlyAgents[agentType] {
		return true
	}
	if vendorID == "custom" { // a relay's base_url given by the user is taken as its Anthropic endpoint
		return true
	}
	_, native := v.Endpoints[protocolOfAgent[agentType]]
	return native
}

// VendorMatrix returns every vendor × attachable CLI combination.
func VendorMatrix() []MatrixCell {
	var out []MatrixCell
	for _, v := range WizardVendors {
		if v.ID == "custom" {
			continue
		}
		for _, at := range AttachableAgents {
			if !VendorServes(v.ID, at) {
				continue
			}
			p := ResolveWizardProvider(v.ID, at, v.OpenAIBase, "", v.Model)
			mode := "native"
			if p.APIFormat == APIFormatOpenAIChat {
				mode = "convert"
			}
			out = append(out, MatrixCell{Vendor: v.ID, AgentType: at, Mode: mode, BaseURL: p.BaseURL})
		}
	}
	return out
}

// ResolveWizardProvider builds the provider for vendor × agentType. baseURL
// overrides the vendor's OpenAI base (local / custom); empty = vendor default.
func ResolveWizardProvider(vendorID, agentType, baseURL, apiKey, model string) ProviderConfig {
	v, _ := wizardVendor(vendorID)
	if model == "" {
		model = v.Model
	}
	p := ProviderConfig{Name: "wizard-" + vendorID, APIKey: apiKey, Model: model}
	if vendorID == "" || vendorID == "custom" {
		p.Name = "wizard-custom"
	}
	proto := protocolOfAgent[agentType]
	custom := baseURL != "" && strings.TrimRight(baseURL, "/") != strings.TrimRight(v.OpenAIBase, "/")
	if ep, ok := v.Endpoints[proto]; ok && !custom {
		p.BaseURL = ep
		if proto == ProtocolAnthropic {
			p.Thinking = v.Thinking
		}
		if proto == ProtocolResponses {
			p.CodexWireAPI = "responses"
		}
		return p
	}
	if baseURL == "" {
		baseURL = v.OpenAIBase
	}
	p.BaseURL = strings.TrimRight(baseURL, "/")
	if proto != ProtocolOpenAIChat {
		p.APIFormat = APIFormatOpenAIChat
	}
	return p
}

// nonInteractiveProbeEnv disables Cursor CLI's startup SSH keychain-write probe
// during non-interactive CLI detection without changing credentialStoreKind, so real
// macOS Keychain logins remain detectable while isolated HOME or SSH environments
// never trigger SecurityAgent prompts.
var nonInteractiveProbeEnv = []string{"CURSOR_AGENT_CLI_ASSUME_SSH=0"}

// probeCmd: a CLI probe whose timeout really ends it. On Windows an npm CLI is a .cmd shim: the
// timeout kills cmd.exe but its node.exe keeps the output pipe, and Output() waited for it forever,
// so `setup apply` never printed and DSH said 「成员没写进后台：没有输出」 (#1914). WaitDelay stops waiting.
func probeCmd(ctx context.Context, path string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.WaitDelay = 2 * time.Second
	cmd.Env = MergeEnv(os.Environ(), nonInteractiveProbeEnv)
	return cmd
}

// SupportedCLI is one agent CLI bothouse can drive, whether or not it is installed here: the list the channel page
// shows (安装 / 连接), taken from cliSpecs so it is never a second copy.
type SupportedCLI struct {
	AgentType string `json:"agent_type"`
	Label     string `json:"label"`
	// Display: the name every page shows for this CLI (the channel page's member names, the admin wizard): the
	// product's own name; Codex is "Codex CLI" and DSH's CLI "DSH CLI" so it never meets the DSH member.
	Display string   `json:"display"`
	Bins    []string `json:"bins"`
	// Install: the install command for the system the bridge runs on (Windows has its own for some CLIs).
	Install string `json:"install,omitempty"`
	// InstallNoteZh / InstallNoteEn: what to know before installing it ("" = nothing), see cliInstallNotes.
	InstallNoteZh string `json:"install_note_zh,omitempty"`
	InstallNoteEn string `json:"install_note_en,omitempty"`
	// Login: the command a user types to sign in once the CLI is installed ("" = the CLI signs in by itself).
	Login string `json:"login,omitempty"`
}

// cliLoginCmd: how each CLI signs in (shown by the channel page and the admin setup wizard, one copy here).
var cliLoginCmd = map[string]string{"claudecode": "claude", "codex": "codex login", "gemini": "gemini", "opencode": "opencode auth login", "dsh": "dsh", "antigravity": "agy", "devin": "devin auth login"}

// cliInstallNotes (#2907): {zh, en} shown next to the install command of a CLI that is not installed.
var cliInstallNotes = map[string][2]string{
	"qoder": {"要的是 qodercli 命令行，只装 Qoder 桌面版不算", "needs the qodercli command; the Qoder desktop app alone does not count"},
	// github.com/iflow-ai/iflow-cli README
	"iflow": {"官方已于 2026-04-17 停止服务，不建议新装", "its vendor shut it down on 2026-04-17; not recommended for a new install"},
}

// cliDisplayName: see SupportedCLI.Display. dsh/collab/roster.mjs CLI_NAMES keeps the same four names (a test pins them).
func cliDisplayName(agentType, label string) string {
	switch agentType {
	case "codex":
		return "Codex CLI"
	case "dsh":
		return "DSH CLI"
	}
	if i := strings.Index(label, " ("); i > 0 {
		return label[:i]
	}
	return label
}

// SupportedCLIs lists every agent type with an adapter (cliSpecs entries that have an agent type), in cliSpecs order.
func SupportedCLIs() []SupportedCLI {
	out := []SupportedCLI{}
	for _, s := range cliSpecs {
		if s.agentType != "" {
			out = append(out, SupportedCLI{AgentType: s.agentType, Label: s.label, Display: cliDisplayName(s.agentType, s.label), Bins: s.bins,
				Install: typedCLIInstall(s.agentType, s.install, runtime.GOOS), InstallNoteZh: cliInstallNotes[s.agentType][0], InstallNoteEn: cliInstallNotes[s.agentType][1],
				Login: cliLoginCmd[s.agentType]})
		}
	}
	return out
}

// CompleteProcessPATH appends the common install dirs (ExtraBinDirs, and on Windows the saved PATH) to
// this process's own PATH, once, at bridge start. Everything the bridge starts inherits it: cron --exec
// jobs, the Python lookup, hooks. A start with the short launchd default PATH (/usr/bin:/bin:/usr/sbin:/sbin,
// the app opened from Finder or reopened by System Settings) otherwise lost ~/.local/bin, so a cron job
// running `claude` failed with "No such file or directory" (#2539). Entries already on PATH keep winning.
func CompleteProcessPATH() {
	cur := os.Getenv("PATH")
	if next := AppendPathDirs(cur, append(savedPathDirs(), ExtraBinDirs()...)...); next != cur {
		_ = os.Setenv("PATH", next)
	}
}
