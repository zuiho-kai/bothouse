package config

import (
	"encoding/json"
	"fmt"
	ccconnect "github.com/chenhg5/cc-connect"
	"log/slog"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/BurntSushi/toml"
	"github.com/chenhg5/cc-connect/core"
)

// validRunAsUserName is the portable-username character set plus digits.
// POSIX does not require a specific pattern, but every mainstream Linux and
// macOS system accepts these characters for login names. Rejecting anything
// outside this set removes an injection vector into the sudo argv.
func isValidRunAsUserName(name string) bool {
	if name == "" || len(name) > 32 {
		return false
	}
	for i, r := range name {
		switch {
		case r >= 'a' && r <= 'z':
		case r >= 'A' && r <= 'Z':
		case r == '_':
		case r >= '0' && r <= '9' && i > 0:
		case (r == '-' || r == '.') && i > 0:
		default:
			return false
		}
	}
	return true
}

var dangerousEnvVars = map[string]bool{
	"LD_PRELOAD":            true,
	"LD_LIBRARY_PATH":       true,
	"DYLD_INSERT_LIBRARIES": true,
	"DYLD_LIBRARY_PATH":     true,
	"PATH":                  true,
	"HOME":                  true,
	"USER":                  true,
	"SHELL":                 true,
	"SUDO_USER":             true,
	"SUDO_COMMAND":          true,
}

func validateRunAsEnv(prefix string, envVars []string) error {
	for _, v := range envVars {
		name := strings.TrimSpace(v)
		if dangerousEnvVars[strings.ToUpper(name)] {
			return fmt.Errorf("config: %s.run_as_env must not include dangerous variable %q", prefix, name)
		}
	}
	return nil
}

func validateRunAsUser(prefix, name string) error {
	if name == "" {
		return nil
	}
	if runtime.GOOS == "windows" {
		return fmt.Errorf("config: %s.run_as_user is only supported on Linux/macOS", prefix)
	}
	if name == "root" || name == "0" {
		return fmt.Errorf("config: %s.run_as_user must not be root", prefix)
	}
	if !isValidRunAsUserName(name) {
		return fmt.Errorf("config: %s.run_as_user %q contains invalid characters (allowed: a-z, A-Z, 0-9, -, _, .; must start with a letter or underscore)", prefix, name)
	}
	return nil
}

// configMu serializes read-modify-write cycles to prevent lost updates.
var configMu configLock

// ConfigPath stores the path to the config file for saving
var ConfigPath string

type Config struct {
	UsagePrices map[string]core.TokenPrice `toml:"usage_prices"`
	// TurnSpendCap: USD one cron / timer / workspace turn may cost before it is stopped; unset = no cap.
	TurnSpendCap   core.TurnSpendCaps `toml:"turn_spend_cap"`
	DataDir        string             `toml:"data_dir"` // session store directory, default ~/.cc-connect
	AttachmentSend string             `toml:"attachment_send"`
	// Quiet is legacy: when true and [display] does not set thinking_messages / tool_messages,
	// engines behave as if those flags were false. Per-project quiet overrides when set.
	Quiet              *bool                   `toml:"quiet,omitempty"`
	Providers          []ProviderConfig        `toml:"providers"`                      // global shared providers
	ProviderPresetsURL string                  `toml:"provider_presets_url,omitempty"` // remote JSON URL for provider presets
	LivestreamRooms    []LivestreamRoom        `toml:"livestream_rooms,omitempty"`
	Projects           []ProjectConfig         `toml:"projects"`
	Commands           []CommandConfig         `toml:"commands"`     // global custom slash commands
	Aliases            []AliasConfig           `toml:"aliases"`      // global command aliases
	BannedWords        []string                `toml:"banned_words"` // messages containing any of these words are blocked
	Log                LogConfig               `toml:"log"`
	Language           string                  `toml:"language"` // "en" or "zh", default is "en"
	Speech             SpeechConfig            `toml:"speech"`
	TTS                TTSConfig               `toml:"tts"`
	ImageGen           ImageGenConfig          `toml:"image_gen"`
	Display            DisplayConfig           `toml:"display"`
	StreamPreview      StreamPreviewConfig     `toml:"stream_preview"`      // real-time streaming preview
	InstantReply       InstantReplyConfig      `toml:"instant_reply"`       // immediate confirmation reply
	RateLimit          RateLimitConfig         `toml:"rate_limit"`          // per-session rate limiting
	OutgoingRateLimit  OutgoingRateLimitConfig `toml:"outgoing_rate_limit"` // outgoing message throttling
	Relay              RelayConfig             `toml:"relay"`               // bot-to-bot relay behavior
	Cron               CronConfig              `toml:"cron"`
	Queue              QueueConfig             `toml:"queue"`
	// TeamReview: who verifies handbacks per tier.
	TeamReview TeamReviewConfig `toml:"team_review"`
	// AuxModels: optional OpenAI-compatible auxiliary model endpoints for background tasks (digest, judge, etc.).
	AuxModels AuxModelsConfig `toml:"aux_models"`
	// WorkspaceRouting: optional named execution lanes for splitting verifiable team workspace tasks.
	WorkspaceRouting WorkspaceRoutingConfig `toml:"workspace_routing,omitempty"`
	// Team: bridge-wide team collaboration template/rule overrides.
	Team TeamConfig `toml:"team,omitempty"`
	// SessionSeal: bridge-wide session seal prompt template override.
	SessionSeal SessionSealConfig `toml:"session_seal,omitempty"`
	Webhook    WebhookConfig    `toml:"webhook"`
	Bridge     BridgeConfig     `toml:"bridge"`
	Management ManagementConfig `toml:"management"`
	Plugins    PluginsConfig    `toml:"plugins"`
	Gate       GateConfig       `toml:"gate"`
	// ChannelIsolation: per-channel memory and context isolation (default off; rules in <data_dir>/channel_isolation.json).
	ChannelIsolation ChannelIsolationConfig `toml:"channel_isolation"`
	// ReplyCheck: the reply-exit fact check (contrib/hooks/reply-check.py, #2259). The hook reads this section of
	// config.toml itself on every reply; the bridge only shows and flips the switch.
	ReplyCheck ReplyCheckConfig `toml:"reply_check"`
	// ExitCompare: every product handed to the user is compared side by side with its original or an approved
	// sample first (contrib/gate/deliver.py, #2287). The script reads this section of config.toml itself.
	ExitCompare ExitCompareConfig `toml:"exit_compare"`
	// Cleanup: the janitor (core/janitor.go, #1825). On unless enabled = false; dirs adds places
	// whose children nobody touched for a week are removed, on top of the bridge's own (bgrun runs,
	// iso-check test dirs, walkthrough runs).
	Cleanup CleanupConfig `toml:"cleanup"`
	// Proactive: the door for messages roles send on their own (core/proactive_outbox.go, #1857):
	// merge reminders due together, per-chat budget, back off when nobody answers. Off unless
	// enabled = true (#1860).
	Proactive       ProactiveConfig `toml:"proactive"`
	Hooks           []HookConfig    `toml:"hooks"`
	IdleTimeoutMins *int            `toml:"idle_timeout_mins,omitempty"`  // max minutes between consecutive agent events; 0 = no timeout; default 120
	MaxTurnTimeMins *int            `toml:"max_turn_time_mins,omitempty"` // absolute wall-clock cap per turn in minutes; 0 = disabled (default)
	// ModelAliases: short names /model accepts for a full model ID, bridge-wide (core/model_alias.go),
	// e.g. astra = "gpt-6.3-astra". A new model generation only changes this table.
	ModelAliases map[string]string `toml:"model_aliases"`
	// TeamWatchCheckMins: minutes after a handoff before the watch looks at the workspace
	// (core/team_watch.go). Process-wide. Unset or <= 0 = 10.
	TeamWatchCheckMins *int `toml:"team_watch_check_mins,omitempty"`
	// TeamWatchCheckMinMins / TeamWatchCheckMaxMins: the bounds (minutes) of the check time a
	// workspace estimates for its own task. Unset or <= 0 = 3 / 30.
	TeamWatchCheckMinMins *int `toml:"team_watch_check_min_mins,omitempty"`
	TeamWatchCheckMaxMins *int `toml:"team_watch_check_max_mins,omitempty"`
	// WorkspaceIdleTimeoutMins controls the workspace idle reaper timeout
	// (multi-workspace mode) for every engine in the process. 0 disables
	// reaping. Default: 15 minutes. Defined as a top-level (process-global)
	// setting so the reaper policy is consistent across projects; per-project
	// configuration is intentionally not supported.
	WorkspaceIdleTimeoutMins *int `toml:"workspace_idle_timeout_mins,omitempty"`
	// Shell overrides the default shell used for /shell commands, cron exec,
	// hooks, and webhook exec. On Unix the default is "sh"; on Windows it is
	// "powershell.exe". Set to an absolute path (e.g. "/bin/zsh") to use a
	// different shell. Supported: sh, bash, zsh, fish, cmd, powershell, pwsh.
	Shell string `toml:"shell,omitempty"`
	// ShellProfile is prepended to every shell command before execution. Useful
	// for sourcing shell profiles so that user-defined functions and aliases are
	// available. Example: "source ~/.zshrc"
	ShellProfile string `toml:"shell_profile,omitempty"`
	// MaxAttachmentSizeMB is the per-file size limit, in MiB, for attachments
	// sent through `cc-connect send --file/--image/--audio/--video` and the
	// /send API. 0 (the default) means use core.DefaultMaxAttachmentSize
	// (50 MiB). Raise it to send larger files; the request body limit on the
	// API side scales with this value to account for base64 expansion.
	MaxAttachmentSizeMB int `toml:"max_attachment_size_mb,omitempty"`
}

// CronConfig controls cron job behavior.
type CronConfig struct {
	Silent      *bool  `toml:"silent"`       // suppress cron start notification; default false
	SessionMode string `toml:"session_mode"` // default session mode: "" or "reuse" (default) or "new_per_run"
}

// QueueConfig controls the per-session message queue.
type QueueConfig struct {
	MaxDepth *int `toml:"max_depth"` // max queued messages per session; default 5
}

// WebhookConfig controls the external HTTP webhook endpoint.
type WebhookConfig struct {
	Enabled *bool  `toml:"enabled"`         // default false
	Port    int    `toml:"port,omitempty"`  // listen port; default 9111
	Token   string `toml:"token,omitempty"` // shared secret for authentication; empty = no auth
	Path    string `toml:"path,omitempty"`  // URL path prefix; default "/hook"
	// GitHub: native GitHub webhooks on <path>/github, sorted into immediate / batch / ignore (#1541).
	GitHub GitHubEventsConfig `toml:"github"`
}

// GitHubEventsConfig is [webhook.github]: which repositories' events are taken and how they are
// sorted. See core/github_events.go for the behavior and the defaults.
type GitHubEventsConfig struct {
	Secret             string             `toml:"secret,omitempty"`               // webhook secret set on the GitHub side; required
	BotLogin           string             `toml:"bot_login,omitempty"`            // the bot's GitHub login: own events ignored, "@login" is a mention
	BatchIntervalMins  int                `toml:"batch_interval_mins,omitempty"`  // minutes a batched event waits at most
	BatchMax           int                `toml:"batch_max,omitempty"`            // batched events of one repository that are merged early
	ImmediatePerHour   int                `toml:"immediate_per_hour,omitempty"`   // immediate wakes per repository per hour
	ImmediateMergeSecs int                `toml:"immediate_merge_secs,omitempty"` // window in which immediate events of one issue/PR are one wake
	Repos              []GitHubRepoConfig `toml:"repos"`
}

// GitHubRepoConfig is one [[webhook.github.repos]].
type GitHubRepoConfig struct {
	Repo       string             `toml:"repo"`              // "owner/name"
	Project    string             `toml:"project,omitempty"` // role that is woken; optional with a single project
	SessionKey string             `toml:"session_key"`       // channel the role is woken in
	Rules      []GitHubRuleConfig `toml:"rules"`
}

// GitHubRuleConfig is one [[webhook.github.repos.rules]], matched top-down before the defaults.
type GitHubRuleConfig struct {
	Event      string `toml:"event,omitempty"`       // "issues", "issues.opened" or "*"
	Bot        *bool  `toml:"bot,omitempty"`         // the sender is (not) a bot
	Branch     string `toml:"branch,omitempty"`      // push branch, PR base branch or the branch a check ran on
	Label      string `toml:"label,omitempty"`       // the issue/PR carries this label
	Mention    *bool  `toml:"mention,omitempty"`     // the comment/review does (not) @ the bot
	Keyword    string `toml:"keyword,omitempty"`     // title or text contains this
	Tier       string `toml:"tier"`                  // immediate / batch / ignore
	Project    string `toml:"project,omitempty"`     // overrides the repository's project
	SessionKey string `toml:"session_key,omitempty"` // overrides the repository's session_key
}

// BridgeConfig controls the WebSocket bridge for external platform adapters.
type BridgeConfig struct {
	Enabled     *bool    `toml:"enabled"`                // default false
	Host        string   `toml:"host,omitempty"`         // listen address; empty = this machine only (127.0.0.1), "0.0.0.0" = all interfaces
	Port        int      `toml:"port,omitempty"`         // listen port; default 9810
	Token       string   `toml:"token,omitempty"`        // shared secret for authentication; required unless insecure=true
	Path        string   `toml:"path,omitempty"`         // URL path; default "/bridge/ws"
	CORSOrigins []string `toml:"cors_origins,omitempty"` // allowed CORS origins; empty = no CORS
	Insecure    *bool    `toml:"insecure,omitempty"`     // allow running without token (local dev only); default false
}

// HookConfig is a single event hook rule.
type HookConfig struct {
	Event   string `toml:"event"`             // event name or "*"
	Type    string `toml:"type"`              // "command" or "http"
	Command string `toml:"command,omitempty"` // shell command (type=command)
	URL     string `toml:"url,omitempty"`     // HTTP endpoint (type=http)
	Timeout int    `toml:"timeout,omitempty"` // seconds; 0 = default
	Async   *bool  `toml:"async,omitempty"`   // nil = true (async by default)
}

// ManagementConfig controls the HTTP Management API for external tools.
type ManagementConfig struct {
	Enabled     *bool    `toml:"enabled"`                // default false
	Port        int      `toml:"port,omitempty"`         // listen port; default 9820
	Host        string   `toml:"host,omitempty"`         // listen address; "" = this machine only (127.0.0.1), "0.0.0.0" = all interfaces, or one address (Tailscale IP)
	Token       string   `toml:"token,omitempty"`        // shared secret for authentication; required
	CORSOrigins []string `toml:"cors_origins,omitempty"` // allowed CORS origins; empty = no CORS
}

// PluginsConfig controls what the panel's 插件 page may install (#150 第 b 项).
//
// The panel can run `dsh plugin add`, which makes this machine load code someone else wrote. By
// default only an npm registry package name is accepted: the bytes are the ones the registry
// published. A git repository, a tarball over HTTP or a local path is a different risk, so it needs
// this switch and a second confirmation in the page.
type PluginsConfig struct {
	AllowNonRegistry *bool  `toml:"allow_non_registry"` // default false: registry package names only
	Registry         string `toml:"registry,omitempty"` // default https://registry.npmjs.org/
}

// GateConfig: the local gate bothouse runs (core/gate_proc.go).
type CleanupConfig struct {
	Enabled *bool    `toml:"enabled,omitempty"`
	Dirs    []string `toml:"dirs,omitempty"`
}

type ProactiveConfig struct {
	Enabled *bool `toml:"enabled,omitempty"` // default false
	// MinGap: while nobody has answered, at most one proactive message per chat every two hours
	// (the rhythm from 11-20 「他没回也没关系，过一阵再找他」). Default true; only matters while Enabled.
	MinGap *bool `toml:"min_gap,omitempty"`
	// Progress: the periodic workspace progress line in the task's chat (#2524). Default false
	// (user 12-07 「其他进展报告都暂停，纯浪费」「修好再开」); goes through the chat's level either way.
	Progress *bool `toml:"progress,omitempty"`
}

type GateConfig struct {
	Port int `toml:"port,omitempty"` // 127.0.0.1 port of this data dir's gate; default 9930 (contrib/gate/gate.py); the wizard picks another when 9930 belongs to another install
	// Vector: memory push also searches by vector and merges it with the keyword list (contrib/gate/vector_search.py);
	// needs the embedding service contrib/gate/embed_svc.py running. Default off (user 11-27「可配置项…默认关」).
	Vector    bool   `toml:"vector,omitempty"`
	VectorURL string `toml:"vector_url,omitempty"` // embedding service address; "" = DefaultGateVectorURL
	// Rerank: the memory push takes 30 candidates and orders them with a cross-encoder (bge-reranker-v2-m3) served by
	// the same embed_svc.py (/rerank) before picking what to push (#2423: LoCoMo 1540 questions, strict 50.1%→64.4%).
	// Needs a local model, so default off (user 12-06「如果需要额外模型…可选配置，默认关」); service down = keyword order.
	Rerank bool `toml:"rerank,omitempty"`
	// Sources: a pushed memory line that cites a conversation (sid8「…」 / MM-DD HH:MM #频道「…」) carries the few
	// messages around the quote (contrib/gate/sources.py; #2423 small batch strict 62.7%→78.1%). No model needed:
	// default on; false turns it off.
	Sources *bool `toml:"sources,omitempty"`
}

// ChannelIsolationConfig controls per-channel memory and context isolation (default off).
// Rules live in <data_dir>/channel_isolation.json (or CC_CHANNEL_ISOLATION).
type ChannelIsolationConfig struct {
	Enabled bool `toml:"enabled,omitempty"`
}

// AuxModelEndpoint configures an OpenAI-compatible endpoint for auxiliary tasks.
type AuxModelEndpoint struct {
	BaseURL   string `toml:"base_url,omitempty"`
	Model     string `toml:"model,omitempty"`
	APIKey    string `toml:"api_key,omitempty"`
	APIKeyEnv string `toml:"api_key_env,omitempty"`
}

// AuxModelsConfig configures optional auxiliary models used by background tasks
// (session digest, reply check, exit compare, wiki tools). All fields default to empty
// so unconfigured installs never dial a third-party or local proxy silently.
type AuxModelsConfig struct {
	BaseURL   string                      `toml:"base_url,omitempty"`
	Model     string                      `toml:"model,omitempty"`
	APIKey    string                      `toml:"api_key,omitempty"`
	APIKeyEnv string                      `toml:"api_key_env,omitempty"`
	Digest    AuxModelEndpoint            `toml:"digest"`
	Judge     AuxModelEndpoint            `toml:"judge"`
	Tasks     map[string]AuxModelEndpoint `toml:"tasks,omitempty"`
}

// Resolve returns (baseURL, model, apiKey) for a named auxiliary task, falling back
// from task-specific fields to the shared [aux_models] defaults.
func (a AuxModelsConfig) Resolve(task string) (baseURL, model, apiKey string) {
	var sub AuxModelEndpoint
	switch task {
	case "digest":
		sub = a.Digest
	case "judge":
		sub = a.Judge
	default:
		if a.Tasks != nil {
			sub = a.Tasks[task]
		}
	}
	baseURL = strings.TrimSpace(sub.BaseURL)
	if baseURL == "" {
		baseURL = strings.TrimSpace(a.BaseURL)
	}
	model = strings.TrimSpace(sub.Model)
	if model == "" {
		model = strings.TrimSpace(a.Model)
	}
	apiKey = resolveAuxKey(sub.APIKey, sub.APIKeyEnv)
	if apiKey == "" {
		apiKey = resolveAuxKey(a.APIKey, a.APIKeyEnv)
	}
	return baseURL, model, apiKey
}

func resolveAuxKey(raw, envName string) string {
	if v := strings.TrimSpace(raw); v != "" {
		return v
	}
	if name := strings.TrimSpace(envName); name != "" {
		return strings.TrimSpace(os.Getenv(name))
	}
	return ""
}

// TeamConfig configures bridge-wide team collaboration overrides.
type TeamConfig struct {
	ExitRulesFile string `toml:"exit_rules_file,omitempty"` // optional JSON file overriding embedded team-exit-rules.json
}

// SessionSealConfig configures bridge-wide session seal behavior.
type SessionSealConfig struct {
	PromptFile string `toml:"prompt_file,omitempty"` // optional prompt template file overriding built-in digest prompt
}

// WorkspaceRouteLaneConfig configures one named split execution lane for team workspaces.
type WorkspaceRouteLaneConfig struct {
	Name             string `toml:"name"`
	Provider         string `toml:"provider"`
	Model            string `toml:"model,omitempty"`
	MaxContextTokens int    `toml:"max_context_tokens,omitempty"`
	MaxConcurrency   int    `toml:"max_concurrency,omitempty"`
}

// WorkspaceRoutingConfig controls automatic task routing across named workspace lanes.
// Pointer/nil checks distinguish omitted fields (inherit global) from explicit empty lists or 0.
type WorkspaceRoutingConfig struct {
	Lanes              []WorkspaceRouteLaneConfig `toml:"lanes,omitempty"`
	DirectToolKeywords []string                   `toml:"direct_tool_keywords,omitempty"`
	SmallTaskTokens    *int                       `toml:"small_task_tokens,omitempty"`
	StartTokens        *int                       `toml:"start_tokens,omitempty"`
}

// ResolveWorkspaceRouting returns the effective workspace routing configuration for this project,
// merging explicit per-project [projects.workspace_routing] overrides over global [workspace_routing].
// When neither defines lanes (both nil), legacy workspace_provider / workspace_ds_provider fields
// synthesize basic unlimited lanes; an explicit project `lanes = []` disables routing.
func (p ProjectConfig) ResolveWorkspaceRouting(global WorkspaceRoutingConfig) core.WorkspaceRoutingConfig {
	lanes := global.Lanes
	if p.WorkspaceRouting.Lanes != nil {
		lanes = p.WorkspaceRouting.Lanes
	}
	keywords := global.DirectToolKeywords
	if p.WorkspaceRouting.DirectToolKeywords != nil {
		keywords = p.WorkspaceRouting.DirectToolKeywords
	}
	smallTask := 0
	if p.WorkspaceRouting.SmallTaskTokens != nil {
		smallTask = *p.WorkspaceRouting.SmallTaskTokens
	} else if global.SmallTaskTokens != nil {
		smallTask = *global.SmallTaskTokens
	}
	startTokens := 0
	if p.WorkspaceRouting.StartTokens != nil {
		startTokens = *p.WorkspaceRouting.StartTokens
	} else if global.StartTokens != nil {
		startTokens = *global.StartTokens
	}

	out := core.WorkspaceRoutingConfig{
		DirectToolKeywords: append([]string(nil), keywords...),
		SmallTaskTokens:    smallTask,
		StartTokens:        startTokens,
	}
	for _, l := range lanes {
		out.Lanes = append(out.Lanes, core.WorkspaceRouteLane{
			Name:             l.Name,
			Provider:         l.Provider,
			Model:            l.Model,
			MaxContextTokens: l.MaxContextTokens,
			MaxConcurrency:   l.MaxConcurrency,
		})
	}
	if lanes == nil {
		if prov := strings.TrimSpace(p.WorkspaceDSProvider); prov != "" {
			out.Lanes = append(out.Lanes, core.WorkspaceRouteLane{
				Provider: prov,
				Model:    p.WorkspaceDSModel,
			})
		}
		if prov := strings.TrimSpace(p.WorkspaceProvider); prov != "" {
			out.Lanes = append(out.Lanes, core.WorkspaceRouteLane{
				Provider: prov,
				Model:    p.WorkspaceModel,
			})
		}
	}
	return core.NormalizeWorkspaceRouting(out)
}

