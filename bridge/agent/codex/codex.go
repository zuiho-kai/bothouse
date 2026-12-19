package codex

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/BurntSushi/toml"

	"github.com/chenhg5/cc-connect/core"
	"github.com/chenhg5/cc-connect/scope"

	"github.com/chenhg5/cc-connect/internal/codexhome"
)

const agentName = "codex"

func init() {
	core.RegisterAgent(agentName, New, (&Agent{}).PermissionModes()...)
}

// Agent drives OpenAI Codex CLI using `codex exec --json`.
//
// `codex exec` has no approval IPC, so approvals are not interactive on the
// exec backend. To get interactive approvals, switch to backend="app_server".
//
// Modes on the exec backend (maps to codex exec flags):
//   - "suggest":   --sandbox read-only       + approval_policy=never (no prompts)
//   - "auto-edit": --sandbox workspace-write + approval_policy=never (alias of full-auto)
//   - "full-auto": --sandbox workspace-write + approval_policy=never
//   - "yolo":      --dangerously-bypass-approvals-and-sandbox
type Agent struct {
	channelRoleDir  string      // #2751: the role's own directory when running in a channel folder ("" otherwise)
	channelHooksErr error       // #2751: the role's hooks could not be carried into the channel folder: no session starts
	sessionScope    scope.Scope // folder rules of the sessions this agent starts (scope.go)
	workDir         string
	model           string
	reasoningEffort string
	mode            string // "suggest" | "auto-edit" | "full-auto" | "yolo"
	backend         string // "exec" | "app_server"
	appServerURL    string
	codexHome       string
	// permissionProfile names a [permissions.<name>] profile in codex config;
	// app_server backend only. "" keeps the mode → sandbox mapping.
	permissionProfile  string
	systemPrompt       string
	appendPrompt       string
	skillsLayered      bool
	skillsLayeredIndex string
	cmd                string   // CLI binary name, default "codex"
	cliExtraArgs       []string // extra args parsed from cmd after the binary
	providers          []core.ProviderConfig
	activeIdx          int      // -1 = no provider set
	configEnv          []string // env vars from [projects.agent.options.env] — persists across SetSessionEnv calls
	sessionEnv         []string
	sessionModel       string // per-session override from [projects.session_models]; "" = default
	sessionInstr       string // per-session base-instructions file from [projects.session_instructions]; "" = built-in
	sessionInstrText   string // that file's text, read at config load
	// spawnOpts: run_as_user isolation (#1367); zero value = start codex as the bridge user.
	spawnOpts core.SpawnOptions
	mu        sync.RWMutex

	defaultModelMu     sync.Mutex
	defaultModel       string
	defaultModelReadAt time.Time

	liveModels liveModelCatalog // last ChatGPT model catalog, see fetchModelsFromChatGPT
}

func New(opts map[string]any) (core.Agent, error) {
	workDir, _ := opts["work_dir"].(string)
	if workDir == "" {
		workDir = "."
	}
	model, _ := opts["model"].(string)
	reasoningEffort, _ := opts["reasoning_effort"].(string)
	mode, _ := opts["mode"].(string)
	backend, _ := opts["backend"].(string)
	appServerURL, _ := opts["app_server_url"].(string)
	codexHome, _ := opts["codex_home"].(string)
	permissionProfile, _ := opts["permission_profile"].(string)
	systemPrompt, _ := opts["system_prompt"].(string)
	appendPrompt, _ := opts["append_system_prompt"].(string)
	skillsLayered := layeredSkillsConfigFromOptions(opts)
	// #2751: in a channel's folder the role's AGENTS.md (its persona) is no longer in the cwd
	// chain Codex reads, so it goes into the prompt preamble (core/channel_folder.go). Each
	// session start reads it again (startSessionWith), as Codex does with the cwd's AGENTS.md.
	sessionScope := scope.FromOptions(opts)
	sessionScope.WorkDir = workDir
	channelRoleDir := sessionScope.RoleDir
	// #2751: Codex reads project hooks only from the cwd's .codex/hooks.json, so in a channel
	// folder the role's bothouse hooks (its guards) become user-level hooks of a CODEX_HOME of
	// its own (channel_folder.go). A role whose hooks cannot be carried over does not start.
	var channelHooksErr error
	if channelRoleDir != "" {
		base := strings.TrimSpace(codexHome)
		if base == "" {
			base = envValue(core.ParseConfigEnv(opts), "CODEX_HOME")
		}
		codexHome, channelHooksErr = channelHomeFor(channelRoleDir, base, codexHome)
	}
	mode = normalizeMode(mode)
	backend = normalizeBackend(backend)
	appServerURL = normalizeAppServerURL(appServerURL)

	cmd, cliExtraArgs := core.ParseCmdOpts(opts, "codex")
	spawnOpts := spawnOptsFromOpts(opts)

	// Under run_as_user the target user's PATH decides which codex runs (sudo -i), so skip the
	// bridge-side lookup; a missing CLI there fails loudly at spawn.
	if !spawnOpts.IsolationMode() {
		// Not on PATH: also try the common install dirs and start the absolute path found there.
		resolved, err := core.ResolveCLI(cmd)
		if err != nil {
			return nil, fmt.Errorf("codex: %q %w, install with: npm install -g @openai/codex", cmd, core.ErrCLINotFound)
		}
		cmd = resolved
	}

	// Parse project-level env from opts["env"] (set via [projects.agent.options.env] in config.toml).
	// Stored separately from runtime sessionEnv so SetSessionEnv calls cannot overwrite it.
	// MergeEnv semantics ensure these override any same-named keys inherited from os.Environ()
	// when the codex subprocess is spawned (e.g. user-scoped HTTPS_PROXY leaking into the agent).
	configEnv := core.ParseConfigEnv(opts)

	return &Agent{
		workDir:            workDir,
		channelRoleDir:     channelRoleDir,
		channelHooksErr:    channelHooksErr,
		sessionScope:       sessionScope,
		model:              model,
		reasoningEffort:    normalizeReasoningEffort(reasoningEffort),
		mode:               mode,
		backend:            backend,
		appServerURL:       appServerURL,
		codexHome:          strings.TrimSpace(codexHome),
		permissionProfile:  strings.TrimSpace(permissionProfile),
		systemPrompt:       strings.TrimSpace(systemPrompt),
		appendPrompt:       strings.TrimSpace(appendPrompt),
		skillsLayered:      skillsLayered.Enabled,
		skillsLayeredIndex: skillsLayered.IndexPath,
		cmd:                cmd,
		cliExtraArgs:       cliExtraArgs,
		configEnv:          configEnv,
		activeIdx:          -1,
		spawnOpts:          spawnOpts,
	}, nil
}

