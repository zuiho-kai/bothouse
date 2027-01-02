package core

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// ProjectUsersUpdate carries validated role configuration for SaveProjectSettings.
type ProjectUsersUpdate struct {
	DefaultRole string
	Roles       []RoleInput
}

// ProjectSettingsUpdate is passed to SetSaveProjectSettings to persist management API PATCH fields.
// The implementation (typically in cmd/cc-connect) maps this to config.ProjectSettingsUpdate.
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
	Users             *ProjectUsersUpdate
}

// ManagementServer provides an HTTP REST API for external management tools
// (web dashboards, TUI clients, GUI desktop apps, Mac tray apps, etc.).
type ManagementServer struct {
	usageLedger    *UsageLedger
	usageImporter  *UsageImporter
	port           int
	host           string // "" = this machine only (LocalListenHost)
	token          string
	corsOrigins    []string
	server         *http.Server
	startedAt      time.Time
	roleEvents     *roleEventBroker
	roleBindingsMu sync.Mutex
	inboxMu        sync.Mutex
	reviewMu       sync.Mutex
	reviewDispatch func(ReviewDispatchPacket) error

	mu      sync.RWMutex
	engines map[string]*Engine // project name → engine

	cronScheduler      *CronScheduler
	wikiSubScript      string // sub-wiki.sh of the agent.closed hook, for the wizard (core/setup_wiki.go)
	defaultWikiDir     string // optional explicit wiki root for memory pending/forget endpoints
	timerScheduler     *TimerScheduler
	heartbeatScheduler *HeartbeatScheduler
	bridgeServer       *BridgeServer
	imageGen           *ImageGenerator // opt-in 生图 (#150 item c); nil when [image_gen] is off
	dshProxyOnce       sync.Once
	dshProxy           *dshProxy // /dsh/ channels-page proxy (management_dsh_proxy.go)

	// stopCtx is cancelled in Stop() before Shutdown() so that long-lived request
	// handlers (e.g. the SSE /roles/events stream) notice the shutdown signal and
	// return promptly instead of waiting for the 5-second Shutdown timeout (#1726).
	stopCtx    context.Context
	stopCancel context.CancelFunc

	setupFeishuSave      func(req FeishuSetupSaveRequest) error
	accountHomeSave      func(project, option, dir string) error // #2230: keeps a switched account in config.toml
	setupWeixinSave      func(req WeixinSetupSaveRequest) error
	addPlatformToProject func(projectName, platType string, opts map[string]any, workDir, agentType string) error
	hotLoad              func() HotLoadResult    // starts the projects in config.toml that are not running yet
	hotRemove            func(name string) error // stops a running project removed from config.toml
	removeProject        func(projectName string) error
	saveProjectSettings  func(projectName string, update ProjectSettingsUpdate) error
	getProjectConfig     func(projectName string) map[string]any
	saveProviderRefs     func(projectName string, refs []string) error
	getQQSettings        func(string) (*QQSettings, error)
	saveQQSettings       func(string, QQSettingsUpdate) ([]string, error)
	// Official QQ Bot (platform type "qqbot"), #710 件 5: its own panel, because
	// the OneBot settings above and this one share no options.
	getQQBotSettings   func(string) (*QQBotSettings, error)
	saveQQBotSettings  func(string, QQBotSettingsUpdate) ([]string, error)
	configFilePath     string
	getGlobalSettings  func() map[string]any
	saveGlobalSettings func(map[string]any) error
	getAutostart       func() (AutostartInfo, error)
	setAutostart       func(bool) (AutostartInfo, error)

	// featureList / featureSet: the 功能开关 page (management_features.go)
	featureList func() (FeatureList, error)
	featureSet  func(project, key string, on bool) (bool, error)

	// petControl* / the plugin page's 开启桌宠 (management_pet_control.go)
	petControlStatus  func() PetControlStatus
	petControl        func(action string) error
	petControlSetSize func(role string, size int) error

	// Global provider callbacks (set by cmd/cc-connect)
	listGlobalProviders  func() ([]GlobalProviderInfo, error)
	addGlobalProvider    func(GlobalProviderInfo) error
	updateGlobalProvider func(name string, info GlobalProviderInfo) error
	removeGlobalProvider func(name string) error
	fetchPresets         func() (*ProviderPresetsResponse, error)
	fetchSkillPresets    func() (*SkillPresetsResponse, error)
	downloadSkillPreset  func(string) (string, error)

	// cc-switch migration callback
	listCCSwitchProviders func() ([]CCSwitchProviderInfo, error)

	// setup wizard (setup_wizard.go)
	wizardStore    WizardStore
	wizardDataDir  string
	dshWikiImports sync.WaitGroup

	// 接入应用 (#150): config.toml module states, wired by cmd/cc-connect
	// (management_modules.go). nil = no config read, every row shows not_configured.
	platformModules  func() map[string]PlatformModule
	livestreamModels LivestreamModelActions
	rooms            RoomActions
	// 插件 (#150 第 b 项): what config.toml allows for installs, wired by cmd/cc-connect
	// (plugin_spec.go). nil = registry-only, npm's own registry.
	pluginInstallPolicy func() PluginInstallPolicy

	// key requests (management_key_request.go): "bothouse provider ask-key"
	keyReqOnce         sync.Once
	keyReqs            *keyRequestRegistry
	keyRequestOpener   func(path string)
	saveProviderAPIKey func(project, provider, apiKey string) error
	saveAgentEnv       func(project, key, value string) error // DSH roles: config.SaveAgentEnv
	secretDataDir      string                                 // where "bothouse secret ask" stores values (secret_store.go)

	// config runtime hash/drift tracking & pre-reload schema validation
	configState     *ConfigRuntimeState
	configValidator func(path string) error
}

// setupMgmtHandover is the setup wizard's management server when the roles continue in the same
// process (#3218): the wizard hands it over instead of stopping it, so the channel page never loses
// the API while a first apply starts the roles. main.go adopts it once and keeps serving on the port.
var setupMgmtHandover atomic.Pointer[ManagementServer]

// HandOverSetupManagementServer keeps the wizard's management server for the process that starts the
// roles right after it (see TakeSetupManagementServer). Only meaningful in setup mode.
func HandOverSetupManagementServer(m *ManagementServer) { setupMgmtHandover.Store(m) }

// TakeSetupManagementServer returns the handed-over wizard server once, or nil when the process
// starts roles without a wizard in front of it.
func TakeSetupManagementServer() *ManagementServer { return setupMgmtHandover.Swap(nil) }

// NewManagementServer creates a new management API server.
func NewManagementServer(port int, token string, corsOrigins []string) *ManagementServer {
	m := &ManagementServer{
		port:        port,
		token:       token,
		corsOrigins: corsOrigins,
		engines:     make(map[string]*Engine),
		startedAt:   time.Now(),
		roleEvents:  newRoleEventBroker(),
		configState: NewConfigRuntimeState(),
	}
	m.reviewDispatch = m.deliverReviewNotes
	return m
}

// SetHost sets the listen address ("" or "127.0.0.1" = this machine only, "0.0.0.0" = all
// interfaces, or one real address such as a Tailscale IP); see LocalListenHost.
func (m *ManagementServer) SetHost(host string) { m.host = host }

// SetAccountHomeSave sets how an account switch is kept in config.toml (#2230).
func (m *ManagementServer) SetAccountHomeSave(fn func(project, option, dir string) error) {
	m.accountHomeSave = fn
}

func (m *ManagementServer) RegisterEngine(name string, e *Engine) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.engines[name] = e
	e.roleEvents.Store(m.roleEvents)
}

func (m *ManagementServer) SetCronScheduler(cs *CronScheduler)           { m.cronScheduler = cs }
func (m *ManagementServer) SetWikiSubScript(p string)                    { m.wikiSubScript = p }
func (m *ManagementServer) SetTimerScheduler(ts *TimerScheduler)         { m.timerScheduler = ts }
func (m *ManagementServer) SetHeartbeatScheduler(hs *HeartbeatScheduler) { m.heartbeatScheduler = hs }
func (m *ManagementServer) SetBridgeServer(bs *BridgeServer)             { m.bridgeServer = bs }

func (m *ManagementServer) ensureConfigState() *ConfigRuntimeState {
	if m.configState == nil {
		m.configState = NewConfigRuntimeState()
	}
	return m.configState
}

// SetAppliedConfigHash records the SHA-256 hash of the configuration currently applied in memory.
func (m *ManagementServer) SetAppliedConfigHash(hash string) {
	m.ensureConfigState().SetAppliedHash(hash)
}

// SetConfigValidator sets a schema pre-validator executed before /api/v1/reload applies config changes.
func (m *ManagementServer) SetConfigValidator(fn func(path string) error) {
	m.mu.Lock()
	m.configValidator = fn
	m.mu.Unlock()
}

// RecordConfigReload updates the applied config hash and pending-restart keys after a reload.
func (m *ManagementServer) RecordConfigReload(hash string, pendingRestart []string) {
	m.ensureConfigState().RecordReloadSuccess(hash, pendingRestart)
}

// RecordConfigReloadError records the latest config validation or reload failure without mutating running state.
func (m *ManagementServer) RecordConfigReloadError(errMsg string) {
	m.ensureConfigState().RecordReloadError(errMsg)
}

// ClearConfigReloadError clears any previously recorded config watcher load error.
func (m *ManagementServer) ClearConfigReloadError() {
	m.ensureConfigState().ClearReloadError()
}

// ConfigStateSnapshot returns the current saved vs applied config hash and drift state.
func (m *ManagementServer) ConfigStateSnapshot() ConfigStateSnapshot {
	m.mu.RLock()
	cfgPath := m.configFilePath
	m.mu.RUnlock()
	return m.ensureConfigState().Snapshot(cfgPath)
}
func (m *ManagementServer) SetSetupFeishuSave(fn func(FeishuSetupSaveRequest) error) {
	m.setupFeishuSave = fn
}
func (m *ManagementServer) SetSetupWeixinSave(fn func(WeixinSetupSaveRequest) error) {
	m.setupWeixinSave = fn
}

// HotLoadResult: what one hot load did. Added: projects now online. Failed: project name → why it
// did not come online (nothing of it is left running). Error: the load as a whole did not run.
//
// The setup wizard's save fills the rest: Removed are failed roles it added and took back out of
// config.toml (RollbackError: why that did not work); RestartKeys ("<project>: <option>") and
// ReloadError say why the running roles still need a restart.
type HotLoadResult struct {
	Added         []string          `json:"projects_added"`
	Failed        map[string]string `json:"projects_failed,omitempty"`
	Error         string            `json:"hot_load_error,omitempty"`
	Removed       []string          `json:"projects_removed,omitempty"`
	RollbackError string            `json:"rollback_error,omitempty"`
	RestartKeys   []string          `json:"restart_keys,omitempty"`
	ReloadError   string            `json:"reload_error,omitempty"`
}

// SetHotLoadFunc wires /reload and the setup wizard's save to start projects that were added to
// config.toml while the service runs (cmd/cc-connect projectRuntime.HotLoad).
func (m *ManagementServer) SetHotLoadFunc(fn func() HotLoadResult) {
	m.hotLoad = fn
}

// Errors a project remover (SetRemoveProject) wraps so DELETE /projects/{name} answers 404 / 409.
var (
	ErrProjectNotFound = errors.New("project not found")
	// a config without [[projects]] fails to load, so the service would not start again
	ErrLastProject = errors.New("the last project cannot be removed: config.toml needs at least one [[projects]] entry")
)

// SetHotRemoveFunc wires DELETE /projects/{name} to stop the removed project without a restart
// (cmd/cc-connect projectRuntime.HotRemove).
func (m *ManagementServer) SetHotRemoveFunc(fn func(name string) error) {
	m.hotRemove = fn
}

func (m *ManagementServer) SetAddPlatformToProject(fn func(string, string, map[string]any, string, string) error) {
	m.addPlatformToProject = fn
}

func (m *ManagementServer) SetRemoveProject(fn func(string) error) {
	m.removeProject = fn
}

func (m *ManagementServer) SetConfigFilePath(path string) {
	m.configFilePath = path
}

func (m *ManagementServer) SetSaveProjectSettings(fn func(string, ProjectSettingsUpdate) error) {
	m.saveProjectSettings = fn
}

func (m *ManagementServer) SetGetProjectConfig(fn func(string) map[string]any) {
	m.getProjectConfig = fn
}

func (m *ManagementServer) SetSaveProviderRefs(fn func(string, []string) error) {
	m.saveProviderRefs = fn
}

func (m *ManagementServer) SetGetGlobalSettings(fn func() map[string]any) {
	m.getGlobalSettings = fn
}

func (m *ManagementServer) SetSaveGlobalSettings(fn func(map[string]any) error) {
	m.saveGlobalSettings = fn
}

// GlobalProviderInfo is the wire type for global provider CRUD in the management API.
type GlobalProviderInfo struct {
	Name       string            `json:"name"`
	APIKey     string            `json:"api_key,omitempty"`
	BaseURL    string            `json:"base_url,omitempty"`
	Model      string            `json:"model,omitempty"`
	Thinking   string            `json:"thinking,omitempty"`
	Env        map[string]string `json:"env,omitempty"`
	AgentTypes []string          `json:"agent_types,omitempty"`
	Models     []struct {
		Model string `json:"model"`
		Alias string `json:"alias,omitempty"`
	} `json:"models,omitempty"`
	Endpoints       map[string]string             `json:"endpoints,omitempty"`
	AgentModels     map[string]string             `json:"agent_models,omitempty"`
	AgentModelLists map[string][]GlobalModelEntry `json:"agent_model_lists,omitempty"`
	Codex           *GlobalCodexConfig            `json:"codex,omitempty"`
	Missing         []string                      `json:"missing,omitempty"`
	Incomplete      bool                          `json:"incomplete,omitempty"`
}

// GlobalModelEntry is a model entry inside AgentModelLists.
type GlobalModelEntry struct {
	Model string `json:"model"`
	Alias string `json:"alias,omitempty"`
}

// GlobalCodexConfig holds Codex-specific provider settings for the management API.
type GlobalCodexConfig struct {
	WireAPI     string            `json:"wire_api,omitempty"`
	HTTPHeaders map[string]string `json:"http_headers,omitempty"`
}