// ReplyCheckConfig: before a reply goes out, a model compares each factual sentence with what the agent actually read
// and ran in its session; unsupported sentences are sent back. Off by default; model is chosen from [reply_check],
// [aux_models.judge] / [aux_models], explicit project workspace_ds_provider, or BOTHOUSE_AUX_* env vars.
type ReplyCheckConfig struct {
	Enabled bool   `toml:"enabled,omitempty"`
	Model   string `toml:"model,omitempty"`    // judge model; "" = fall back to [aux_models] / env
	BaseURL string `toml:"base_url,omitempty"` // OpenAI-compatible endpoint (…/v1)
	APIKey  string `toml:"api_key,omitempty"`
}

// ExitCompareConfig: delivery exit side-by-side comparison. Off by default.
// Judge = codex | gemini | claudecode runs that local CLI in a clean session; "" or "api" uses the shared
// judge model resolution ([exit_compare] -> [aux_models.judge] -> [aux_models] -> workspace_ds_provider -> env).
type ExitCompareConfig struct {
	Enabled bool   `toml:"enabled,omitempty"`
	Judge   string `toml:"judge,omitempty"`    // codex | gemini | claudecode | api | ""
	Model   string `toml:"model,omitempty"`    // judge model; "" = fall back to [aux_models] / env
	BaseURL string `toml:"base_url,omitempty"` // OpenAI-compatible endpoint (…/v1)
	APIKey  string `toml:"api_key,omitempty"`
}

// DefaultGateVectorURL: where contrib/gate/embed_svc.py listens by default (EMBED_PORT).
const DefaultGateVectorURL = "http://127.0.0.1:9931"

// GateVectorURL: the embedding service the gate should ask, "" when the vector search is off.
func (g GateConfig) GateVectorURL() string {
	if !g.Vector {
		return ""
	}
	if g.VectorURL != "" {
		return g.VectorURL
	}
	return DefaultGateVectorURL
}

// GateRerankURL: the cross-encoder endpoint the gate should ask ([gate] rerank), "" when off. Same service as the
// vector search (embed_svc.py serves /rerank next to /search), so vector_url names it for both.
func (g GateConfig) GateRerankURL() string {
	if !g.Rerank {
		return ""
	}
	base := g.VectorURL
	if base == "" {
		base = DefaultGateVectorURL
	}
	return strings.TrimRight(base, "/") + "/rerank"
}

// GateSources: whether pushed memory lines carry their source conversation (default on).
func (g GateConfig) GateSources() bool { return g.Sources == nil || *g.Sources }

// Display mode constants.
const (
	DisplayModeFull    = "full"    // show thinking + tool messages as separate messages (default)
	DisplayModeCompact = "compact" // hide thinking/tool, each text segment is a separate card
	DisplayModeQuiet   = "quiet"   // hide thinking/tool, all text appends to one card
)

// DisplayConfig controls how intermediate messages (thinking, tool output) are shown.
type DisplayConfig struct {
	Mode                 *string `toml:"mode"`                   // "full" (default), "compact", or "quiet"
	CardMode             *string `toml:"card_mode"`              // "legacy" (default) or "rich" (Card 2.0 Feishu)
	ThinkingMessages     *bool   `toml:"thinking_messages"`      // whether thinking messages are shown; default false
	ThinkingMaxLen       *int    `toml:"thinking_max_len"`       // max chars for thinking messages; 0 = no truncation; default 300
	ToolMaxLen           *int    `toml:"tool_max_len"`           // max chars for tool use messages; 0 = no truncation; default 500
	ToolMessages         *bool   `toml:"tool_messages"`          // whether tool progress messages are shown; default true
	HistoryMaxLen        *int    `toml:"history_max_len"`        // max chars per /history entry; 0 = no truncation; default 1000
	ShowContextIndicator *bool   `toml:"show_context_indicator"` // whether [ctx: ~N%] suffix is shown; default true
	ReplyFooter          *bool   `toml:"reply_footer"`           // whether Codex-like footer is shown; default true
	HideAgentFooter      *bool   `toml:"hide_agent_footer"`      // strip agent-emitted model/token footer lines; default false
	// AvatarStyle: which built-in role avatar set the web panel and DSH plugin show.
	// "brand" (default, each vendor's own icon) or "chibi" (the built-in Q-style set);
	// user 2026-11-10 「默认是各家原本的图标，内置另一套娘化图标」.
	AvatarStyle string `toml:"avatar_style,omitempty"`
}

// StreamPreviewConfig controls real-time streaming preview in IM.
type StreamPreviewConfig struct {
	Enabled           *bool    `toml:"enabled"`                      // default true
	DisabledPlatforms []string `toml:"disabled_platforms,omitempty"` // platforms where preview is disabled (e.g. ["feishu"])
	IntervalMs        *int     `toml:"interval_ms"`                  // min ms between updates; default 1500
	MinDeltaChars     *int     `toml:"min_delta_chars"`              // min new chars before update; default 30
	MaxChars          *int     `toml:"max_chars"`                    // max preview length; default 2000
}

// InstantReplyConfig controls the immediate confirmation reply sent when a message
// is received, before the agent starts processing. This gives users quick feedback
// that their message was received (e.g. "🤔 Thinking...").
type InstantReplyConfig struct {
	Enabled *bool  `toml:"enabled"` // default false
	Content string `toml:"content"` // custom reply text; empty = use i18n default ("⏳ Processing...")
}

// RateLimitConfig controls per-session message rate limiting.
type RateLimitConfig struct {
	MaxMessages *int `toml:"max_messages"` // max messages per window; 0 = disabled; default 20
	WindowSecs  *int `toml:"window_secs"`  // window size in seconds; default 60
}

// OutgoingRateLimitConfig controls how fast messages are sent TO platforms.
// Prevents account bans on platforms with strict API rate limits (e.g. WeChat Work).
type OutgoingRateLimitConfig struct {
	MaxPerSecond *float64                               `toml:"max_per_second"` // messages per second; 0 = unlimited (default)
	Burst        *int                                   `toml:"burst"`          // max burst size; default = ceil(max_per_second)
	Platforms    map[string]OutgoingRateLimitPlatConfig `toml:"platforms"`      // per-platform overrides keyed by platform type name
}

// OutgoingRateLimitPlatConfig is a per-platform override for outgoing rate limiting.
type OutgoingRateLimitPlatConfig struct {
	MaxPerSecond *float64 `toml:"max_per_second"`
	Burst        *int     `toml:"burst"`
}

// UsersConfig controls per-user role assignments and policies within a project.
type UsersConfig struct {
	DefaultRole string                `toml:"default_role,omitempty"` // role for unmatched users; default "member"
	Roles       map[string]RoleConfig `toml:"roles,omitempty"`
}

// RoleConfig defines policies for a user role.
type RoleConfig struct {
	UserIDs          []string         `toml:"user_ids"`
	DisabledCommands []string         `toml:"disabled_commands,omitempty"`
	RateLimit        *RateLimitConfig `toml:"rate_limit,omitempty"` // nil = inherit global
}

// BotLoopProtectionConfig configures the channel-level sliding-window circuit breaker
// that halts rapid bot-to-bot trigger loops when no human participates.
type BotLoopProtectionConfig struct {
	Enabled    *bool `toml:"enabled,omitempty"`     // nil = enabled (default)
	MaxRounds  int   `toml:"max_rounds,omitempty"`  // max bot-triggered turns within window; 0 = default (10)
	WindowSecs int   `toml:"window_secs,omitempty"` // sliding window duration in seconds; 0 = default (120)
}

// RelayConfig controls bot-to-bot relay behavior.
type RelayConfig struct {
	TimeoutSecs       *int                    `toml:"timeout_secs"`                  // max seconds to wait for relay response; 0 = disabled; default 120
	Visibility        string                  `toml:"visibility,omitempty"`          // "full" (default), "summary", or "none" for group visibility echoes
	BotLoopProtection BotLoopProtectionConfig `toml:"bot_loop_protection,omitempty"` // channel-level bot-to-bot sliding-window circuit breaker
}

// SpeechConfig configures speech-to-text for voice messages.
type SpeechConfig struct {
	Enabled  bool   `toml:"enabled"`
	Provider string `toml:"provider"` // "openai" | "groq" | "qwen" | "gemini"
	Language string `toml:"language"` // e.g. "zh", "en"; empty = auto-detect
	OpenAI   struct {
		APIKey  string `toml:"api_key"`
		BaseURL string `toml:"base_url"`
		Model   string `toml:"model"`
	} `toml:"openai"`
	Groq struct {
		APIKey string `toml:"api_key"`
		Model  string `toml:"model"`
	} `toml:"groq"`
	Qwen struct {
		APIKey  string `toml:"api_key"`
		BaseURL string `toml:"base_url"`
		Model   string `toml:"model"`
	} `toml:"qwen"`
	Gemini struct {
		APIKey string `toml:"api_key"`
		Model  string `toml:"model"`
	} `toml:"gemini"`
}

// TTSConfig configures text-to-speech output (mirrors SpeechConfig style).
type TTSConfig struct {
	Enabled      bool                      `toml:"enabled"`
	Provider     string                    `toml:"provider"`      // "qwen" | "openai" | "minimax" | "mimo" | "espeak" | "pico" | "edge" | "local"
	Voice        string                    `toml:"voice"`         // default voice name (for edge: "zh-CN-XiaoxiaoNeural"; for pico: "zh-CN"; for espeak: "zh"; for mimo: "mimo_default" / "冰糖" / "Mia" …)
	VoiceID      string                    `toml:"voice_id"`      // alias for voice; useful for MiniMax voice IDs
	Speed        float64                   `toml:"speed"`         // optional speaking speed multiplier; 0 = provider default
	LanguageType string                    `toml:"language_type"` // optional provider-specific language hint
	TTSMode      string                    `toml:"tts_mode"`      // "voice_only" (default) | "always"
	MaxTextLen   int                       `toml:"max_text_len"`  // max rune count before skipping TTS; 0 = no limit
	Agents       map[string]TTSAgentConfig `toml:"agents"`        // per-project/agent voice overrides keyed by [[projects]].name
	OpenAI       struct {
		APIKey  string `toml:"api_key"`
		BaseURL string `toml:"base_url"`
		Model   string `toml:"model"`
	} `toml:"openai"`
	Qwen struct {
		APIKey  string `toml:"api_key"`
		BaseURL string `toml:"base_url"`
		Model   string `toml:"model"`
	} `toml:"qwen"`
	MiniMax struct {
		APIKey     string `toml:"api_key"`
		BaseURL    string `toml:"base_url"`
		Model      string `toml:"model"`
		ConfigFile string `toml:"config_file"` // optional JSON auth file; default data_dir/config/minimax.json when api_key is empty
	} `toml:"minimax"`
	Mimo struct {
		APIKey  string `toml:"api_key"`
		BaseURL string `toml:"base_url"`
		Model   string `toml:"model"`
	} `toml:"mimo"`
	// Local is a self-hosted voice-clone service (e.g. ~/ai-voice role_tts_server.py
	// running IndexTTS 2.0): POST {base_url}/audio/speech {"input","voice"} → mp3.
	// voice names a reference clip on the server, so set it per project under [tts.agents.<name>].
	Local struct {
		BaseURL        string `toml:"base_url"`        // default http://127.0.0.1:8790/v1
		TimeoutSeconds int    `toml:"timeout_seconds"` // default 180
	} `toml:"local"`
}

// TTSAgentConfig overrides global [tts] synthesis parameters for one project.
// Keys are project names, which map naturally to cc-connect's agent workspaces
// (for example assistant, reviewer).
type TTSAgentConfig struct {
	Provider     string  `toml:"provider,omitempty"`
	Voice        string  `toml:"voice,omitempty"`
	VoiceID      string  `toml:"voice_id,omitempty"`
	Speed        float64 `toml:"speed,omitempty"`
	LanguageType string  `toml:"language_type,omitempty"`
	MaxTextLen   *int    `toml:"max_text_len,omitempty"`
}

// ResolvedTTSConfig is the effective TTS config for a single project after
// applying [tts.agents.<project>] overrides.
type ResolvedTTSConfig struct {
	Enabled      bool
	Provider     string
	Voice        string
	Speed        float64
	LanguageType string
	TTSMode      string
	MaxTextLen   int
}

// ResolveTTSConfigForProject returns the effective TTS settings for projectName.
// Legacy [tts].voice remains supported; [tts].voice_id is treated as an alias
// and takes precedence when both are set.
func ResolveTTSConfigForProject(tts TTSConfig, projectName string) ResolvedTTSConfig {
	res := ResolvedTTSConfig{
		Enabled:      tts.Enabled,
		Provider:     strings.TrimSpace(tts.Provider),
		Voice:        firstNonEmpty(tts.VoiceID, tts.Voice),
		Speed:        tts.Speed,
		LanguageType: tts.LanguageType,
		TTSMode:      tts.TTSMode,
		MaxTextLen:   tts.MaxTextLen,
	}
	if tts.Agents == nil {
		return res
	}
	agent, ok := tts.Agents[projectName]
	if !ok {
		return res
	}
	if v := strings.TrimSpace(agent.Provider); v != "" {
		res.Provider = v
	}
	if v := firstNonEmpty(agent.VoiceID, agent.Voice); v != "" {
		res.Voice = v
	}
	if agent.Speed > 0 {
		res.Speed = agent.Speed
	}
	if v := strings.TrimSpace(agent.LanguageType); v != "" {
		res.LanguageType = v
	}
	if agent.MaxTextLen != nil {
		res.MaxTextLen = *agent.MaxTextLen
	}
	return res
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

// MiniMaxLocalConfig is the JSON shape used by Agent Studio / MiniMax skills.
type MiniMaxLocalConfig struct {
	APIKey  string `json:"api_key"`
	APIHost string `json:"api_host"`
	BaseURL string `json:"base_url"`
}

// LoadMiniMaxLocalConfig reads a MiniMax JSON config without exposing secrets.
// It returns an empty config when the file does not exist.
func LoadMiniMaxLocalConfig(dataDir, configFile string) (MiniMaxLocalConfig, error) {
	if strings.TrimSpace(configFile) == "" {
		configFile = filepath.Join(dataDir, "config", "minimax.json")
	}
	configFile = expandUserPath(configFile)
	data, err := os.ReadFile(configFile)
	if err != nil {
		if os.IsNotExist(err) {
			return MiniMaxLocalConfig{}, nil
		}
		return MiniMaxLocalConfig{}, fmt.Errorf("read minimax config: %w", err)
	}
	var cfg MiniMaxLocalConfig
	if err := json.Unmarshal(data, &cfg); err != nil {
		return MiniMaxLocalConfig{}, fmt.Errorf("parse minimax config: %w", err)
	}
	return cfg, nil
}

func expandUserPath(path string) string {
	// Only the current user's home shorthand is expanded; ~user paths are left
	// unchanged to avoid platform-specific user lookup behavior.
	if path == "~" {
		if home, err := os.UserHomeDir(); err == nil {
			return home
		}
	}
	if strings.HasPrefix(path, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, path[2:])
		}
	}
	return path
}

// ImageGenConfig configures opt-in image generation (生图) for #150 item c.
// Off by default: a picture costs the owner money, so nothing runs until
// enabled = true and an api_key is set. Mirrors the [tts] shape: one section,
// one provider, its credentials nested underneath.
type ImageGenConfig struct {
	Enabled  bool   `toml:"enabled"`  // default false
	Provider string `toml:"provider"` // "openai" (default) — OpenAI-compatible /images/generations
	OutDir   string `toml:"out_dir,omitempty"`
	OpenAI   struct {
		APIKey  string `toml:"api_key"`
		BaseURL string `toml:"base_url"`
		Model   string `toml:"model"`             // default gpt-image-1
		Size    string `toml:"size,omitempty"`    // e.g. "1024x1024"; empty = provider default
		Quality string `toml:"quality,omitempty"` // e.g. "low"; empty = provider default
	} `toml:"openai"`
}

// HeartbeatConfig controls periodic heartbeat for a project.
type HeartbeatConfig struct {
	Enabled      *bool  `toml:"enabled"`                  // default false
	IntervalMins *int   `toml:"interval_mins,omitempty"`  // minutes between heartbeats; default 30
	OnlyWhenIdle *bool  `toml:"only_when_idle,omitempty"` // only fire when the session is not busy; default true
	SessionKey   string `toml:"session_key,omitempty"`    // target session key (e.g. "telegram:123:123"); required
	Prompt       string `toml:"prompt,omitempty"`         // explicit prompt; if empty, reads HEARTBEAT.md from work_dir
	Silent       *bool  `toml:"silent,omitempty"`         // suppress heartbeat notification; default true
	TimeoutMins  *int   `toml:"timeout_mins,omitempty"`   // max execution time; default 30
}

// AutoCompressConfig controls automatic context compression for a project.
type AutoCompressConfig struct {
	Enabled    *bool `toml:"enabled,omitempty"`      // default false
	MaxTokens  *int  `toml:"max_tokens,omitempty"`   // estimated token threshold to trigger /compress
	MinGapMins *int  `toml:"min_gap_mins,omitempty"` // minimum minutes between auto-compress runs (default 30)
}

// ColdCacheIdleDefault preserves Codex conversations across idle periods. A
// configured idle threshold opts back in. The size limit is independent.
func (p *ProjectConfig) ColdCacheIdleDefault() bool {
	c := p.ColdCacheFresh
	return p.Agent.Type != "codex" || c.IdleMins != nil || c.MinTokens != nil
}

// ColdCacheFreshConfig controls replacement after idle and at the context size limit.
type ColdCacheFreshConfig struct {
	Enabled   *bool `toml:"enabled,omitempty"`    // false disables both limits, true opts in to idle replacement
	IdleMins  *int  `toml:"idle_mins,omitempty"`  // minutes since the last reply (default 60); checked only when the agent process starts, so keep it >= agent_session_idle_timeout_mins
	MinTokens *int  `toml:"min_tokens,omitempty"` // context size worth leaving (default 80000)
	// MaxContextTokens: once the last reply's context reaches this, the next message starts fresh whatever the idle time (default 300000)
	MaxContextTokens *int `toml:"max_context_tokens,omitempty"`
}

// ImageFreshConfig (maomao fork): once the images in a session's context add
// up to max_mb of base64, start a fresh agent session on the next message and
// hand over the old transcript's text (no images). Off unless enabled.
type ImageFreshConfig struct {
	Enabled *bool    `toml:"enabled,omitempty"` // default false
	MaxMB   *float64 `toml:"max_mb,omitempty"`  // base64 MB of images in the context (default 3)
}

// ObserveConfig controls forwarding of native terminal Claude Code sessions to a messaging platform.
type ObserveConfig struct {
	Enabled bool   `toml:"enabled"`
	Channel string `toml:"channel"`
}

// ReferenceConfig controls local file reference normalization and rendering.
type ReferenceConfig struct {
	NormalizeAgents []string `toml:"normalize_agents,omitempty"`
	RenderPlatforms []string `toml:"render_platforms,omitempty"`
	DisplayPath     string   `toml:"display_path,omitempty"`
	MarkerStyle     string   `toml:"marker_style,omitempty"`
	EnclosureStyle  string   `toml:"enclosure_style,omitempty"`
}