func normalizeBackend(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "app-server", "app_server", "appserver", "ws":
		return "app_server"
	default:
		return "exec"
	}
}

func normalizeAppServerURL(raw string) string {
	url := strings.TrimSpace(raw)
	if url == "" {
		// maomao fork: the session only speaks JSON-RPC over stdio. A ws default
		// makes newer codex listen on the socket and ignore stdin, so initialize
		// times out (2026-10-12, both codex subs dead after the steer rollout).
		return "stdio://"
	}
	if strings.EqualFold(url, "stdio") {
		return "stdio://"
	}
	return url
}

func normalizeMode(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "auto-edit", "autoedit", "auto_edit", "edit":
		return "auto-edit"
	case "full-auto", "fullauto", "full_auto", "auto":
		return "full-auto"
	case "yolo", "bypass", "dangerously-bypass":
		return "yolo"
	default:
		return "suggest"
	}
}

func normalizeReasoningEffort(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "":
		return ""
	case "low":
		return "low"
	case "medium", "med":
		return "medium"
	case "high":
		return "high"
	case "xhigh", "x-high", "very-high":
		return "xhigh"
	default:
		return ""
	}
}

func (a *Agent) Name() string { return agentName }

// ReportsContextCompaction: only the app-server backend reports contextCompaction items
// (appserver_session.go); exec runs compact inside codex without telling the bridge.
func (a *Agent) ReportsContextCompaction() bool {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.backend == "app_server"
}

func (a *Agent) SetWorkDir(dir string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.workDir = dir
	slog.Info("codex: work_dir changed", "work_dir", dir)
}

func (a *Agent) GetWorkDir() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.workDir
}

func (a *Agent) SetModel(model string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.model = model
	slog.Info("codex: model changed", "model", model)
}

func (a *Agent) GetModel() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return core.GetProviderModel(a.providers, a.activeIdx, a.model)
}

// DefaultModel asks Codex for the inherited model when the bridge has no explicit
// model and there is no live session to report one. Roles polls this value.
func (a *Agent) DefaultModel(ctx context.Context) string {
	a.defaultModelMu.Lock()
	defer a.defaultModelMu.Unlock()
	if time.Since(a.defaultModelReadAt) < time.Minute {
		return a.defaultModel
	}

	a.mu.RLock()
	bin, workDir, spawnOpts := a.cmd, a.workDir, a.spawnOpts
	var args []string
	if a.backend != "app_server" {
		args = a.cliExtraArgs
	}
	env := append([]string(nil), a.configEnv...)
	env = append(env, a.providerEnvLocked()...)
	env = append(env, a.sessionEnv...)
	if a.codexHome != "" {
		env = append(env, "CODEX_HOME="+a.codexHome)
	}
	a.mu.RUnlock()

	probeCtx, cancel := context.WithTimeout(ctx, codexRuntimeConfigTimeout)
	defer cancel()
	model, _, err := loadCodexRuntimeConfigAs(probeCtx, spawnOpts, bin, args, workDir, env)
	if err == nil {
		a.defaultModel = model
	} else if ctx.Err() != nil {
		return a.defaultModel
	} else {
		slog.Debug("codex: could not read inherited model", "error", err)
	}
	a.defaultModelReadAt = time.Now()
	return a.defaultModel
}