func providerConfigHasModel(p ProviderConfig) bool {
	if strings.TrimSpace(p.Model) != "" {
		return true
	}
	for _, m := range p.Models {
		if strings.TrimSpace(m.Name) != "" {
			return true
		}
	}
	return false
}

func providerConfigEffective(p ProviderConfig) bool {
	return strings.TrimSpace(p.APIKey) != "" || strings.TrimSpace(p.BaseURL) != "" ||
		providerConfigHasModel(p) || strings.TrimSpace(p.Thinking) != "" ||
		len(p.Env) > 0 || strings.TrimSpace(p.CodexWireAPI) != "" ||
		len(p.CodexHTTPHeaders) > 0 || strings.TrimSpace(p.APIFormat) != ""
}

func providerConfigMissing(p ProviderConfig) []string {
	var missing []string
	if strings.TrimSpace(p.APIKey) == "" {
		missing = append(missing, "api_key")
	}
	if strings.TrimSpace(p.BaseURL) == "" {
		missing = append(missing, "base_url")
	}
	if !providerConfigHasModel(p) {
		missing = append(missing, "model")
	}
	return missing
}

func nonEmptyStringMapValue(values map[string]string) bool {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return true
		}
	}
	return false
}

func globalProviderHasModel(g GlobalProviderInfo) bool {
	if strings.TrimSpace(g.Model) != "" || nonEmptyStringMapValue(g.AgentModels) {
		return true
	}
	for _, m := range g.Models {
		if strings.TrimSpace(m.Model) != "" {
			return true
		}
	}
	for _, list := range g.AgentModelLists {
		for _, m := range list {
			if strings.TrimSpace(m.Model) != "" {
				return true
			}
		}
	}
	return false
}

func globalProviderEffective(g GlobalProviderInfo) bool {
	return strings.TrimSpace(g.APIKey) != "" || strings.TrimSpace(g.BaseURL) != "" ||
		globalProviderHasModel(g) || strings.TrimSpace(g.Thinking) != "" || len(g.Env) > 0 ||
		nonEmptyStringMapValue(g.Endpoints) ||
		(g.Codex != nil && (strings.TrimSpace(g.Codex.WireAPI) != "" || len(g.Codex.HTTPHeaders) > 0))
}

func globalProviderMissing(g GlobalProviderInfo) []string {
	var missing []string
	if strings.TrimSpace(g.APIKey) == "" {
		missing = append(missing, "api_key")
	}
	if strings.TrimSpace(g.BaseURL) == "" && !nonEmptyStringMapValue(g.Endpoints) {
		missing = append(missing, "base_url")
	}
	if !globalProviderHasModel(g) {
		missing = append(missing, "model")
	}
	return missing
}

func incompleteProviderMessage(name string) string {
	return fmt.Sprintf("incomplete provider %q: configure at least one provider-specific setting (for example api_key, base_url, model, endpoint, or env) before saving, linking, or activating it", name)
}

func (m *ManagementServer) SetListGlobalProviders(fn func() ([]GlobalProviderInfo, error)) {
	m.listGlobalProviders = fn
}
func (m *ManagementServer) SetAddGlobalProvider(fn func(GlobalProviderInfo) error) {
	m.addGlobalProvider = fn
}
func (m *ManagementServer) SetUpdateGlobalProvider(fn func(string, GlobalProviderInfo) error) {
	m.updateGlobalProvider = fn
}
func (m *ManagementServer) SetRemoveGlobalProvider(fn func(string) error) {
	m.removeGlobalProvider = fn
}
func (m *ManagementServer) SetFetchPresets(fn func() (*ProviderPresetsResponse, error)) {
	m.fetchPresets = fn
}
func (m *ManagementServer) SetFetchSkillPresets(fn func() (*SkillPresetsResponse, error)) {
	m.fetchSkillPresets = fn
}
func (m *ManagementServer) SetListCCSwitchProviders(fn func() ([]CCSwitchProviderInfo, error)) {
	m.listCCSwitchProviders = fn
}

// CCSwitchProviderInfo represents a provider read from the cc-switch database.
type CCSwitchProviderInfo struct {
	Name      string `json:"name"`
	AppType   string `json:"app_type"`
	APIKey    string `json:"api_key,omitempty"`
	BaseURL   string `json:"base_url,omitempty"`
	Model     string `json:"model,omitempty"`
	IsCurrent bool   `json:"is_current"`
}

func (m *ManagementServer) Start() {
	mux := http.NewServeMux()
	handler := m.buildHandler(mux)

	stopCtx, stopCancel := context.WithCancel(context.Background())
	m.stopCtx = stopCtx
	m.stopCancel = stopCancel

	ln, err := net.Listen("tcp", net.JoinHostPort(LocalListenHost(m.host), strconv.Itoa(m.port)))
	if err != nil {
		slog.Error("management api listen failed", "error", err)
		return
	}
	// Update m.port to the actual bound port (important when port=0 lets the OS pick).
	m.port = ln.Addr().(*net.TCPAddr).Port

	m.server = &http.Server{
		Addr:    ln.Addr().String(),
		Handler: handler,
		// BaseContext lets Stop() cancel all in-flight request contexts immediately
		// so that long-lived handlers (e.g. SSE /roles/events) return before the
		// Shutdown timeout fires (#1726).
		BaseContext: func(_ net.Listener) context.Context { return stopCtx },
	}
	observeManagementConnections(m.server)
	go func() {
		err := m.server.Serve(ln)
		slog.Info("management api serve exited", "pid", os.Getpid(), "error", err)
		if err != nil && err != http.ErrServerClosed {
			slog.Error("management api server error", "error", err)
		}
	}()
	activeMgmt.Store(m)
	slog.Info("management api started", "port", m.port)
}

func (m *ManagementServer) buildHandler(mux *http.ServeMux) http.Handler {
	prefix := "/api/v1"

	mux.HandleFunc(prefix+"/usage/", m.wrap(m.handleUsage))
	mux.HandleFunc(prefix+"/team/board", m.wrap(m.handleTeamBoard)) // desktop pet 待办 (management_team_board.go)
	mux.HandleFunc(prefix+"/team/inbox", m.wrap(m.handleInbox))     // panel inbox: questions and permission prompts (management_inbox.go)
	mux.HandleFunc(prefix+"/team/inbox/answer", m.wrap(m.handleInboxAnswer))
	mux.HandleFunc(prefix+"/team/inbox/seen", m.wrap(m.handleInboxSeen))
	m.registerReviewRoutes(mux, prefix)
	mux.HandleFunc(prefix+"/key-requests", m.wrap(m.handleKeyRequests)) // provider ask-key (management_key_request.go)
	mux.HandleFunc(prefix+"/key-requests/", m.wrap(m.handleKeyRequestAction))

	// System
	mux.HandleFunc(prefix+"/version", m.handlePublicVersion)
	mux.HandleFunc(prefix+"/status", m.wrap(m.handleStatus))
	mux.HandleFunc(prefix+"/next", m.wrap(m.handleNext))
	mux.HandleFunc(prefix+"/next/verdict", m.wrap(m.handleNext))
	mux.HandleFunc(prefix+"/next/revisions", m.wrap(m.handleNext))
	mux.HandleFunc(prefix+"/activity", m.wrap(m.handleActivity))
	mux.HandleFunc(prefix+"/restart", m.wrap(m.handleRestart))
	mux.HandleFunc(prefix+"/update", m.wrap(m.handleUpdate))
	mux.HandleFunc(prefix+"/update/apply", m.wrap(m.handleUpdateApply))
	mux.HandleFunc(prefix+"/update/ack", m.wrap(m.handleUpdateAck))
	mux.HandleFunc(prefix+"/reload", m.wrap(m.handleReload))
	mux.HandleFunc(prefix+"/stop", m.wrap(m.handleAtomicStop))
	mux.HandleFunc(prefix+"/stop/holds", m.wrap(m.handleStopHolds))
	mux.HandleFunc(prefix+"/stop/resume", m.wrap(m.handleStopResume))
	mux.HandleFunc(prefix+"/bot-loop/status", m.wrap(m.handleBotLoopStatus))
	mux.HandleFunc(prefix+"/bot-loop/reset", m.wrap(m.handleBotLoopReset))
	mux.HandleFunc(prefix+"/config", m.wrap(m.handleConfig))
	mux.HandleFunc(prefix+"/settings", m.wrap(m.handleGlobalSettings))
	mux.HandleFunc(prefix+"/features", m.wrap(m.handleFeatures))   // 功能开关 (management_features.go)
	mux.HandleFunc(prefix+"/isolation", m.wrap(m.handleIsolation)) // 频道隔离 (management_isolation.go)
	mux.HandleFunc(prefix+"/autostart", m.wrap(m.handleAutostart))

	// Agents & Platforms (registry)
	mux.HandleFunc(prefix+"/agents", m.wrap(m.handleAgents))

	// 接入应用 (#150): which chat apps are wired, and where each one is added
	mux.HandleFunc(prefix+"/modules", m.wrap(m.handleModules))
	mux.HandleFunc(prefix+"/livestreams/status", m.wrap(m.handleLivestreamStatus))
	mux.HandleFunc(prefix+"/livestreams/refresh", m.wrap(m.handleLivestreamRefresh))
	mux.HandleFunc(prefix+"/livestreams/rooms", m.wrap(m.handleRooms))
	mux.HandleFunc(prefix+"/livestreams/model", m.wrap(m.handleLivestreamModel))

	// Projects
	mux.HandleFunc(prefix+"/projects", m.wrap(m.handleProjects))
	mux.HandleFunc(prefix+"/projects/", m.wrap(m.handleProjectRoutes))

	// 插件 (#150 第 b 项): the DSH profile's own bundles — list, add, switch on/off, remove
	mux.HandleFunc(prefix+"/plugins", m.wrap(m.handlePlugins))
	mux.HandleFunc(prefix+"/plugins/role-bindings", m.wrap(m.handleRoleBindings))
	mux.HandleFunc(prefix+"/plugins/install", m.wrap(m.handlePluginsInstall))
	mux.HandleFunc(prefix+"/plugins/inspect", m.wrap(m.handlePluginsInspect))
	mux.HandleFunc(prefix+"/plugins/switch", m.wrap(m.handlePluginsSwitch))
	// 插件卸载 (#1377): 锁内直接调 DSH 的 runProfilePnpm（不是会自己抢同一把锁的 `dsh plugin remove`），
	// 卸载前三道前置检查（内置层、link 层、被依赖）
	mux.HandleFunc(prefix+"/plugins/uninstall", m.wrap(m.handlePluginsUninstall))
	// 插件配置 (#150 ②a): 一份插件自己的 config，读出来改完存回 profile 的 patch
	mux.HandleFunc(prefix+"/plugins/config", m.wrap(m.handlePluginsConfig))
	// 形象包适配 (#416): 读本机形象包与素材文件
	mux.HandleFunc(prefix+"/plugins/pets", m.wrap(m.handlePetPacks))
	mux.HandleFunc(prefix+"/plugins/pets/asset", m.wrap(m.handlePetAsset))
	mux.HandleFunc(prefix+"/plugins/pets/fetch", m.wrap(m.handlePetFetch))
	// 桌宠开关 (#3091): the plugin page starts/stops the desktop pet and resizes a member's pet
	mux.HandleFunc(prefix+"/plugins/pet", m.wrap(m.handlePetControl))
	mux.HandleFunc(prefix+"/plugins/pet/size", m.wrap(m.handlePetSize))

	// Cron (global)
	mux.HandleFunc(prefix+"/cron", m.wrap(m.handleCron))
	mux.HandleFunc(prefix+"/cron/", m.wrap(m.handleCronByID))
	mux.HandleFunc(prefix+"/timer", m.wrap(m.handleTimers)) // one-shot timers, global tasks page (management_timer.go)
	mux.HandleFunc(prefix+"/timer/routes", m.wrap(m.handleTimerRoutes))
	mux.HandleFunc(prefix+"/timer/", m.wrap(m.handleTimerByID)) // DELETE /timer/<id>

	// Setup (QR onboarding for feishu/weixin)
	mux.HandleFunc(prefix+"/setup/feishu/begin", m.wrap(m.handleSetupFeishuBegin))
	mux.HandleFunc(prefix+"/setup/feishu/poll", m.wrap(m.handleSetupFeishuPoll))
	mux.HandleFunc(prefix+"/setup/feishu/save", m.wrap(m.handleSetupFeishuSave))
	mux.HandleFunc(prefix+"/setup/weixin/begin", m.wrap(m.handleSetupWeixinBegin))
	mux.HandleFunc(prefix+"/setup/weixin/poll", m.wrap(m.handleSetupWeixinPoll))
	mux.HandleFunc(prefix+"/setup/weixin/save", m.wrap(m.handleSetupWeixinSave))

	// Setup wizard (conest): local CLIs, API×CLI matrix, Discord/Feishu pickers, 自建平台 (cloud_web) local hub + test, jev test, one-shot apply
	mux.HandleFunc(prefix+"/setup/twitch/begin", m.wrap(m.handleSetupTwitchBegin))
	mux.HandleFunc(prefix+"/setup/twitch/status", m.wrap(m.handleSetupTwitchStatus))
	mux.HandleFunc(prefix+"/setup/dsh/status", m.wrap(m.handleSetupDSHStatus))
	mux.HandleFunc(prefix+"/setup/dsh/install", m.wrap(m.handleSetupDSHInstall))
	mux.HandleFunc(prefix+"/setup/dsh/configure", traceDSHRequest(m.wrap(m.handleSetupDSHConfigure)))
	mux.HandleFunc(prefix+"/setup/dsh/api", m.wrap(m.handleSetupDSHAPI))
	mux.HandleFunc(prefix+"/setup/dsh/open", traceDSHRequest(m.wrap(m.handleSetupDSHOpen)))
	mux.HandleFunc(prefix+"/setup/dsh/open-desktop", m.wrap(m.handleSetupDSHOpenDesktop))
	mux.HandleFunc(prefix+"/setup/channel-page", m.wrap(m.handleSetupChannelPage))
	mux.HandleFunc(prefix+"/setup/state", m.wrap(m.handleSetupState))
	mux.HandleFunc(prefix+"/setup/clis", m.wrap(m.handleSetupCLIs))
	mux.HandleFunc(prefix+"/setup/cli/supported", m.wrap(m.handleSetupCLISupported))
	mux.HandleFunc(prefix+"/setup/cli/install", m.wrap(m.handleSetupCLIInstall))
	mux.HandleFunc(prefix+"/setup/cli/login", m.wrap(m.handleSetupCLILogin))
	mux.HandleFunc(prefix+"/setup/matrix", m.wrap(m.handleSetupMatrix))
	mux.HandleFunc(prefix+"/setup/personas", m.wrap(m.handleSetupPersonas))
	mux.HandleFunc(prefix+"/setup/persona", m.wrap(m.handleSetupPersona))
	mux.HandleFunc(prefix+"/setup/discord/bots", m.wrap(m.handleSetupDiscordBots))
	mux.HandleFunc(prefix+"/setup/discord/check", m.wrap(m.handleSetupDiscordCheck))
	mux.HandleFunc(prefix+"/setup/discord/channels", m.wrap(m.handleSetupDiscordChannels))
	mux.HandleFunc(prefix+"/setup/feishu/chats", m.wrap(m.handleSetupFeishuChats))
	mux.HandleFunc(prefix+"/setup/cloudweb/local", m.wrap(m.handleSetupCloudWebLocal))
	mux.HandleFunc(prefix+"/setup/cloudweb/start", m.wrap(m.handleSetupCloudWebStart))
	mux.HandleFunc(prefix+"/setup/cloudweb/test", m.wrap(m.handleSetupCloudWebTest))
	mux.HandleFunc(prefix+"/setup/jev/test", m.wrap(m.handleSetupJevTest))
	mux.HandleFunc(prefix+"/setup/provider/models", m.wrap(m.handleSetupProviderModels))
	mux.HandleFunc(prefix+"/setup/jev/save", m.wrap(m.handleSetupJevSave))
	// 闸门设置页 (#217): 装好以后也能改谁在什么时候接话，以及闸门模型 API（jev）
	mux.HandleFunc(prefix+"/forum", m.wrap(m.handleForum))
	mux.HandleFunc(prefix+"/setup/gate", m.wrap(m.handleSetupGateSettings))
	mux.HandleFunc(prefix+"/setup/gate/save", m.wrap(m.handleSetupGateSave))
	mux.HandleFunc(prefix+"/setup/gate/start", m.wrap(m.handleSetupGateStart))
	mux.HandleFunc(prefix+"/setup/apply", m.wrap(m.handleSetupApply))

	// Avatar / persona library (packs)
	m.registerLibraryRoutes(mux, prefix)

	// Image generation (生图, opt-in via [image_gen])
	m.registerImageGenRoutes(mux, prefix)

	// Memory transparency: human/AI zones, pending queue, and dry-run forget
	m.registerMemoryRoutes(mux, prefix)

	// Global Providers
	mux.HandleFunc(prefix+"/providers", m.wrap(m.handleGlobalProviders))
	mux.HandleFunc(prefix+"/providers/", m.wrap(m.handleGlobalProviderRoutes))

	// Skills
	mux.HandleFunc(prefix+"/skills", m.wrap(m.handleSkills))
	mux.HandleFunc(prefix+"/skills/managed", m.wrap(m.handleManagedSkills))
	mux.HandleFunc(prefix+"/skills/managed/", m.wrap(m.handleManagedSkill))
	mux.HandleFunc(prefix+"/skills/install", m.wrap(m.handleSkillInstall))
	mux.HandleFunc(prefix+"/skills/presets", m.wrap(m.handleSkillPresets))

	// Roles
	mux.HandleFunc(prefix+"/roles", m.wrap(m.handleRoles))
	mux.HandleFunc(prefix+"/access", m.wrap(m.handleAccess))
	mux.HandleFunc(prefix+"/roles/quotas", m.wrap(m.handleRoleQuotas))
	mux.HandleFunc(prefix+"/roles/events", m.wrap(m.handleRoleEvents))
	mux.HandleFunc(prefix+"/roles/", m.wrap(m.handleRoleRoutes))
	mux.HandleFunc(prefix+"/dsh/summary", m.wrap(m.handleDSHSummary))
	mux.HandleFunc(prefix+"/dsh/members", m.wrap(m.handleDSHAPI))
	mux.HandleFunc(prefix+"/dsh/members/", m.wrap(m.handleDSHAPI))
	mux.HandleFunc(prefix+"/dsh/model-routes", m.wrap(m.handleDSHAPI))
	mux.HandleFunc(prefix+"/dsh/cli-options", m.wrap(m.handleDSHAPI))
	mux.HandleFunc(prefix+"/dsh/channels", m.wrap(m.handleDSHAPI))
	mux.HandleFunc(prefix+"/dsh/projects/", m.wrap(m.handleDSHAPI))

	// Devices (adapters from bridge server)
	mux.HandleFunc(prefix+"/devices", m.wrap(m.handleDevices))

	// Bridge
	mux.HandleFunc(prefix+"/bridge/adapters", m.wrap(m.handleBridgeAdapters))

	// Static file serving for cc-connect-web (SPA)
	return m.withStaticFallback(mux)
}