// ProjectConfig binds one agent (with a specific work_dir) to one or more platforms.
type ProjectConfig struct {
	LivestreamDetached bool `toml:"livestream_detached,omitempty"`
	// PublicProgress is enabled when omitted so a main bot's first delegation
	// can create its task card automatically. Set it to false to opt out.
	PublicProgress *bool `toml:"public_progress,omitempty"`
	// PublicProgressThreadArchiveMins is how many minutes after a task card
	// reaches completed/failed/cancelled its Discord thread is archived. nil
	// uses 1440; 0 disables automatic archiving. The thread itself is created
	// with Discord's maximum auto-archive duration (10080 minutes), so Discord
	// does not hide it before this scan runs.
	PublicProgressThreadArchiveMins *int `toml:"public_progress_thread_archive_mins,omitempty"`
	// PublicProgressResultReadyArchiveMins is how many minutes after a task
	// card reaches result_ready its Discord thread is archived, without
	// changing the card state. nil uses 4320 (3 days), the wait C酱 suggested
	// in the PR #498 review: result_ready cards rarely get accepted and would
	// otherwise keep their threads active forever. 0 disables this archive.
	// Keep it below the thread's 10080-minute Discord auto-archive so the
	// bridge scan, not Discord, decides when the thread is hidden.
	PublicProgressResultReadyArchiveMins *int   `toml:"public_progress_result_ready_archive_mins,omitempty"`
	Name                                 string `toml:"name"`
	Mode                                 string `toml:"mode,omitempty"`     // "" or "multi-workspace"
	BaseDir                              string `toml:"base_dir,omitempty"` // parent dir for workspaces
	SkipGit                              *bool  `toml:"skip_git,omitempty"`
	// WorkspaceInitAllowLocalPaths allows /workspace init and the conversational
	// init flow to bind existing local directories. Default false keeps init
	// limited to git URLs; use /workspace bind or /workspace route for explicit
	// local bindings.
	WorkspaceInitAllowLocalPaths *bool                `toml:"workspace_init_allow_local_paths,omitempty"`
	Agent                        AgentConfig          `toml:"agent"`
	Platforms                    []PlatformConfig     `toml:"platforms"`
	Heartbeat                    HeartbeatConfig      `toml:"heartbeat"`
	AutoCompress                 AutoCompressConfig   `toml:"auto_compress"`
	ColdCacheFresh               ColdCacheFreshConfig `toml:"cold_cache_fresh"`
	ImageFresh                   ImageFreshConfig     `toml:"image_fresh"`
	// SessionModels (maomao fork) maps a cc-connect session key (e.g.
	// "discord:<channel id>") to the model that session runs on; sessions not
	// listed use the agent's model. Only agents implementing
	// core.SessionModelInjector (codex) honor it.
	SessionModels map[string]string `toml:"session_models,omitempty"`
	// SessionInstructions (maomao fork) maps a session key to a file whose
	// text replaces the agent's built-in base instructions for that session
	// (codex: model_instructions_file / thread baseInstructions). Sessions not
	// listed keep the built-in prompt. Only core.SessionInstructionsInjector
	// agents (codex) honor it.
	SessionInstructions map[string]string `toml:"session_instructions,omitempty"`
	// WorkspaceRouting: optional per-project override for named workspace execution lanes.
	WorkspaceRouting WorkspaceRoutingConfig `toml:"workspace_routing,omitempty"`
	// Legacy single/dual workspace provider fields (prefer [[workspace_routing.lanes]]).
	WorkspaceProvider   string `toml:"workspace_provider,omitempty"`
	WorkspaceModel      string `toml:"workspace_model,omitempty"`
	WorkspaceDSProvider string `toml:"workspace_ds_provider,omitempty"`
	WorkspaceDSModel    string `toml:"workspace_ds_model,omitempty"`
	// ResetOnIdleMins automatically rotates to a new cc-connect session after
	// the current session has been inactive for the specified number of minutes.
	// 0 or nil disables the behavior.
	ResetOnIdleMins *int `toml:"reset_on_idle_mins,omitempty"`
	// AgentSessionIdleTimeoutMins 在指定分钟数后关闭空闲的 live agent 进程，
	// 同时保留已保存的 session ID，便于下一条消息继续恢复。0 或 nil 表示禁用。
	AgentSessionIdleTimeoutMins *int `toml:"agent_session_idle_timeout_mins,omitempty"`
	// Secretary: with at least three independent items in progress in one channel,
	// nil answers direct status questions from the board and queues new assignments
	// without extra model calls. True also allows casual chat via the configured
	// gate model. False disables the secretary entirely.
	Secretary *bool `toml:"secretary,omitempty"`
	// GateURL (maomao fork): fast-brain gate consulted for every user message.
	// It answers reply / insert / silent; empty disables the gate.
	GateURL string `toml:"gate_url,omitempty"`
	// GateTimeoutMs bounds the gate call; on timeout or error the message is replied to.
	GateTimeoutMs int `toml:"gate_timeout_ms,omitempty"`
	// GateBurstWindowMs controls idle text coalescing; <= 0 keeps 1500ms.
	// Attachment bursts retain the default delays.
	GateBurstWindowMs int `toml:"gate_burst_window_ms,omitempty"`
	// GateSenderSilence holds one person's ordinary idle messages until that person stops typing
	// for GateSenderSilenceMs (default 1500ms), at most GateSenderSilenceMaxMs from the first one
	// (default 6000ms), so three lines in a row become one turn. Only plain typed messages from
	// one person, not @-ing this bot or a teammate and not a DM, are held. nil = on for a QQ
	// project, off elsewhere (user 2026-11-09 asked for it in QQ).
	// Defaults follow 石英 (cneicy/astrbot_plugin_shrink, AGPL, idea only) and user 2026-11-09
	// 「同一个人连发几条合并成一次回」.
	GateSenderSilence    *bool `toml:"gate_sender_silence,omitempty"`
	GateSenderSilenceMs  int   `toml:"gate_sender_silence_ms,omitempty"`
	GateSenderSilenceMax int   `toml:"gate_sender_silence_max_ms,omitempty"`
	// GateFallback is the action used when the gate errors or times out (default "reply";
	// sub agents that only speak when @-ed should use "context").
	GateFallback string `toml:"gate_fallback,omitempty"`
	// GateLocal: without gate_url, built-in rules handle a message that calls a busy bot (stop
	// word → cancel the running turn; anything else → insert into it). nil = on.
	// Source: user 2026-10-23 「默认打开」.
	GateLocal *bool `toml:"gate_local,omitempty"`
	// ChatModel / TaskModel (maomao fork): when both are set, the gate's "chat"/"task" tag picks
	// the model for each idle turn. ChatEffort / TaskEffort optionally set reasoning effort for
	// agents that support it. ModelTierStickyMins keeps a session on the task model after a task
	// (default 10).
	ChatModel           string `toml:"chat_model,omitempty"`
	TaskModel           string `toml:"task_model,omitempty"`
	ChatEffort          string `toml:"chat_effort,omitempty"`
	TaskEffort          string `toml:"task_effort,omitempty"`
	ModelTierStickyMins int    `toml:"model_tier_sticky_mins,omitempty"`
	// WorkModel / HardModel: the models a workspace runs this role's dispatched tasks on. `th give`
	// must then say whether the task is ordinary (WorkModel; empty falls back to TaskModel, then
	// the role's own model) or hard (HardModel); a rejected or stalled task is re-dispatched on
	// HardModel. The role's own model (chat_model, else the agent's model) stays for chatting,
	// dispatching and accepting. Without HardModel dispatch is unchanged.
	WorkModel string `toml:"work_model,omitempty"`
	HardModel string `toml:"hard_model,omitempty"`
	// FallbackModels (#134): models this bot switches between when a turn keeps failing with a
	// temporary error (429, at capacity, 5xx, cut-off stream …) capacityAttempts times in a row.
	// The next entry after the current model is tried (the list wraps, so two entries back each
	// other up); the conversation is kept and the channel is told. Empty (default) = never switch.
	// Source: 用户 2026-11-04 17:07「可以」（同角色连续429自动切备用中转/模型）; only ids the agent
	// already lists are used, no new credentials.
	FallbackModels []string `toml:"fallback_models,omitempty"`
	// TeamStatusDir (maomao fork): write this project's busy/idle sessions to <dir>/<project>.json
	// so teammates can see them. Empty disables the status board.
	TeamStatusDir string `toml:"team_status_dir,omitempty"`
	// TeamName is this project's display name in the team status (default: project name).
	TeamName       string `toml:"team_name,omitempty"`
	NameCustomized *bool  `toml:"name_customized,omitempty"`
	// TeamStatusInject prepends the other projects' status to each turn (for the main bot).
	TeamStatusInject bool `toml:"team_status_inject,omitempty"`
	// ChannelBoard (maomao fork): this project's Discord bot posts, pins and edits one
	// "频道任务看板" per channel, covering every bot of the process (core/channel_board.go).
	// Default off.
	ChannelBoard bool `toml:"channel_board,omitempty"`
	// MemoryIndex (maomao fork): the bot's own wiki MEMORY.md, put before the first turn of every fresh agent
	// context (Claude Code loads its auto-memory itself; Codex/Antigravity bots need this). Empty disables it.
	MemoryIndex string `toml:"memory_index,omitempty"`
	// TeamExperienceDir: folder in the team wiki where personal agents' 【经验】 lines are filed, one page
	// each, and searched when the lead hands them work (core/team_experience.go). Empty disables it.
	TeamExperienceDir string `toml:"team_experience_dir,omitempty"`
	// PersonalAgents: bot user IDs of teammates' own agents (own computer, own quota) in the team server.
	PersonalAgents []string `toml:"personal_agents,omitempty"`
	// LifePage: a file saying how the role is now (pocket, home, promises, work at hand), put before every turn
	// sent to the agent, cron included; the agent edits it in place. Created from a template when missing.
	// Empty disables it.
	LifePage string `toml:"life_page,omitempty"`
	// TeamBoard (lead only) keeps one live, pinned "who is doing what" message per channel, edited
	// in place. Unset means on, so a lead gets the board without config and an upgrade turns it on
	// without editing config.toml; team_board = false opts out (TeamBoardEnabled). Ignored on
	// non-lead projects.
	TeamBoard *bool `toml:"team_board,omitempty"`
	// TaskForum mirrors team tasks in the server forum. Unset preserves the enabled default.
	TaskForum *bool `toml:"task_forum,omitempty"`
	// MentionAssigner (lead only): the report post and the question passed to the owner open with
	// an @ of whoever set the task — a task set by a bot or a timer @ the owner
	// (core/team_task_assigner.go, #988). Default off (user 11-23 「做个开关默认关闭 有的人可能
	// 不喜欢被打扰」); the assigner is still recorded on the board row either way.
	MentionAssigner *bool `toml:"mention_assigner,omitempty"`
	// KeepRunning (lead only): when a chat's task-board work runs out, the bridge wakes the chat's
	// lead once to dispatch the next task or wrap up (core/team_lead_autowake.go). Unset = on;
	// keep_running = false turns it off for every chat, board keep-running on|off overrides per chat.
	KeepRunning *bool `toml:"keep_running,omitempty"`
	// MentionHumanGate: gate human @ notifications so ordinary bot replies keep <@human> as text
	// without pinging; only release posts (th ok, controlled by mention_assigner) and decision
	// asks (th ask / bothouse send --ask-user) ping, with short-window dedup
	// (core/mention_gate.go, #2091). Default off (user 11-23 「依旧是开关默认关的形式 就是关了
	// 用户也能通过添加规则让角色做完了或者啥时侯at它 就是不要影响或者导致冲突」).
	MentionHumanGate *bool `toml:"mention_human_gate,omitempty"`
	// Source: #797. Nonpositive values follow the existing one-hour stuck threshold.
	TeamReviewAfterSeconds int `toml:"team_review_after_seconds,omitempty"`
	// TeamWorkspaces (lead only, on supported platforms) enables `bothouse workspace new` to create
	// or adopt 「工作区1」 and add 「工作区n+1」 (core/team_workspace.go). Existing channels were
	// previously backfilled at startup. Workspaces are now created on request, per the user follow-up
	// 「先不用，干活了再建」. Default on for the lead (user 2026-10-24 00:50
	// 「默认给我们频道建立工作区1」). Set team_workspaces = false to opt out. Ignored on non-lead projects.
	TeamWorkspaces *bool `toml:"team_workspaces,omitempty"`
	// MemberWorkspaces (#1355): every real person who joins gets a personal directory and may authorize
	// GitHub with their own device code; gh / git run through `bothouse member` with the credentials of
	// whoever started the turn (core/member_workspace.go). Off unless the owner agreed to it (wizard
	// team page or `bothouse member enable`).
	MemberWorkspaces *bool `toml:"member_workspaces,omitempty"`
	// DispatchMode (team mode C): how this project's bot hands out work — "solo" (only its own
	// subtasks), "team" (only other members), "mixed" (whoever fits; default). User 2026-10-24
	// 01:25 「单模型多进程，完全团队模式，混合模式……默认混合模型」; same names as DSH's channel setting.
	DispatchMode string `toml:"dispatch_mode,omitempty"`
	// RunAsUser, when set, causes the agent command for this project to be
	// spawned under a different Unix user via `sudo -n -iu <user> --`. This
	// provides OS-level file-system isolation from the supervisor user who
	// runs cc-connect itself. Requires passwordless sudo to the target user
	// and is POSIX-only. See docs/usage.md "Running agents as a different
	// Unix user" for setup and migration.
	RunAsUser string `toml:"run_as_user,omitempty"`
	// RunAsEnv optionally extends the minimal environment variable allowlist
	// that crosses the sudo boundary when RunAsUser is set. The default
	// allowlist (LANG, LC_*, TERM) is always included; PATH is NOT preserved
	// by default — the target user's login PATH is used. Dangerous variables
	// (LD_PRELOAD, PATH, HOME, etc.) are rejected at config validation.
	// Use this only for variables the target user cannot set in their profile.
	RunAsEnv []string `toml:"run_as_env,omitempty"`
	// ShowContextIndicator: nil/true = render the reply footer's first line
	// (model · effort · token usage · context %); false = hide that line.
	// Subordinate to ReplyFooter — the master footer toggle.
	ShowContextIndicator *bool `toml:"show_context_indicator,omitempty"`
	// ShowWorkdirIndicator: nil/true = render the reply footer's second line
	// (workspace directory); false = hide that line. Subordinate to ReplyFooter.
	ShowWorkdirIndicator *bool `toml:"show_workdir_indicator,omitempty"`
	// ShowQuotaIndicator: nil/true = append the account quota to the status
	// line; false = never query or show it. Subordinate to ShowContextIndicator.
	ShowQuotaIndicator *bool `toml:"show_quota_indicator,omitempty"`
	// ShowQuotaStatus: nil/true = without a measured quota, show its status
	// (unavailable / no data / querying / query failed); false = show nothing.
	ShowQuotaStatus *bool `toml:"show_quota_status,omitempty"`
	// InjectSubagentPolicy: true = prefix every agent turn with the bridge
	// delegation policy (start subagents only on explicit human consent);
	// nil/false = send the request as is, so roles may open subagents.
	InjectSubagentPolicy *bool `toml:"inject_subagent_policy,omitempty"`
	// InjectAgentIdentity: nil/true = prepend the bridge identity block each
	// turn; false = the persona owns identity (saves prompt tokens).
	InjectAgentIdentity *bool `toml:"inject_agent_identity,omitempty"`
	// QueuedNotice: nil/true sends a queue receipt; false queues silently.
	QueuedNotice *bool `toml:"queued_notice,omitempty"`
	// InjectTeamRules: nil/true = prepend the team-mode rules each turn;
	// false = skip them (a chat persona outside the team channels).
	InjectTeamRules *bool `toml:"inject_team_rules,omitempty"`
	// ReplyFooter: nil/true = render the reply footer; false = disable it
	// entirely (the per-line indicator flags above become no-ops).
	ReplyFooter      *bool        `toml:"reply_footer,omitempty"`
	InjectSender     *bool        `toml:"inject_sender,omitempty"`     // prepend sender identity (platform + user ID) to each message sent to the agent
	DisabledCommands []string     `toml:"disabled_commands,omitempty"` // commands to disable for this project (e.g. ["restart", "upgrade"])
	AdminFrom        string       `toml:"admin_from,omitempty"`        // comma-separated user IDs allowed to run privileged commands; "*" = all allowed users
	Users            *UsersConfig `toml:"users,omitempty"`             // per-user role config; nil = legacy behavior
	// WorkspaceIdleTimeoutMinsLegacy is the deprecated per-project form of
	// the workspace idle reaper timeout. New configs should set the top-level
	// Config.WorkspaceIdleTimeoutMins instead. When the top-level field is
	// unset, this legacy value is still honored (with a deprecation warning)
	// to keep existing configs working. Will be removed in a future release.
	WorkspaceIdleTimeoutMinsLegacy *int `toml:"workspace_idle_timeout_mins,omitempty"`
	// Quiet is legacy per-project override; see Config.Quiet. When true and global [display]
	// omits thinking_messages / tool_messages, those default to off for this project.
	Quiet *bool `toml:"quiet,omitempty"`
	// Display, when non-nil, overrides individual fields of the global [display]
	// block for this project. Each sub-field is independently optional; unset
	// fields fall back to the global [display] value, then to the built-in
	// defaults. Example: enable verbose display globally but force quiet on a
	// specific noisy project, or vice versa.
	//
	//   [display]
	//   thinking_messages = true
	//   tool_messages = true
	//
	//   [[projects]]
	//   name = "noisy-project"
	//   [projects.display]
	//   thinking_messages = false
	//   tool_messages = false
	Display    *DisplayConfig  `toml:"display,omitempty"`
	Observe    *ObserveConfig  `toml:"observe,omitempty"`
	References ReferenceConfig `toml:"references,omitempty"`
	// FilterExternalSessions: when true, /list only shows sessions created by
	// cc-connect, hiding sessions created by direct CLI usage in the same work_dir.
	// Default is false (show all sessions).
	FilterExternalSessions *bool `toml:"filter_external_sessions,omitempty"`
	// Shell overrides the global shell for this project. See Config.Shell.
	Shell string `toml:"shell,omitempty"`
	// ShellProfile overrides the global shell_profile for this project.
	ShellProfile string `toml:"shell_profile,omitempty"`
}

// PublicProgressEnabled reports whether public task cards are available for
// this project. Unset keeps the team default on; false is an explicit opt-out.
func (p ProjectConfig) PublicProgressEnabled() bool {
	return p.PublicProgress == nil || *p.PublicProgress
}

// GateLocalEnabled reports whether the built-in busy rules are on (gate_local; unset = on, user
// 2026-10-23 「默认打开」). They only act while gate_url is empty.
// TeamWorkspacesEnabled reports team mode D (default on; only acts on the primary role).
func (p ProjectConfig) TaskForumEnabled() bool { return p.TaskForum == nil || *p.TaskForum }

// KeepRunningEnabled: default on — it only fires once per chat when its work runs out.
func (p ProjectConfig) KeepRunningEnabled() bool { return p.KeepRunning == nil || *p.KeepRunning }

// MentionAssignerEnabled: default off (user 11-23 「做个开关默认关闭」); mention_assigner = true
// restores the #988 mentions.
func (p ProjectConfig) MentionAssignerEnabled() bool {
	return p.MentionAssigner != nil && *p.MentionAssigner
}

// MentionHumanGateEnabled: default off (user 11-23 「依旧是开关默认关的形式 就是关了用户也能通过
// 添加规则让角色做完了或者啥时侯at它」); mention_human_gate = true enables #2091 human mention gating.
func (p ProjectConfig) MentionHumanGateEnabled() bool {
	return p.MentionHumanGate != nil && *p.MentionHumanGate
}

func (p ProjectConfig) TeamBoardEnabled() bool {
	return p.TeamBoard == nil || *p.TeamBoard
}

// InjectSenderEnabled: an explicit inject_sender wins; unset means on for a multi-person
// channel (a platform with allow_from = "*" or share_session_in_channel = true), so the
// agent always knows who said the newest line. One-person setups stay off.
func (p ProjectConfig) InjectSenderEnabled() bool {
	if p.InjectSender != nil {
		return *p.InjectSender
	}
	for _, pl := range p.Platforms {
		if pl.Disabled {
			continue
		}
		if s, ok := pl.Options["allow_from"].(string); ok && strings.TrimSpace(s) == "*" {
			return true
		}
		switch v := pl.Options["share_session_in_channel"].(type) {
		case bool:
			if v {
				return true
			}
		case string:
			if strings.EqualFold(strings.TrimSpace(v), "true") {
				return true
			}
		}
	}
	return false
}

// MemberWorkspacesEnabled reports member_workspaces (default off).
func (p ProjectConfig) MemberWorkspacesEnabled() bool {
	return p.MemberWorkspaces != nil && *p.MemberWorkspaces
}

func (p ProjectConfig) TeamWorkspacesEnabled() bool {
	return p.TeamWorkspaces == nil || *p.TeamWorkspaces
}

func (p ProjectConfig) GateLocalEnabled() bool {
	return p.GateLocal == nil || *p.GateLocal
}

// GateSenderSilenceEnabled reports whether one person's consecutive idle messages are merged
// into one turn after they fall quiet (gate_sender_silence). Unset = on for a QQ project (user
// 2026-11-09 asked for it there: people type several short lines in a row) and off elsewhere (the
// wait adds latency to every plain message and no other channel asked for it).
func (p ProjectConfig) GateSenderSilenceEnabled() bool {
	if p.GateSenderSilence != nil {
		return *p.GateSenderSilence
	}
	for _, pc := range p.ActivePlatforms() {
		if pc.Type == "qq" {
			return true
		}
	}
	return false
}

type AgentConfig struct {
	Type         string           `toml:"type"`
	Options      map[string]any   `toml:"options"`
	ProviderRefs []string         `toml:"provider_refs,omitempty"` // references to global [[providers]] by name
	Providers    []ProviderConfig `toml:"providers"`
}

// ProviderModelConfig defines a selectable model entry for a provider,
// with an optional short alias used by the /model command.
type ProviderModelConfig struct {
	Model string `toml:"model"`
	Alias string `toml:"alias,omitempty"`
}

type ProviderConfig struct {
	Name            string                           `toml:"name"`
	APIKey          string                           `toml:"api_key"`
	BaseURL         string                           `toml:"base_url,omitempty"`
	Model           string                           `toml:"model,omitempty"`
	Models          []ProviderModelConfig            `toml:"models,omitempty"`
	Thinking        string                           `toml:"thinking,omitempty"`
	Env             map[string]string                `toml:"env,omitempty"`
	AgentTypes      []string                         `toml:"agent_types,omitempty"`       // optional: restrict to specific agent types (e.g. ["claudecode", "codex"])
	Endpoints       map[string]string                `toml:"endpoints,omitempty"`         // per-agent-type base URL overrides (e.g. codex = "https://x/v1")
	AgentModels     map[string]string                `toml:"agent_models,omitempty"`      // per-agent-type default model (e.g. codex = "openai/gpt-5.3-codex")
	AgentModelLists map[string][]ProviderModelConfig `toml:"agent_model_lists,omitempty"` // per-agent-type model lists (overrides Models when matched)
	Codex           *CodexProviderConfig             `toml:"codex,omitempty"`             // Codex-specific provider settings
	APIFormat       string                           `toml:"api_format,omitempty"`        // "openai_chat" = upstream only speaks /chat/completions; converted locally for claude/codex/gemini
}

// CodexProviderConfig holds Codex CLI-specific provider fields
// that map to [model_providers.<name>] in Codex's own config.toml.
type CodexProviderConfig struct {
	EnvKey      string            `toml:"env_key,omitempty" json:"env_key,omitempty"`
	WireAPI     string            `toml:"wire_api,omitempty" json:"wire_api,omitempty"`
	HTTPHeaders map[string]string `toml:"http_headers,omitempty" json:"http_headers,omitempty"`
}

type PlatformConfig struct {
	Type    string         `toml:"type"`
	Options map[string]any `toml:"options"`
	// Disabled keeps the section (credentials, options) but the bridge neither creates nor
	// connects it (`bothouse module disable <platform>`, #812).
	Disabled bool `toml:"disabled,omitempty"`
}

// ActivePlatforms lists the enabled inputs owned by the project engine.
// Legacy livestream inputs start separately, even when the agent is unavailable.
func (p ProjectConfig) ActivePlatforms() []PlatformConfig {
	var out []PlatformConfig
	for _, pc := range p.Platforms {
		if !pc.Disabled && !IsLivestream(pc.Type) {
			out = append(out, pc)
		}
	}
	return out
}

// AliasConfig maps a trigger string to a command (e.g. "帮助" → "/help").
type AliasConfig struct {
	Name    string `toml:"name"`    // trigger text (e.g. "帮助")
	Command string `toml:"command"` // target command (e.g. "/help")
}

// CommandConfig defines a user-customizable slash command that expands a prompt template or executes a shell command.
type CommandConfig struct {
	Name        string `toml:"name"`
	Description string `toml:"description"`
	Prompt      string `toml:"prompt"`   // prompt template (mutually exclusive with Exec)
	Exec        string `toml:"exec"`     // shell command to execute (mutually exclusive with Prompt)
	WorkDir     string `toml:"work_dir"` // optional: working directory for exec command
}

type LogConfig struct {
	Level string `toml:"level"`
}

// load parses, env-resolves, and wires providers in the config file but does
// NOT validate — callers must call validate() or validatePermissive() themselves.
func load(path string) (*Config, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("read config file: %w", err)
	}
	cfg := &Config{Log: LogConfig{Level: "info"}}
	if err := toml.Unmarshal(data, cfg); err != nil {
		return nil, fmt.Errorf("parse config: %w", err)
	}
	resolveEnvInConfig(cfg)
	if cfg.DataDir == "" {
		if home, err := os.UserHomeDir(); err == nil {
			cfg.DataDir = ccconnect.DataDir(home)
		} else {
			cfg.DataDir = ".bothouse"
		}
	}
	resolveSecretsInConfig(cfg)
	cfg.AttachmentSend = strings.ToLower(strings.TrimSpace(cfg.AttachmentSend))
	if cfg.AttachmentSend == "" {
		cfg.AttachmentSend = "on"
	}
	cfg.ResolveProviderRefs()
	cfg.ImageGen.OutDir = expandUserPath(cfg.ImageGen.OutDir)
	return cfg, nil
}

// LoadPermissive loads the config file and performs all validation except the
// "at least one platform per project" check. Use this for commands (like
// `cc-connect web`) that should work even before platforms are configured.
func LoadPermissive(path string) (*Config, error) {
	cfg, err := load(path)
	if err != nil {
		return nil, err
	}
	if err := cfg.validatePermissive(); err != nil {
		return nil, err
	}
	return cfg, nil
}

func Load(path string) (*Config, error) {
	cfg, err := load(path)
	if err != nil {
		return nil, err
	}
	if err := cfg.validate(); err != nil {
		return nil, err
	}
	warnMisplacedAdminFrom(cfg)
	return cfg, nil
}

// MisplacedAdminFrom lists, as "project/platform", every admin_from written under a
// platform's options. Only the [[projects]]-level admin_from is read, so one written
// there is ignored and the owner silently gets no DM (send --dm) and no admin commands.
func MisplacedAdminFrom(cfg *Config) []string {
	var out []string
	for _, p := range cfg.Projects {
		for _, pl := range p.Platforms {
			if _, ok := pl.Options["admin_from"]; ok {
				out = append(out, p.Name+"/"+pl.Type)
			}
		}
	}
	return out
}

// misplacedAdminFromWarned: Load runs several times at startup; warn once per place.
var misplacedAdminFromWarned sync.Map