func (a *Agent) SetReasoningEffort(effort string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.reasoningEffort = normalizeReasoningEffort(effort)
	slog.Info("codex: reasoning effort changed", "reasoning_effort", a.reasoningEffort)
}

func (a *Agent) GetReasoningEffort() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.reasoningEffort
}

func (a *Agent) AvailableReasoningEfforts() []string {
	return []string{"low", "medium", "high", "xhigh"}
}

func (a *Agent) configuredModels() []core.ModelOption {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return core.GetProviderModels(a.providers, a.activeIdx)
}

func (a *Agent) AvailableModels(ctx context.Context) []core.ModelOption {
	if models := readCodexModelCatalog(); len(models) > 0 {
		return models
	}
	if models := a.configuredModels(); len(models) > 0 {
		return models
	}
	// Without a bridge-side provider the agent runs on its CODEX_HOME login;
	// ask ChatGPT for the current catalog instead of the stale on-disk cache.
	if !a.hasActiveProvider() {
		if models := a.fetchModelsFromChatGPT(ctx); len(models) > 0 {
			return models
		}
	}
	if models := a.fetchModelsFromAPI(ctx); len(models) > 0 {
		return models
	}
	if models := readCodexCachedModels(); len(models) > 0 {
		return models
	}
	return []core.ModelOption{
		{Name: "o4-mini", Desc: "O4 Mini (fast reasoning)"},
		{Name: "o3", Desc: "O3 (most capable reasoning)"},
		{Name: "gpt-4.1", Desc: "GPT-4.1 (balanced)"},
		{Name: "gpt-4.1-mini", Desc: "GPT-4.1 Mini (fast)"},
		{Name: "gpt-4.1-nano", Desc: "GPT-4.1 Nano (fastest)"},
		{Name: "codex-mini-latest", Desc: "Codex Mini (code-optimized)"},
	}
}

// nonChatSubstrings identifies non chat/completion modalities returned by
// GET /v1/models that must not appear in the codex /model chooser.
var nonChatSubstrings = []string{
	"embedding", "whisper", "tts", "moderation", "dall-e",
	"realtime", "transcribe", "search-preview", "image",
	"audio-preview",
}

// isCodexChatModel reports whether an OpenAI-compatible model ID names a
// chat/completion model that Codex CLI can drive. Used to filter the
// /v1/models response into the /model command suggestion list.
//
// Rules (case-insensitive):
//   - Reject any ID containing a non-chat modality substring (embedding,
//     whisper, tts, dall-e, audio-preview, realtime, transcribe, moderation,
//     image, search-preview).
//   - Accept known chat family prefixes: gpt-*, chatgpt-*, codex-*, o1-*,
//     o3-*, o4-*, o5-*.
//   - Accept bare reasoning family IDs: o1 / o3 / o4 / o5.
//
// Uses pattern matching rather than a static allowlist so new frontier models
// (gpt-5.x, gpt-6, o5-*, codex-*, etc.) are picked up automatically.
func isCodexChatModel(id string) bool {
	if id == "" {
		return false
	}
	lower := strings.ToLower(id)
	for _, s := range nonChatSubstrings {
		if strings.Contains(lower, s) {
			return false
		}
	}
	switch {
	case strings.HasPrefix(lower, "gpt-"),
		strings.HasPrefix(lower, "chatgpt-"),
		strings.HasPrefix(lower, "codex-"),
		strings.HasPrefix(lower, "o1-"),
		strings.HasPrefix(lower, "o3-"),
		strings.HasPrefix(lower, "o4-"),
		strings.HasPrefix(lower, "o5-"):
		return true
	}
	switch lower {
	case "o1", "o3", "o4", "o5":
		return true
	}
	return false
}

func (a *Agent) hasActiveProvider() bool {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.activeIdx >= 0 && a.activeIdx < len(a.providers)
}

func (a *Agent) fetchModelsFromAPI(ctx context.Context) []core.ModelOption {
	a.mu.Lock()
	apiKey := ""
	baseURL := ""
	if a.activeIdx >= 0 && a.activeIdx < len(a.providers) {
		apiKey = a.providers[a.activeIdx].APIKey
		baseURL = a.providers[a.activeIdx].BaseURL
	}
	a.mu.Unlock()

	if apiKey == "" {
		apiKey = os.Getenv("OPENAI_API_KEY")
	}
	if apiKey == "" {
		return nil
	}
	if baseURL == "" {
		baseURL = os.Getenv("OPENAI_BASE_URL")
	}
	if baseURL == "" {
		baseURL = "https://api.openai.com"
	}
	baseURL = strings.TrimRight(baseURL, "/")

	req, err := http.NewRequestWithContext(ctx, "GET", baseURL+"/v1/models", nil)
	if err != nil {
		return nil
	}
	req.Header.Set("Authorization", "Bearer "+apiKey)

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		slog.Debug("codex: failed to fetch models", "error", err)
		return nil
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil
	}

	var result struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&result); err != nil {
		return nil
	}

	var models []core.ModelOption
	for _, m := range result.Data {
		if isCodexChatModel(m.ID) {
			models = append(models, core.ModelOption{Name: m.ID})
		}
	}
	sort.Slice(models, func(i, j int) bool { return models[i].Name < models[j].Name })
	return models
}