// Stop lets in-flight requests finish before closing: the setup wizard's "restart to apply"
// (POST /restart) hands over to the restart and gets stopped right away, and Close() used to
// drop its reply mid-write ("connection closed without response" in the browser / client).
// Same 5-second Shutdown as BridgeServer.Stop and WebhookServer.Stop.
func (m *ManagementServer) Stop() {
	if m.server != nil {
		slog.Info("management api shutdown started", "pid", os.Getpid())
		// Cancel the base context first so long-lived handlers (SSE /roles/events)
		// return immediately instead of blocking on the Shutdown timeout (#1726).
		if m.stopCancel != nil {
			m.stopCancel()
		}
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if err := m.server.Shutdown(ctx); err != nil {
			slog.Warn("management api shutdown failed", "pid", os.Getpid(), "error", err)
			m.server.Close()
		}
		slog.Info("management api shutdown ended", "pid", os.Getpid())
	}
}

// withStaticFallback wraps the API mux with a file server for the web UI.
// API requests (/api/) go to the mux; everything else tries embedded static
// files, falling back to index.html for SPA routing.
func (m *ManagementServer) withStaticFallback(apiMux *http.ServeMux) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == dshProxyPrefix || strings.HasPrefix(r.URL.Path, dshProxyPrefix+"/") {
			m.handleDSHProxy(w, r)
			return
		}
		if strings.HasPrefix(r.URL.Path, "/api/") {
			apiMux.ServeHTTP(w, r)
			return
		}
		if m.bridgeServer != nil && r.URL.Path == m.bridgeServer.path {
			m.bridgeServer.handleWS(w, r)
			return
		}
		assets := GetWebAssets()
		if assets == nil {
			if r.URL.Path == "/" || r.URL.Path == "/login" {
				w.Header().Set("Cache-Control", "no-store")
				http.Error(w, NewI18n(LangEnglish).T(MsgWebNotSupported), http.StatusServiceUnavailable)
				return
			}
			apiMux.ServeHTTP(w, r)
			return
		}
		m.setCORS(w, r)
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		// Try to serve the exact file from the embedded FS.
		urlPath := strings.TrimPrefix(r.URL.Path, "/")
		if urlPath == "" {
			urlPath = "index.html"
		}
		if f, err := assets.Open(urlPath); err == nil {
			f.Close()
			http.FileServer(http.FS(assets)).ServeHTTP(w, r)
			return
		}
		// SPA fallback: serve index.html for any non-file route.
		indexData, err := fs.ReadFile(assets, "index.html")
		if err != nil {
			apiMux.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write(indexData)
	})
}

// ── Auth & Middleware ──────────────────────────────────────────

func (m *ManagementServer) wrap(handler http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		defer drainRequestBody(r)
		m.setCORS(w, r)
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		if !m.authenticate(r) {
			mgmtError(w, http.StatusUnauthorized, "unauthorized: missing or invalid token")
			return
		}
		// #3110: the panel keeps its token in localStorage, which a link or a frame cannot carry. Every call
		// it signs with that token also refreshes the /dsh/-only cookie, so the channels, devices and galaxy
		// pages open from plain links and frames — no ?token= in the address bar, nothing left to hand over.
		if strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ") {
			m.setDSHCookie(w, r)
		}
		handler(w, r)
	}
}

// drainRequestBody reads what a handler left of a small request body before the response goes out.
// A client that sends "Connection: close" (Python urllib does on every request) gets no draining from
// net/http: the server closes the socket with the body still unread, the kernel answers with a TCP
// RST, and Windows drops the response the client had not read yet — ConnectionResetError
// [WinError 10054] on POST /setup/dsh/open, a handler that never reads its "{}" (windows-e2e,
// runs 42794984764, 42799948850, 42804201043; #1392). Bodies past the cap are left to net/http.
func drainRequestBody(r *http.Request) {
	if r.Body == nil || r.Body == http.NoBody {
		return
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(r.Body, maxDrainRequestBody))
}

// maxDrainRequestBody is net/http's own limit for draining an unread body (maxPostHandlerReadBytes).
const maxDrainRequestBody = 256 << 10

func (m *ManagementServer) authenticate(r *http.Request) bool {
	if m.token == "" {
		return true
	}
	// Bearer token
	if auth := r.Header.Get("Authorization"); strings.HasPrefix(auth, "Bearer ") {
		return subtle.ConstantTimeCompare([]byte(strings.TrimPrefix(auth, "Bearer ")), []byte(m.token)) == 1
	}
	// Query param
	if t := r.URL.Query().Get("token"); t != "" {
		return subtle.ConstantTimeCompare([]byte(t), []byte(m.token)) == 1
	}
	return false
}

func (m *ManagementServer) setCORS(w http.ResponseWriter, r *http.Request) {
	if len(m.corsOrigins) == 0 {
		return
	}
	origin := r.Header.Get("Origin")
	for _, o := range m.corsOrigins {
		if o == "*" || o == origin {
			w.Header().Set("Access-Control-Allow-Origin", origin)
			w.Header().Set("Access-Control-Allow-Methods", "GET, PUT, POST, PATCH, DELETE, OPTIONS")
			w.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type")
			w.Header().Set("Access-Control-Max-Age", "86400")
			break
		}
	}
}

// ── Response helpers ──────────────────────────────────────────

func mgmtJSON(w http.ResponseWriter, status int, data any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(map[string]any{"ok": true, "data": data}); err != nil {
		slog.Error("management api: write JSON failed", "error", err)
	}
}

func splitSessionKey(key string) []string {
	return strings.SplitN(key, ":", 3)
}

func mgmtError(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": msg}); err != nil {
		slog.Error("management api: write error JSON failed", "error", err)
	}
}

// mgmtErrorWithMoment is mgmtError plus the object a partial success produced
// (换说说: the new post exists even though the call failed). The body stays
// ok:false so callers cannot mistake it for success, and the extra field lets
// the panel show which post went out and offer to remove one of the two.
func mgmtErrorWithMoment(w http.ResponseWriter, status int, msg string, moment any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(map[string]any{"ok": false, "error": msg, "moment": moment}); err != nil {
		slog.Error("management api: write error JSON failed", "error", err)
	}
}

func mgmtOK(w http.ResponseWriter, msg string) {
	mgmtJSON(w, http.StatusOK, map[string]string{"message": msg})
}

// ── System endpoints ──────────────────────────────────────────

type projectPermissionMode struct {
	Key    string `json:"key"`
	Access string `json:"access"`
	Name   string `json:"name"`
	NameZh string `json:"name_zh"`
	Desc   string `json:"desc"`
	DescZh string `json:"desc_zh"`
}

type projectPermissions struct {
	Default string                  `json:"default_mode"`
	Modes   []projectPermissionMode `json:"modes"`
}

func describePermissions(agent string, modes []PermissionModeInfo) projectPermissions {
	var result projectPermissions
	for _, mode := range modes {
		if mode.Key == DefaultAgentMode(agent) {
			result.Default = mode.Key
		}
		level := mode.Access
		if level == "" {
			level = AccessLevelOfMode(mode.Key)
		}
		result.Modes = append(result.Modes, projectPermissionMode{mode.Key, level, mode.Name, mode.NameZh, mode.Desc, mode.DescZh})
	}
	return result
}

func projectModes(agent Agent, target string) []PermissionModeInfo {
	if ms, ok := agent.(ModeSwitcher); ok && target == agent.Name() {
		return ms.PermissionModes()
	}
	return agentFactories[target].modes
}

func (m *ManagementServer) handleAgents(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		mgmtError(w, http.StatusMethodNotAllowed, "GET only")
		return
	}
	permissions := make(map[string]projectPermissions)
	for name, registration := range agentFactories {
		if len(registration.modes) > 0 {
			permissions[name] = describePermissions(name, registration.modes)
		}
	}
	mgmtJSON(w, http.StatusOK, map[string]any{
		"permissions": permissions,
		"agents":      ListRegisteredAgents(),
		"platforms":   ListRegisteredPlatforms(),
	})
}