func warnMisplacedAdminFrom(cfg *Config) {
	for _, at := range MisplacedAdminFrom(cfg) {
		if _, dup := misplacedAdminFromWarned.LoadOrStore(at, true); dup {
			continue
		}
		slog.Warn("config: admin_from under [projects.platforms.options] is ignored — move it up to the "+
			"[[projects]] block (next to name), then restart",
			"at", at)
	}
}

var envPlaceholderPattern = regexp.MustCompile(`\$\{([A-Za-z_][A-Za-z0-9_]*)\}`)

func resolveEnvInConfig(cfg *Config) {
	resolveStrings(reflect.ValueOf(cfg), resolveEnvPlaceholders)
}

// resolveSecretsInConfig swaps each ${secret:NAME} for the value the user typed into a
// "bothouse secret ask" popup (core/secret_store.go). It runs after the env pass, once data_dir is
// known, and logs only the names it cannot find.
func resolveSecretsInConfig(cfg *Config) {
	path := core.SecretStorePath(cfg.DataDir)
	var store map[string]core.SecretEntry
	resolveStrings(reflect.ValueOf(cfg), func(s string) string {
		if !strings.Contains(s, "${secret:") {
			return s
		}
		if store == nil {
			var err error
			if store, err = core.LoadSecretStore(path); err != nil {
				slog.Warn("config: secret store unreadable; ${secret:...} references stay empty", "path", path, "error", err)
				store = map[string]core.SecretEntry{}
			}
		}
		out, missing := core.ResolveSecretRefs(s, store)
		for _, name := range missing {
			slog.Warn("config: ${secret:...} names a secret that is not stored; ask the user with bothouse secret ask", "name", name)
		}
		return out
	})
}

// resolveStrings applies fn to every string reachable from v.
func resolveStrings(v reflect.Value, fn func(string) string) {
	if !v.IsValid() {
		return
	}

	switch v.Kind() {
	case reflect.Pointer:
		if !v.IsNil() {
			resolveStrings(v.Elem(), fn)
		}
	case reflect.Struct:
		for i := 0; i < v.NumField(); i++ {
			resolveStrings(v.Field(i), fn)
		}
	case reflect.String:
		if v.CanSet() {
			v.SetString(fn(v.String()))
		}
	case reflect.Slice, reflect.Array:
		for i := 0; i < v.Len(); i++ {
			elem := v.Index(i)
			if elem.CanSet() {
				elem.Set(resolveClone(elem, fn))
				continue
			}
			resolveStrings(elem, fn)
		}
	case reflect.Map:
		if v.IsNil() {
			return
		}
		iter := v.MapRange()
		for iter.Next() {
			v.SetMapIndex(iter.Key(), resolveClone(iter.Value(), fn))
		}
	case reflect.Interface:
		if v.IsNil() || !v.CanSet() {
			return
		}
		v.Set(resolveClone(v.Elem(), fn))
	}
}

func resolveClone(v reflect.Value, fn func(string) string) reflect.Value {
	if !v.IsValid() {
		return v
	}

	switch v.Kind() {
	case reflect.String:
		out := reflect.New(v.Type()).Elem()
		out.SetString(fn(v.String()))
		return out
	case reflect.Pointer:
		if v.IsNil() {
			return reflect.Zero(v.Type())
		}
		out := reflect.New(v.Type().Elem())
		out.Elem().Set(v.Elem())
		resolveStrings(out.Elem(), fn)
		return out
	case reflect.Struct:
		out := reflect.New(v.Type()).Elem()
		out.Set(v)
		resolveStrings(out, fn)
		return out
	case reflect.Slice:
		if v.IsNil() {
			return reflect.Zero(v.Type())
		}
		out := reflect.MakeSlice(v.Type(), v.Len(), v.Len())
		for i := 0; i < v.Len(); i++ {
			out.Index(i).Set(resolveClone(v.Index(i), fn))
		}
		return out
	case reflect.Array:
		out := reflect.New(v.Type()).Elem()
		for i := 0; i < v.Len(); i++ {
			out.Index(i).Set(resolveClone(v.Index(i), fn))
		}
		return out
	case reflect.Map:
		if v.IsNil() {
			return reflect.Zero(v.Type())
		}
		out := reflect.MakeMapWithSize(v.Type(), v.Len())
		iter := v.MapRange()
		for iter.Next() {
			out.SetMapIndex(iter.Key(), resolveClone(iter.Value(), fn))
		}
		return out
	case reflect.Interface:
		if v.IsNil() {
			return reflect.Zero(v.Type())
		}
		out := reflect.New(v.Type()).Elem()
		out.Set(resolveClone(v.Elem(), fn))
		return out
	default:
		return v
	}
}

func resolveEnvPlaceholders(s string) string {
	if !strings.Contains(s, "${") {
		return s
	}
	return envPlaceholderPattern.ReplaceAllStringFunc(s, func(match string) string {
		parts := envPlaceholderPattern.FindStringSubmatch(match)
		if len(parts) != 2 {
			return match
		}
		val, ok := os.LookupEnv(parts[1])
		if !ok {
			slog.Warn("config: env var placeholder references unset variable",
				"var", parts[1], "placeholder", match)
		}
		return val
	})
}

// projectQuietEffective returns whether legacy quiet applies to this project: an explicit
// per-project quiet overrides; otherwise the global root quiet applies.
func projectQuietEffective(cfg *Config, proj *ProjectConfig) bool {
	if proj.Quiet != nil {
		return *proj.Quiet
	}
	if cfg.Quiet != nil {
		return *cfg.Quiet
	}
	return false
}

// EffectiveDisplay resolves the per-project [projects.display] override on top
// of the global [display] block, falling back to built-in defaults.
//
// Resolution order for mode (thinking/tool visibility):
//  1. Explicit [projects.display].mode wins.
//  2. Explicit [display].mode wins.
//  3. Legacy quiet = true (without display.mode) → "quiet".
//  4. Default → "full".
//
// Resolution order for thinking_messages / tool_messages:
//  1. project-level [projects.display].<field> (highest precedence)
//  2. global [display].<field>
//  3. mode-derived default (compact/quiet → false, full → true)
func EffectiveDisplay(cfg *Config, proj *ProjectConfig) (mode string, thinkingMessages, toolMessages bool, thinkingMaxLen, toolMaxLen int, showContextIndicator, replyFooter, hideAgentFooter bool) {
	var projDisp *DisplayConfig
	if proj != nil {
		projDisp = proj.Display
	}

	// Resolve mode.
	mode = DisplayModeFull
	if projDisp != nil && projDisp.Mode != nil {
		mode = *projDisp.Mode
	} else if cfg.Display.Mode != nil {
		mode = *cfg.Display.Mode
	} else if projectQuietEffective(cfg, proj) {
		mode = DisplayModeQuiet
	}

	// Mode-derived defaults.
	thinkingDefault, toolDefault := false, true
	switch mode {
	case DisplayModeCompact, DisplayModeQuiet:
		thinkingDefault, toolDefault = false, false
	}

	pickBool := func(projVal, globalVal *bool, dflt bool) bool {
		if projVal != nil {
			return *projVal
		}
		if globalVal != nil {
			return *globalVal
		}
		return dflt
	}
	pickInt := func(projVal, globalVal *int, dflt int) int {
		if projVal != nil {
			return *projVal
		}
		if globalVal != nil {
			return *globalVal
		}
		return dflt
	}

	getProjBool := func(f func(*DisplayConfig) *bool) *bool {
		if projDisp == nil {
			return nil
		}
		return f(projDisp)
	}
	getProjInt := func(f func(*DisplayConfig) *int) *int {
		if projDisp == nil {
			return nil
		}
		return f(projDisp)
	}

	thinkingMessages = pickBool(
		getProjBool(func(d *DisplayConfig) *bool { return d.ThinkingMessages }),
		cfg.Display.ThinkingMessages,
		thinkingDefault,
	)
	toolMessages = pickBool(
		getProjBool(func(d *DisplayConfig) *bool { return d.ToolMessages }),
		cfg.Display.ToolMessages,
		toolDefault,
	)
	thinkingMaxLen = pickInt(
		getProjInt(func(d *DisplayConfig) *int { return d.ThinkingMaxLen }),
		cfg.Display.ThinkingMaxLen,
		300,
	)
	toolMaxLen = pickInt(
		getProjInt(func(d *DisplayConfig) *int { return d.ToolMaxLen }),
		cfg.Display.ToolMaxLen,
		500,
	)

	// ShowContextIndicator precedence: proj.ShowContextIndicator > proj.Display.ShowContextIndicator > cfg.Display.ShowContextIndicator > default true
	if proj != nil && proj.ShowContextIndicator != nil {
		showContextIndicator = *proj.ShowContextIndicator
	} else if projDisp != nil && projDisp.ShowContextIndicator != nil {
		showContextIndicator = *projDisp.ShowContextIndicator
	} else if cfg.Display.ShowContextIndicator != nil {
		showContextIndicator = *cfg.Display.ShowContextIndicator
	} else {
		showContextIndicator = true
	}

	// ReplyFooter precedence: proj.ReplyFooter > proj.Display.ReplyFooter > cfg.Display.ReplyFooter > default true
	if proj != nil && proj.ReplyFooter != nil {
		replyFooter = *proj.ReplyFooter
	} else if projDisp != nil && projDisp.ReplyFooter != nil {
		replyFooter = *projDisp.ReplyFooter
	} else if cfg.Display.ReplyFooter != nil {
		replyFooter = *cfg.Display.ReplyFooter
	} else {
		replyFooter = true
	}

	hideAgentFooter = pickBool(
		getProjBool(func(d *DisplayConfig) *bool { return d.HideAgentFooter }),
		cfg.Display.HideAgentFooter,
		false,
	)

	return
}

// EffectiveHistoryMaxLen returns the per-entry /history truncation length.
// Resolution: project [display] > global [display] > default 1000. A value
// of 0 disables truncation.
func EffectiveHistoryMaxLen(cfg *Config, proj *ProjectConfig) int {
	if proj != nil && proj.Display != nil && proj.Display.HistoryMaxLen != nil {
		return *proj.Display.HistoryMaxLen
	}
	if cfg != nil && cfg.Display.HistoryMaxLen != nil {
		return *cfg.Display.HistoryMaxLen
	}
	return 1000
}

// EffectiveShell returns the shell binary, flag, and init command for the project.
// Resolution: per-project > global > platform default.
// The flag is auto-detected: "/C" for cmd, "-Command" for powershell/pwsh, "-c" for everything else.
func EffectiveShell(cfg *Config, proj *ProjectConfig) (shell, flag, shellProfile string) {
	s := ""
	p := ""
	if proj != nil {
		s = proj.Shell
		p = proj.ShellProfile
	}
	if s == "" {
		s = cfg.Shell
	}
	if p == "" {
		p = cfg.ShellProfile
	}
	if s == "" {
		if runtime.GOOS == "windows" {
			return "powershell.exe", "-Command", p
		}
		return "sh", "-c", p
	}
	base := strings.ToLower(filepath.Base(s))
	switch {
	case base == "cmd" || base == "cmd.exe":
		return s, "/C", p
	case strings.HasPrefix(base, "powershell") || strings.HasPrefix(base, "pwsh"):
		return s, "-Command", p
	default:
		return s, "-c", p
	}
}

// EffectiveCardMode returns the card rendering mode for the project: "rich" (Feishu Card 2.0)
// or "legacy" (default plain messages). Per-project overrides global.
func EffectiveCardMode(cfg *Config, proj *ProjectConfig) string {
	var projDisp *DisplayConfig
	if proj != nil {
		projDisp = proj.Display
	}
	if projDisp != nil && projDisp.CardMode != nil {
		if m := strings.ToLower(strings.TrimSpace(*projDisp.CardMode)); m == "rich" || m == "legacy" {
			return m
		}
	}
	if cfg.Display.CardMode != nil {
		if m := strings.ToLower(strings.TrimSpace(*cfg.Display.CardMode)); m == "rich" || m == "legacy" {
			return m
		}
	}
	return "legacy"
}

// validatePermissive is like validate but skips the "at least one platform"
// requirement so that commands like `cc-connect web` can operate on agent-only
// configs before platforms have been set up.
func (c *Config) validatePermissive() error {
	return c.validateInternal(true)
}

func (c *Config) validate() error {
	return c.validateInternal(false)
}

func (c *Config) validateInternal(permissive bool) error {
	for model, price := range c.UsagePrices {
		if err := price.Validate(); err != nil {
			return fmt.Errorf("config: usage_prices.%s: %w", model, err)
		}
	}

	if err := validateDisplayConfig("display", &c.Display); err != nil {
		return err
	}
	switch strings.ToLower(strings.TrimSpace(c.AttachmentSend)) {
	case "", "on", "off":
	default:
		return fmt.Errorf("config: attachment_send must be \"on\" or \"off\"")
	}
	if c.Relay.TimeoutSecs != nil && *c.Relay.TimeoutSecs < 0 {
		return fmt.Errorf("config: relay.timeout_secs must be >= 0")
	}
	switch strings.ToLower(strings.TrimSpace(c.Relay.Visibility)) {
	case "", "full", "summary", "none":
	default:
		return fmt.Errorf("config: relay.visibility must be \"full\", \"summary\", or \"none\"")
	}
	if err := c.validateRooms(); err != nil {
		return err
	}
	if len(c.Projects) == 0 && len(c.LivestreamRooms) == 0 {
		return fmt.Errorf("config: at least one [[projects]] entry is required")
	}
	for i, proj := range c.Projects {
		prefix := fmt.Sprintf("projects[%d]", i)
		if proj.Name == "" {
			return fmt.Errorf("config: %s.name is required", prefix)
		}
		if proj.Agent.Type == "" {
			return fmt.Errorf("config: %s.agent.type is required", prefix)
		}
		switch proj.DispatchMode {
		case "", "solo", "team", "mixed":
		default:
			return fmt.Errorf("config: %s.dispatch_mode must be \"solo\", \"team\", or \"mixed\"", prefix)
		}
		if len(proj.Platforms) == 0 && !permissive && !proj.LivestreamDetached {
			return fmt.Errorf("config: %s needs at least one [[projects.platforms]]", prefix)
		}
		for j, p := range proj.Platforms {
			if p.Type == "" {
				return fmt.Errorf("config: %s.platforms[%d].type is required", prefix, j)
			}
		}
		if proj.Mode == "multi-workspace" {
			if proj.BaseDir == "" {
				return fmt.Errorf("project %q: multi-workspace mode requires base_dir", proj.Name)
			}
			if _, ok := proj.Agent.Options["work_dir"]; ok {
				return fmt.Errorf("project %q: multi-workspace mode conflicts with agent work_dir (use base_dir instead)", proj.Name)
			}
		}
		if proj.ResetOnIdleMins != nil && *proj.ResetOnIdleMins < 0 {
			return fmt.Errorf("config: %s.reset_on_idle_mins must be >= 0", prefix)
		}
		if proj.AgentSessionIdleTimeoutMins != nil && *proj.AgentSessionIdleTimeoutMins < 0 {
			return fmt.Errorf("config: %s.agent_session_idle_timeout_mins must be >= 0", prefix)
		}
		if err := validateRunAsUser(prefix, proj.RunAsUser); err != nil {
			return err
		}
		if err := validateRunAsEnv(prefix, proj.RunAsEnv); err != nil {
			return err
		}
		if err := validateReferenceConfig(prefix, proj.References); err != nil {
			return err
		}
		if err := validateUsersConfig(prefix, proj.Users); err != nil {
			return err
		}
		if err := validateDisplayConfig(prefix+".display", proj.Display); err != nil {
			return err
		}
		for key, path := range proj.SessionInstructions {
			if err := validateSessionInstructionsFile(path); err != nil {
				return fmt.Errorf("config: %s.session_instructions[%q]: %w", prefix, key, err)
			}
		}
	}
	return c.validateSchemaInternal(permissive)
}