func readCodexCachedModels() []core.ModelOption {
	codexHome, _ := resolveCodexHome(nil)
	if codexHome == "" {
		return nil
	}
	path := filepath.Join(codexHome, "models_cache.json")
	b, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	return parseCodexModelsJSON(b)
}

// parseCodexModelsJSON parses a Codex models JSON file (model_catalog.json
// or models_cache.json) into a deduplicated, filtered slice of ModelOption.
// It is shared by readCodexCachedModels and readCodexModelCatalog.
func parseCodexModelsJSON(data []byte) []core.ModelOption {
	var payload struct {
		Models []struct {
			Slug           string `json:"slug"`
			DisplayName    string `json:"display_name"`
			Description    string `json:"description"`
			Visibility     string `json:"visibility"`
			SupportedInAPI bool   `json:"supported_in_api"`
		} `json:"models"`
	}
	if err := json.Unmarshal(data, &payload); err != nil {
		return nil
	}

	var models []core.ModelOption
	seen := make(map[string]struct{}, len(payload.Models))
	for _, m := range payload.Models {
		name := strings.TrimSpace(m.Slug)
		if name == "" {
			name = strings.TrimSpace(m.DisplayName)
		}
		if name == "" {
			continue
		}
		if m.Visibility != "" && m.Visibility != "list" {
			continue
		}
		if !m.SupportedInAPI {
			continue
		}
		if _, ok := seen[name]; ok {
			continue
		}
		seen[name] = struct{}{}
		models = append(models, core.ModelOption{
			Name: name,
			Desc: strings.TrimSpace(m.Description),
		})
	}
	return models
}

// readCodexModelCatalog reads $CODEX_HOME/config.toml to find the
// model_catalog_json setting, then reads and parses that JSON file.
// This is the authoritative source of model metadata for Codex CLI,
// maintained by the Codex distribution itself.
func readCodexModelCatalog() []core.ModelOption {
	codexHome, _ := resolveCodexHome(nil)
	if codexHome == "" {
		return nil
	}

	// Parse CODEX_HOME/config.toml to find model_catalog_json path
	cfgPath := filepath.Join(codexHome, "config.toml")
	var cfg struct {
		ModelCatalogJSON string `toml:"model_catalog_json"`
	}
	if _, err := toml.DecodeFile(cfgPath, &cfg); err != nil {
		slog.Debug("codex: failed to read config.toml for model_catalog_json", "error", err)
		return nil
	}
	if cfg.ModelCatalogJSON == "" {
		return nil
	}

	// Expand ~ and resolve relative paths against CODEX_HOME
	catalogPath := cfg.ModelCatalogJSON
	switch {
	case strings.HasPrefix(catalogPath, "~/"):
		home, err := os.UserHomeDir()
		if err != nil {
			slog.Debug("codex: cannot resolve home dir for model_catalog_json", "error", err)
			return nil
		}
		catalogPath = filepath.Join(home, catalogPath[2:])
	case catalogPath == "~":
		home, err := os.UserHomeDir()
		if err != nil {
			return nil
		}
		catalogPath = home
	case !filepath.IsAbs(catalogPath):
		catalogPath = filepath.Join(codexHome, catalogPath)
	}

	b, err := os.ReadFile(catalogPath)
	if err != nil {
		slog.Debug("codex: failed to read model_catalog_json", "path", catalogPath, "error", err)
		return nil
	}

	models := parseCodexModelsJSON(b)
	if models == nil {
		slog.Debug("codex: failed to parse model_catalog_json", "path", catalogPath)
	}
	return models
}
func (a *Agent) SetSessionEnv(env []string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.sessionEnv = env
}

// SetSessionModel sets the model the next StartSession uses instead of the
// agent model ("" = agent model). The engine calls it before each start.
func (a *Agent) SetSessionModel(model string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.sessionModel = strings.TrimSpace(model)
}

// SetSessionInstructions sets the instructions that replace codex's built-in
// base instructions for the next StartSession ("" = built-in). app-server
// sends the text; exec passes the path to codex.
func (a *Agent) SetSessionInstructions(path, text string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.sessionInstr = strings.TrimSpace(path)
	a.sessionInstrText = strings.TrimSpace(text)
}