func (m *ManagementServer) handleStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		mgmtError(w, http.StatusMethodNotAllowed, "GET only")
		return
	}

	m.mu.RLock()
	var next NextRuntime
	for _, e := range m.engines {
		if e.next == nil || (next != nil && e.next != next) {
			next = nil
			break
		}
		next = e.next
	}
	m.mu.RUnlock()
	nextReady, nextClock := false, false
	nextRuntime := ""
	if next != nil {
		_, err := next.Call(NextRequest{Op: "ping"})
		nextReady = err == nil
		if _, embedded := next.(*EmbeddedNext); embedded {
			nextRuntime = "in_process"
			if nextReady && m.cronScheduler != nil && m.timerScheduler != nil && m.heartbeatScheduler != nil {
				clock := m.cronScheduler.nextClock
				if clock != nil && clock == m.timerScheduler.clock && clock == m.heartbeatScheduler.clock {
					clock.mu.Lock()
					nextClock = clock.runtime == next && !clock.closed && !clock.dirty
					clock.mu.Unlock()
				}
			}
		}
	}
	m.mu.RLock()
	defer m.mu.RUnlock()

	platformSet := make(map[string]bool)
	shellPIDs := []int{}
	for _, e := range m.engines {
		e.autoShellPIDs.Range(func(pid, _ any) bool {
			shellPIDs = append(shellPIDs, pid.(int))
			return true
		})
		e.platformLifecycleMu.Lock()
		for _, p := range e.platforms {
			if !e.platformReady[p] {
				continue
			}
			// The bridge transport is not a chat platform; it is reported under "bridge".
			if _, ok := p.(*BridgePlatform); ok {
				continue
			}
			platformSet[p.Name()] = true
		}
		e.platformLifecycleMu.Unlock()
	}
	platforms := make([]string, 0, len(platformSet))
	for p := range platformSet {
		platforms = append(platforms, p)
	}

	adapters := []map[string]any{}
	if m.bridgeServer != nil {
		adapters = m.listBridgeAdapters()
	}

	slices.Sort(shellPIDs)
	cfgSnap := m.ensureConfigState().Snapshot(m.configFilePath)
	resp := map[string]any{
		"version":              CurrentVersion,
		"scheduled_shell_pids": shellPIDs,
		"uptime_seconds":       int(time.Since(m.startedAt).Seconds()),
		"connected_platforms":  platforms,
		"next_ready":           nextReady,
		"next_runtime":         nextRuntime,
		"next_clock":           nextClock,
		"projects_count":       len(m.engines),
		"bridge_adapters":      adapters,
		"applied_config_hash":  cfgSnap.AppliedConfigHash,
		"saved_config_hash":    cfgSnap.SavedConfigHash,
		"config_drift":         cfgSnap.ConfigDrift,
	}
	if cfgSnap.ConfigReloadError != "" {
		resp["config_reload_error"] = cfgSnap.ConfigReloadError
	}
	if len(cfgSnap.ConfigPendingRestart) > 0 {
		resp["config_pending_restart"] = cfgSnap.ConfigPendingRestart
	}
	if cfgSnap.AppliedAt != "" {
		resp["config_applied_at"] = cfgSnap.AppliedAt
	}
	if m.cronScheduler != nil {
		resp["manual_cron_running"] = m.cronScheduler.manualRunning.Load()
	}
	if commit, built := buildInfoFields(); commit != "" || built != "" {
		resp["commit"], resp["build_time"] = commit, built
	}
	if commit, built := buildInfoFields(); commit != "" || built != "" {
		resp["commit"], resp["build_time"] = commit, built
	}
	if m.bridgeServer != nil {
		resp["bridge"] = map[string]any{
			"enabled":   true,
			"port":      m.bridgeServer.port,
			"path":      m.bridgeServer.path,
			"token":     m.bridgeServer.token,
			"token_set": m.bridgeServer.token != "",
		}
	}
	mgmtJSON(w, http.StatusOK, resp)
}

func (m *ManagementServer) handleRestart(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		mgmtError(w, http.StatusMethodNotAllowed, "POST only")
		return
	}
	var body struct {
		SessionKey string `json:"session_key"`
		Platform   string `json:"platform"`
	}
	// Body is optional; ignore decode errors from empty body
	if r.Body != nil {
		_ = json.NewDecoder(r.Body).Decode(&body)
	}

	select {
	case RestartCh <- RestartRequest{SessionKey: body.SessionKey, Platform: body.Platform}:
		mgmtOK(w, "restart initiated")
	default:
		mgmtError(w, http.StatusConflict, "restart already in progress")
	}
}

// reloadRunning re-reads config.toml into every running project. It returns the
// "<project>: <option>" entries that changed but need a restart.
func (m *ManagementServer) reloadRunning() ([]string, error) {
	var pending []string
	var reloadErr error
	var reloadedHash string
	WithAccessReloadLock(func() {
		m.mu.RLock()
		defer m.mu.RUnlock()
		for name, e := range m.engines {
			if e.configReloadFunc == nil {
				continue
			}
			r, err := e.configReloadFunc()
			if err != nil {
				reloadErr = fmt.Errorf("reload %s: %v", name, err)
				return
			}
			for _, k := range r.RestartKeys {
				pending = append(pending, name+": "+k)
			}
		}
		if m.configFilePath != "" {
			if h, err := ComputeConfigFileHash(m.configFilePath); err == nil {
				reloadedHash = h
			}
		}
	})
	if reloadErr != nil {
		m.RecordConfigReloadError(reloadErr.Error())
		return pending, reloadErr
	}
	// reloadRunning applies the same per-engine config reload as /api/v1/reload;
	// without recording the hash here every management-driven save would leave
	// config_drift stuck on in /api/v1/status.
	m.RecordConfigReload(reloadedHash, pending)
	return pending, nil
}

// reloadPlatformSave applies live-reloadable allowlist fields after a platform settings
// save and reports whether any non-live changes still require a restart.
// Callers must hold accessReloadMu via WithAccessReloadLock.
func (m *ManagementServer) reloadPlatformSave(projName, platType string, allowFrom *string, changed []string) bool {
	m.mu.RLock()
	e := m.engines[projName]
	m.mu.RUnlock()
	if e == nil || !hasRunningPlatform(e, platType) {
		return len(changed) > 0
	}
	if allowFrom != nil {
		setPlatformAllowFrom(e, map[string]string{platType: *allowFrom})
	}
	if e.configReloadFunc != nil {
		res, err := e.configReloadFunc()
		if err != nil {
			slog.Warn("management: config reload failed after saving platform settings", "project", projName, "platform", platType, "error", err)
			return len(changed) > 0
		}
		return len(res.RestartKeys) > 0
	}
	return len(changed) > 0
}

func normalizePlatformAllowFrom(in map[string]string) (map[string]string, error) {
	if in == nil {
		return nil, nil
	}
	out := make(map[string]string, len(in))
	for k, v := range in {
		key := strings.ToLower(strings.TrimSpace(k))
		if key == "" {
			return nil, fmt.Errorf("empty platform name in platform_allow_from")
		}
		val := strings.TrimSpace(v)
		if prev, exists := out[key]; exists && prev != val {
			return nil, fmt.Errorf("conflicting platform_allow_from values for %q", key)
		}
		out[key] = val
	}
	return out, nil
}

func (m *ManagementServer) handleReload(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		mgmtError(w, http.StatusMethodNotAllowed, "POST only")
		return
	}
	// Setup mode (runSetupOnly: no project runs and nothing can hot-load) used to answer 200 here and
	// load nothing, so the channel page's `bothouse setup apply` took it as done and the bridge stayed in
	// the wizard with 0 projects (#2190 审查 12). The page would start a new bridge on a non-2xx answer,
	// but that one exits on this bridge's lock: a restart is what loads the new projects.
	m.mu.RLock()
	setupMode := m.hotLoad == nil && len(m.engines) == 0
	validator := m.configValidator
	cfgPath := m.configFilePath
	m.mu.RUnlock()
	if setupMode {
		select {
		case RestartCh <- RestartRequest{}:
			mgmtJSON(w, http.StatusOK, map[string]any{"message": "no project was running: restarting to load the config", "restart": true})
		default:
			mgmtError(w, http.StatusConflict, "restart already in progress")
		}
		return
	}

	if validator != nil && cfgPath != "" {
		if err := validator(cfgPath); err != nil {
			m.RecordConfigReloadError(err.Error())
			mgmtError(w, http.StatusBadRequest, err.Error())
			return
		}
	}

	var updated []string
	var pendingRestart []string
	var reloadErr error
	var reloadedHash string
	WithAccessReloadLock(func() {
		m.mu.RLock()
		defer m.mu.RUnlock()
		for name, e := range m.engines {
			if e.configReloadFunc != nil {
				res, err := e.configReloadFunc()
				if err != nil {
					reloadErr = fmt.Errorf("reload %s: %v", name, err)
					return
				}
				if res != nil {
					for _, k := range res.RestartKeys {
						pendingRestart = append(pendingRestart, name+": "+k)
					}
				}
				updated = append(updated, name)
			}
		}
		if cfgPath != "" {
			if h, err := ComputeConfigFileHash(cfgPath); err == nil {
				reloadedHash = h
			}
		}
	})
	if reloadErr != nil {
		m.RecordConfigReloadError(reloadErr.Error())
		mgmtError(w, http.StatusInternalServerError, reloadErr.Error())
		return
	}

	m.RecordConfigReload(reloadedHash, pendingRestart)
	cfgSnap := m.ConfigStateSnapshot()

	// after the read lock: a hot-loaded project registers itself here (RegisterEngine takes m.mu)
	resp := map[string]any{
		"message":             "config reloaded",
		"projects_updated":    updated,
		"projects_added":      []string{},
		"applied_config_hash": cfgSnap.AppliedConfigHash,
		"saved_config_hash":   cfgSnap.SavedConfigHash,
		"config_drift":        cfgSnap.ConfigDrift,
	}
	if len(pendingRestart) > 0 {
		resp["pending_restart"] = pendingRestart
	}
	if m.hotLoad != nil {
		hl := m.hotLoad()
		if hl.Added != nil {
			resp["projects_added"] = hl.Added
		}
		if len(hl.Failed) > 0 {
			resp["projects_failed"] = hl.Failed
		}
		if hl.Error != "" {
			resp["hot_load_error"] = hl.Error
		}
	}
	mgmtJSON(w, http.StatusOK, resp)
}

func (m *ManagementServer) handleConfig(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		mgmtError(w, http.StatusMethodNotAllowed, "GET only")
		return
	}

	if m.configFilePath == "" {
		mgmtError(w, http.StatusNotFound, "config file path not set")
		return
	}
	data, err := os.ReadFile(m.configFilePath)
	if err != nil {
		mgmtError(w, http.StatusInternalServerError, "read config: "+err.Error())
		return
	}

	// Credentials never leave the machine in clear text: the panel shows this
	// text as-is, so every token/secret/api_key value is masked here (#710 件3).
	redacted, err := RedactConfigText(string(data))
	if err != nil {
		// Fail closed: a config that cannot be redacted and verified — including
		// one that does not parse as TOML — is not served at all rather than
		// served with secrets in it (#480).
		slog.Error("management api: redact config failed", "error", err)
		mgmtError(w, http.StatusInternalServerError, "redact config: "+err.Error())
		return
	}

	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write([]byte(redacted))
}

func (m *ManagementServer) handleGlobalSettings(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		if m.getGlobalSettings == nil {
			mgmtError(w, http.StatusServiceUnavailable, "global settings not available")
			return
		}
		mgmtJSON(w, http.StatusOK, m.getGlobalSettings())

	case http.MethodPatch:
		if m.saveGlobalSettings == nil {
			mgmtError(w, http.StatusServiceUnavailable, "global settings save not available")
			return
		}
		var updates map[string]any
		if err := json.NewDecoder(r.Body).Decode(&updates); err != nil {
			mgmtError(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
			return
		}
		if err := m.saveGlobalSettings(updates); err != nil {
			mgmtError(w, http.StatusInternalServerError, "save: "+err.Error())
			return
		}
		if m.getGlobalSettings != nil {
			mgmtJSON(w, http.StatusOK, m.getGlobalSettings())
		} else {
			mgmtOK(w, "settings saved")
		}

	default:
		mgmtError(w, http.StatusMethodNotAllowed, "GET or PATCH only")
	}
}

// ── Project endpoints ─────────────────────────────────────────

func (m *ManagementServer) handleProjects(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		mgmtError(w, http.StatusMethodNotAllowed, "GET only")
		return
	}
	m.mu.RLock()
	defer m.mu.RUnlock()

	projects := make([]map[string]any, 0, len(m.engines))
	for name, e := range m.engines {
		platNames := make([]string, len(e.platforms))
		for i, p := range e.platforms {
			platNames[i] = p.Name()
		}

		sessCount := len(e.sessions.AllSessions())

		hbEnabled := false
		if m.heartbeatScheduler != nil {
			if st := m.heartbeatScheduler.Status(name); st != nil {
				hbEnabled = st.Enabled
			}
		}

		projects = append(projects, map[string]any{
			"name":              name,
			"display_name":      e.DisplayName(),
			"agent_type":        e.agent.Name(),
			"platforms":         platNames,
			"sessions_count":    sessCount,
			"heartbeat_enabled": hbEnabled,
		})
	}
	mgmtJSON(w, http.StatusOK, map[string]any{"projects": projects})
}

// handleProjectRoutes dispatches /api/v1/projects/{name}/...
func (m *ManagementServer) handleProjectRoutes(w http.ResponseWriter, r *http.Request) {
	// Parse: /api/v1/projects/{name}[/sub[/subsub]]
	path := strings.TrimPrefix(r.URL.Path, "/api/v1/projects/")
	parts := strings.SplitN(path, "/", 3)
	if len(parts) == 0 || parts[0] == "" {
		mgmtError(w, http.StatusBadRequest, "project name required")
		return
	}

	projName := parts[0]

	sub := ""
	if len(parts) > 1 {
		sub = parts[1]
	}
	rest := ""
	if len(parts) > 2 {
		rest = parts[2]
	}

	// add-platform writes config only; it does not need a running engine
	// and must work for brand-new projects that have no engine yet.
	if sub == "add-platform" {
		m.handleProjectAddPlatform(w, r, projName)
		return
	}

	// Settings are persisted even when the project's platform is stopped.
	if sub == "qq" {
		m.handleProjectQQ(w, r, projName, rest)
		return
	}
	// "qqbot" is the official Bot (platform type "qqbot"), a separate platform
	// from the OneBot bridge above; the two never share options (#710 件 5).
	if sub == "qqbot" {
		m.handleProjectQQBot(w, r, projName, rest)
		return
	}

	m.mu.RLock()
	engine, ok := m.engines[projName]
	m.mu.RUnlock()
	if !ok {
		mgmtError(w, http.StatusNotFound, fmt.Sprintf("project not found: %s", projName))
		return
	}

	switch sub {
	case "":
		m.handleProjectDetail(w, r, projName, engine)
	case "sessions":
		m.handleProjectSessions(w, r, projName, engine, rest)
	case "send":
		m.handleProjectSend(w, r, engine)
	case "stop":
		m.handleProjectStop(w, r, projName)
	case "providers":
		m.handleProjectProviders(w, r, engine, rest)
	case "provider-refs":
		m.handleProjectProviderRefs(w, r, projName, engine)
	case "models":
		m.handleProjectModels(w, r, engine)
	case "model":
		m.handleProjectModel(w, r, engine)
	case "heartbeat":
		m.handleProjectHeartbeat(w, r, projName, rest)
	case "social":
		m.handleProjectSocial(w, r, engine, rest)
	case "authorization":
		m.handleProjectAuthorization(w, r, engine, rest)
	case "users":
		m.handleProjectUsers(w, r, projName, engine)
	case "persona":
		m.handleProjectPersona(w, r, engine)
	case "account-home":
		m.handleProjectAccountHome(w, r, projName, engine)
	default:
		mgmtError(w, http.StatusNotFound, "not found")
	}
}