// validateSessionInstructionsFile rejects a session_instructions entry whose
// file is not an absolute path to a readable, non-empty file, so a bad entry
// fails the load instead of failing (and unbinding) sessions at start time.
func validateSessionInstructionsFile(path string) error {
	path = strings.TrimSpace(path)
	if path == "" {
		return nil
	}
	if !filepath.IsAbs(path) {
		return fmt.Errorf("must be an absolute path, got %q", path)
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	if strings.TrimSpace(string(b)) == "" {
		return fmt.Errorf("%s is empty", path)
	}
	return nil
}

func validateDisplayConfig(prefix string, display *DisplayConfig) error {
	if display == nil {
		return nil
	}
	if display.Mode != nil {
		switch *display.Mode {
		case DisplayModeFull, DisplayModeCompact, DisplayModeQuiet:
		default:
			return fmt.Errorf("config: %s.mode must be \"full\", \"compact\", or \"quiet\"", prefix)
		}
	}
	if display.CardMode != nil {
		switch strings.ToLower(strings.TrimSpace(*display.CardMode)) {
		case "legacy", "rich":
		default:
			return fmt.Errorf("config: %s.card_mode must be \"legacy\" or \"rich\"", prefix)
		}
	}
	if display.HistoryMaxLen != nil && *display.HistoryMaxLen < 0 {
		return fmt.Errorf("config: %s.history_max_len must be >= 0", prefix)
	}
	return nil
}

var supportedReferenceAgents = map[string]struct{}{
	"all":        {},
	"codex":      {},
	"claudecode": {},
}

var supportedReferencePlatforms = map[string]struct{}{
	"all":    {},
	"feishu": {},
	"weixin": {},
}

var supportedReferenceDisplayPaths = map[string]struct{}{
	"":                 {},
	"absolute":         {},
	"relative":         {},
	"basename":         {},
	"dirname_basename": {},
	"smart":            {},
}

var supportedReferenceMarkerStyles = map[string]struct{}{
	"":      {},
	"none":  {},
	"ascii": {},
	"emoji": {},
}

var supportedReferenceEnclosureStyles = map[string]struct{}{
	"":          {},
	"none":      {},
	"bracket":   {},
	"angle":     {},
	"fullwidth": {},
	"code":      {},
}

func validateReferenceConfig(prefix string, rc ReferenceConfig) error {
	for _, v := range rc.NormalizeAgents {
		key := strings.ToLower(strings.TrimSpace(v))
		if _, ok := supportedReferenceAgents[key]; !ok {
			return fmt.Errorf("config: %s.references.normalize_agents has unsupported value %q", prefix, v)
		}
	}
	for _, v := range rc.RenderPlatforms {
		key := strings.ToLower(strings.TrimSpace(v))
		if _, ok := supportedReferencePlatforms[key]; !ok {
			return fmt.Errorf("config: %s.references.render_platforms has unsupported value %q", prefix, v)
		}
	}
	if _, ok := supportedReferenceDisplayPaths[strings.ToLower(strings.TrimSpace(rc.DisplayPath))]; !ok {
		return fmt.Errorf("config: %s.references.display_path has unsupported value %q", prefix, rc.DisplayPath)
	}
	if _, ok := supportedReferenceMarkerStyles[strings.ToLower(strings.TrimSpace(rc.MarkerStyle))]; !ok {
		return fmt.Errorf("config: %s.references.marker_style has unsupported value %q", prefix, rc.MarkerStyle)
	}
	if _, ok := supportedReferenceEnclosureStyles[strings.ToLower(strings.TrimSpace(rc.EnclosureStyle))]; !ok {
		return fmt.Errorf("config: %s.references.enclosure_style has unsupported value %q", prefix, rc.EnclosureStyle)
	}
	return nil
}

// validateUsersConfig checks the [projects.users] section for consistency.
func validateUsersConfig(prefix string, u *UsersConfig) error {
	if u == nil {
		return nil
	}
	if len(u.Roles) == 0 {
		return fmt.Errorf("config: %s.users has no roles defined", prefix)
	}
	wildcardCount := 0
	seenUserIDs := make(map[string]string) // userID → role name
	for roleName, rc := range u.Roles {
		if len(rc.UserIDs) == 0 {
			return fmt.Errorf("config: %s.users.roles.%s has empty user_ids", prefix, roleName)
		}
		for _, uid := range rc.UserIDs {
			if uid == "*" {
				wildcardCount++
				continue
			}
			lower := strings.ToLower(uid)
			if prev, dup := seenUserIDs[lower]; dup {
				return fmt.Errorf("config: %s.users: user %q appears in both role %q and %q", prefix, uid, prev, roleName)
			}
			seenUserIDs[lower] = roleName
		}
	}
	if wildcardCount > 1 {
		return fmt.Errorf("config: %s.users: wildcard user_ids=[\"*\"] appears in multiple roles", prefix)
	}
	if u.DefaultRole != "" {
		if _, ok := u.Roles[u.DefaultRole]; !ok {
			return fmt.Errorf("config: %s.users.default_role %q does not match any defined role", prefix, u.DefaultRole)
		}
	}
	return nil
}

// SaveActiveProvider persists the active provider name for a project.
// It uses surgical text editing to preserve comments and unknown fields.
func SaveActiveProvider(projectName, providerName string) error {
	configMu.Lock()
	defer configMu.Unlock()
	return patchProjectAgentOption(projectName, "provider", providerName)
}

// SaveProviderModel persists the selected model for a provider in a project.
// It first looks in the project's inline providers, then falls back to
// global [[providers]] if the provider is referenced via provider_refs.
// Uses surgical text editing to preserve comments and unknown fields.
func SaveProviderModel(projectName, providerName, model string) error {
	return saveProviderField(projectName, providerName, "model", model)
}

// SaveProviderAPIKey writes the api_key of one of a project's providers (inline, or the global
// [[providers]] entry it references), the same way SaveProviderModel writes its model. It is what
// "bothouse provider ask-key" saves once the user typed the key in the desktop window (#key-prompt).
func SaveProviderAPIKey(projectName, providerName, apiKey string) error {
	return saveProviderField(projectName, providerName, "api_key", apiKey)
}

// SaveAgentEnv sets one variable of a project's agent env ([projects.agent.options.env]), creating that
// table when the project has none. It is where "bothouse provider ask-key" saves a DSH role's model key
// (the variable its llm-deepseek apiKeyEnv names). Only that one line changes.
func SaveAgentEnv(projectName, key, value string) error {
	configMu.Lock()
	defer configMu.Unlock()
	if ConfigPath == "" {
		return fmt.Errorf("config path not set")
	}
	data, err := os.ReadFile(ConfigPath)
	if err != nil {
		return fmt.Errorf("read config: %w", err)
	}
	out, err := patchProjectAgentEnvText(string(data), projectName, key, value)
	if err != nil {
		return err
	}
	return writeRawConfig(out)
}

var tomlBareKeyRe = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

// patchProjectAgentEnvText is SaveAgentEnv on a string.
func patchProjectAgentEnvText(raw, projectName, key, value string) (string, error) {
	if !tomlBareKeyRe.MatchString(key) {
		return "", fmt.Errorf("env variable name %q is not a plain name", key)
	}
	cfg := &Config{}
	if err := toml.Unmarshal([]byte(raw), cfg); err != nil {
		return "", fmt.Errorf("parse config: %w", err)
	}
	projectIdx := -1
	for i := range cfg.Projects {
		if cfg.Projects[i].Name == projectName {
			projectIdx = i
			break
		}
	}
	if projectIdx < 0 {
		return "", fmt.Errorf("project %q not found in config", projectName)
	}
	lines, hadTrailing := splitConfigLines(raw)
	spans := buildRawProjectSpans(lines)
	if projectIdx >= len(spans) {
		return "", fmt.Errorf("project %q located in parsed config but not raw file", projectName)
	}
	span := spans[projectIdx]
	if span.agentOptionsStart < 0 {
		return "", fmt.Errorf("project %q has no [projects.agent.options]", projectName)
	}
	for ln := span.agentOptionsStart + 1; ln <= span.agentOptionsEnd; ln++ {
		if matchTomlStringKey(lines[ln], "env") {
			return "", fmt.Errorf("project %q writes its agent env inline (env = {...}); move it to a [projects.agent.options.env] table", projectName)
		}
	}
	for ln := span.start + 1; ln <= span.end; ln++ {
		if !matchTableHeader(lines[ln], "[projects.agent.options.env]") {
			continue
		}
		end := span.end
		for j := ln + 1; j <= span.end; j++ {
			if isAnyTableHeader(lines[j]) {
				end = j - 1
				break
			}
		}
		// insert after the last non-blank line, not after the blank lines before the next table
		for end > ln && strings.TrimSpace(lines[end]) == "" {
			end--
		}
		lines = upsertTomlStringKey(lines, ln+1, end, key, value)
		return joinConfigLines(lines, hadTrailing), nil
	}
	at := span.agentOptionsEnd
	for at > span.agentOptionsStart && strings.TrimSpace(lines[at]) == "" {
		at--
	}
	lines = insertLines(lines, at+1, []string{"", "[projects.agent.options.env]", fmt.Sprintf("%s = %s", key, quoteTomlString(value))})
	return joinConfigLines(lines, hadTrailing), nil
}

func saveProviderField(projectName, providerName, key, value string) error {
	configMu.Lock()
	defer configMu.Unlock()
	if ConfigPath == "" {
		return fmt.Errorf("config path not set")
	}
	data, err := os.ReadFile(ConfigPath)
	if err != nil {
		return fmt.Errorf("read config: %w", err)
	}
	raw := string(data)
	cfg := &Config{}
	if err := toml.Unmarshal(data, cfg); err != nil {
		return fmt.Errorf("parse config: %w", err)
	}

	projectIdx := -1
	for i := range cfg.Projects {
		if cfg.Projects[i].Name == projectName {
			projectIdx = i
			break
		}
	}
	if projectIdx < 0 {
		return fmt.Errorf("project %q not found in config", projectName)
	}

	lines, hadTrailing := splitConfigLines(raw)
	spans := buildRawProjectSpans(lines)
	if projectIdx >= len(spans) {
		return fmt.Errorf("project %q located in parsed config but not raw file", projectName)
	}
	projSpan := spans[projectIdx]

	for j, prov := range cfg.Projects[projectIdx].Agent.Providers {
		if prov.Name == providerName {
			if j < len(projSpan.agentProviders) {
				ps := projSpan.agentProviders[j]
				lines = upsertTomlStringKey(lines, ps.start+1, ps.end, key, value)
				return writeRawConfig(joinConfigLines(lines, hadTrailing))
			}
			break
		}
	}

	for _, ref := range cfg.Projects[projectIdx].Agent.ProviderRefs {
		if ref == providerName {
			return patchGlobalProviderField(lines, hadTrailing, cfg, providerName, key, value)
		}
	}
	return fmt.Errorf("provider %q not found in project %q", providerName, projectName)
}

func patchGlobalProviderField(lines []string, hadTrailing bool, cfg *Config, providerName, key, value string) error {
	globalStarts := make([]int, 0, 4)
	for i := range lines {
		if matchTableHeader(lines[i], "[[providers]]") {
			globalStarts = append(globalStarts, i)
		}
	}
	for k, gp := range cfg.Providers {
		if gp.Name != providerName || k >= len(globalStarts) {
			continue
		}
		gstart := globalStarts[k]
		gend := len(lines) - 1
		if k+1 < len(globalStarts) {
			gend = globalStarts[k+1] - 1
		}
		for j := gstart + 1; j <= gend; j++ {
			if isAnyTableHeader(lines[j]) {
				gend = j - 1
				break
			}
		}
		lines = upsertTomlStringKey(lines, gstart+1, gend, key, value)
		return writeRawConfig(joinConfigLines(lines, hadTrailing))
	}
	return fmt.Errorf("global provider %q not found", providerName)
}

// SaveAgentModel persists the selected default model for a project's agent.
// It uses surgical text editing to preserve comments and unknown fields.
func SaveAgentModel(projectName, model string) error {
	configMu.Lock()
	defer configMu.Unlock()
	return patchProjectAgentOption(projectName, "model", model)
}

// SaveAgentOption persists one string option of a project's agent (#2230: account_home, codex_home).
func SaveAgentOption(projectName, key, value string) error {
	configMu.Lock()
	defer configMu.Unlock()
	return patchProjectAgentOption(projectName, key, value)
}

// SaveAgentReasoningEffort persists the project agent's reasoning effort.
func SaveAgentReasoningEffort(projectName, effort string) error {
	configMu.Lock()
	defer configMu.Unlock()
	return patchProjectAgentOption(projectName, "reasoning_effort", effort)
}

// AddProviderToConfig adds a provider to a project's agent config and saves.
func AddProviderToConfig(projectName string, provider ProviderConfig) error {
	configMu.Lock()
	defer configMu.Unlock()
	if ConfigPath == "" {
		return fmt.Errorf("config path not set")
	}
	data, err := os.ReadFile(ConfigPath)
	if err != nil {
		return fmt.Errorf("read config: %w", err)
	}
	cfg := &Config{}
	if err := toml.Unmarshal(data, cfg); err != nil {
		return fmt.Errorf("parse config: %w", err)
	}

	found := false
	for i := range cfg.Projects {
		if cfg.Projects[i].Name == projectName {
			for _, existing := range cfg.Projects[i].Agent.Providers {
				if existing.Name == provider.Name {
					return fmt.Errorf("provider %q already exists in project %q", provider.Name, projectName)
				}
			}
			cfg.Projects[i].Agent.Providers = append(cfg.Projects[i].Agent.Providers, provider)
			found = true
			break
		}
	}
	if !found {
		return fmt.Errorf("project %q not found in config", projectName)
	}
	return saveConfig(cfg)
}

// RemoveProviderFromConfig removes a provider from a project's agent config and saves.
// For global providers referenced via provider_refs, it removes the reference
// instead of deleting the global definition.
func RemoveProviderFromConfig(projectName, providerName string) error {
	configMu.Lock()
	defer configMu.Unlock()
	if ConfigPath == "" {
		return fmt.Errorf("config path not set")
	}
	data, err := os.ReadFile(ConfigPath)
	if err != nil {
		return fmt.Errorf("read config: %w", err)
	}
	cfg := &Config{}
	if err := toml.Unmarshal(data, cfg); err != nil {
		return fmt.Errorf("parse config: %w", err)
	}

	found := false
	for i := range cfg.Projects {
		if cfg.Projects[i].Name != projectName {
			continue
		}
		// Check inline providers
		providers := cfg.Projects[i].Agent.Providers
		for j := range providers {
			if providers[j].Name == providerName {
				cfg.Projects[i].Agent.Providers = append(providers[:j], providers[j+1:]...)
				found = true
				break
			}
		}
		// Also remove from provider_refs if present
		refs := cfg.Projects[i].Agent.ProviderRefs
		for j := range refs {
			if refs[j] == providerName {
				cfg.Projects[i].Agent.ProviderRefs = append(refs[:j], refs[j+1:]...)
				found = true
				break
			}
		}
		break
	}
	if !found {
		return fmt.Errorf("provider %q not found in project %q", providerName, projectName)
	}
	return saveConfig(cfg)
}

// ResolveProviderRefs merges global [[providers]] into each project that uses
// provider_refs. Inline [[projects.agent.providers]] entries are appended after
// resolved refs; if an inline entry has the same name as a global one, the
// inline entry wins (override).
func (cfg *Config) ResolveProviderRefs() {
	if len(cfg.Providers) == 0 {
		return
	}
	globalByName := make(map[string]ProviderConfig, len(cfg.Providers))
	for _, p := range cfg.Providers {
		globalByName[p.Name] = p
	}
	for i := range cfg.Projects {
		refs := cfg.Projects[i].Agent.ProviderRefs
		if len(refs) == 0 {
			continue
		}
		agentType := cfg.Projects[i].Agent.Type
		inlineNames := make(map[string]bool, len(cfg.Projects[i].Agent.Providers))
		for _, p := range cfg.Projects[i].Agent.Providers {
			inlineNames[p.Name] = true
		}
		var resolved []ProviderConfig
		for _, name := range refs {
			if inlineNames[name] {
				continue // inline override takes precedence
			}
			gp, ok := globalByName[name]
			if !ok {
				slog.Warn("provider ref not found in global [[providers]]", "project", cfg.Projects[i].Name, "ref", name)
				continue
			}
			if len(gp.AgentTypes) > 0 && !containsString(gp.AgentTypes, agentType) {
				slog.Debug("skipping provider: agent type mismatch", "provider", name, "project", cfg.Projects[i].Name,
					"provider_agents", gp.AgentTypes, "project_agent", agentType)
				continue
			}
			resolved = append(resolved, gp.ResolveForAgent(agentType))
		}
		cfg.Projects[i].Agent.Providers = append(resolved, cfg.Projects[i].Agent.Providers...)
	}
}

// ResolveForAgent applies per-agent-type overrides (Endpoints, AgentModels,
// AgentModelLists) to a copy of the provider and returns it.
func (p ProviderConfig) ResolveForAgent(agentType string) ProviderConfig {
	if ep, ok := p.Endpoints[agentType]; ok && ep != "" {
		p.BaseURL = ep
	}
	if am, ok := p.AgentModels[agentType]; ok && am != "" {
		p.Model = am
	}
	if aml, ok := p.AgentModelLists[agentType]; ok && len(aml) > 0 {
		p.Models = aml
	}
	return p
}

func containsString(ss []string, s string) bool {
	for _, v := range ss {
		if v == s {
			return true
		}
	}
	return false
}

// ── Global provider CRUD ───────────────────────────────────────

// ListGlobalProviders returns the top-level [[providers]] list.
func ListGlobalProviders() ([]ProviderConfig, error) {
	configMu.Lock()
	defer configMu.Unlock()
	cfg, err := loadLocked()
	if err != nil {
		return nil, err
	}
	return cfg.Providers, nil
}

// AddGlobalProvider appends a provider to the top-level [[providers]] and saves.
func AddGlobalProvider(provider ProviderConfig) error {
	configMu.Lock()
	defer configMu.Unlock()
	cfg, err := loadLocked()
	if err != nil {
		return err
	}
	for _, existing := range cfg.Providers {
		if existing.Name == provider.Name {
			return fmt.Errorf("global provider %q already exists", provider.Name)
		}
	}
	cfg.Providers = append(cfg.Providers, provider)
	return saveConfig(cfg)
}

// UpdateGlobalProvider replaces an existing global provider by name.
func UpdateGlobalProvider(name string, provider ProviderConfig) error {
	configMu.Lock()
	defer configMu.Unlock()
	cfg, err := loadLocked()
	if err != nil {
		return err
	}
	for i := range cfg.Providers {
		if cfg.Providers[i].Name == name {
			provider.Name = name // name is immutable in update
			cfg.Providers[i] = provider
			return saveConfig(cfg)
		}
	}
	return fmt.Errorf("global provider %q not found", name)
}

// RemoveGlobalProvider removes a provider from top-level [[providers]] and
// also strips the name from every project's provider_refs, then saves.
func RemoveGlobalProvider(name string) error {
	configMu.Lock()
	defer configMu.Unlock()
	cfg, err := loadLocked()
	if err != nil {
		return err
	}
	found := false
	for i := range cfg.Providers {
		if cfg.Providers[i].Name == name {
			cfg.Providers = append(cfg.Providers[:i], cfg.Providers[i+1:]...)
			found = true
			break
		}
	}
	if !found {
		return fmt.Errorf("global provider %q not found", name)
	}
	for i := range cfg.Projects {
		refs := cfg.Projects[i].Agent.ProviderRefs
		for j := 0; j < len(refs); j++ {
			if refs[j] == name {
				cfg.Projects[i].Agent.ProviderRefs = append(refs[:j], refs[j+1:]...)
				break
			}
		}
	}
	return saveConfig(cfg)
}

func loadLocked() (*Config, error) {
	if ConfigPath == "" {
		return nil, fmt.Errorf("config path not set")
	}
	data, err := os.ReadFile(ConfigPath)
	if err != nil {
		return nil, fmt.Errorf("read config: %w", err)
	}
	cfg := &Config{}
	if err := toml.Unmarshal(data, cfg); err != nil {
		return nil, fmt.Errorf("parse config: %w", err)
	}
	return cfg, nil
}

// saveConfig encodes cfg (a *Config, or the raw map[string]any document the
// setup wizard edits) and atomically replaces config.toml.
func saveConfig(cfg any) error {
	dir := filepath.Dir(ConfigPath)
	tmp, err := os.CreateTemp(dir, ".config-*.tmp")
	if err != nil {
		return fmt.Errorf("create temp config: %w", err)
	}
	tmpPath := tmp.Name()

	var buf strings.Builder
	if err := toml.NewEncoder(&buf).Encode(cfg); err != nil {
		tmp.Close()
		os.Remove(tmpPath)
		return fmt.Errorf("encode config: %w", err)
	}

	formatted := formatTOML(buf.String())
	if _, err := ValidateTOML([]byte(formatted), true); err != nil {
		tmp.Close()
		os.Remove(tmpPath)
		return err
	}
	if _, err := tmp.WriteString(formatted); err != nil {
		tmp.Close()
		os.Remove(tmpPath)
		return fmt.Errorf("write config: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		os.Remove(tmpPath)
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpPath)
		return err
	}
	return os.Rename(tmpPath, ConfigPath)
}

// formatTOML post-processes raw TOML encoder output to improve readability:
//   - inserts blank lines before section/array-table headers
//   - removes empty section headers (no key-value pairs between this header and the next)
//
// It deliberately keeps all key-value lines intact, including zero-value ones
// (e.g. `thinking_messages = false`, `port = 0`), because those may be explicitly set by the user.
func formatTOML(raw string) string {
	lines := strings.Split(raw, "\n")
	stringLines := multilineTOMLLines(lines)

	// Pass 1: identify empty sections (header followed only by blank lines
	// until the next header or EOF).
	skipSection := make(map[int]bool)
	for i, line := range lines {
		trimmed := strings.TrimSpace(line)
		if stringLines[i] || len(trimmed) == 0 || trimmed[0] != '[' {
			continue
		}
		hasContent := false
		for j := i + 1; j < len(lines); j++ {
			if stringLines[j] {
				hasContent = true
				break
			}
			t := strings.TrimSpace(lines[j])
			if len(t) > 0 && t[0] == '[' {
				break
			}
			if t != "" {
				hasContent = true
				break
			}
		}
		if !hasContent {
			skipSection[i] = true
		}
	}

	// Pass 2: strip trailing whitespace from each line, skip empty sections,
	// ensure a blank line before section headers, and collapse consecutive
	// blank lines into one.
	var out []string
	prevBlank := false
	for i, line := range lines {
		if skipSection[i] {
			continue
		}
		if stringLines[i] {
			out = append(out, line)
			prevBlank = false
			continue
		}
		line = strings.TrimRight(line, " \t")
		trimmed := strings.TrimSpace(line)
		isBlank := trimmed == ""

		if isBlank {
			if prevBlank {
				continue
			}
			prevBlank = true
			out = append(out, "")
			continue
		}
		prevBlank = false

		if trimmed[0] == '[' {
			if len(out) > 0 && strings.TrimSpace(out[len(out)-1]) != "" {
				out = append(out, "")
			}
		}
		out = append(out, line)
	}

	// Trim leading and trailing blank lines, then ensure single trailing newline.
	for len(out) > 0 && strings.TrimSpace(out[0]) == "" {
		out = out[1:]
	}
	for len(out) > 0 && strings.TrimSpace(out[len(out)-1]) == "" {
		out = out[:len(out)-1]
	}
	return strings.Join(out, "\n") + "\n"
}

// multilineTOMLLines marks lines that touch a multiline string so the formatter
// leaves their bytes intact. Single-line strings and comments can contain triple
// quotes too, so track those while looking for multiline delimiters.
func multilineTOMLLines(lines []string) []bool {
	protected := make([]bool, len(lines))
	var quote byte
	multiline := false
	for n, line := range lines {
		protected[n] = multiline
		for i := 0; i < len(line); {
			c := line[i]
			if quote == 0 {
				if c == '#' {
					break
				}
				if c == '\'' || c == '"' {
					quote = c
					if i+2 < len(line) && line[i+1] == c && line[i+2] == c {
						multiline = true
						protected[n] = true
						i += 3
						continue
					}
				}
				i++
				continue
			}
			if quote == '"' && c == '\\' {
				i += 2 // An escaped quote cannot open or close a string.
				continue
			}
			if c != quote {
				i++
				continue
			}
			if !multiline {
				quote = 0
				i++
				continue
			}
			end := i
			for end < len(line) && line[end] == quote {
				end++
			}
			if end-i >= 3 {
				// Four or five quotes end the string with one or two quote
				// characters; consume the whole run, not just the delimiter.
				quote = 0
				multiline = false
			}
			i = end
		}
	}
	return protected
}

// SaveLanguage saves the language setting to the config file.
// Uses surgical text editing to preserve comments and unknown fields.
func SaveLanguage(lang string) error {
	configMu.Lock()
	defer configMu.Unlock()
	return patchTopLevelField("language", lang)
}

// ListProjects returns project names from the config file.
func ListProjects() ([]string, error) {
	if ConfigPath == "" {
		return nil, fmt.Errorf("config path not set")
	}
	data, err := os.ReadFile(ConfigPath)
	if err != nil {
		return nil, fmt.Errorf("read config: %w", err)
	}
	cfg := &Config{}
	if err := toml.Unmarshal(data, cfg); err != nil {
		return nil, fmt.Errorf("parse config: %w", err)
	}
	var names []string
	for _, p := range cfg.Projects {
		names = append(names, p.Name)
	}
	return names, nil
}

// AddCommand adds a global custom command and persists to config.
func AddCommand(cmd CommandConfig) error {
	configMu.Lock()
	defer configMu.Unlock()
	if ConfigPath == "" {
		return fmt.Errorf("config path not set")
	}
	data, err := os.ReadFile(ConfigPath)
	if err != nil {
		return fmt.Errorf("read config: %w", err)
	}
	cfg := &Config{}
	if err := toml.Unmarshal(data, cfg); err != nil {
		return fmt.Errorf("parse config: %w", err)
	}
	for _, c := range cfg.Commands {
		if c.Name == cmd.Name {
			return fmt.Errorf("command %q already exists", cmd.Name)
		}
	}
	cfg.Commands = append(cfg.Commands, cmd)
	return saveConfig(cfg)
}

// RemoveCommand removes a global custom command and persists to config.
func RemoveCommand(name string) error {
	configMu.Lock()
	defer configMu.Unlock()
	if ConfigPath == "" {
		return fmt.Errorf("config path not set")
	}
	data, err := os.ReadFile(ConfigPath)
	if err != nil {
		return fmt.Errorf("read config: %w", err)
	}
	cfg := &Config{}
	if err := toml.Unmarshal(data, cfg); err != nil {
		return fmt.Errorf("parse config: %w", err)
	}
	found := false
	var remaining []CommandConfig
	for _, c := range cfg.Commands {
		if c.Name == name {
			found = true
		} else {
			remaining = append(remaining, c)
		}
	}
	if !found {
		return fmt.Errorf("command %q not found", name)
	}
	cfg.Commands = remaining
	return saveConfig(cfg)
}

// AddAlias adds a global alias and persists to config.
func AddAlias(alias AliasConfig) error {
	configMu.Lock()
	defer configMu.Unlock()
	if ConfigPath == "" {
		return fmt.Errorf("config path not set")
	}
	data, err := os.ReadFile(ConfigPath)
	if err != nil {
		return fmt.Errorf("read config: %w", err)
	}
	cfg := &Config{}
	if err := toml.Unmarshal(data, cfg); err != nil {
		return fmt.Errorf("parse config: %w", err)
	}
	for i, a := range cfg.Aliases {
		if a.Name == alias.Name {
			cfg.Aliases[i] = alias
			return saveConfig(cfg)
		}
	}
	cfg.Aliases = append(cfg.Aliases, alias)
	return saveConfig(cfg)
}

// RemoveAlias removes a global alias and persists to config.
func RemoveAlias(name string) error {
	configMu.Lock()
	defer configMu.Unlock()
	if ConfigPath == "" {
		return fmt.Errorf("config path not set")
	}
	data, err := os.ReadFile(ConfigPath)
	if err != nil {
		return fmt.Errorf("read config: %w", err)
	}
	cfg := &Config{}
	if err := toml.Unmarshal(data, cfg); err != nil {
		return fmt.Errorf("parse config: %w", err)
	}
	found := false
	var remaining []AliasConfig
	for _, a := range cfg.Aliases {
		if a.Name == name {
			found = true
		} else {
			remaining = append(remaining, a)
		}
	}
	if !found {
		return fmt.Errorf("alias %q not found", name)
	}
	cfg.Aliases = remaining
	return saveConfig(cfg)
}

// SaveDisplayConfig persists the display settings to the config file.
// Uses surgical text editing to preserve comments and unknown fields.
func SaveDisplayConfig(mode *string, thinkingMessages *bool, thinkingMaxLen, toolMaxLen *int, toolMessages *bool) error {
	configMu.Lock()
	defer configMu.Unlock()
	if mode != nil {
		if err := patchSectionField("display", "mode", quoteTomlString(*mode)); err != nil {
			return err
		}
	}
	if thinkingMessages != nil {
		if err := patchSectionField("display", "thinking_messages", fmt.Sprintf("%t", *thinkingMessages)); err != nil {
			return err
		}
	}
	if thinkingMaxLen != nil {
		if err := patchSectionField("display", "thinking_max_len", fmt.Sprintf("%d", *thinkingMaxLen)); err != nil {
			return err
		}
	}
	if toolMaxLen != nil {
		if err := patchSectionField("display", "tool_max_len", fmt.Sprintf("%d", *toolMaxLen)); err != nil {
			return err
		}
	}
	if toolMessages != nil {
		if err := patchSectionField("display", "tool_messages", fmt.Sprintf("%t", *toolMessages)); err != nil {
			return err
		}
	}
	return nil
}

// SaveTTSMode persists the TTS mode setting to the config file.
// Uses surgical text editing to preserve comments and unknown fields.
func SaveTTSMode(mode string) error {
	configMu.Lock()
	defer configMu.Unlock()
	return patchSectionField("tts", "tts_mode", quoteTomlString(mode))
}

// GetProjectProviders returns providers for a given project.
func GetProjectProviders(projectName string) ([]ProviderConfig, string, error) {
	if ConfigPath == "" {
		return nil, "", fmt.Errorf("config path not set")
	}
	data, err := os.ReadFile(ConfigPath)
	if err != nil {
		return nil, "", fmt.Errorf("read config: %w", err)
	}
	cfg := &Config{}
	if err := toml.Unmarshal(data, cfg); err != nil {
		return nil, "", fmt.Errorf("parse config: %w", err)
	}
	for _, p := range cfg.Projects {
		if p.Name == projectName {
			active, _ := p.Agent.Options["provider"].(string)
			return p.Agent.Providers, active, nil
		}
	}
	return nil, "", fmt.Errorf("project %q not found", projectName)
}

// FeishuCredentialUpdateOptions controls how Feishu/Lark platform credentials
// are written back into config.toml for a specific project.
type FeishuCredentialUpdateOptions struct {
	ProjectName       string // required
	PlatformIndex     int    // 1-based index among feishu/lark platforms in the project; 0 = first
	PlatformType      string // optional target type: "feishu" or "lark"; empty keeps existing type
	AppID             string // required
	AppSecret         string // required
	OwnerOpenID       string // optional owner id from onboarding flow
	SetAllowFromEmpty bool   // when true, seed/append allow_from with OwnerOpenID while preserving "*"
}

// EnsureProjectWithFeishuOptions controls project auto-provisioning for Feishu/Lark setup.
type EnsureProjectWithFeishuOptions struct {
	ProjectName      string // required
	PlatformType     string // optional: "feishu" or "lark", default "feishu"
	CloneFromProject string // optional source project name to clone agent config from
	WorkDir          string // optional default work_dir when creating project
	AgentType        string // optional default agent type when no source project exists, default "codex"
	OwnerOpenID      string // optional verified Feishu account for a new Codex role
}

// EnsureProjectWithFeishuResult describes whether project provisioning created a new project.
type EnsureProjectWithFeishuResult struct {
	Created          bool
	AddedPlatform    bool
	ProjectIndex     int
	PlatformAbsIndex int // first feishu/lark platform in project, -1 if absent
	PlatformType     string
}

// FeishuCredentialUpdateResult describes where credentials were written.
type FeishuCredentialUpdateResult struct {
	ProjectName      string
	ProjectIndex     int
	PlatformAbsIndex int // absolute index in projects[i].platforms
	PlatformType     string
	AllowFrom        string
}

// EnsureProjectWithFeishuPlatform ensures target project exists. If project does
// not exist, it creates one with a Feishu/Lark platform so credentials can be
// written immediately.
func EnsureProjectWithFeishuPlatform(opts EnsureProjectWithFeishuOptions) (*EnsureProjectWithFeishuResult, error) {
	configMu.Lock()
	defer configMu.Unlock()

	if ConfigPath == "" {
		return nil, fmt.Errorf("config path not set")
	}
	projectName := strings.TrimSpace(opts.ProjectName)
	if projectName == "" {
		return nil, fmt.Errorf("project name is required")
	}

	platformType := strings.ToLower(strings.TrimSpace(opts.PlatformType))
	if platformType == "" {
		platformType = "feishu"
	}
	if platformType != "feishu" && platformType != "lark" {
		return nil, fmt.Errorf("invalid platform type %q (want feishu or lark)", opts.PlatformType)
	}

	data, err := os.ReadFile(ConfigPath)
	if err != nil {
		return nil, fmt.Errorf("read config: %w", err)
	}
	raw := string(data)
	cfg := &Config{}
	if err := toml.Unmarshal(data, cfg); err != nil {
		return nil, fmt.Errorf("parse config: %w", err)
	}

	for i := range cfg.Projects {
		if cfg.Projects[i].Name != projectName {
			continue
		}
		platformIdx := firstFeishuPlatformIndex(cfg.Projects[i].Platforms)
		added := false
		if platformIdx < 0 {
			lines, hadTrailing := splitConfigLines(raw)
			spans := buildRawProjectSpans(lines)
			if i >= len(spans) {
				return nil, fmt.Errorf("project %q located in parsed config but not raw file", projectName)
			}
			insertAt := spans[i].end + 1
			block := make([]string, 0, 7)
			if insertAt > 0 && strings.TrimSpace(lines[insertAt-1]) != "" {
				block = append(block, "")
			}
			block = append(block, "[[projects.platforms]]")
			block = append(block, fmt.Sprintf("type = %s", quoteTomlString(platformType)))
			block = append(block, "")
			block = append(block, "[projects.platforms.options]")
			if insertAt < len(lines) && strings.TrimSpace(lines[insertAt]) != "" {
				block = append(block, "")
			}
			lines = insertLines(lines, insertAt, block)
			if err := writeRawConfig(joinConfigLines(lines, hadTrailing)); err != nil {
				return nil, err
			}
			platformIdx = len(cfg.Projects[i].Platforms)
			added = true
		}
		return &EnsureProjectWithFeishuResult{
			Created:          false,
			AddedPlatform:    added,
			ProjectIndex:     i,
			PlatformAbsIndex: platformIdx,
			PlatformType:     platformType,
		}, nil
	}

	newAgent, err := pickAgentTemplateForNewProject(cfg, opts)
	if err != nil {
		return nil, err
	}
	proj := ProjectConfig{
		Name:      projectName,
		Agent:     newAgent,
		Platforms: []PlatformConfig{{Type: platformType, Options: map[string]any{}}},
	}
	if proj.Agent.Type == "" {
		proj.Agent.Type = "codex"
	}
	if proj.Agent.Options == nil {
		proj.Agent.Options = map[string]any{}
	}
	workDir := strings.TrimSpace(opts.WorkDir)
	if workDir != "" {
		proj.Agent.Options["work_dir"] = workDir
	}

	lines, hadTrailing := splitConfigLines(raw)
	if len(lines) > 0 && strings.TrimSpace(lines[len(lines)-1]) != "" {
		lines = append(lines, "")
	}
	lines = append(lines, "[[projects]]")
	lines = append(lines, fmt.Sprintf("name = %s", quoteTomlString(proj.Name)))
	owner := strings.TrimSpace(opts.OwnerOpenID)
	direct := defaultFeishuDirectCodex(proj.Agent.Type, platformType, map[string]any{"allow_from": owner})
	if direct {
		lines = append(lines, "inject_team_rules = false")
	}
	lines = append(lines, "")
	lines = append(lines, "[projects.agent]")
	lines = append(lines, fmt.Sprintf("type = %s", quoteTomlString(proj.Agent.Type)))
	lines = append(lines, "")
	lines = append(lines, "[projects.agent.options]")
	if wd, ok := proj.Agent.Options["work_dir"].(string); ok && strings.TrimSpace(wd) != "" {
		lines = append(lines, fmt.Sprintf("work_dir = %s", quoteTomlString(wd)))
	}
	if mode, ok := proj.Agent.Options["mode"].(string); ok && strings.TrimSpace(mode) != "" {
		lines = append(lines, fmt.Sprintf("mode = %s", quoteTomlString(mode)))
	}
	lines = append(lines, "")
	lines = append(lines, "[[projects.platforms]]")
	lines = append(lines, fmt.Sprintf("type = %s", quoteTomlString(platformType)))
	lines = append(lines, "")
	lines = append(lines, "[projects.platforms.options]")
	if direct {
		lines = append(lines, fmt.Sprintf("allow_from = %s", quoteTomlString(owner)))
	}
	if err := writeRawConfig(joinConfigLines(lines, hadTrailing)); err != nil {
		return nil, err
	}

	return &EnsureProjectWithFeishuResult{
		Created:          true,
		AddedPlatform:    false,
		ProjectIndex:     len(cfg.Projects),
		PlatformAbsIndex: 0,
		PlatformType:     platformType,
	}, nil
}

// SaveFeishuPlatformCredentials updates app_id/app_secret for a project's
// Feishu/Lark platform and persists the config atomically.
func SaveFeishuPlatformCredentials(opts FeishuCredentialUpdateOptions) (*FeishuCredentialUpdateResult, error) {
	configMu.Lock()
	defer configMu.Unlock()

	if ConfigPath == "" {
		return nil, fmt.Errorf("config path not set")
	}
	if strings.TrimSpace(opts.ProjectName) == "" {
		return nil, fmt.Errorf("project name is required")
	}
	if strings.TrimSpace(opts.AppID) == "" || strings.TrimSpace(opts.AppSecret) == "" {
		return nil, fmt.Errorf("app_id and app_secret are required")
	}
	if opts.PlatformIndex < 0 {
		return nil, fmt.Errorf("platform index must be >= 0")
	}
	if opts.PlatformType != "" && opts.PlatformType != "feishu" && opts.PlatformType != "lark" {
		return nil, fmt.Errorf("invalid platform type %q (want feishu or lark)", opts.PlatformType)
	}

	data, err := os.ReadFile(ConfigPath)
	if err != nil {
		return nil, fmt.Errorf("read config: %w", err)
	}
	raw := string(data)
	cfg := &Config{}
	if err := toml.Unmarshal(data, cfg); err != nil {
		return nil, fmt.Errorf("parse config: %w", err)
	}

	projectIdx := -1
	for i := range cfg.Projects {
		if cfg.Projects[i].Name == opts.ProjectName {
			projectIdx = i
			break
		}
	}
	if projectIdx < 0 {
		return nil, fmt.Errorf("project %q not found", opts.ProjectName)
	}

	proj := &cfg.Projects[projectIdx]
	candidates := make([]int, 0, len(proj.Platforms))
	for i := range proj.Platforms {
		t := strings.ToLower(strings.TrimSpace(proj.Platforms[i].Type))
		if t == "feishu" || t == "lark" {
			candidates = append(candidates, i)
		}
	}
	if len(candidates) == 0 {
		return nil, fmt.Errorf("project %q has no feishu/lark platform", opts.ProjectName)
	}

	targetPos := 0
	if opts.PlatformIndex > 0 {
		targetPos = opts.PlatformIndex - 1
	}
	if targetPos < 0 || targetPos >= len(candidates) {
		return nil, fmt.Errorf(
			"platform index %d out of range: project %q has %d feishu/lark platform(s)",
			opts.PlatformIndex, opts.ProjectName, len(candidates),
		)
	}

	absIdx := candidates[targetPos]
	platform := &proj.Platforms[absIdx]
	if opts.PlatformType != "" {
		platform.Type = opts.PlatformType
	}
	if platform.Options == nil {
		platform.Options = map[string]any{}
	}

	platform.Options["app_id"] = strings.TrimSpace(opts.AppID)
	platform.Options["app_secret"] = strings.TrimSpace(opts.AppSecret)

	allowFrom := strings.TrimSpace(stringOption(platform.Options["allow_from"]))
	if opts.SetAllowFromEmpty && strings.TrimSpace(opts.OwnerOpenID) != "" {
		allowFrom = mergeAllowFromValue(allowFrom, strings.TrimSpace(opts.OwnerOpenID))
		if allowFrom != "" {
			platform.Options["allow_from"] = allowFrom
		}
	}

	lines, hadTrailing := splitConfigLines(raw)
	spans := buildRawProjectSpans(lines)
	if projectIdx >= len(spans) {
		return nil, fmt.Errorf("project %q located in parsed config but not raw file", opts.ProjectName)
	}
	if absIdx >= len(spans[projectIdx].platforms) {
		return nil, fmt.Errorf("feishu/lark platform located in parsed config but not raw file")
	}

	reloadSpan := func() rawPlatformSpan {
		spans = buildRawProjectSpans(lines)
		return spans[projectIdx].platforms[absIdx]
	}
	span := spans[projectIdx].platforms[absIdx]

	if opts.PlatformType != "" {
		if span.typeLine >= 0 {
			lines[span.typeLine] = replaceTomlStringKeyLine(lines[span.typeLine], "type", opts.PlatformType)
		} else {
			lines = insertLines(lines, span.start+1, []string{fmt.Sprintf("type = %s", quoteTomlString(opts.PlatformType))})
		}
		span = reloadSpan()
	}

	if span.optionsStart < 0 {
		insertAt := span.end + 1
		block := make([]string, 0, 4)
		if insertAt > 0 && strings.TrimSpace(lines[insertAt-1]) != "" {
			block = append(block, "")
		}
		block = append(block, "[projects.platforms.options]")
		if insertAt < len(lines) && strings.TrimSpace(lines[insertAt]) != "" {
			block = append(block, "")
		}
		lines = insertLines(lines, insertAt, block)
		span = reloadSpan()
	}

	lines = upsertTomlStringKey(lines, span.optionsStart+1, span.optionsEnd, "app_id", strings.TrimSpace(opts.AppID))
	span = reloadSpan()
	lines = upsertTomlStringKey(lines, span.optionsStart+1, span.optionsEnd, "app_secret", strings.TrimSpace(opts.AppSecret))
	span = reloadSpan()
	if opts.SetAllowFromEmpty && strings.TrimSpace(opts.OwnerOpenID) != "" {
		lines = upsertTomlStringKey(lines, span.optionsStart+1, span.optionsEnd, "allow_from", allowFrom)
		span = reloadSpan()
	}

	if err := writeRawConfig(joinConfigLines(lines, hadTrailing)); err != nil {
		return nil, err
	}

	return &FeishuCredentialUpdateResult{
		ProjectName:      opts.ProjectName,
		ProjectIndex:     projectIdx,
		PlatformAbsIndex: absIdx,
		PlatformType:     platform.Type,
		AllowFrom:        allowFrom,
	}, nil
}

func stringOption(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return ""
}

func mergeAllowFromValue(current, userID string) string {
	current = strings.TrimSpace(current)
	userID = strings.TrimSpace(userID)

	if current == "*" || userID == "" {
		return current
	}
	if current == "" {
		return userID
	}

	parts := strings.Split(current, ",")
	merged := make([]string, 0, len(parts)+1)
	seen := make(map[string]struct{}, len(parts)+1)

	appendPart := func(v string) {
		v = strings.TrimSpace(v)
		if v == "" {
			return
		}
		if v == "*" {
			merged = []string{"*"}
			return
		}
		if _, ok := seen[v]; ok {
			return
		}
		seen[v] = struct{}{}
		merged = append(merged, v)
	}

	for _, part := range parts {
		if len(merged) == 1 && merged[0] == "*" {
			return "*"
		}
		appendPart(part)
	}
	if len(merged) == 1 && merged[0] == "*" {
		return "*"
	}
	appendPart(userID)
	if len(merged) == 1 && merged[0] == "*" {
		return "*"
	}
	return strings.Join(merged, ",")
}

func firstFeishuPlatformIndex(platforms []PlatformConfig) int {
	for i := range platforms {
		t := strings.ToLower(strings.TrimSpace(platforms[i].Type))
		if t == "feishu" || t == "lark" {
			return i
		}
	}
	return -1
}

func firstWeixinPlatformIndex(platforms []PlatformConfig) int {
	for i := range platforms {
		t := strings.ToLower(strings.TrimSpace(platforms[i].Type))
		if t == "weixin" {
			return i
		}
	}
	return -1
}

// EnsureProjectWithWeixinOptions controls project auto-provisioning for Weixin (ilink) setup.
type EnsureProjectWithWeixinOptions struct {
	ProjectName      string
	CloneFromProject string
	WorkDir          string
	AgentType        string
}

// EnsureProjectWithWeixinResult describes whether project provisioning created a new project or platform block.
type EnsureProjectWithWeixinResult struct {
	Created          bool
	AddedPlatform    bool
	ProjectIndex     int
	PlatformAbsIndex int
}

// WeixinCredentialUpdateOptions updates token (and optional URLs) for a project's Weixin platform.
type WeixinCredentialUpdateOptions struct {
	ProjectName       string
	PlatformIndex     int // 1-based index among weixin platforms; 0 = first
	Token             string
	BaseURL           string // optional; empty = do not change in TOML
	CDNBaseURL        string // optional; empty = do not change
	AccountID         string // optional ilink_bot_id → options.account_id
	ScannedUserID     string // optional ilink_user_id for allow_from merge when SetAllowFromEmpty
	SetAllowFromEmpty bool
}

// WeixinCredentialUpdateResult describes where credentials were written.
type WeixinCredentialUpdateResult struct {
	ProjectName      string
	ProjectIndex     int
	PlatformAbsIndex int
	AllowFrom        string
}

// EnsureProjectWithWeixinPlatform ensures the target project exists and has a weixin platform entry.
func EnsureProjectWithWeixinPlatform(opts EnsureProjectWithWeixinOptions) (*EnsureProjectWithWeixinResult, error) {
	configMu.Lock()
	defer configMu.Unlock()

	if ConfigPath == "" {
		return nil, fmt.Errorf("config path not set")
	}
	projectName := strings.TrimSpace(opts.ProjectName)
	if projectName == "" {
		return nil, fmt.Errorf("project name is required")
	}

	data, err := os.ReadFile(ConfigPath)
	if err != nil {
		return nil, fmt.Errorf("read config: %w", err)
	}
	raw := string(data)
	cfg := &Config{}
	if err := toml.Unmarshal(data, cfg); err != nil {
		return nil, fmt.Errorf("parse config: %w", err)
	}

	for i := range cfg.Projects {
		if cfg.Projects[i].Name != projectName {
			continue
		}
		platformIdx := firstWeixinPlatformIndex(cfg.Projects[i].Platforms)
		added := false
		if platformIdx < 0 {
			lines, hadTrailing := splitConfigLines(raw)
			spans := buildRawProjectSpans(lines)
			if i >= len(spans) {
				return nil, fmt.Errorf("project %q located in parsed config but not raw file", projectName)
			}
			insertAt := spans[i].end + 1
			block := make([]string, 0, 7)
			if insertAt > 0 && strings.TrimSpace(lines[insertAt-1]) != "" {
				block = append(block, "")
			}
			block = append(block, "[[projects.platforms]]")
			block = append(block, `type = "weixin"`)
			block = append(block, "")
			block = append(block, "[projects.platforms.options]")
			if insertAt < len(lines) && strings.TrimSpace(lines[insertAt]) != "" {
				block = append(block, "")
			}
			lines = insertLines(lines, insertAt, block)
			if err := writeRawConfig(joinConfigLines(lines, hadTrailing)); err != nil {
				return nil, err
			}
			platformIdx = len(cfg.Projects[i].Platforms)
			added = true
		}
		return &EnsureProjectWithWeixinResult{
			Created:          false,
			AddedPlatform:    added,
			ProjectIndex:     i,
			PlatformAbsIndex: platformIdx,
		}, nil
	}

	newAgent, err := pickAgentTemplateForNewProject(cfg, EnsureProjectWithFeishuOptions{CloneFromProject: opts.CloneFromProject, WorkDir: opts.WorkDir, AgentType: opts.AgentType})
	if err != nil {
		return nil, err
	}
	proj := ProjectConfig{
		Name:      projectName,
		Agent:     newAgent,
		Platforms: []PlatformConfig{{Type: "weixin", Options: map[string]any{}}},
	}
	if proj.Agent.Type == "" {
		proj.Agent.Type = "codex"
	}
	if proj.Agent.Options == nil {
		proj.Agent.Options = map[string]any{}
	}
	workDir := strings.TrimSpace(opts.WorkDir)
	if workDir != "" {
		proj.Agent.Options["work_dir"] = workDir
	}

	lines, hadTrailing := splitConfigLines(raw)
	if len(lines) > 0 && strings.TrimSpace(lines[len(lines)-1]) != "" {
		lines = append(lines, "")
	}
	lines = append(lines, "[[projects]]")
	lines = append(lines, fmt.Sprintf("name = %s", quoteTomlString(proj.Name)))
	lines = append(lines, "")
	lines = append(lines, "[projects.agent]")
	lines = append(lines, fmt.Sprintf("type = %s", quoteTomlString(proj.Agent.Type)))
	lines = append(lines, "")
	lines = append(lines, "[projects.agent.options]")
	if wd, ok := proj.Agent.Options["work_dir"].(string); ok && strings.TrimSpace(wd) != "" {
		lines = append(lines, fmt.Sprintf("work_dir = %s", quoteTomlString(wd)))
	}
	if mode, ok := proj.Agent.Options["mode"].(string); ok && strings.TrimSpace(mode) != "" {
		lines = append(lines, fmt.Sprintf("mode = %s", quoteTomlString(mode)))
	}
	lines = append(lines, "")
	lines = append(lines, "[[projects.platforms]]")
	lines = append(lines, `type = "weixin"`)
	lines = append(lines, "")
	lines = append(lines, "[projects.platforms.options]")
	if err := writeRawConfig(joinConfigLines(lines, hadTrailing)); err != nil {
		return nil, err
	}

	return &EnsureProjectWithWeixinResult{
		Created:          true,
		AddedPlatform:    false,
		ProjectIndex:     len(cfg.Projects),
		PlatformAbsIndex: 0,
	}, nil
}

// SaveWeixinPlatformCredentials updates token (and optional fields) for a project's Weixin platform.
func SaveWeixinPlatformCredentials(opts WeixinCredentialUpdateOptions) (*WeixinCredentialUpdateResult, error) {
	configMu.Lock()
	defer configMu.Unlock()

	if ConfigPath == "" {
		return nil, fmt.Errorf("config path not set")
	}
	if strings.TrimSpace(opts.ProjectName) == "" {
		return nil, fmt.Errorf("project name is required")
	}
	if strings.TrimSpace(opts.Token) == "" {
		return nil, fmt.Errorf("token is required")
	}
	if opts.PlatformIndex < 0 {
		return nil, fmt.Errorf("platform index must be >= 0")
	}

	data, err := os.ReadFile(ConfigPath)
	if err != nil {
		return nil, fmt.Errorf("read config: %w", err)
	}
	raw := string(data)
	cfg := &Config{}
	if err := toml.Unmarshal(data, cfg); err != nil {
		return nil, fmt.Errorf("parse config: %w", err)
	}

	projectIdx := -1
	for i := range cfg.Projects {
		if cfg.Projects[i].Name == opts.ProjectName {
			projectIdx = i
			break
		}
	}
	if projectIdx < 0 {
		return nil, fmt.Errorf("project %q not found", opts.ProjectName)
	}

	proj := &cfg.Projects[projectIdx]
	candidates := make([]int, 0, len(proj.Platforms))
	for i := range proj.Platforms {
		t := strings.ToLower(strings.TrimSpace(proj.Platforms[i].Type))
		if t == "weixin" {
			candidates = append(candidates, i)
		}
	}
	if len(candidates) == 0 {
		return nil, fmt.Errorf("project %q has no weixin platform", opts.ProjectName)
	}

	targetPos := 0
	if opts.PlatformIndex > 0 {
		targetPos = opts.PlatformIndex - 1
	}
	if targetPos < 0 || targetPos >= len(candidates) {
		return nil, fmt.Errorf(
			"platform index %d out of range: project %q has %d weixin platform(s)",
			opts.PlatformIndex, opts.ProjectName, len(candidates),
		)
	}

	absIdx := candidates[targetPos]
	platform := &proj.Platforms[absIdx]
	if platform.Options == nil {
		platform.Options = map[string]any{}
	}

	token := strings.TrimSpace(opts.Token)
	platform.Options["token"] = token

	if u := strings.TrimSpace(opts.BaseURL); u != "" {
		platform.Options["base_url"] = u
	}
	if u := strings.TrimSpace(opts.CDNBaseURL); u != "" {
		platform.Options["cdn_base_url"] = u
	}
	if id := strings.TrimSpace(opts.AccountID); id != "" {
		platform.Options["account_id"] = id
	}

	allowFrom := strings.TrimSpace(stringOption(platform.Options["allow_from"]))
	if opts.SetAllowFromEmpty && strings.TrimSpace(opts.ScannedUserID) != "" {
		allowFrom = mergeAllowFromValue(allowFrom, strings.TrimSpace(opts.ScannedUserID))
		if allowFrom != "" {
			platform.Options["allow_from"] = allowFrom
		}
	}

	lines, hadTrailing := splitConfigLines(raw)
	spans := buildRawProjectSpans(lines)
	if projectIdx >= len(spans) {
		return nil, fmt.Errorf("project %q located in parsed config but not raw file", opts.ProjectName)
	}
	if absIdx >= len(spans[projectIdx].platforms) {
		return nil, fmt.Errorf("weixin platform located in parsed config but not raw file")
	}

	reloadSpan := func() rawPlatformSpan {
		spans = buildRawProjectSpans(lines)
		return spans[projectIdx].platforms[absIdx]
	}
	span := spans[projectIdx].platforms[absIdx]

	if span.optionsStart < 0 {
		insertAt := span.end + 1
		block := make([]string, 0, 4)
		if insertAt > 0 && strings.TrimSpace(lines[insertAt-1]) != "" {
			block = append(block, "")
		}
		block = append(block, "[projects.platforms.options]")
		if insertAt < len(lines) && strings.TrimSpace(lines[insertAt]) != "" {
			block = append(block, "")
		}
		lines = insertLines(lines, insertAt, block)
		span = reloadSpan()
	}

	lines = upsertTomlStringKey(lines, span.optionsStart+1, span.optionsEnd, "token", token)
	span = reloadSpan()

	if u := strings.TrimSpace(opts.BaseURL); u != "" {
		lines = upsertTomlStringKey(lines, span.optionsStart+1, span.optionsEnd, "base_url", u)
		span = reloadSpan()
	}
	if u := strings.TrimSpace(opts.CDNBaseURL); u != "" {
		lines = upsertTomlStringKey(lines, span.optionsStart+1, span.optionsEnd, "cdn_base_url", u)
		span = reloadSpan()
	}
	if id := strings.TrimSpace(opts.AccountID); id != "" {
		lines = upsertTomlStringKey(lines, span.optionsStart+1, span.optionsEnd, "account_id", id)
		span = reloadSpan()
	}
	if opts.SetAllowFromEmpty && strings.TrimSpace(opts.ScannedUserID) != "" {
		lines = upsertTomlStringKey(lines, span.optionsStart+1, span.optionsEnd, "allow_from", allowFrom)
		span = reloadSpan()
	}

	if err := writeRawConfig(joinConfigLines(lines, hadTrailing)); err != nil {
		return nil, err
	}

	return &WeixinCredentialUpdateResult{
		ProjectName:      opts.ProjectName,
		ProjectIndex:     projectIdx,
		PlatformAbsIndex: absIdx,
		AllowFrom:        allowFrom,
	}, nil
}

// agentForNewProject builds a new project's agent table from the agent type the panel sends:
// a plain type, or "acp:<command>". A bare "acp" is refused (core.ErrACPCommandRequired):
// acp.New fails without a command, and one failing agent stops the whole bridge at start.
func agentForNewProject(agentType string) (AgentConfig, error) {
	realType, preset, _ := strings.Cut(strings.TrimSpace(agentType), ":")
	preset = strings.TrimSpace(preset)
	agentOpts := map[string]any{}
	if realType == "acp" {
		if preset == "" {
			return AgentConfig{}, core.ErrACPCommandRequired
		}
		agentOpts["command"] = preset
		agentOpts["display_name"] = preset
	}
	return AgentConfig{Type: realType, Options: agentOpts}, nil
}

func pickAgentTemplateForNewProject(cfg *Config, opts EnsureProjectWithFeishuOptions) (AgentConfig, error) {
	cloneName := strings.TrimSpace(opts.CloneFromProject)
	if cloneName != "" {
		for i := range cfg.Projects {
			if cfg.Projects[i].Name == cloneName {
				return cloneAgentConfig(cfg.Projects[i].Agent), nil
			}
		}
	}
	if agentType := strings.TrimSpace(opts.AgentType); agentType != "" {
		return agentForNewProject(agentType)
	}
	if len(cfg.Projects) > 0 {
		return cloneAgentConfig(cfg.Projects[0].Agent), nil
	}
	return AgentConfig{
		Type:    "codex",
		Options: map[string]any{},
	}, nil
}

func cloneAgentConfig(in AgentConfig) AgentConfig {
	out := AgentConfig{
		Type:    in.Type,
		Options: cloneAnyMap(in.Options),
	}
	if len(in.Providers) > 0 {
		out.Providers = make([]ProviderConfig, len(in.Providers))
		for i := range in.Providers {
			p := ProviderConfig{
				Name:        in.Providers[i].Name,
				APIKey:      in.Providers[i].APIKey,
				BaseURL:     in.Providers[i].BaseURL,
				Model:       in.Providers[i].Model,
				Models:      append([]ProviderModelConfig(nil), in.Providers[i].Models...),
				Thinking:    in.Providers[i].Thinking,
				Env:         cloneStringMap(in.Providers[i].Env),
				Endpoints:   cloneStringMap(in.Providers[i].Endpoints),
				AgentModels: cloneStringMap(in.Providers[i].AgentModels),
			}
			if len(in.Providers[i].AgentModelLists) > 0 {
				p.AgentModelLists = make(map[string][]ProviderModelConfig, len(in.Providers[i].AgentModelLists))
				for k, v := range in.Providers[i].AgentModelLists {
					p.AgentModelLists[k] = append([]ProviderModelConfig(nil), v...)
				}
			}
			if in.Providers[i].Codex != nil {
				p.Codex = &CodexProviderConfig{
					EnvKey:      in.Providers[i].Codex.EnvKey,
					WireAPI:     in.Providers[i].Codex.WireAPI,
					HTTPHeaders: cloneStringMap(in.Providers[i].Codex.HTTPHeaders),
				}
			}
			out.Providers[i] = p
		}
	}
	return out
}

func cloneAnyMap(in map[string]any) map[string]any {
	if in == nil {
		return map[string]any{}
	}
	out := make(map[string]any, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

func cloneStringMap(in map[string]string) map[string]string {
	if in == nil {
		return nil
	}
	out := make(map[string]string, len(in))
	for k, v := range in {
		out[k] = v
	}
	return out
}

// patchProjectAgentOption does a surgical text-level update of a single key
// under [projects.agent.options] for the given project. It preserves all
// comments, unknown fields, and formatting in the config file.
// The caller must hold configMu.
func patchProjectAgentOption(projectName, key, value string) error {
	if ConfigPath == "" {
		return fmt.Errorf("config path not set")
	}
	data, err := os.ReadFile(ConfigPath)
	if err != nil {
		return fmt.Errorf("read config: %w", err)
	}
	out, err := patchProjectAgentOptionText(string(data), projectName, key, value)
	if err != nil {
		return err
	}
	return writeRawConfig(out)
}

// patchProjectAgentOptionText is patchProjectAgentOption on a string: it
// returns raw with the key set, without touching the file.
func patchProjectAgentOptionText(raw, projectName, key, value string) (string, error) {
	cfg := &Config{}
	if err := toml.Unmarshal([]byte(raw), cfg); err != nil {
		return "", fmt.Errorf("parse config: %w", err)
	}

	projectIdx := -1
	for i := range cfg.Projects {
		if cfg.Projects[i].Name == projectName {
			projectIdx = i
			break
		}
	}
	if projectIdx < 0 {
		return "", fmt.Errorf("project %q not found in config", projectName)
	}

	lines, hadTrailing := splitConfigLines(raw)
	spans := buildRawProjectSpans(lines)
	if projectIdx >= len(spans) {
		return "", fmt.Errorf("project %q located in parsed config but not raw file", projectName)
	}
	projSpan := spans[projectIdx]

	if projSpan.agentOptionsStart < 0 {
		// [projects.agent.options] doesn't exist; create it.
		insertAt := projSpan.agentEnd + 1
		if projSpan.agentStart < 0 {
			// [projects.agent] also doesn't exist; insert after [[projects]] header + name line
			insertAt = projSpan.start + 1
			for ln := projSpan.start + 1; ln <= projSpan.end; ln++ {
				if isAnyTableHeader(lines[ln]) {
					insertAt = ln
					break
				}
				insertAt = ln + 1
			}
			block := []string{"", "[projects.agent]", "type = \"claudecode\"", "", "[projects.agent.options]"}
			lines = insertLines(lines, insertAt, block)
		} else {
			block := []string{"", "[projects.agent.options]"}
			lines = insertLines(lines, insertAt, block)
		}
		spans = buildRawProjectSpans(lines)
		projSpan = spans[projectIdx]
	}

	lines = upsertTomlStringKey(lines, projSpan.agentOptionsStart+1, projSpan.agentOptionsEnd, key, value)
	return joinConfigLines(lines, hadTrailing), nil
}

// patchTopLevelField does a surgical text-level update of a single top-level
// key in the config file. The caller must hold configMu.
func patchTopLevelField(key, value string) error {
	if ConfigPath == "" {
		return fmt.Errorf("config path not set")
	}
	data, err := os.ReadFile(ConfigPath)
	if err != nil {
		return fmt.Errorf("read config: %w", err)
	}
	raw := string(data)
	lines, hadTrailing := splitConfigLines(raw)

	// Top-level keys appear before the first section header.
	topEnd := len(lines) - 1
	for i := range lines {
		if isAnyTableHeader(lines[i]) {
			topEnd = i - 1
			break
		}
	}

	for i := 0; i <= topEnd && i < len(lines); i++ {
		if matchTomlStringKey(lines[i], key) {
			lines[i] = replaceTomlStringKeyLine(lines[i], key, value)
			return writeRawConfig(joinConfigLines(lines, hadTrailing))
		}
	}
	// Key not found; insert before the first section header.
	insertAt := topEnd + 1
	if insertAt < 0 {
		insertAt = 0
	}
	lines = insertLines(lines, insertAt, []string{fmt.Sprintf("%s = %s", key, quoteTomlString(value))})
	return writeRawConfig(joinConfigLines(lines, hadTrailing))
}

// patchSectionField does a surgical text-level update of a single key
// under a given [section] in the config file. The caller must hold configMu.
func patchSectionField(section, key, tomlValue string) error {
	if ConfigPath == "" {
		return fmt.Errorf("config path not set")
	}
	data, err := os.ReadFile(ConfigPath)
	if err != nil {
		return fmt.Errorf("read config: %w", err)
	}
	raw := string(data)
	lines, hadTrailing := splitConfigLines(raw)

	sectionStart := -1
	sectionEnd := len(lines) - 1
	header := "[" + section + "]"
	for i := range lines {
		if sectionStart < 0 && matchTableHeader(lines[i], header) {
			sectionStart = i
			continue
		}
		if sectionStart >= 0 && isAnyTableHeader(lines[i]) {
			sectionEnd = i - 1
			break
		}
	}

	if sectionStart < 0 {
		topEnd := len(lines) - 1
		for i := range lines {
			if isAnyTableHeader(lines[i]) {
				topEnd = i - 1
				break
			}
		}
		insertAt := topEnd + 1
		if insertAt < 0 {
			insertAt = 0
		}
		block := []string{"", header, fmt.Sprintf("%s = %s", key, tomlValue)}
		lines = insertLines(lines, insertAt, block)
		return writeRawConfig(joinConfigLines(lines, hadTrailing))
	}

	lines = upsertTomlRawKey(lines, sectionStart+1, sectionEnd, key, tomlValue)
	return writeRawConfig(joinConfigLines(lines, hadTrailing))
}

type rawProjectSpan struct {
	start     int
	end       int
	platforms []rawPlatformSpan

	agentStart        int // [projects.agent] header; -1 if absent
	agentEnd          int // last line before the next header or project end
	agentOptionsStart int // [projects.agent.options] header; -1 if absent
	agentOptionsEnd   int // last line of agent options section
	agentProviders    []rawProviderSpan
}

type rawProviderSpan struct {
	start    int // [[projects.agent.providers]] header
	end      int
	nameLine int // line with name = "..."
}

type rawPlatformSpan struct {
	start        int
	end          int
	typeLine     int
	optionsStart int
	optionsEnd   int
}

func splitConfigLines(raw string) ([]string, bool) {
	if raw == "" {
		return []string{}, false
	}
	hadTrailing := strings.HasSuffix(raw, "\n")
	raw = strings.TrimSuffix(raw, "\n")
	if raw == "" {
		return []string{}, hadTrailing
	}
	return strings.Split(raw, "\n"), hadTrailing
}

func joinConfigLines(lines []string, hadTrailing bool) string {
	out := strings.Join(lines, "\n")
	if hadTrailing || len(lines) > 0 {
		out += "\n"
	}
	return out
}

func buildRawProjectSpans(lines []string) []rawProjectSpan {
	return buildRawOwnerSpans(lines, "projects")
}

func buildRawOwnerSpans(lines []string, table string) []rawProjectSpan {
	projectStarts := make([]int, 0, 4)
	for i := range lines {
		if matchTableHeader(lines[i], "[["+table+"]]") {
			projectStarts = append(projectStarts, i)
		}
	}
	if len(projectStarts) == 0 {
		return nil
	}

	spans := make([]rawProjectSpan, 0, len(projectStarts))
	for i, start := range projectStarts {
		end := len(lines) - 1
		if i+1 < len(projectStarts) {
			end = projectStarts[i+1] - 1
		}
		span := rawProjectSpan{
			start:             start,
			end:               end,
			agentStart:        -1,
			agentEnd:          -1,
			agentOptionsStart: -1,
			agentOptionsEnd:   -1,
		}

		for ln := start + 1; ln <= end; ln++ {
			if matchTableHeader(lines[ln], "[projects.agent]") && !matchTableHeader(lines[ln], "[projects.agent.options]") && !matchTableHeader(lines[ln], "[[projects.agent.providers]]") {
				span.agentStart = ln
				span.agentEnd = end
				for j := ln + 1; j <= end; j++ {
					if isAnyTableHeader(lines[j]) {
						span.agentEnd = j - 1
						break
					}
				}
			}
			if matchTableHeader(lines[ln], "[projects.agent.options]") {
				span.agentOptionsStart = ln
				span.agentOptionsEnd = end
				for j := ln + 1; j <= end; j++ {
					if isAnyTableHeader(lines[j]) {
						span.agentOptionsEnd = j - 1
						break
					}
				}
			}
			if matchTableHeader(lines[ln], "[[projects.agent.providers]]") {
				provSpan := rawProviderSpan{start: ln, end: end, nameLine: -1}
				for j := ln + 1; j <= end; j++ {
					if isAnyTableHeader(lines[j]) {
						provSpan.end = j - 1
						break
					}
				}
				for j := ln + 1; j <= provSpan.end; j++ {
					if matchTomlStringKey(lines[j], "name") {
						provSpan.nameLine = j
						break
					}
				}
				span.agentProviders = append(span.agentProviders, provSpan)
			}
		}

		platformStarts := make([]int, 0, 2)
		for ln := start + 1; ln <= end; ln++ {
			if matchTableHeader(lines[ln], "[["+table+".platforms]]") {
				platformStarts = append(platformStarts, ln)
			}
		}
		for p, pstart := range platformStarts {
			pend := end
			if p+1 < len(platformStarts) {
				pend = platformStarts[p+1] - 1
			}
			ps := rawPlatformSpan{
				start:        pstart,
				end:          pend,
				typeLine:     -1,
				optionsStart: -1,
				optionsEnd:   -1,
			}
			inMainPlatformTable := true
			for ln := pstart + 1; ln <= pend; ln++ {
				if isAnyTableHeader(lines[ln]) {
					inMainPlatformTable = false
				}
				if inMainPlatformTable && ps.typeLine < 0 && matchTomlStringKey(lines[ln], "type") {
					ps.typeLine = ln
				}
				if ps.optionsStart < 0 && matchTableHeader(lines[ln], "["+table+".platforms.options]") {
					ps.optionsStart = ln
					ps.optionsEnd = pend
					for j := ln + 1; j <= pend; j++ {
						if isAnyTableHeader(lines[j]) {
							ps.optionsEnd = j - 1
							break
						}
					}
				}
			}
			span.platforms = append(span.platforms, ps)
		}

		spans = append(spans, span)
	}
	return spans
}

func matchTableHeader(line, header string) bool {
	t := strings.TrimSpace(line)
	if !strings.HasPrefix(t, header) {
		return false
	}
	if len(t) == len(header) {
		return true
	}
	next := t[len(header)]
	return next == ' ' || next == '\t' || next == '#'
}

func isAnyTableHeader(line string) bool {
	t := strings.TrimSpace(line)
	return strings.HasPrefix(t, "[")
}

func matchTomlStringKey(line, key string) bool {
	t := strings.TrimSpace(line)
	if t == "" || strings.HasPrefix(t, "#") || strings.HasPrefix(t, "[") {
		return false
	}
	if !strings.HasPrefix(t, key) {
		return false
	}
	rest := strings.TrimSpace(strings.TrimPrefix(t, key))
	return strings.HasPrefix(rest, "=")
}

func insertLines(lines []string, at int, block []string) []string {
	if at < 0 {
		at = 0
	}
	if at > len(lines) {
		at = len(lines)
	}
	out := make([]string, 0, len(lines)+len(block))
	out = append(out, lines[:at]...)
	out = append(out, block...)
	out = append(out, lines[at:]...)
	return out
}

func upsertTomlStringKey(lines []string, start, end int, key, value string) []string {
	if start < 0 {
		start = 0
	}
	if end >= len(lines) {
		end = len(lines) - 1
	}
	for i := start; i <= end && i < len(lines); i++ {
		if matchTomlStringKey(lines[i], key) {
			lines[i] = replaceTomlStringKeyLine(lines[i], key, value)
			return lines
		}
	}
	insertAt := end + 1
	if insertAt < start {
		insertAt = start
	}
	return insertLines(lines, insertAt, []string{fmt.Sprintf("%s = %s", key, quoteTomlString(value))})
}

func replaceTomlStringKeyLine(line, key, value string) string {
	indent := leadingWhitespace(line)
	comment := extractLineComment(line)
	updated := fmt.Sprintf("%s%s = %s", indent, key, quoteTomlString(value))
	if comment != "" {
		updated += " " + comment
	}
	return updated
}

// upsertTomlRawKey is like upsertTomlStringKey but writes the value literally
// (no quoting). Use for booleans, integers, and pre-formatted values.
func upsertTomlRawKey(lines []string, start, end int, key, rawValue string) []string {
	if start < 0 {
		start = 0
	}
	if end >= len(lines) {
		end = len(lines) - 1
	}
	for i := start; i <= end && i < len(lines); i++ {
		if matchTomlStringKey(lines[i], key) {
			indent := leadingWhitespace(lines[i])
			comment := extractLineComment(lines[i])
			lines[i] = fmt.Sprintf("%s%s = %s", indent, key, rawValue)
			if comment != "" {
				lines[i] += " " + comment
			}
			return lines
		}
	}
	insertAt := end + 1
	if insertAt < start {
		insertAt = start
	}
	return insertLines(lines, insertAt, []string{fmt.Sprintf("%s = %s", key, rawValue)})
}

func quoteTomlString(value string) string {
	return strconv.Quote(value)
}

func leadingWhitespace(s string) string {
	i := 0
	for i < len(s) {
		if s[i] != ' ' && s[i] != '\t' {
			break
		}
		i++
	}
	return s[:i]
}

func extractLineComment(line string) string {
	inQuote := false
	escaped := false
	for i := 0; i < len(line); i++ {
		ch := line[i]
		if escaped {
			escaped = false
			continue
		}
		if ch == '\\' && inQuote {
			escaped = true
			continue
		}
		if ch == '"' {
			inQuote = !inQuote
			continue
		}
		if ch == '#' && !inQuote {
			return strings.TrimSpace(line[i:])
		}
	}
	return ""
}

// ProjectSettingsUpdate carries optional field updates for SaveProjectSettings.
type ProjectSettingsUpdate struct {
	DisplayName       *string
	NameCustomized    *bool
	Language          *string
	AdminFrom         *string
	DisabledCommands  []string
	WorkDir           *string
	Mode              *string
	AgentType         *string
	PlatformAllowFrom map[string]string
	MemberWorkspaces  *bool
	Users             *UsersConfig
}

// SaveProjectSettings persists project-level settings and the global language to config.toml.
func SaveProjectSettings(projectName string, update ProjectSettingsUpdate) error {
	configMu.Lock()
	defer configMu.Unlock()
	if ConfigPath == "" {
		return fmt.Errorf("config path not set")
	}
	data, err := os.ReadFile(ConfigPath)
	if err != nil {
		return fmt.Errorf("read config: %w", err)
	}
	cfg := &Config{}
	if err := toml.Unmarshal(data, cfg); err != nil {
		return fmt.Errorf("parse config: %w", err)
	}

	if update.Language != nil {
		cfg.Language = *update.Language
	}

	for i := range cfg.Projects {
		if cfg.Projects[i].Name != projectName {
			continue
		}
		proj := &cfg.Projects[i]
		oldName := proj.TeamName
		if update.MemberWorkspaces != nil {
			v := *update.MemberWorkspaces
			proj.MemberWorkspaces = &v
		}
		if update.DisplayName != nil {
			proj.TeamName = strings.TrimSpace(*update.DisplayName)
		}
		if update.NameCustomized != nil {
			proj.NameCustomized = update.NameCustomized
		}
		if update.AgentType != nil && *update.AgentType != proj.Agent.Type {
			newType := *update.AgentType
			if proj.NameCustomized != nil && !*proj.NameCustomized && update.DisplayName == nil {
				taken := []string{}
				for _, other := range cfg.Projects {
					if other.Name != projectName {
						n := other.TeamName
						if n == "" {
							n = other.Name
						}
						taken = append(taken, n)
					}
				}
				proj.TeamName = core.NextRoleName(core.AgentDisplayName(newType), taken)
			}
			wd, _ := proj.Agent.Options["work_dir"].(string)
			if wd != "" {
				from, to := core.PersonaFilePath(proj.Agent.Type, wd), core.PersonaFilePath(newType, wd)
				if from != to {
					content, err := os.ReadFile(from)
					if err != nil && !os.IsNotExist(err) {
						return fmt.Errorf("read role instructions: %w", err)
					}
					if err == nil {
						if oldName != "" && oldName != proj.TeamName {
							content = []byte(core.RenamePersonaIdentity(string(content), oldName, proj.TeamName))
						}
						existing, err := os.ReadFile(to)
						if err != nil && !os.IsNotExist(err) {
							return fmt.Errorf("read target role instructions: %w", err)
						}
						if err == nil {
							if err := core.AtomicWriteFile(backupPath(to, time.Now()), existing, 0o644); err != nil {
								return fmt.Errorf("backup target role instructions: %w", err)
							}
							// Keep the target's repository instructions as well as the role persona.
							content = append(append(existing, []byte("\n\n")...), content...)
						}
						if err := core.AtomicWriteFile(to, content, 0o644); err != nil {
							return fmt.Errorf("preserve role instructions: %w", err)
						}
					}
				}
			}
			proj.Agent.Type = newType
			if update.Mode == nil {
				mode := core.DefaultAgentMode(newType)
				update.Mode = &mode
			}
			// Filter out provider_refs incompatible with the new agent type.
			globalByName := make(map[string]ProviderConfig, len(cfg.Providers))
			for _, p := range cfg.Providers {
				globalByName[p.Name] = p
			}
			var compatible []string
			for _, ref := range proj.Agent.ProviderRefs {
				gp, ok := globalByName[ref]
				if !ok {
					continue
				}
				if len(gp.AgentTypes) > 0 && !containsString(gp.AgentTypes, newType) {
					slog.Info("removing incompatible provider ref on agent type change",
						"project", projectName, "provider", ref,
						"provider_agents", gp.AgentTypes, "new_agent", newType)
					continue
				}
				compatible = append(compatible, ref)
			}
			proj.Agent.ProviderRefs = compatible
			// Clear active provider if it was removed.
			if opts := proj.Agent.Options; opts != nil {
				if prov, ok := opts["provider"].(string); ok && prov != "" {
					found := false
					for _, ref := range compatible {
						if ref == prov {
							found = true
							break
						}
					}
					if !found {
						delete(opts, "provider")
					}
				}
			}
		}
		if proj.NameCustomized != nil && proj.TeamName != "" {
			for j := range proj.Platforms {
				platform := &proj.Platforms[j]
				if platform.Type != "cloud_web" {
					continue
				}
				raw, _ := platform.Options["ws_url"].(string)
				u, err := url.Parse(raw)
				if err != nil {
					return fmt.Errorf("role platform URL: %w", err)
				}
				q := u.Query()
				q.Set("name", proj.TeamName)
				u.RawQuery = q.Encode()
				platform.Options["ws_url"] = u.String()
			}
		}
		if update.AdminFrom != nil {
			proj.AdminFrom = *update.AdminFrom
		}
		if update.DisabledCommands != nil {
			proj.DisabledCommands = update.DisabledCommands
		}
		if update.WorkDir != nil || update.Mode != nil {
			if proj.Agent.Options == nil {
				proj.Agent.Options = map[string]any{}
			}
		}
		if update.WorkDir != nil {
			wd := strings.TrimSpace(*update.WorkDir)
			if wd == "" {
				delete(proj.Agent.Options, "work_dir")
			} else {
				proj.Agent.Options["work_dir"] = wd
			}
		}
		if update.Mode != nil {
			mode := strings.TrimSpace(*update.Mode)
			if mode == "" {
				delete(proj.Agent.Options, "mode")
			} else {
				proj.Agent.Options["mode"] = mode
			}
		}
		if update.Users != nil {
			proj.Users = update.Users
		}
		if update.PlatformAllowFrom != nil {
			for j := range proj.Platforms {
				typ := strings.TrimSpace(proj.Platforms[j].Type)
				if typ == "" {
					continue
				}
				platName, _ := proj.Platforms[j].Options["name"].(string)
				af, found := core.LookupPlatformAllowFrom(update.PlatformAllowFrom, strings.TrimSpace(platName), typ)
				if !found {
					continue
				}
				if proj.Platforms[j].Options == nil {
					proj.Platforms[j].Options = map[string]any{}
				}
				proj.Platforms[j].Options["allow_from"] = strings.TrimSpace(af)
			}
		}
		if err := saveConfig(cfg); err != nil {
			return err
		}
		if oldName != proj.TeamName || update.AgentType != nil {
			dataDir := cfg.DataDir
			if dataDir == "" {
				home, err := os.UserHomeDir()
				if err != nil {
					_ = core.AtomicWriteFile(ConfigPath, data, 0o600)
					return fmt.Errorf("resolve setup data directory: %w", err)
				}
				dataDir = ccconnect.DataDir(home)
			}
			snapshot := core.WizardSnapshot{}
			for _, p := range snapshotOf(cfg) {
				snapshot.Projects = append(snapshot.Projects, core.WizardExistingProject{
					Name: p.Name, DisplayName: p.TeamName, AgentType: p.AgentType, WorkDir: p.WorkDir,
					Platforms: p.Platforms, GateURL: p.GateURL, GateFallback: p.GateFallback,
				})
			}
			if err := core.RefreshSetupRoleIdentity(dataDir, snapshot, projectName, oldName); err != nil {
				_ = core.AtomicWriteFile(ConfigPath, data, 0o600)
				return err
			}
		}
		return nil
	}
	return fmt.Errorf("project %q not found", projectName)
}

// GetProjectConfigDetails returns persisted project fields from the config file for the management API.
func GetProjectConfigDetails(projectName string) map[string]any {
	if ConfigPath == "" {
		return nil
	}
	data, err := os.ReadFile(ConfigPath)
	if err != nil {
		return nil
	}
	cfg := &Config{}
	if err := toml.Unmarshal(data, cfg); err != nil {
		return nil
	}
	for _, p := range cfg.Projects {
		if p.Name != projectName {
			continue
		}
		result := map[string]any{}
		if p.NameCustomized != nil {
			result["name_customized"] = *p.NameCustomized
		}
		if p.Agent.Options != nil {
			if wd, ok := p.Agent.Options["work_dir"].(string); ok && strings.TrimSpace(wd) != "" {
				result["work_dir"] = wd
			}
			if mode, ok := p.Agent.Options["mode"].(string); ok && strings.TrimSpace(mode) != "" {
				result["mode"] = mode
			}
		}
		platConfigs := make([]map[string]any, len(p.Platforms))
		for j, plat := range p.Platforms {
			pc := map[string]any{"type": plat.Type}
			if plat.Options != nil {
				if af, ok := plat.Options["allow_from"].(string); ok {
					pc["allow_from"] = af
				}
			}
			platConfigs[j] = pc
		}
		result["platform_configs"] = platConfigs
		if len(p.Agent.ProviderRefs) > 0 {
			result["provider_refs"] = p.Agent.ProviderRefs
		}
		return result
	}
	return nil
}

// SaveProviderRefs updates provider_refs for a project.
func SaveProviderRefs(projectName string, refs []string) error {
	configMu.Lock()
	defer configMu.Unlock()
	if ConfigPath == "" {
		return fmt.Errorf("config path not set")
	}
	data, err := os.ReadFile(ConfigPath)
	if err != nil {
		return fmt.Errorf("read config: %w", err)
	}
	cfg := &Config{}
	if err := toml.Unmarshal(data, cfg); err != nil {
		return fmt.Errorf("parse config: %w", err)
	}
	for i := range cfg.Projects {
		if cfg.Projects[i].Name == projectName {
			cfg.Projects[i].Agent.ProviderRefs = refs
			return saveConfig(cfg)
		}
	}
	return fmt.Errorf("project %q not found", projectName)
}

// RemoveProject removes a project from the config file.
func RemoveProject(projectName string) error {
	configMu.Lock()
	defer configMu.Unlock()
	if ConfigPath == "" {
		return fmt.Errorf("config path not set")
	}
	data, err := os.ReadFile(ConfigPath)
	if err != nil {
		return fmt.Errorf("read config: %w", err)
	}
	cfg := &Config{}
	if err := toml.Unmarshal(data, cfg); err != nil {
		return fmt.Errorf("parse config: %w", err)
	}
	found := false
	for i := range cfg.Projects {
		if cfg.Projects[i].Name == projectName {
			if len(cfg.Projects) == 1 {
				return fmt.Errorf("project %q: %w", projectName, core.ErrLastProject)
			}
			cfg.Projects = append(cfg.Projects[:i], cfg.Projects[i+1:]...)
			found = true
			break
		}
	}
	if !found {
		return fmt.Errorf("project %q: %w", projectName, core.ErrProjectNotFound)
	}
	return saveConfig(cfg)
}

// AddPlatformToProject appends a platform config to a project. The local DSH
// connection can also update its room and always requires an existing project.
// If the project doesn't exist, it is created using agentType and workDir when provided,
// otherwise agent config is cloned from the first existing project when present.
func AddPlatformToProject(projectName string, platform PlatformConfig, workDir, agentType string) error {
	if room, localDSH := platform.Options[core.LocalDSHRoomOption]; localDSH && platform.Type == "cloud_web" {
		_, err := ApplyWizardProjects(func(projects []WizardProjectSnapshot) ([]WizardProjectOptions, error) {
			for _, project := range projects {
				if project.Name != projectName {
					continue
				}
				options := platform.Options
				if existing, hasCloudWeb := project.Platforms[platform.Type]; hasCloudWeb {
					if _, alreadyLocal := existing[core.LocalDSHRoomOption]; !alreadyLocal {
						return nil, core.ErrLocalDSHCloudWebConflict
					}
					options = map[string]any{core.LocalDSHRoomOption: room}
					if name, ok := platform.Options["dsh_member_name"].(string); ok {
						options["dsh_member_name"] = name
					}
				}
				return []WizardProjectOptions{{Name: projectName, PlatformType: platform.Type, Options: options}}, nil
			}
			return nil, fmt.Errorf("local DSH: project %q does not exist", projectName)
		})
		return err
	}

	configMu.Lock()
	defer configMu.Unlock()
	if ConfigPath == "" {
		return fmt.Errorf("config path not set")
	}
	data, err := os.ReadFile(ConfigPath)
	if err != nil {
		return fmt.Errorf("read config: %w", err)
	}
	cfg := &Config{}
	if err := toml.Unmarshal(data, cfg); err != nil {
		return fmt.Errorf("parse config: %w", err)
	}
	if platform.Options == nil {
		platform.Options = map[string]any{}
	}
	for i := range cfg.Projects {
		if cfg.Projects[i].Name == projectName {
			cfg.Projects[i].Platforms = append(cfg.Projects[i].Platforms, platform)
			return saveConfig(cfg)
		}
	}
	agentCfg := AgentConfig{Type: "codex", Options: map[string]any{}}
	at := strings.TrimSpace(agentType)
	if at != "" {
		if agentCfg, err = agentForNewProject(at); err != nil {
			return err
		}
	}
	if len(cfg.Projects) > 0 && at == "" {
		agentCfg = cloneAgentConfig(cfg.Projects[0].Agent)
	}
	wd := strings.TrimSpace(workDir)
	if wd != "" {
		if agentCfg.Options == nil {
			agentCfg.Options = map[string]any{}
		}
		agentCfg.Options["work_dir"] = wd
	}
	cfg.Projects = append(cfg.Projects, ProjectConfig{
		Name:      projectName,
		Agent:     agentCfg,
		Platforms: []PlatformConfig{platform},
	})
	return saveConfig(cfg)
}

func writeRawConfig(content string) error {
	return writeConfigText(formatTOML(content))
}

// writeConfigText atomically persists exact bytes, without formatting the file.
func writeConfigText(content string) error {
	if _, err := ValidateTOML([]byte(content), true); err != nil {
		return err
	}
	dir := filepath.Dir(ConfigPath)
	tmp, err := os.CreateTemp(dir, ".config-*.tmp")
	if err != nil {
		return fmt.Errorf("create temp config: %w", err)
	}
	tmpPath := tmp.Name()
	if _, err := tmp.WriteString(content); err != nil {
		tmp.Close()
		os.Remove(tmpPath)
		return fmt.Errorf("write config: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		os.Remove(tmpPath)
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpPath)
		return err
	}
	return os.Rename(tmpPath, ConfigPath)
}

// FormatConfigFile reads the config file at the given path, formats it, and
// writes it back. It validates the TOML syntax before writing.
func FormatConfigFile(path string) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("read config: %w", err)
	}
	cfg := &Config{}
	if err := toml.Unmarshal(data, cfg); err != nil {
		return fmt.Errorf("invalid TOML: %w", err)
	}
	formatted := formatTOML(string(data))
	if formatted == string(data) {
		return nil
	}
	dir := filepath.Dir(path)
	tmp, err := os.CreateTemp(dir, ".config-*.tmp")
	if err != nil {
		return fmt.Errorf("create temp file: %w", err)
	}
	tmpPath := tmp.Name()
	if _, err := tmp.WriteString(formatted); err != nil {
		tmp.Close()
		os.Remove(tmpPath)
		return fmt.Errorf("write formatted config: %w", err)
	}
	if err := tmp.Sync(); err != nil {
		tmp.Close()
		os.Remove(tmpPath)
		return err
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpPath)
		return err
	}
	return os.Rename(tmpPath, path)
}