func (a *Agent) StartSession(ctx context.Context, sessionID string) (core.AgentSession, error) {
	return a.startSession(ctx, sessionID, false)
}

// forceExec snapshots the same model/provider/environment without opening a live
// app-server chat session. Native compaction uses this configuration snapshot.
func (a *Agent) startSession(ctx context.Context, sessionID string, forceExec bool) (core.AgentSession, error) {
	return a.startSessionWith(ctx, sessionID, forceExec, nil, nil)
}

// startSessionWith is startSession with per-session settings passed in
// (settings != nil) instead of read from SetSessionModel/SetSessionInstructions,
// and extra environment for an isolated voice conversation (voiceEnv).
func (a *Agent) startSessionWith(ctx context.Context, sessionID string, forceExec bool, settings *core.SessionSettings, voiceEnv []string) (core.AgentSession, error) {
	a.mu.Lock()
	mode := core.SessionMode(ctx, a.mode) // the channel's level for this member, when it picked one
	if settings != nil && settings.Mode != "" {
		mode = settings.Mode
	}
	model := a.model
	reasoningEffort := a.reasoningEffort
	backend := a.backend
	appServerURL := a.appServerURL
	codexHome := a.codexHome
	permissionProfile := a.permissionProfile
	systemPrompt := a.systemPrompt
	appendPrompt := scopeFencePrompt(a.sessionScope, a.appendPrompt) // scope.go
	skillsLayered := a.skillsLayered
	skillsLayeredIndex := a.skillsLayeredIndex
	cliBin := a.cmd
	cliExtraArgs := a.cliExtraArgs
	workDir := a.workDir
	spawnOpts := a.spawnOpts
	// Order matters for MergeEnv override semantics (later wins):
	//   1. configEnv — static env from [projects.agent.options.env]
	//   2. providerEnv — per-provider keys (OPENAI_API_KEY etc.)
	//   3. sessionEnv — runtime overrides from /env or admin actions
	extraEnv := append([]string(nil), a.configEnv...)
	extraEnv = append(extraEnv, a.providerEnvLocked()...)
	extraEnv = append(extraEnv, a.sessionEnv...)
	extraEnv = core.MergeEnv(extraEnv, voiceEnv)
	// The mode as it is now (/mode), not as it was when the agent was made.
	sessionScope := a.sessionScope
	sessionScope.Mode = mode
	fenceArgs, toolArgs := scopeFenceArgs(sessionScope, extraEnv), scopeToolArgs(sessionScope) // scope.go
	var baseURL string
	if a.activeIdx >= 0 && a.activeIdx < len(a.providers) {
		if m := a.providers[a.activeIdx].Model; m != "" {
			model = m
		}
		baseURL = a.providers[a.activeIdx].ForProtocol(core.ProtocolResponses).BaseURL
	}
	sessionModel, instrFile, instrText := a.sessionModel, a.sessionInstr, a.sessionInstrText
	if settings == nil {
		if snapshot, ok := core.SessionSettingsFromContext(ctx); ok {
			settings = &snapshot
		}
	}
	if settings != nil {
		sessionModel = strings.TrimSpace(settings.Model)
		if settings.ReasoningEffort != "" {
			reasoningEffort = settings.ReasoningEffort
		}
		instrFile, instrText = strings.TrimSpace(settings.InstructionsPath), strings.TrimSpace(settings.InstructionsText)
	}
	if sessionModel != "" {
		model = sessionModel
	}
	provName, provAPIKey, provWireAPI, provHeaders := a.activeProviderCodexConfig()
	a.mu.Unlock()

	model, reasoningEffort = core.SessionModelAndEffort(ctx, model, reasoningEffort)

	if skillsLayered && sessionID == "" && !forceExec {
		layeredPrompt, err := buildLayeredSkillsPreamble(workDir, skillsLayeredIndex)
		if err != nil {
			slog.Warn("codex: layered skill index unavailable, keeping native catalog", "work_dir", workDir, "error", err)
		} else if layeredPrompt != "" {
			fenceArgs = append(fenceArgs, "-c", "skills.include_instructions=false")
			appendPrompt = strings.TrimSpace(appendPrompt + "\n\n" + layeredPrompt)
		}
	}

	if provName != "" {
		if err := ensureCodexProviderConfig(codexHome, provName, baseURL, provWireAPI, provHeaders); err != nil {
			slog.Warn("codex: failed to write provider config", "provider", provName, "error", err)
		}
		if err := ensureCodexAuth(codexHome, provAPIKey); err != nil {
			slog.Warn("codex: failed to write auth.json", "provider", provName, "error", err)
		}
	}

	if a.channelHooksErr != nil {
		return nil, fmt.Errorf("codex: this member's bothouse hooks could not be carried into the channel folder, so it does not start without them: %w", a.channelHooksErr)
	}
	if backend == "app_server" && !forceExec {
		return newAppServerSessionAs(ctx, spawnOpts, cliBin, appServerURL, workDir, model, reasoningEffort, mode, sessionID, baseURL, provName, extraEnv, codexHome, permissionProfile, systemPrompt, appendPrompt, instrText, append(fenceArgs, toolArgs...)...)
	}
	if codexHome != "" {
		extraEnv = append(extraEnv, "CODEX_HOME="+codexHome)
	}

	if len(toolArgs) > 0 {
		cliExtraArgs = append(append([]string(nil), cliExtraArgs...), toolArgs...)
	}
	cs, err := newCodexSession(ctx, cliBin, cliExtraArgs, workDir, model, reasoningEffort, mode, sessionID, baseURL, extraEnv, provName, systemPrompt, appendPrompt)
	if err == nil {
		cs.spawnOpts = spawnOpts
		cs.fenceArgs = fenceArgs
		cs.instructionsFile = instrFile
		if forceExec {
			cs.compactInstructions = instrText
			if backend == "app_server" {
				cs.compactPermissionProfile = permissionProfile
			}
		}
	}
	return cs, err
}