func (m *ManagementServer) handleProjectDetail(w http.ResponseWriter, r *http.Request, name string, e *Engine) {
	if r.Method == http.MethodGet {
		// connected is the runtime readiness bit (platformReady), not "this platform is written in
		// config.toml": a platform whose Start failed, or an async one still reconnecting, is listed
		// but not connected. Same map and same lock bridgeRoles reads (management_roles_devices.go),
		// so the detail page and the roles page cannot disagree.
		platInfos := make([]map[string]any, 0, len(e.platforms))
		e.platformLifecycleMu.Lock()
		for _, p := range e.platforms {
			// The bridge transport is not a chat platform (handleStatus reports it under "bridge"),
			// and it is attached after Engine.Start, so it never appears in platformReady. Listing it
			// here would pin a permanent red pill on a transport that is in fact working.
			if _, ok := p.(*BridgePlatform); ok {
				continue
			}
			platInfos = append(platInfos, map[string]any{
				"type":      p.Name(),
				"connected": e.platformReady[p],
			})
		}
		e.platformLifecycleMu.Unlock()

		allSessions := e.sessions.AllSessions()
		sessCount := len(allSessions)

		e.interactiveMu.Lock()
		keys := make([]string, 0, len(e.interactiveStates))
		for k := range e.interactiveStates {
			keys = append(keys, k)
		}
		e.interactiveMu.Unlock()

		data := map[string]any{
			"name":                name,
			"display_name":        e.DisplayName(),
			"agent_type":          e.agent.Name(),
			"platforms":           platInfos,
			"sessions_count":      sessCount,
			"active_session_keys": keys,
		}

		if m.heartbeatScheduler != nil {
			if st := m.heartbeatScheduler.Status(name); st != nil {
				data["heartbeat"] = map[string]any{
					"enabled":       st.Enabled,
					"paused":        st.Paused,
					"interval_mins": st.IntervalMins,
					"session_key":   st.SessionKey,
				}
			}
		}

		e.userRolesMu.RLock()
		adminFrom := e.adminFrom
		e.userRolesMu.RUnlock()

		data["settings"] = map[string]any{
			"language":          string(e.i18n.CurrentLang()),
			"admin_from":        adminFrom,
			"disabled_commands": e.GetDisabledCommands(),
		}

		var workDir string
		if wd, ok := e.agent.(interface{ GetWorkDir() string }); ok {
			workDir = wd.GetWorkDir()
		}
		var agentMode string
		if am, ok := e.agent.(interface{ GetMode() string }); ok {
			agentMode = am.GetMode()
		}
		data["work_dir"] = workDir
		data["agent_mode"] = agentMode
		if len(agentFactories[e.agent.Name()].modes) == 0 {
			if modes := projectModes(e.agent, e.agent.Name()); len(modes) > 0 {
				data["permissions"] = describePermissions(e.agent.Name(), modes)
			}
		}

		if m.getProjectConfig != nil {
			if extra := m.getProjectConfig(name); extra != nil {
				for k, v := range extra {
					data[k] = v
				}
			}
		}

		mgmtJSON(w, http.StatusOK, data)
		return
	}

	if r.Method == http.MethodPatch {
		var body struct {
			Language          *string           `json:"language"`
			AdminFrom         *string           `json:"admin_from"`
			DisabledCommands  []string          `json:"disabled_commands"`
			WorkDir           *string           `json:"work_dir"`
			Mode              *string           `json:"mode"`
			AgentType         *string           `json:"agent_type"`
			DisplayName       *string           `json:"display_name"`
			NameCustomized    *bool             `json:"name_customized"`
			PlatformAllowFrom map[string]string `json:"platform_allow_from"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			mgmtError(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
			return
		}
		if body.DisplayName != nil {
			value := strings.TrimSpace(*body.DisplayName)
			if value == "" || len([]rune(value)) > 128 {
				mgmtError(w, http.StatusBadRequest, "display_name must be 1-128 characters")
				return
			}
			body.DisplayName = &value
		}
		if body.WorkDir != nil {
			workDir, err := validateProjectWorkDir(*body.WorkDir)
			if err != nil {
				mgmtError(w, http.StatusBadRequest, err.Error())
				return
			}
			*body.WorkDir = workDir
		}

		target := e.agent.Name()
		if body.AgentType != nil && *body.AgentType != target {
			target = *body.AgentType
			if _, ok := agentFactories[target]; !ok {
				mgmtError(w, http.StatusBadRequest, fmt.Sprintf("unknown agent type %q", *body.AgentType))
				return
			}
		}
		restartRequired := target != e.agent.Name()
		if body.Mode != nil {
			modes := projectModes(e.agent, target)
			if len(modes) > 0 && !slices.ContainsFunc(modes, func(mode PermissionModeInfo) bool { return mode.Key == *body.Mode }) {
				mgmtError(w, http.StatusBadRequest, fmt.Sprintf("unsupported permission mode for %s", target))
				return
			}
		}

		normalizedAllowFrom, err := normalizePlatformAllowFrom(body.PlatformAllowFrom)
		if err != nil {
			mgmtError(w, http.StatusBadRequest, err.Error())
			return
		}

		if body.Language != nil {
			switch *body.Language {
			case "en":
				e.i18n.SetLang(LangEnglish)
			case "zh":
				e.i18n.SetLang(LangChinese)
			case "zh-TW":
				e.i18n.SetLang(LangTraditionalChinese)
			case "ja":
				e.i18n.SetLang(LangJapanese)
			case "es":
				e.i18n.SetLang(LangSpanish)
			}
		}
		if body.DisabledCommands != nil {
			e.SetDisabledCommands(body.DisabledCommands)
		}
		if body.WorkDir != nil {
			if switcher, ok := e.agent.(WorkDirSwitcher); ok {
				switcher.SetWorkDir(*body.WorkDir)
			}
		}

		var saveErr error
		var newMode string
		var modeChanged bool
		WithAccessReloadLock(func() {
			if m.saveProjectSettings != nil {
				patch := ProjectSettingsUpdate{
					DisplayName: body.DisplayName, NameCustomized: body.NameCustomized,
					Language:          body.Language,
					AdminFrom:         body.AdminFrom,
					DisabledCommands:  body.DisabledCommands,
					WorkDir:           body.WorkDir,
					Mode:              body.Mode,
					AgentType:         body.AgentType,
					PlatformAllowFrom: normalizedAllowFrom,
				}
				if err := m.saveProjectSettings(name, patch); err != nil {
					saveErr = err
					return
				}
			}
			if body.Mode != nil && !restartRequired {
				if switcher, ok := e.agent.(ModeSwitcher); ok {
					newMode = setProjectMode(e, switcher, *body.Mode)
					modeChanged = true
				}
			}
			if body.AdminFrom != nil {
				e.SetAdminFrom(*body.AdminFrom)
			}
			if normalizedAllowFrom != nil {
				setPlatformAllowFrom(e, normalizedAllowFrom)
			}
		})
		if saveErr != nil {
			slog.Warn("management: failed to persist project settings", "project", name, "error", saveErr)
			mgmtError(w, http.StatusInternalServerError, "save project settings: "+saveErr.Error())
			return
		}
		if modeChanged {
			recycleInteractiveStatesForMode(e, newMode)
		}

		resp := map[string]any{"message": "settings updated"}
		if restartRequired || body.DisplayName != nil {
			resp["restart_required"] = true
		}
		mgmtJSON(w, http.StatusOK, resp)
		return
	}

	if r.Method == http.MethodDelete {
		if m.removeProject == nil {
			mgmtError(w, http.StatusNotImplemented, "project removal not configured")
			return
		}
		if err := m.removeProject(name); err != nil {
			status := http.StatusInternalServerError
			switch {
			case errors.Is(err, ErrProjectNotFound):
				status = http.StatusNotFound
			case errors.Is(err, ErrLastProject):
				status = http.StatusConflict
			}
			mgmtError(w, status, err.Error())
			return
		}
		resp := map[string]any{
			"message":          fmt.Sprintf("project %q removed from config", name),
			"restart_required": true,
		}
		if m.hotRemove != nil {
			hl := HotLoadResult{Added: []string{}}
			if err := m.hotRemove(name); err != nil {
				hl.Error = err.Error()
				slog.Warn("management: removed project still needs a restart", "project", name, "error", err)
			} else {
				hl.Removed = []string{name}
				resp["restart_required"] = false
			}
			resp["hot_load"] = hl
		}
		mgmtJSON(w, http.StatusOK, resp)
		return
	}

	mgmtError(w, http.StatusMethodNotAllowed, "GET, PATCH or DELETE only")
}

// ── Users endpoints ──────────────────────────────────────────

func (m *ManagementServer) handleProjectUsers(w http.ResponseWriter, r *http.Request, projName string, e *Engine) {
	switch r.Method {
	case http.MethodGet:
		e.userRolesMu.RLock()
		urm := e.userRoles
		e.userRolesMu.RUnlock()
		mgmtJSON(w, http.StatusOK, urm.Snapshot())

	case http.MethodPatch:
		var body struct {
			DefaultRole string                     `json:"default_role"`
			Roles       map[string]json.RawMessage `json:"roles"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			mgmtError(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
			return
		}

		var roles []RoleInput
		for name, raw := range body.Roles {
			var rc struct {
				UserIDs          []string `json:"user_ids"`
				DisabledCommands []string `json:"disabled_commands"`
				RateLimit        *struct {
					MaxMessages *int `json:"max_messages"`
					WindowSecs  *int `json:"window_secs"`
				} `json:"rate_limit"`
			}
			if err := json.Unmarshal(raw, &rc); err != nil {
				mgmtError(w, http.StatusBadRequest, fmt.Sprintf("invalid role %q: %s", name, err))
				return
			}
			ri := RoleInput{
				Name:             name,
				UserIDs:          rc.UserIDs,
				DisabledCommands: rc.DisabledCommands,
			}
			if rc.RateLimit != nil {
				ri.RateLimit = DefaultRoleRateLimit(rc.RateLimit.MaxMessages, rc.RateLimit.WindowSecs)
			}
			roles = append(roles, ri)
		}

		defaultRole := NormalizeDefaultRole(body.DefaultRole)

		if err := ValidateRoleInputs(defaultRole, roles); err != nil {
			mgmtError(w, http.StatusBadRequest, "invalid users config: "+err.Error())
			return
		}

		var saveErr error
		WithAccessReloadLock(func() {
			if m.saveProjectSettings != nil {
				if err := m.saveProjectSettings(projName, ProjectSettingsUpdate{
					Users: &ProjectUsersUpdate{DefaultRole: defaultRole, Roles: roles},
				}); err != nil {
					saveErr = err
					return
				}
			}
			urm := NewUserRoleManager()
			urm.Configure(defaultRole, roles)
			e.SetUserRoles(urm)
		})
		if saveErr != nil {
			slog.Warn("management: failed to persist project users", "project", projName, "error", saveErr)
			mgmtError(w, http.StatusInternalServerError, "save project users: "+saveErr.Error())
			return
		}

		mgmtOK(w, "users config updated")

	default:
		mgmtError(w, http.StatusMethodNotAllowed, "GET or PATCH only")
	}
}

// ── Session endpoints ─────────────────────────────────────────

func (m *ManagementServer) handleProjectSessions(w http.ResponseWriter, r *http.Request, projName string, e *Engine, rest string) {
	// sub-routes like /sessions/switch
	if rest == "switch" {
		m.handleProjectSessionSwitch(w, r, e)
		return
	}
	if rest != "" {
		m.handleProjectSessionDetail(w, r, e, rest)
		return
	}

	switch r.Method {
	case http.MethodGet:
		activeKeys := make(map[string]string) // sessionKey → platform
		e.interactiveMu.Lock()
		for key, state := range e.interactiveStates {
			pName := ""
			if state.platform != nil {
				pName = state.platform.Name()
			}
			activeKeys[key] = pName
		}
		e.interactiveMu.Unlock()

		idToKey, activeIDs := e.sessions.SessionKeyMap()
		stored := e.sessions.AllSessions()
		sessions := make([]map[string]any, 0, len(stored))
		for _, s := range stored {
			s.mu.Lock()
			histCount := len(s.History)
			var lastMsg map[string]any
			if histCount > 0 {
				last := s.History[histCount-1]
				preview := last.Content
				if r := []rune(preview); len(r) > 200 {
					preview = string(r[:200])
				}
				lastMsg = map[string]any{
					"role":      last.Role,
					"content":   preview,
					"timestamp": last.Timestamp,
				}
			}
			info := map[string]any{
				"id":            s.ID,
				"name":          s.Name,
				"session_key":   idToKey[s.ID],
				"agent_type":    s.AgentType,
				"active":        activeIDs[s.ID],
				"history_count": histCount,
				"created_at":    s.CreatedAt,
				"updated_at":    s.UpdatedAt,
				"last_message":  lastMsg,
			}
			s.mu.Unlock()

			sessionKey := idToKey[s.ID]
			_, live := activeKeys[sessionKey]
			info["live"] = live
			if p, ok := activeKeys[sessionKey]; ok {
				info["platform"] = p
			} else if len(sessionKey) > 0 {
				parts := splitSessionKey(sessionKey)
				if len(parts) > 0 {
					info["platform"] = parts[0]
				}
			}

			if meta := e.sessions.GetUserMeta(sessionKey); meta != nil {
				info["user_name"] = meta.UserName
				info["chat_name"] = meta.ChatName
			}

			sessions = append(sessions, info)
		}

		data := map[string]any{
			"sessions":          sessions,
			"active_keys":       activeKeys,
			"proactive_targets": proactiveSessionTargets(e.Platforms()),
		}
		if key := r.URL.Query().Get("reset_session_key"); key != "" {
			data["reset_target"] = e.sessions.resetTarget(key)
		}
		mgmtJSON(w, http.StatusOK, data)

	case http.MethodPost:
		var body struct {
			SessionKey string `json:"session_key"`
			Name       string `json:"name"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			mgmtError(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
			return
		}
		if body.SessionKey == "" {
			mgmtError(w, http.StatusBadRequest, "session_key is required")
			return
		}

		s := e.sessions.GetOrCreateActive(body.SessionKey)
		if body.Name != "" {
			s.SetName(body.Name)
		}
		e.sessions.Save()

		mgmtJSON(w, http.StatusOK, map[string]any{
			"session_key": body.SessionKey,
			"name":        s.GetName(),
		})

	default:
		mgmtError(w, http.StatusMethodNotAllowed, "GET or POST only")
	}
}

func (m *ManagementServer) handleProjectSessionDetail(w http.ResponseWriter, r *http.Request, e *Engine, sessionID string) {
	switch r.Method {
	case http.MethodGet:
		s := e.sessions.FindByID(sessionID)
		if s == nil {
			mgmtError(w, http.StatusNotFound, "session not found")
			return
		}
		histLimit := 50
		if v := r.URL.Query().Get("history_limit"); v != "" {
			if n, err := strconv.Atoi(v); err == nil && n > 0 {
				histLimit = n
			}
		}
		before := -1
		if v := r.URL.Query().Get("history_before"); v != "" {
			n, err := strconv.Atoi(v)
			if err != nil || n < 0 {
				mgmtError(w, http.StatusBadRequest, "history_before must be a non-negative index")
				return
			}
			before = n
		}

		idToKey, _ := e.sessions.SessionKeyMap()
		sessionKey := idToKey[s.ID]
		activeID := e.sessions.ActiveSessionID(sessionKey)

		e.interactiveMu.Lock()
		_, live := e.interactiveStates[sessionKey]
		e.interactiveMu.Unlock()

		s.mu.Lock()
		end := len(s.History)
		if before >= 0 {
			if before > end {
				s.mu.Unlock()
				mgmtError(w, http.StatusConflict, "history changed; reload the session")
				return
			}
			end = before
		}
		start := max(0, end-histLimit)
		histJSON := make([]HistoryEntry, end-start)
		copy(histJSON, s.History[start:end])
		data := map[string]any{
			"id":                s.ID,
			"name":              s.Name,
			"session_key":       sessionKey,
			"agent_session_id":  s.AgentSessionID,
			"agent_type":        s.AgentType,
			"active":            activeID == s.ID,
			"active_session_id": activeID,
			"live":              live,
			"history_count":     len(s.History),
			"created_at":        s.CreatedAt,
			"updated_at":        s.UpdatedAt,
			"history":           histJSON,
		}
		data["history_start"] = start
		s.mu.Unlock()

		if len(sessionKey) > 0 {
			parts := splitSessionKey(sessionKey)
			if len(parts) > 0 {
				data["platform"] = parts[0]
			}
		}

		mgmtJSON(w, http.StatusOK, data)

	case http.MethodDelete:
		if e.sessions.DeleteByID(sessionID) {
			mgmtOK(w, "session deleted")
		} else {
			mgmtError(w, http.StatusNotFound, "session not found")
		}

	default:
		mgmtError(w, http.StatusMethodNotAllowed, "GET or DELETE only")
	}
}

func (m *ManagementServer) handleProjectSessionSwitch(w http.ResponseWriter, r *http.Request, e *Engine) {
	if r.Method != http.MethodPost {
		mgmtError(w, http.StatusMethodNotAllowed, "POST only")
		return
	}
	var body struct {
		SessionKey string `json:"session_key"`
		SessionID  string `json:"session_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		mgmtError(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return
	}
	if body.SessionKey == "" || body.SessionID == "" {
		mgmtError(w, http.StatusBadRequest, "session_key and session_id are required")
		return
	}
	s, err := e.sessions.SwitchSession(body.SessionKey, body.SessionID)
	if err != nil {
		mgmtError(w, http.StatusNotFound, err.Error())
		return
	}
	mgmtJSON(w, http.StatusOK, map[string]any{
		"message":           "active session switched",
		"active_session_id": s.ID,
	})
}

func (m *ManagementServer) handleProjectSend(w http.ResponseWriter, r *http.Request, e *Engine) {
	if r.Method != http.MethodPost {
		mgmtError(w, http.StatusMethodNotAllowed, "POST only")
		return
	}
	var body struct {
		SessionKey string `json:"session_key"`
		Message    string `json:"message"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		mgmtError(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return
	}
	if body.Message == "" {
		mgmtError(w, http.StatusBadRequest, "message is required")
		return
	}
	if err := e.SendToSession(body.SessionKey, body.Message); err != nil {
		mgmtError(w, http.StatusInternalServerError, err.Error())
		return
	}
	mgmtOK(w, "message sent")
}

// ── Provider endpoints ────────────────────────────────────────

func (m *ManagementServer) handleProjectProviders(w http.ResponseWriter, r *http.Request, e *Engine, rest string) {
	ps, ok := e.agent.(ProviderSwitcher)
	if !ok {
		mgmtError(w, http.StatusBadRequest, "agent does not support provider switching")
		return
	}

	// /providers/{name}/activate
	if rest != "" {
		parts := strings.SplitN(rest, "/", 2)
		provName := parts[0]
		action := ""
		if len(parts) > 1 {
			action = parts[1]
		}
		if action == "activate" && r.Method == http.MethodPost {
			providers := ps.ListProviders()
			var target *ProviderConfig
			for i := range providers {
				if providers[i].Name == provName {
					target = &providers[i]
					break
				}
			}
			if target == nil {
				mgmtError(w, http.StatusNotFound, fmt.Sprintf("provider not found: %s", provName))
				return
			}
			if !providerConfigEffective(*target) {
				mgmtError(w, http.StatusBadRequest, incompleteProviderMessage(provName))
				return
			}
			if !ps.SetActiveProvider(provName) {
				mgmtError(w, http.StatusNotFound, fmt.Sprintf("provider not found: %s", provName))
				return
			}
			syncWorkspaceActiveProvider(e, ps.ListProviders(), provName)
			e.resetAllSessions()
			if e.providerSaveFunc != nil {
				_ = e.providerSaveFunc(provName)
			}
			mgmtJSON(w, http.StatusOK, map[string]any{
				"active_provider": provName,
				"message":         "provider activated",
			})
			return
		}
		if r.Method == http.MethodDelete {
			current := ps.GetActiveProvider()
			if current != nil && current.Name == provName {
				mgmtError(w, http.StatusBadRequest, "cannot remove active provider; switch to another first")
				return
			}
			providers := ps.ListProviders()
			var remaining []ProviderConfig
			found := false
			for _, p := range providers {
				if p.Name == provName {
					found = true
					continue
				}
				remaining = append(remaining, p)
			}
			if !found {
				mgmtError(w, http.StatusNotFound, fmt.Sprintf("provider not found: %s", provName))
				return
			}
			ps.SetProviders(remaining)
			syncWorkspaceProviderList(e, remaining)
			if e.providerRemoveSaveFunc != nil {
				_ = e.providerRemoveSaveFunc(provName)
			}
			mgmtOK(w, "provider removed")
			return
		}
		mgmtError(w, http.StatusNotFound, "not found")
		return
	}

	switch r.Method {
	case http.MethodGet:
		providers := ps.ListProviders()
		current := ps.GetActiveProvider()
		provList := make([]map[string]any, len(providers))
		activeName := ""
		if current != nil {
			activeName = current.Name
		}
		for i, p := range providers {
			provList[i] = map[string]any{
				"name":       p.Name,
				"active":     p.Name == activeName,
				"model":      p.Model,
				"base_url":   p.BaseURL,
				"missing":    providerConfigMissing(p),
				"incomplete": !providerConfigEffective(p),
			}
		}
		mgmtJSON(w, http.StatusOK, map[string]any{
			"providers":       provList,
			"active_provider": activeName,
		})

	case http.MethodPost:
		var body struct {
			Name     string            `json:"name"`
			APIKey   string            `json:"api_key"`
			BaseURL  string            `json:"base_url"`
			Model    string            `json:"model"`
			Thinking string            `json:"thinking"`
			Env      map[string]string `json:"env"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			mgmtError(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
			return
		}
		if body.Name == "" {
			mgmtError(w, http.StatusBadRequest, "name is required")
			return
		}
		prov := ProviderConfig{
			Name:     body.Name,
			APIKey:   body.APIKey,
			BaseURL:  body.BaseURL,
			Model:    body.Model,
			Thinking: body.Thinking,
			Env:      body.Env,
		}
		if !providerConfigEffective(prov) {
			mgmtError(w, http.StatusBadRequest, incompleteProviderMessage(body.Name))
			return
		}
		// #2113: a display name ("Opus 4.7") becomes the endpoint's model ID before it is saved
		model, err := ResolveModelID(r.Context(), body.BaseURL, body.APIKey, body.Model)
		if err != nil {
			mgmtError(w, http.StatusBadRequest, err.Error())
			return
		}
		body.Model = model
		prov.Model = model
		providers := ps.ListProviders()
		providers = append(providers, prov)
		ps.SetProviders(providers)
		syncWorkspaceProviderList(e, providers)
		if e.providerAddSaveFunc != nil {
			_ = e.providerAddSaveFunc(prov)
		}
		mgmtJSON(w, http.StatusOK, map[string]any{
			"name":    body.Name,
			"message": "provider added",
		})

	default:
		mgmtError(w, http.StatusMethodNotAllowed, "GET or POST only")
	}
}

func (m *ManagementServer) handleProjectProviderRefs(w http.ResponseWriter, r *http.Request, projName string, e *Engine) {
	switch r.Method {
	case http.MethodGet:
		if m.getProjectConfig == nil {
			mgmtJSON(w, http.StatusOK, map[string]any{"provider_refs": []string{}})
			return
		}
		cfg := m.getProjectConfig(projName)
		refs, _ := cfg["provider_refs"].([]string)
		if refs == nil {
			refs = []string{}
		}
		mgmtJSON(w, http.StatusOK, map[string]any{"provider_refs": refs})

	case http.MethodPut:
		if m.saveProviderRefs == nil {
			mgmtError(w, http.StatusNotImplemented, "provider refs saving not available")
			return
		}
		var body struct {
			ProviderRefs []string `json:"provider_refs"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			mgmtError(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
			return
		}
		currentRefs := make(map[string]bool)
		if m.getProjectConfig != nil {
			if cfg := m.getProjectConfig(projName); cfg != nil {
				refs, _ := cfg["provider_refs"].([]string)
				for _, ref := range refs {
					currentRefs[ref] = true
				}
			}
		}
		globalMap := make(map[string]GlobalProviderInfo)
		if m.listGlobalProviders != nil {
			globals, err := m.listGlobalProviders()
			if err != nil {
				mgmtError(w, http.StatusInternalServerError, err.Error())
				return
			}
			for _, g := range globals {
				globalMap[g.Name] = g
			}
			for _, ref := range body.ProviderRefs {
				if currentRefs[ref] {
					continue
				}
				if g, ok := globalMap[ref]; ok && !globalProviderEffective(g) {
					mgmtError(w, http.StatusBadRequest, incompleteProviderMessage(ref))
					return
				}
			}
		}
		if err := m.saveProviderRefs(projName, body.ProviderRefs); err != nil {
			mgmtError(w, http.StatusInternalServerError, err.Error())
			return
		}
		// Reload providers into the running engine, resolving per-agent overrides
		ps, ok := e.agent.(ProviderSwitcher)
		if ok && m.listGlobalProviders != nil {
			existing := ps.ListProviders()
			existingNames := make(map[string]bool, len(existing))
			for _, p := range existing {
				existingNames[p.Name] = true
			}
			agentType := e.agent.Name()
			for _, ref := range body.ProviderRefs {
				if existingNames[ref] {
					continue
				}
				if g, ok := globalMap[ref]; ok {
					ps.SetProviders(append(ps.ListProviders(), resolveGlobalProviderForAgent(g, agentType)))
				}
			}
			syncWorkspaceProviderList(e, ps.ListProviders())
		}
		mgmtOK(w, "provider refs updated")

	default:
		mgmtError(w, http.StatusMethodNotAllowed, "GET or PUT only")
	}
}

func (m *ManagementServer) handleProjectModels(w http.ResponseWriter, r *http.Request, e *Engine) {
	if r.Method != http.MethodGet {
		mgmtError(w, http.StatusMethodNotAllowed, "GET only")
		return
	}
	ms, ok := e.agent.(ModelSwitcher)
	if !ok {
		mgmtError(w, http.StatusBadRequest, "agent does not support model switching")
		return
	}
	fetchCtx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	models := ms.AvailableModels(fetchCtx)
	names := make([]string, len(models))
	for i, m := range models {
		names[i] = m.Name
	}
	current := displayModelName(ms.GetModel())
	if current == "" {
		if defaults, ok := e.agent.(interface{ DefaultModel(context.Context) string }); ok {
			current = displayModelName(defaults.DefaultModel(fetchCtx))
		}
	}
	mgmtJSON(w, http.StatusOK, map[string]any{
		"models":  names,
		"current": current,
	})
}

func (m *ManagementServer) handleProjectModel(w http.ResponseWriter, r *http.Request, e *Engine) {
	if r.Method == http.MethodGet {
		query := r.URL.Query()
		key := strings.TrimSpace(query.Get("session_key"))
		if key == "" {
			mgmtError(w, http.StatusBadRequest, "session_key is required")
			return
		}
		_, sessions := e.sessionContextForKey(key)
		id := query.Get("session_id")
		if id != "" {
			// The management session list uses the project's session store.
			sessions = e.sessions
			keys, _ := sessions.SessionKeyMap()
			if keys[id] != key {
				mgmtError(w, http.StatusNotFound, "session not found")
				return
			}
		}
		activeID := sessions.ActiveSessionID(key)
		if id == "" {
			id = activeID
		}
		model := e.conversationModel(key, sessions.FindByID(id), id == activeID)
		mgmtJSON(w, http.StatusOK, map[string]string{"model": displayModelName(model)})
		return
	}
	if r.Method != http.MethodPost {
		mgmtError(w, http.StatusMethodNotAllowed, "GET or POST only")
		return
	}
	if _, ok := e.agent.(ModelSwitcher); !ok {
		mgmtError(w, http.StatusBadRequest, "agent does not support model switching")
		return
	}
	var body struct {
		Model string `json:"model"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		mgmtError(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
		return
	}
	if body.Model == "" {
		mgmtError(w, http.StatusBadRequest, "model is required")
		return
	}
	model, err := e.switchModel(body.Model)
	if err != nil {
		mgmtError(w, http.StatusInternalServerError, err.Error())
		return
	}
	mgmtJSON(w, http.StatusOK, map[string]any{
		"model":   model,
		"message": "model updated",
	})
}

func (e *Engine) conversationModel(key string, session *Session, active bool) string {
	var nativeID, lastModel string
	if session != nil {
		session.mu.Lock()
		nativeID, lastModel = session.AgentSessionID, session.LastModel
		session.mu.Unlock()
	}
	if active {
		interactiveKey := e.interactiveKeyForSessionKey(key)
		e.modelSwitchMu.Lock()
		request, ok := e.pendingSwitch[key]
		if !ok {
			request = e.pendingSwitch[interactiveKey]
		}
		e.modelSwitchMu.Unlock()
		if request.Model != "" {
			return request.Model
		}
		if model := e.sessionModelFor(key); model != "" {
			return model
		}
		if live := e.liveModelSession(key); live != nil && live.Alive() && (nativeID == "" || nativeID == live.CurrentSessionID()) {
			if model := replyFooterModel(live, nil); model != "" {
				return model
			}
		}
	}
	return lastModel
}

// ── Heartbeat endpoints ───────────────────────────────────────

func (m *ManagementServer) handleProjectHeartbeat(w http.ResponseWriter, r *http.Request, projName, rest string) {
	if m.heartbeatScheduler == nil {
		mgmtError(w, http.StatusServiceUnavailable, "heartbeat scheduler not available")
		return
	}

	switch rest {
	case "", "status":
		// PUT {enabled, interval_mins?, session_key?}: switch it on or off; answers the state it is in then.
		if r.Method == http.MethodPut && rest == "" {
			var body struct {
				Enabled      bool   `json:"enabled"`
				IntervalMins int    `json:"interval_mins"`
				SessionKey   string `json:"session_key"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				mgmtError(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
				return
			}
			if body.IntervalMins < 0 {
				mgmtError(w, http.StatusBadRequest, "interval_mins must be >= 1")
				return
			}
			m.mu.RLock()
			engine := m.engines[projName]
			m.mu.RUnlock()
			if body.Enabled && body.SessionKey == "" && engine != nil && m.heartbeatScheduler.Status(projName) == nil {
				body.SessionKey = lastUserChat(engine)
			}
			if err := m.heartbeatScheduler.Set(projName, body.Enabled, body.IntervalMins, body.SessionKey); err != nil {
				mgmtError(w, http.StatusConflict, err.Error())
				return
			}
		} else if r.Method != http.MethodGet {
			mgmtError(w, http.StatusMethodNotAllowed, "GET or PUT only")
			return
		}
		st := m.heartbeatScheduler.Status(projName)
		if st == nil {
			mgmtJSON(w, http.StatusOK, map[string]any{"enabled": false})
			return
		}
		data := map[string]any{
			"enabled":        st.Enabled,
			"paused":         st.Paused,
			"interval_mins":  st.IntervalMins,
			"only_when_idle": st.OnlyWhenIdle,
			"session_key":    st.SessionKey,
			"silent":         st.Silent,
			"run_count":      st.RunCount,
			"error_count":    st.ErrorCount,
			"skipped_busy":   st.SkippedBusy,
			"last_error":     st.LastError,
			"problem":        st.Problem,
		}
		if !st.LastRun.IsZero() {
			data["last_run"] = st.LastRun.Format(time.RFC3339)
		}
		mgmtJSON(w, http.StatusOK, data)

	case "pause":
		if r.Method != http.MethodPost {
			mgmtError(w, http.StatusMethodNotAllowed, "POST only")
			return
		}
		if m.heartbeatScheduler.Pause(projName) {
			mgmtOK(w, "heartbeat paused")
		} else {
			mgmtError(w, http.StatusNotFound, "heartbeat not found for project")
		}

	case "resume":
		if r.Method != http.MethodPost {
			mgmtError(w, http.StatusMethodNotAllowed, "POST only")
			return
		}
		if m.heartbeatScheduler.Resume(projName) {
			mgmtOK(w, "heartbeat resumed")
		} else {
			mgmtError(w, http.StatusNotFound, "heartbeat not found for project")
		}

	case "run":
		if r.Method != http.MethodPost {
			mgmtError(w, http.StatusMethodNotAllowed, "POST only")
			return
		}
		if m.heartbeatScheduler.TriggerNow(projName) {
			mgmtOK(w, "heartbeat triggered")
		} else {
			mgmtError(w, http.StatusNotFound, "heartbeat not found for project")
		}

	case "interval":
		if r.Method != http.MethodPost {
			mgmtError(w, http.StatusMethodNotAllowed, "POST only")
			return
		}
		var body struct {
			Minutes int `json:"minutes"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			mgmtError(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
			return
		}
		if body.Minutes < 1 {
			mgmtError(w, http.StatusBadRequest, "minutes must be >= 1")
			return
		}
		if m.heartbeatScheduler.SetInterval(projName, body.Minutes) {
			mgmtJSON(w, http.StatusOK, map[string]any{
				"interval_mins": body.Minutes,
				"message":       "interval updated",
			})
		} else {
			mgmtError(w, http.StatusNotFound, "heartbeat not found for project")
		}

	default:
		mgmtError(w, http.StatusNotFound, "not found")
	}
}

// ── Cron endpoints ────────────────────────────────────────────

type cronJobPayload struct {
	CronJob
	NextRun *time.Time `json:"next_run,omitempty"`
	System  bool       `json:"system,omitempty"`
}

func cronJobPayloadFor(cs *CronScheduler, job *CronJob) cronJobPayload {
	payload := cronJobPayload{CronJob: *job, System: isSystemCronDescription(job.Description)}
	if job.Enabled {
		if next := cs.NextRun(job.ID); !next.IsZero() {
			payload.NextRun = &next
		}
	}
	return payload
}

func (m *ManagementServer) validateCronTarget(project string, job *CronJob) error {
	m.mu.RLock()
	engine := m.engines[project]
	m.mu.RUnlock()
	if engine == nil {
		return fmt.Errorf("project %q not found", project)
	}
	return validateCronTarget(engine, job)
}

func cronTargetValidationNeeded(updates map[string]any) bool {
	for _, field := range []string{"project", "session_key", "prompt", "exec", "mute"} {
		if _, ok := updates[field]; ok {
			return true
		}
	}
	return false
}

func (m *ManagementServer) handleCron(w http.ResponseWriter, r *http.Request) {
	if m.cronScheduler == nil {
		mgmtError(w, http.StatusServiceUnavailable, "cron scheduler not available")
		return
	}

	switch r.Method {
	case http.MethodGet:
		project := r.URL.Query().Get("project")
		var jobs []*CronJob
		if project != "" {
			jobs = m.cronScheduler.Store().ListByProject(project)
		} else {
			jobs = m.cronScheduler.Store().List()
		}
		payloads := make([]cronJobPayload, 0, len(jobs))
		for _, job := range jobs {
			payloads = append(payloads, cronJobPayloadFor(m.cronScheduler, job))
		}
		mgmtJSON(w, http.StatusOK, map[string]any{"jobs": payloads})

	case http.MethodPost:
		var req CronAddRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			mgmtError(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
			return
		}
		if req.CronExpr == "" {
			mgmtError(w, http.StatusBadRequest, "cron_expr is required")
			return
		}
		if req.Prompt == "" && req.Exec == "" {
			mgmtError(w, http.StatusBadRequest, "either prompt or exec is required")
			return
		}
		if req.Prompt != "" && req.Exec != "" {
			mgmtError(w, http.StatusBadRequest, "prompt and exec are mutually exclusive")
			return
		}

		project := req.Project
		if project == "" {
			m.mu.RLock()
			if len(m.engines) == 1 {
				for name := range m.engines {
					project = name
				}
			}
			m.mu.RUnlock()
		}
		if project == "" {
			mgmtError(w, http.StatusBadRequest, "project is required (multiple projects configured)")
			return
		}

		job := &CronJob{
			ID:          GenerateCronID(),
			Project:     project,
			SessionKey:  req.SessionKey,
			CronExpr:    req.CronExpr,
			Prompt:      req.Prompt,
			Exec:        req.Exec,
			WorkDir:     req.WorkDir,
			Description: req.Description,
			Enabled:     true,
			Silent:      req.Silent,
			OwnerOnly:   req.OwnerOnly,
			SessionMode: NormalizeCronSessionMode(req.SessionMode),
			Mode:        req.Mode,
			TimeoutMins: req.TimeoutMins,
			CreatedAt:   time.Now(),
		}
		if err := m.validateCronTarget(project, job); err != nil {
			mgmtError(w, http.StatusBadRequest, err.Error())
			return
		}
		if err := m.cronScheduler.AddJob(job); err != nil {
			mgmtError(w, http.StatusBadRequest, err.Error())
			return
		}
		mgmtJSON(w, http.StatusOK, cronJobPayloadFor(m.cronScheduler, job))

	default:
		mgmtError(w, http.StatusMethodNotAllowed, "GET or POST only")
	}
}

func (m *ManagementServer) handleCronByID(w http.ResponseWriter, r *http.Request) {
	if m.cronScheduler == nil {
		mgmtError(w, http.StatusServiceUnavailable, "cron scheduler not available")
		return
	}
	path := strings.TrimPrefix(r.URL.Path, "/api/v1/cron/")
	path = strings.Trim(path, "/")
	if path == "" {
		mgmtError(w, http.StatusBadRequest, "cron job id required")
		return
	}
	parts := strings.Split(path, "/")
	if len(parts) > 2 {
		mgmtError(w, http.StatusNotFound, "unknown cron route")
		return
	}
	id := parts[0]
	action := ""
	if len(parts) > 1 {
		action = parts[1]
	}

	switch r.Method {
	case http.MethodDelete:
		if action != "" {
			mgmtError(w, http.StatusNotFound, "unknown cron route")
			return
		}
		if m.cronScheduler.RemoveJob(id) {
			mgmtOK(w, "cron job deleted")
		} else {
			mgmtError(w, http.StatusNotFound, fmt.Sprintf("cron job not found: %s", id))
		}

	case http.MethodPatch:
		if action != "" {
			mgmtError(w, http.StatusNotFound, "unknown cron route")
			return
		}
		var updates map[string]any
		if err := json.NewDecoder(r.Body).Decode(&updates); err != nil {
			mgmtError(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
			return
		}
		// Check the whole edit on a copy first: a refused field must not leave the others applied.
		if original := m.cronScheduler.Store().Get(id); original != nil {
			job := original
			for field, value := range updates {
				edited, err := EditedCronJob(job, field, value)
				if err != nil {
					mgmtError(w, http.StatusBadRequest, fmt.Sprintf("update %s: %s", field, err.Error()))
					return
				}
				job = edited
			}
			if cronTargetValidationNeeded(updates) {
				// A job whose target already does not resolve (its platform was removed or is offline)
				// keeps its other fields editable; only moving it is held to a working target.
				moved := job.Project != original.Project || job.SessionKey != original.SessionKey
				if err := m.validateCronTarget(job.Project, job); err != nil &&
					(moved || m.validateCronTarget(original.Project, original) == nil) {
					mgmtError(w, http.StatusBadRequest, err.Error())
					return
				}
			}
		}
		for field, value := range updates {
			if err := m.cronScheduler.UpdateJob(id, field, value); err != nil {
				mgmtError(w, http.StatusBadRequest, fmt.Sprintf("update %s: %s", field, err.Error()))
				return
			}
		}
		job := m.cronScheduler.Store().Get(id)
		if job == nil {
			mgmtError(w, http.StatusNotFound, "cron job not found after update")
			return
		}
		mgmtJSON(w, http.StatusOK, cronJobPayloadFor(m.cronScheduler, job))

	case http.MethodPost:
		if action != "exec" && action != "run" {
			mgmtError(w, http.StatusNotFound, "unknown cron route")
			return
		}
		if err := m.cronScheduler.RunJobNow(id); err != nil {
			if errors.Is(err, ErrCronJobNotFound) {
				mgmtError(w, http.StatusNotFound, err.Error())
				return
			}
			if errors.Is(err, ErrCronQuotaExhausted) {
				mgmtError(w, http.StatusConflict, err.Error())
				return
			}
			mgmtError(w, http.StatusBadRequest, err.Error())
			return
		}
		mgmtJSON(w, http.StatusAccepted, map[string]string{
			"id":     id,
			"status": "triggered",
		})

	default:
		mgmtError(w, http.StatusMethodNotAllowed, "DELETE, PATCH, or POST only")
	}
}

// ── Bridge endpoints ──────────────────────────────────────────

func (m *ManagementServer) handleBridgeAdapters(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		mgmtError(w, http.StatusMethodNotAllowed, "GET only")
		return
	}
	adapters := m.listBridgeAdapters()
	if adapters == nil {
		// Same shape as /devices: an empty list, not JSON null, so a client never has to special-case
		// "bridge server not running" from "no adapters registered".
		adapters = []map[string]any{}
	}
	mgmtJSON(w, http.StatusOK, map[string]any{"adapters": adapters})
}

func (m *ManagementServer) listBridgeAdapters() []map[string]any {
	if m.bridgeServer == nil {
		return nil
	}
	m.bridgeServer.mu.RLock()
	defer m.bridgeServer.mu.RUnlock()

	adapters := make([]map[string]any, 0, len(m.bridgeServer.adapters))
	for name, a := range m.bridgeServer.adapters {
		caps := make([]string, 0, len(a.capabilities))
		for c := range a.capabilities {
			caps = append(caps, c)
		}

		project := ""
		m.bridgeServer.enginesMu.RLock()
		for pName, ref := range m.bridgeServer.engines {
			if ref.platform != nil && ref.platform.Name() == name {
				project = pName
				break
			}
		}
		m.bridgeServer.enginesMu.RUnlock()

		adapters = append(adapters, map[string]any{
			"platform":     name,
			"project":      project,
			"capabilities": caps,
		})
	}
	return adapters
}

// ── Global provider endpoints ─────────────────────────────────

func (m *ManagementServer) handleGlobalProviders(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		if m.listGlobalProviders == nil {
			mgmtJSON(w, http.StatusOK, map[string]any{"providers": []any{}})
			return
		}
		providers, err := m.listGlobalProviders()
		if err != nil {
			mgmtError(w, http.StatusInternalServerError, err.Error())
			return
		}
		for i := range providers {
			providers[i].Missing = globalProviderMissing(providers[i])
			providers[i].Incomplete = !globalProviderEffective(providers[i])
		}
		mgmtJSON(w, http.StatusOK, map[string]any{"providers": providers})

	case http.MethodPost:
		if m.addGlobalProvider == nil {
			mgmtError(w, http.StatusNotImplemented, "not configured")
			return
		}
		var body GlobalProviderInfo
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			mgmtError(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
			return
		}
		if body.Name == "" {
			mgmtError(w, http.StatusBadRequest, "name is required")
			return
		}
		if !globalProviderEffective(body) {
			mgmtError(w, http.StatusBadRequest, incompleteProviderMessage(body.Name))
			return
		}
		if !resolveGlobalProviderModel(w, r, &body) {
			return
		}
		if err := m.addGlobalProvider(body); err != nil {
			if strings.Contains(err.Error(), "already exists") {
				mgmtError(w, http.StatusConflict, err.Error())
			} else {
				mgmtError(w, http.StatusInternalServerError, err.Error())
			}
			return
		}
		mgmtJSON(w, http.StatusOK, map[string]any{"name": body.Name, "message": "provider added"})

	default:
		mgmtError(w, http.StatusMethodNotAllowed, "GET or POST only")
	}
}

// resolveGlobalProviderModel: #2113 — the provider's model, and each per-agent model, as the
// endpoint's model ID; a display name with no match answers 400.
func resolveGlobalProviderModel(w http.ResponseWriter, r *http.Request, body *GlobalProviderInfo) bool {
	model, err := ResolveModelID(r.Context(), body.BaseURL, body.APIKey, body.Model)
	if err == nil {
		body.Model = model
		for at, am := range body.AgentModels {
			base := body.BaseURL
			if ep := body.Endpoints[at]; ep != "" {
				base = ep
			}
			if am, err = ResolveModelID(r.Context(), base, body.APIKey, am); err != nil {
				break
			}
			body.AgentModels[at] = am
		}
	}
	// the model lists the switcher offers: an entry's model is sent to the API as is
	for i := 0; err == nil && i < len(body.Models); i++ {
		body.Models[i].Model, err = ResolveModelID(r.Context(), body.BaseURL, body.APIKey, body.Models[i].Model)
	}
	for at, list := range body.AgentModelLists {
		base := body.BaseURL
		if ep := body.Endpoints[at]; ep != "" {
			base = ep
		}
		for i := 0; err == nil && i < len(list); i++ {
			list[i].Model, err = ResolveModelID(r.Context(), base, body.APIKey, list[i].Model)
		}
	}
	if err != nil {
		mgmtError(w, http.StatusBadRequest, err.Error())
		return false
	}
	return true
}

func (m *ManagementServer) handleGlobalProviderRoutes(w http.ResponseWriter, r *http.Request) {
	rest := strings.TrimPrefix(r.URL.Path, "/api/v1/providers/")
	if rest == "" {
		m.handleGlobalProviders(w, r)
		return
	}

	// /providers/presets
	if rest == "presets" {
		m.handleProviderPresets(w, r)
		return
	}

	if rest == "presets/builtin" {
		m.handleBuiltinProviderPresets(w, r)
		return
	}

	// /providers/cc-switch — list providers from cc-switch database
	if rest == "cc-switch" {
		m.handleCCSwitchProviders(w, r)
		return
	}

	// /providers/{name} or /providers/{name}/...
	parts := strings.SplitN(rest, "/", 2)
	name := parts[0]

	switch r.Method {
	case http.MethodPut, http.MethodPatch:
		if m.updateGlobalProvider == nil {
			mgmtError(w, http.StatusNotImplemented, "not configured")
			return
		}
		var body GlobalProviderInfo
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			mgmtError(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
			return
		}
		if !globalProviderEffective(body) {
			mgmtError(w, http.StatusBadRequest, incompleteProviderMessage(body.Name))
			return
		}
		if !resolveGlobalProviderModel(w, r, &body) {
			return
		}
		if err := m.updateGlobalProvider(name, body); err != nil {
			if strings.Contains(err.Error(), "not found") {
				mgmtError(w, http.StatusNotFound, err.Error())
			} else {
				mgmtError(w, http.StatusInternalServerError, err.Error())
			}
			return
		}
		mgmtOK(w, "provider updated")

	case http.MethodDelete:
		if m.removeGlobalProvider == nil {
			mgmtError(w, http.StatusNotImplemented, "not configured")
			return
		}
		if err := m.removeGlobalProvider(name); err != nil {
			if strings.Contains(err.Error(), "not found") {
				mgmtError(w, http.StatusNotFound, err.Error())
			} else {
				mgmtError(w, http.StatusInternalServerError, err.Error())
			}
			return
		}
		m.purgeProviderFromEngines(name)
		mgmtOK(w, "provider removed")

	default:
		mgmtError(w, http.StatusMethodNotAllowed, "PUT, PATCH or DELETE only")
	}
}

// purgeProviderFromEngines removes a deleted global provider from every
// running engine's ProviderSwitcher so the runtime stays consistent.
func (m *ManagementServer) purgeProviderFromEngines(name string) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, e := range m.engines {
		ps, ok := e.agent.(ProviderSwitcher)
		if !ok {
			continue
		}
		providers := ps.ListProviders()
		for i, p := range providers {
			if p.Name == name {
				updated := append(providers[:i], providers[i+1:]...)
				ps.SetProviders(updated)
				syncWorkspaceProviderList(e, updated)
				break
			}
		}
	}
}

func (m *ManagementServer) handleProviderPresets(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		mgmtError(w, http.StatusMethodNotAllowed, "GET only")
		return
	}
	if m.fetchPresets == nil {
		mgmtJSON(w, http.StatusOK, &ProviderPresetsResponse{Version: 1})
		return
	}
	data, err := m.fetchPresets()
	if err != nil {
		mgmtError(w, http.StatusBadGateway, err.Error())
		return
	}
	mgmtJSON(w, http.StatusOK, data)
}

func (m *ManagementServer) handleBuiltinProviderPresets(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		mgmtError(w, http.StatusMethodNotAllowed, "GET only")
		return
	}
	data, err := loadBuiltinProviderPresets()
	if err != nil {
		mgmtError(w, http.StatusInternalServerError, err.Error())
		return
	}
	mgmtJSON(w, http.StatusOK, data)
}

func (m *ManagementServer) handleCCSwitchProviders(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		if m.listCCSwitchProviders == nil {
			mgmtJSON(w, http.StatusOK, map[string]any{"providers": []any{}, "available": false})
			return
		}
		providers, err := m.listCCSwitchProviders()
		if err != nil {
			mgmtJSON(w, http.StatusOK, map[string]any{"providers": []any{}, "available": false, "error": err.Error()})
			return
		}
		mgmtJSON(w, http.StatusOK, map[string]any{"providers": providers, "available": true})

	case http.MethodPost:
		if m.listCCSwitchProviders == nil || m.addGlobalProvider == nil {
			mgmtError(w, http.StatusNotImplemented, "not configured")
			return
		}
		var body struct {
			Names []string `json:"names"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			mgmtError(w, http.StatusBadRequest, "invalid JSON: "+err.Error())
			return
		}
		if len(body.Names) == 0 {
			mgmtError(w, http.StatusBadRequest, "names is required")
			return
		}

		all, err := m.listCCSwitchProviders()
		if err != nil {
			mgmtError(w, http.StatusInternalServerError, "read cc-switch: "+err.Error())
			return
		}
		byName := make(map[string]CCSwitchProviderInfo, len(all))
		for _, p := range all {
			byName[p.Name] = p
		}

		var imported, skipped []string
		for _, name := range body.Names {
			src, ok := byName[name]
			if !ok {
				skipped = append(skipped, name)
				continue
			}
			gp := GlobalProviderInfo{
				Name:    src.Name,
				APIKey:  src.APIKey,
				BaseURL: src.BaseURL,
				Model:   src.Model,
			}
			if src.AppType == "claude" {
				gp.AgentTypes = []string{"claudecode"}
			} else if src.AppType == "codex" {
				gp.AgentTypes = []string{"codex"}
			}
			if !globalProviderEffective(gp) {
				skipped = append(skipped, name)
				continue
			}
			if err := m.addGlobalProvider(gp); err != nil {
				skipped = append(skipped, name)
				continue
			}
			imported = append(imported, name)
		}
		mgmtJSON(w, http.StatusOK, map[string]any{
			"imported": imported,
			"skipped":  skipped,
		})

	default:
		mgmtError(w, http.StatusMethodNotAllowed, "GET or POST only")
	}
}

// resolveGlobalProviderForAgent creates a ProviderConfig from a GlobalProviderInfo,
// applying per-agent-type overrides for base_url, model, and models.
func resolveGlobalProviderForAgent(g GlobalProviderInfo, agentType string) ProviderConfig {
	pc := ProviderConfig{
		Name:    g.Name,
		APIKey:  g.APIKey,
		BaseURL: g.BaseURL,
		Model:   g.Model,
	}
	if ep, ok := g.Endpoints[agentType]; ok && ep != "" {
		pc.BaseURL = ep
	}
	if am, ok := g.AgentModels[agentType]; ok && am != "" {
		pc.Model = am
	}
	if aml, ok := g.AgentModelLists[agentType]; ok && len(aml) > 0 {
		pc.Models = make([]ModelOption, len(aml))
		for i, m := range aml {
			pc.Models[i] = ModelOption{Name: m.Model, Alias: m.Alias}
		}
	} else if len(g.Models) > 0 {
		pc.Models = make([]ModelOption, len(g.Models))
		for i, m := range g.Models {
			pc.Models[i] = ModelOption{Name: m.Model, Alias: m.Alias}
		}
	}
	return pc
}

// ── Skills API ──

type skillInfo struct {
	Name        string `json:"name"`
	DisplayName string `json:"display_name,omitempty"`
	Description string `json:"description,omitempty"`
	Source      string `json:"source"`
	Global      bool   `json:"global,omitempty"`
}

type projectSkills struct {
	Project   string      `json:"project"`
	AgentType string      `json:"agent_type"`
	Dirs      []string    `json:"dirs"`
	Skills    []skillInfo `json:"skills"`
}

func (m *ManagementServer) handleSkills(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		mgmtError(w, http.StatusMethodNotAllowed, "GET only")
		return
	}

	m.mu.RLock()
	defer m.mu.RUnlock()

	var result []projectSkills
	for name, e := range m.engines {
		skills := e.ListSkills()
		items := make([]skillInfo, 0, len(skills))
		for _, s := range skills {
			items = append(items, skillInfo{
				Name:        s.Name,
				DisplayName: s.DisplayName,
				Description: s.Description,
				Source:      s.Source,
				Global:      isGlobalSkillSource(s.Source),
			})
		}
		result = append(result, projectSkills{
			Project:   name,
			AgentType: e.AgentTypeName(),
			Dirs:      e.SkillDirs(),
			Skills:    items,
		})
	}

	var managed []managedSkill
	var pending []managedSkillRecord
	var err error
	if m.wizardDataDir != "" {
		managed, pending, err = listManagedSkills(m.wizardDataDir)
	}
	if err != nil {
		mgmtError(w, http.StatusInternalServerError, "read managed skills: "+err.Error())
		return
	}
	mgmtJSON(w, http.StatusOK, map[string]any{"projects": result, "managed_skills": managed, "pending_skills": pending})
}

func (m *ManagementServer) handleSkillPresets(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		mgmtError(w, http.StatusMethodNotAllowed, "GET only")
		return
	}
	if m.fetchSkillPresets == nil {
		mgmtJSON(w, http.StatusOK, &SkillPresetsResponse{Version: 1})
		return
	}
	data, err := m.fetchSkillPresets()
	if err != nil {
		mgmtError(w, http.StatusBadGateway, "fetch skill presets: "+err.Error())
		return
	}
	mgmtJSON(w, http.StatusOK, data)
}

// handleProjectAccountHome: GET the login directory the project's agent runs with, POST {"home": dir}
// to switch it ("" = the CLI's default login). #2230
func (m *ManagementServer) handleProjectAccountHome(w http.ResponseWriter, r *http.Request, project string, e *Engine) {
	switch r.Method {
	case http.MethodGet:
		home, err := engineAccountHome(e)
		if err != nil {
			mgmtError(w, http.StatusBadRequest, err.Error())
			return
		}
		mgmtJSON(w, http.StatusOK, map[string]any{"home": home})
	case http.MethodPost:
		var body struct {
			Home *string `json:"home"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.Home == nil {
			mgmtError(w, http.StatusBadRequest, `body must be {"home": "<dir>"} ("" = the CLI's default login)`)
			return
		}
		if h := strings.TrimSpace(*body.Home); h != "" && !filepath.IsAbs(h) {
			mgmtError(w, http.StatusBadRequest, "home must be an absolute path")
			return
		}
		var save func(option, dir string) error
		if m.accountHomeSave != nil {
			save = func(option, dir string) error { return m.accountHomeSave(project, option, dir) }
		}
		changed, err := switchAccountHome(e, *body.Home, save)
		if err != nil {
			status := http.StatusInternalServerError
			if errors.Is(err, ErrNoAccountHome) {
				status = http.StatusBadRequest
			}
			mgmtError(w, status, err.Error())
			return
		}
		mgmtJSON(w, http.StatusOK, map[string]any{"home": strings.TrimSpace(*body.Home), "changed": changed})
	default:
		mgmtError(w, http.StatusMethodNotAllowed, "GET or POST only")
	}
}