// GetGlobalSettings reads global settings from config.toml.
func GetGlobalSettings() map[string]any {
	if ConfigPath == "" {
		return nil
	}
	data, err := os.ReadFile(ConfigPath)
	if err != nil {
		return nil
	}
	cfg := &Config{}
	if err := toml.Unmarshal(data, cfg); err != nil {
		return nil
	}
	result := map[string]any{
		"language":        cfg.Language,
		"attachment_send": cfg.AttachmentSend,
		"log_level":       cfg.Log.Level,
	}
	if cfg.IdleTimeoutMins != nil {
		result["idle_timeout_mins"] = *cfg.IdleTimeoutMins
	} else {
		result["idle_timeout_mins"] = 120
	}
	if cfg.MaxTurnTimeMins != nil {
		result["max_turn_time_mins"] = *cfg.MaxTurnTimeMins
	} else {
		result["max_turn_time_mins"] = 0
	}
	// Display
	result["avatar_style"] = NormalizeAvatarStyle(cfg.Display.AvatarStyle)
	if cfg.Display.ThinkingMessages != nil {
		result["thinking_messages"] = *cfg.Display.ThinkingMessages
	} else {
		result["thinking_messages"] = false
	}
	if cfg.Display.ThinkingMaxLen != nil {
		result["thinking_max_len"] = *cfg.Display.ThinkingMaxLen
	} else {
		result["thinking_max_len"] = 300
	}
	if cfg.Display.ToolMessages != nil {
		result["tool_messages"] = *cfg.Display.ToolMessages
	} else {
		result["tool_messages"] = true
	}
	if cfg.Display.ToolMaxLen != nil {
		result["tool_max_len"] = *cfg.Display.ToolMaxLen
	} else {
		result["tool_max_len"] = 500
	}
	if cfg.Display.HistoryMaxLen != nil {
		result["history_max_len"] = *cfg.Display.HistoryMaxLen
	} else {
		result["history_max_len"] = 1000
	}
	// Stream preview
	spEnabled := true
	if cfg.StreamPreview.Enabled != nil {
		spEnabled = *cfg.StreamPreview.Enabled
	}
	result["stream_preview_enabled"] = spEnabled
	spInterval := 1500
	if cfg.StreamPreview.IntervalMs != nil {
		spInterval = *cfg.StreamPreview.IntervalMs
	}
	result["stream_preview_interval_ms"] = spInterval
	// Rate limit
	rlMax := 20
	if cfg.RateLimit.MaxMessages != nil {
		rlMax = *cfg.RateLimit.MaxMessages
	}
	result["rate_limit_max_messages"] = rlMax
	rlWindow := 60
	if cfg.RateLimit.WindowSecs != nil {
		rlWindow = *cfg.RateLimit.WindowSecs
	}
	result["rate_limit_window_secs"] = rlWindow
	// Queue
	queueMax := 5
	if cfg.Queue.MaxDepth != nil {
		queueMax = *cfg.Queue.MaxDepth
	}
	result["queue_max_depth"] = queueMax
	result["review_simple_role"] = cfg.TeamReview.Simple
	result["review_complex_role"] = cfg.TeamReview.Complex
	result["review_simple_model"] = cfg.TeamReview.SimpleModel
	result["review_complex_model"] = cfg.TeamReview.ComplexModel
	return result
}