func (a *Agent) ListSessions(_ context.Context) ([]core.AgentSessionInfo, error) {
	a.mu.RLock()
	codexHome := a.codexHome
	workDir := a.workDir
	a.mu.RUnlock()
	return listCodexSessions(workDir, codexHome)
}

func (a *Agent) GetSessionHistory(_ context.Context, sessionID string, limit int) ([]core.HistoryEntry, error) {
	a.mu.RLock()
	codexHome := a.codexHome
	a.mu.RUnlock()
	return getSessionHistory(sessionID, codexHome, limit)
}

func (a *Agent) DeleteSession(_ context.Context, sessionID string) error {
	a.mu.RLock()
	codexHome := a.codexHome
	a.mu.RUnlock()
	path := findSessionFile(sessionID, codexHome)
	if path == "" {
		return fmt.Errorf("session file not found: %s", sessionID)
	}
	return os.Remove(path)
}

func (a *Agent) Stop() error { return nil }

// SetMode changes the approval mode for future sessions.
func (a *Agent) SetMode(mode string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.mode = normalizeMode(mode)
	slog.Info("codex: approval mode changed", "mode", a.mode)
}

func (a *Agent) GetMode() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.mode
}

// GetRunAsUser / GetRunAsEnv let the engine copy run_as_user to per-workspace agents
// (core.Engine.getOrCreateWorkspaceAgent) and report isolation; same contract as claudecode.
func (a *Agent) GetRunAsUser() string {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.spawnOpts.RunAsUser
}

func (a *Agent) GetRunAsEnv() []string {
	a.mu.RLock()
	defer a.mu.RUnlock()
	if len(a.spawnOpts.EnvAllowlist) == 0 {
		return nil
	}
	return append([]string(nil), a.spawnOpts.EnvAllowlist...)
}

func (a *Agent) WorkspaceAgentOptions() map[string]any {
	a.mu.RLock()
	defer a.mu.RUnlock()

	opts := map[string]any{
		"mode":    a.mode,
		"backend": a.backend,
	}
	if a.model != "" {
		opts["model"] = a.model
	}
	if a.reasoningEffort != "" {
		opts["reasoning_effort"] = a.reasoningEffort
	}
	if a.appServerURL != "" {
		opts["app_server_url"] = a.appServerURL
	}
	if a.codexHome != "" {
		opts["codex_home"] = a.codexHome
	}
	if a.permissionProfile != "" {
		opts["permission_profile"] = a.permissionProfile
	}
	// #2751: a per-folder agent runs the same codex binary with the same env and prompts as
	// the role (a channel folder is the common case now, not only /workspace).
	if a.cmd != "" {
		cmd := []any{a.cmd}
		for _, arg := range a.cliExtraArgs {
			cmd = append(cmd, arg)
		}
		opts["cmd"] = cmd
	}
	if len(a.configEnv) > 0 {
		env := make(map[string]any, len(a.configEnv))
		for _, kv := range a.configEnv {
			if k, v, ok := strings.Cut(kv, "="); ok {
				env[k] = v
			}
		}
		opts["env"] = env
	}
	if a.systemPrompt != "" {
		opts["system_prompt"] = a.systemPrompt
	}
	if a.appendPrompt != "" && a.channelRoleDir == "" {
		opts["append_system_prompt"] = a.appendPrompt
	}
	if a.skillsLayered {
		opts["skills_layered"] = true
	}
	if a.skillsLayeredIndex != "" {
		opts["skills_layered_index"] = a.skillsLayeredIndex
	}
	return opts
}

// ── SkillProvider implementation ──────────────────────────────

func (a *Agent) SkillDirs() []string {
	a.mu.RLock()
	workDir := a.workDir
	codexHome := a.codexHome
	a.mu.RUnlock()
	absDir, err := filepath.Abs(workDir)
	if err != nil {
		absDir = workDir
	}
	return codexSkillDirs(absDir, codexHome)
}