// TeamReviewConfig: the role (project name; each role runs its own model) that verifies a
// handback of each tier. Empty = no preference, the usual pick (core/team_task_review.go).
// An unmarked handback is simple; a reviewer escalates with board tier <id> complex.
//
// SimpleModel/ComplexModel: a model ID from that tier's role's model list; the review then runs
// in a fresh session of the role on that model instead of the role's own (user 2026-11-04 13:20
// 「DSH 设置简单/复杂档可直接选模型」). Empty = the role's own model; ignored without a role.
type TeamReviewConfig struct {
	// Disabled: handbacks close as done without dispatching a teammate to verify
	// (user 2026-11-07「关」: matches 10-26「不派审查、不做复核」).
	Disabled     bool   `toml:"disabled,omitempty"`
	Simple       string `toml:"simple,omitempty"`
	Complex      string `toml:"complex,omitempty"`
	SimpleModel  string `toml:"simple_model,omitempty"`
	ComplexModel string `toml:"complex_model,omitempty"`
	// AcceptModels: optional model preference order for workspace handback acceptance turns.
	// The first model offered by the acceptor's backend wins; empty disables the override and
	// falls back to the role's tier/review model selection in core.
	AcceptModels []string `toml:"accept_models,omitempty"`
}

// GlobalSettingsUpdate holds fields to update in global config.
type GlobalSettingsUpdate struct {
	Language           *string `json:"language"`
	AttachmentSend     *string `json:"attachment_send"`
	LogLevel           *string `json:"log_level"`
	IdleTimeoutMins    *int    `json:"idle_timeout_mins"`
	ThinkingMessages   *bool   `json:"thinking_messages"`
	ThinkingMaxLen     *int    `json:"thinking_max_len"`
	ToolMessages       *bool   `json:"tool_messages"`
	ToolMaxLen         *int    `json:"tool_max_len"`
	StreamPreviewOn    *bool   `json:"stream_preview_enabled"`
	StreamPreviewIntMs *int    `json:"stream_preview_interval_ms"`
	RateLimitMax       *int    `json:"rate_limit_max_messages"`
	RateLimitWindow    *int    `json:"rate_limit_window_secs"`
	QueueMaxDepth      *int    `json:"queue_max_depth"`
	ReviewSimpleRole   *string `json:"review_simple_role"`
	ReviewComplexRole  *string `json:"review_complex_role"`
	ReviewSimpleModel  *string `json:"review_simple_model"`
	ReviewComplexModel *string `json:"review_complex_model"`
	AvatarStyle        *string `json:"avatar_style"`
}