// ── ContextCompressor implementation ──────────────────────────

// CompressCommand returns "" because Codex native slash commands (/compact, /clear)
// are not reliably executed in exec/resume mode — they may be treated as plain text.
// See: https://github.com/chenhg5/cc-connect/issues/378
func (a *Agent) CompressCommand() string { return "" }

func codexSkillDirs(workDir, explicitCodexHome string) []string {
	homeDir, _ := os.UserHomeDir()
	codexHome := strings.TrimSpace(explicitCodexHome)
	if codexHome == "" {
		codexHome = codexhome.Dir()
	}

	projectDirs := walkUpCodexProjectSkillDirs(workDir, homeDir)
	userDirs := make([]string, 0, 2)
	if codexHome != "" {
		userDirs = append(userDirs, filepath.Join(codexHome, "skills"))
	}
	if homeDir != "" {
		userDirs = append(userDirs, filepath.Join(homeDir, ".agents", "skills"))
	}
	return uniqueCodexSkillDirs(append(projectDirs, userDirs...))
}

func walkUpCodexProjectSkillDirs(workDir, homeDir string) []string {
	current := filepath.Clean(workDir)
	homeDir = filepath.Clean(homeDir)
	stopAt := findCodexProjectRoot(current)

	var dirs []string
	for {
		if homeDir != "" && sameCodexPath(current, homeDir) {
			break
		}
		dirs = append(dirs,
			filepath.Join(current, ".agents", "skills"),
			filepath.Join(current, ".codex", "skills"),
		)
		if stopAt != "" && sameCodexPath(current, stopAt) {
			break
		}
		parent := filepath.Dir(current)
		if parent == current {
			break
		}
		current = parent
	}
	return uniqueCodexSkillDirs(dirs)
}

func findCodexProjectRoot(start string) string {
	current := filepath.Clean(start)
	for {
		for _, marker := range []string{".git", ".jj"} {
			if _, err := os.Stat(filepath.Join(current, marker)); err == nil {
				return current
			}
		}
		parent := filepath.Dir(current)
		if parent == current {
			return ""
		}
		current = parent
	}
}

func sameCodexPath(a, b string) bool {
	if a == "" || b == "" {
		return false
	}
	return filepath.Clean(a) == filepath.Clean(b)
}

func uniqueCodexSkillDirs(paths []string) []string {
	seen := make(map[string]struct{}, len(paths))
	out := make([]string, 0, len(paths))
	for _, path := range paths {
		if path == "" {
			continue
		}
		clean := filepath.Clean(path)
		if _, ok := seen[clean]; ok {
			continue
		}
		seen[clean] = struct{}{}
		out = append(out, clean)
	}
	return out
}

// ── MemoryFileProvider implementation ─────────────────────────

func (a *Agent) ProjectMemoryFile() string {
	absDir, err := filepath.Abs(a.workDir)
	if err != nil {
		absDir = a.workDir
	}
	return filepath.Join(absDir, "AGENTS.md")
}

// GlobalMemoryFile is the AGENTS.md of the CODEX_HOME this agent's sessions run with
// (usageCodexHome), so `/memory global` edits the file the member's Codex reads.
func (a *Agent) GlobalMemoryFile() string {
	codexHome, err := a.usageCodexHome()
	if err != nil || codexHome == "" {
		return ""
	}
	return filepath.Join(codexHome, "AGENTS.md")
}

// ── ProviderSwitcher implementation ──────────────────────────

func (a *Agent) SetProviders(providers []core.ProviderConfig) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.providers = providers
}

func (a *Agent) SetActiveProvider(name string) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	if name == "" {
		a.activeIdx = -1
		slog.Info("codex: provider cleared")
		return true
	}
	for i, p := range a.providers {
		if p.Name == name {
			a.activeIdx = i
			slog.Info("codex: provider switched", "provider", name)
			return true
		}
	}
	return false
}

func (a *Agent) GetActiveProvider() *core.ProviderConfig {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.activeIdx < 0 || a.activeIdx >= len(a.providers) {
		return nil
	}
	p := a.providers[a.activeIdx]
	return &p
}

func (a *Agent) ListProviders() []core.ProviderConfig {
	a.mu.Lock()
	defer a.mu.Unlock()
	result := make([]core.ProviderConfig, len(a.providers))
	copy(result, a.providers)
	return result
}

func (a *Agent) providerEnvLocked() []string {
	if a.activeIdx < 0 || a.activeIdx >= len(a.providers) {
		return nil
	}
	p := a.providers[a.activeIdx].ForProtocol(core.ProtocolResponses)
	var env []string
	if p.APIKey != "" {
		env = append(env, "OPENAI_API_KEY="+p.APIKey)
	}
	if p.BaseURL != "" {
		env = append(env, "OPENAI_BASE_URL="+p.BaseURL)
	}
	for k, v := range p.Env {
		env = append(env, k+"="+v)
	}
	return env
}