// Avatar sets for Display.AvatarStyle.
const (
	AvatarStyleBrand = "brand" // each vendor's own icon (default)
	AvatarStyleChibi = "chibi" // built-in Q-style set
)

// NormalizeAvatarStyle maps an empty or unknown value to the default brand set.
func NormalizeAvatarStyle(v string) string {
	if strings.TrimSpace(v) == AvatarStyleChibi {
		return AvatarStyleChibi
	}
	return AvatarStyleBrand
}

// SaveGlobalSettings persists global settings to config.toml.
func SaveGlobalSettings(u GlobalSettingsUpdate) error {
	configMu.Lock()
	defer configMu.Unlock()
	if ConfigPath == "" {
		return fmt.Errorf("config path not set")
	}
	data, err := os.ReadFile(ConfigPath)
	if err != nil {
		return fmt.Errorf("read config: %w", err)
	}
	cfg := &Config{}
	if err := toml.Unmarshal(data, cfg); err != nil {
		return fmt.Errorf("parse config: %w", err)
	}
	if u.Language != nil {
		cfg.Language = *u.Language
	}
	if u.AttachmentSend != nil {
		cfg.AttachmentSend = *u.AttachmentSend
	}
	if u.LogLevel != nil {
		cfg.Log.Level = *u.LogLevel
	}
	if u.IdleTimeoutMins != nil {
		cfg.IdleTimeoutMins = u.IdleTimeoutMins
	}
	if u.ThinkingMessages != nil {
		cfg.Display.ThinkingMessages = u.ThinkingMessages
	}
	if u.ThinkingMaxLen != nil {
		cfg.Display.ThinkingMaxLen = u.ThinkingMaxLen
	}
	if u.ToolMessages != nil {
		cfg.Display.ToolMessages = u.ToolMessages
	}
	if u.ToolMaxLen != nil {
		cfg.Display.ToolMaxLen = u.ToolMaxLen
	}
	if u.StreamPreviewOn != nil {
		cfg.StreamPreview.Enabled = u.StreamPreviewOn
	}
	if u.StreamPreviewIntMs != nil {
		cfg.StreamPreview.IntervalMs = u.StreamPreviewIntMs
	}
	if u.RateLimitMax != nil {
		cfg.RateLimit.MaxMessages = u.RateLimitMax
	}
	if u.RateLimitWindow != nil {
		cfg.RateLimit.WindowSecs = u.RateLimitWindow
	}
	if u.QueueMaxDepth != nil {
		cfg.Queue.MaxDepth = u.QueueMaxDepth
	}
	if u.ReviewSimpleRole != nil {
		cfg.TeamReview.Simple = strings.TrimSpace(*u.ReviewSimpleRole)
	}
	if u.ReviewComplexRole != nil {
		cfg.TeamReview.Complex = strings.TrimSpace(*u.ReviewComplexRole)
	}
	if u.ReviewSimpleModel != nil {
		cfg.TeamReview.SimpleModel = strings.TrimSpace(*u.ReviewSimpleModel)
	}
	if u.ReviewComplexModel != nil {
		cfg.TeamReview.ComplexModel = strings.TrimSpace(*u.ReviewComplexModel)
	}
	if u.AvatarStyle != nil {
		v := strings.TrimSpace(*u.AvatarStyle)
		if v != AvatarStyleBrand && v != AvatarStyleChibi {
			return fmt.Errorf("avatar_style must be %q or %q", AvatarStyleBrand, AvatarStyleChibi)
		}
		cfg.Display.AvatarStyle = v
	}
	return saveConfig(cfg)
}

// WebSetupResult holds the config values after enabling web admin.
type WebSetupResult struct {
	ManagementPort  int
	ManagementToken string
	BridgePort      int
	BridgeToken     string
	AlreadyEnabled  bool
}

// EnableWebAdmin enables the bridge and management sections in config.toml.
// If already enabled, returns the existing config values without changes.
func EnableWebAdmin(mgmtToken, bridgeToken string) (*WebSetupResult, error) {
	configMu.Lock()
	defer configMu.Unlock()
	if ConfigPath == "" {
		return nil, fmt.Errorf("config path not set")
	}
	data, err := os.ReadFile(ConfigPath)
	if err != nil {
		return nil, fmt.Errorf("read config: %w", err)
	}
	cfg := &Config{}
	if err := toml.Unmarshal(data, cfg); err != nil {
		return nil, fmt.Errorf("parse config: %w", err)
	}

	mgmtEnabled := cfg.Management.Enabled != nil && *cfg.Management.Enabled
	bridgeEnabled := cfg.Bridge.Enabled != nil && *cfg.Bridge.Enabled

	if mgmtEnabled && bridgeEnabled {
		return &WebSetupResult{
			ManagementPort:  orDefault(cfg.Management.Port, 9820),
			ManagementToken: cfg.Management.Token,
			BridgePort:      orDefault(cfg.Bridge.Port, 9810),
			BridgeToken:     cfg.Bridge.Token,
			AlreadyEnabled:  true,
		}, nil
	}

	t := true
	changed := false
	if !mgmtEnabled {
		cfg.Management.Enabled = &t
		if cfg.Management.Port == 0 {
			cfg.Management.Port = 9820
		}
		if cfg.Management.Token == "" {
			cfg.Management.Token = mgmtToken
		}
		if len(cfg.Management.CORSOrigins) == 0 {
			cfg.Management.CORSOrigins = []string{"*"}
		}
		changed = true
	}
	if !bridgeEnabled {
		cfg.Bridge.Enabled = &t
		if cfg.Bridge.Port == 0 {
			cfg.Bridge.Port = 9810
		}
		if cfg.Bridge.Token == "" {
			cfg.Bridge.Token = bridgeToken
		}
		if len(cfg.Bridge.CORSOrigins) == 0 {
			cfg.Bridge.CORSOrigins = []string{"*"}
		}
		changed = true
	}

	if changed {
		if err := saveConfig(cfg); err != nil {
			return nil, fmt.Errorf("save config: %w", err)
		}
	}

	return &WebSetupResult{
		ManagementPort:  orDefault(cfg.Management.Port, 9820),
		ManagementToken: cfg.Management.Token,
		BridgePort:      orDefault(cfg.Bridge.Port, 9810),
		BridgeToken:     cfg.Bridge.Token,
		AlreadyEnabled:  false,
	}, nil
}

func orDefault(v, d int) int {
	if v == 0 {
		return d
	}
	return v
}

// AgentIdentityEnabled reports whether the bridge prepends its per-turn
// identity block. Default true; set inject_agent_identity = false for a
// project whose persona file already states who it is.
func (p ProjectConfig) AgentIdentityEnabled() bool {
	if p.InjectAgentIdentity != nil {
		return *p.InjectAgentIdentity
	}
	return true
}