// activeProviderCodexConfig returns Codex-specific config for the active provider.
// Returns non-empty name when the provider has codex config (wire_api, headers)
// OR when it has a BaseURL (third-party provider needing auth.json).
func (a *Agent) activeProviderCodexConfig() (name string, apiKey string, wireAPI string, headers map[string]string) {
	if a.activeIdx < 0 || a.activeIdx >= len(a.providers) {
		return
	}
	p := a.providers[a.activeIdx].ForProtocol(core.ProtocolResponses)
	hasCodexConfig := p.CodexWireAPI != "" || len(p.CodexHTTPHeaders) > 0
	isThirdParty := p.BaseURL != "" && p.APIKey != ""
	if !hasCodexConfig && !isThirdParty {
		return
	}
	return p.Name, p.APIKey, p.CodexWireAPI, p.CodexHTTPHeaders
}

// PermissionModes returns the supported codex permission modes.
//
// Behavior depends on backend:
//   - exec backend (default): codex exec has no approval IPC, so all modes run
//     with approval_policy=never. Sandbox tier is what controls access. The
//     "suggest" label refers to the *intent* (read-only safety) — the CLI does
//     not pop interactive approval prompts on this backend.
//   - app_server backend: "suggest" enables real interactive approval requests
//     (execCommandApproval / applyPatchApproval / permissionsApproval).
//
// Note: auto-edit and full-auto produce the same flags on the exec backend
// (codex CLI has no separate "ask for shell only" mode); auto-edit is kept as
// an alias for backward compatibility with existing user configs.
func (a *Agent) PermissionModes() []core.PermissionModeInfo {
	return []core.PermissionModeInfo{
		{Key: "suggest", Name: "Suggest", NameZh: "建议",
			Desc:   "Read-only sandbox; on exec backend no prompts, on app_server backend asks for every tool call",
			DescZh: "只读沙箱；exec 后端不弹审批，app_server 后端每次工具调用都会询问"},
		{Key: "auto-edit", Name: "Auto Edit", NameZh: "自动编辑",
			Desc:   "Workspace-write sandbox, no approval prompts (alias of Full Auto)",
			DescZh: "工作区可写沙箱，不弹审批（等同于全自动）"},
		{Key: "full-auto", Name: "Full Auto", NameZh: "全自动",
			Desc:   "Workspace-write sandbox, no approval prompts",
			DescZh: "工作区可写沙箱，不弹审批"},
		{Key: "yolo", Name: "YOLO", NameZh: "YOLO 模式",
			Desc:   "Bypass all approvals and sandbox (DANGEROUS)",
			DescZh: "跳过所有审批和沙箱（危险）"},
	}
}

// SupportsMidTurnInput reports whether Send during a running turn is folded into that turn.
// Only the app-server backend can (turn/steer); codex exec would start a second process.
func (a *Agent) SupportsMidTurnInput() bool { return a.backend == "app_server" }

// AccountHome implements core.AccountHomeSwitcher (#2230): the account's CODEX_HOME ("" = the default login).
func (a *Agent) AccountHome() string {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.codexHome
}

// SetAccountHome points the sessions started from now on at another CODEX_HOME.
func (a *Agent) SetAccountHome(dir string) {
	a.mu.Lock()
	a.codexHome = strings.TrimSpace(dir)
	// #2751: in a channel folder the account is the base of the role's own CODEX_HOME.
	if a.channelRoleDir != "" {
		a.codexHome, a.channelHooksErr = channelHomeFor(a.channelRoleDir, a.codexHome, a.codexHome)
	}
	a.mu.Unlock()
}

func (a *Agent) AccountHomeOption() string { return "codex_home" }

// channelFolderInstructions (#2751): the role's persona (<role>/AGENTS.md) and where it works,
// for a Codex member running in a channel's folder, ahead of any configured append prompt.
func channelFolderInstructions(roleDir, workDir string, addDirs []string, appendPrompt string) string {
	var parts []string
	if roleDir != "" {
		if b, err := os.ReadFile(filepath.Join(roleDir, "AGENTS.md")); err == nil && strings.TrimSpace(string(b)) != "" {
			parts = append(parts, "Your role instructions (from "+filepath.Join(roleDir, "AGENTS.md")+", your own directory; they still apply here):\n"+strings.TrimSpace(string(b)))
		}
	}
	where := "This channel is bound to the folder " + workDir + ": it is your working directory; work on files there."
	if len(addDirs) > 0 {
		where += " The channel's extra folders, also yours to work in: " + strings.Join(addDirs, ", ") + "."
	}
	parts = append(parts, where)
	if s := strings.TrimSpace(appendPrompt); s != "" {
		parts = append(parts, s)
	}
	return strings.Join(parts, "\n\n")
}
