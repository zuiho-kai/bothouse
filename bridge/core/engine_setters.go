package core

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"log/slog"
	"maps"
	"sort"
	"strings"
	"sync"
	"time"
)

// DefaultWorkspaceIdleTimeout is the default time a workspace can be idle
// before the reaper reclaims it.
const DefaultWorkspaceIdleTimeout = 15 * time.Minute

// SetMultiWorkspace enables multi-workspace mode for the engine.
func (e *Engine) SetMultiWorkspace(baseDir, bindingStorePath string) {
	e.multiWorkspace = true
	e.baseDir = baseDir
	e.workspaceBindings = NewWorkspaceBindingManager(bindingStorePath)
	e.workspacePool = newWorkspacePool(DefaultWorkspaceIdleTimeout)
	e.initFlows = make(map[string]*workspaceInitFlow)
	go e.runIdleReaper()
}

// SetWorkspaceIdleTimeout overrides the workspace idle reaper timeout.
// Must be called after SetMultiWorkspace. A zero value disables reaping.
func (e *Engine) SetWorkspaceIdleTimeout(d time.Duration) {
	if e.workspacePool != nil {
		e.workspacePool.mu.Lock()
		e.workspacePool.idleTimeout = d
		e.workspacePool.mu.Unlock()
	}
}

// SetWorkspaceInitAllowLocalPaths controls whether workspace init accepts
// existing local directories as targets. When false, init remains git-URL only.
func (e *Engine) SetWorkspaceInitAllowLocalPaths(allow bool) {
	e.workspaceInitAllowLocalPaths = allow
}

func (e *Engine) runIdleReaper() {
	ticker := time.NewTicker(1 * time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-e.ctx.Done():
			return
		case <-ticker.C:
			e.reapIdleWorkspaces()
		}
	}
}

func (e *Engine) reapIdleWorkspaces() {
	if e.workspacePool == nil {
		return
	}

	reaped := e.workspacePool.ReapIdle()
	if len(reaped) == 0 {
		return
	}

	reapedSet := make(map[string]struct{}, len(reaped))
	for _, ws := range reaped {
		reapedSet[ws] = struct{}{}
	}

	type cleanupTarget struct {
		key   string
		state *interactiveState
	}

	var targets []cleanupTarget
	e.interactiveMu.Lock()
	for key, state := range e.interactiveStates {
		if _, ok := reapedSet[state.workspaceDir]; ok {
			targets = append(targets, cleanupTarget{key: key, state: state})
		}
	}
	e.interactiveMu.Unlock()

	for _, target := range targets {
		e.cleanupInteractiveState(target.key, target.state)
	}
	for _, ws := range reaped {
		slog.Info("workspace idle-reaped", "workspace", ws)
	}
}

// SetHooks configures the lifecycle event hook manager.
func (e *Engine) SetHooks(hm *HookManager) {
	e.hooks = hm
}

// SetShell configures the shell binary, flag, and shell profile used for exec.
func (e *Engine) SetShell(shell, flag, shellProfile string) {
	e.shell = shell
	e.shellFlag = flag
	e.shellProfile = shellProfile
}

func (e *Engine) SetSpeechConfig(cfg SpeechCfg) {
	e.speech = cfg
}

// SetTTSConfig configures the text-to-speech subsystem.
func (e *Engine) SetTTSConfig(cfg *TTSCfg) {
	e.tts = cfg
}

// SetTTSSaveFunc registers a callback that persists TTS mode changes.
func (e *Engine) SetTTSSaveFunc(fn func(mode string) error) {
	e.ttsSaveFunc = fn
}

// SetDisplayConfig overrides the default truncation settings.
func (e *Engine) SetDisplayConfig(cfg DisplayCfg) {
	e.display = cfg
}

// SetInstantReply configures the immediate confirmation reply.
func (e *Engine) SetInstantReply(cfg InstantReplyCfg) {
	e.instantReply = cfg
}

// SetReferenceConfig configures local reference normalization/rendering.
func (e *Engine) SetReferenceConfig(cfg ReferenceRenderCfg) {
	e.references = normalizeReferenceRenderCfg(cfg)
}

// estimateTokensWithPendingAssistant is like estimateTokens but includes an assistant
// message not yet written to history (used at EventResult before AddHistory).
func estimateTokensWithPendingAssistant(entries []HistoryEntry, pendingAssistant string) int {
	// Heuristic: ~1 token per 4 characters in mixed English/Chinese.
	count := 0
	for _, h := range entries {
		count += len([]rune(h.Content))
	}
	if pendingAssistant != "" {
		count += len([]rune(pendingAssistant))
	}
	if count == 0 {
		return 0
	}
	return (count + 3) / 4
}

// SetAutoCompressConfig configures automatic context compression.
func (e *Engine) SetAutoCompressConfig(enabled bool, maxTokens int, minGap time.Duration) {
	e.autoCompressEnabled = enabled
	e.autoCompressMaxTokens = maxTokens
	if minGap <= 0 {
		minGap = 30 * time.Minute
	}
	e.autoCompressMinGap = minGap
}

// SetResetOnIdle configures automatic session rotation after prolonged inactivity.
// A zero or negative duration disables the behavior.
func (e *Engine) SetResetOnIdle(d time.Duration) {
	if d <= 0 {
		e.resetOnIdle = 0
		return
	}
	e.resetOnIdle = d
}

// SetAgentSessionIdleTimeout 配置单轮正常结束后的 live agent 空闲关闭时间。
// 小于等于 0 表示禁用。
func (e *Engine) SetAgentSessionIdleTimeout(d time.Duration) {
	if d <= 0 {
		e.agentSessionIdleTimeoutNanos.Store(0)
		e.cancelAllAgentSessionIdleCloses()
		return
	}
	e.agentSessionIdleTimeoutNanos.Store(int64(d))
}

func (e *Engine) cancelAllAgentSessionIdleCloses() {
	e.interactiveMu.Lock()
	states := make([]*interactiveState, 0, len(e.interactiveStates))
	for _, state := range e.interactiveStates {
		states = append(states, state)
	}
	e.interactiveMu.Unlock()
	for _, state := range states {
		e.cancelAgentSessionIdleClose(state)
	}
}

// SetShowContextIndicator controls whether the reply footer's first line
// (model / reasoning effort / token counts / context %) is rendered.
// Subordinate to SetReplyFooterEnabled — when the footer is disabled overall,
// this flag has no effect.
func (e *Engine) SetShowContextIndicator(show bool) {
	e.showContextIndicator = show
}

// SetShowWorkdirIndicator controls whether the reply footer's second line
// (workspace directory) is rendered. Subordinate to SetReplyFooterEnabled.
func (e *Engine) SetShowWorkdirIndicator(show bool) {
	e.showWorkdirIndicator = show
}

// SetShowQuotaIndicator controls whether the status line carries the account
// quota. When false the quota is never queried; model and context stay.
func (e *Engine) SetShowQuotaIndicator(show bool) {
	e.hideQuotaIndicator.Store(!show)
}

// SetShowQuotaStatus controls the quota status texts (unavailable, no data,
// querying, query failed). false = without a measured quota the footer says
// nothing about quota. Default true.
func (e *Engine) SetShowQuotaStatus(show bool) {
	e.hideQuotaStatus.Store(!show)
}

// SetSubagentPolicyEnabled controls whether each agent turn is prefixed with
// the delegation policy (core/subagent.go). Default on.
func (e *Engine) SetSubagentPolicyEnabled(on bool) {
	e.skipSubagentPolicy.Store(!on)
}

// SetReplyFooterEnabled is the master toggle for the per-turn reply footer.
// When false, no footer (statusline-style or single-line) is emitted, and the
// per-line flags (SetShowContextIndicator / SetShowWorkdirIndicator) become
// no-ops.
func (e *Engine) SetReplyFooterEnabled(show bool) {
	e.replyFooterEnabled = show
}

// SetFilterExternalSessions controls whether /list, /switch, /delete, etc.
// hide sessions created by direct CLI usage in the same work_dir.
// Default false = show all sessions from the agent.
func (e *Engine) SetFilterExternalSessions(v bool) {
	e.filterExternalSessions = v
}

func (e *Engine) SetWebSetupFunc(fn func() (int, string, bool, error)) { e.webSetupFunc = fn }
func (e *Engine) SetWebStatusFunc(fn func() string)                    { e.webStatusFunc = fn }

func (e *Engine) SetSkipGit(skipGit bool) {
	e.skipGit = skipGit
}

// SetInjectSender controls whether sender identity (platform and user ID) is
// prepended to each message before forwarding it to the agent. When enabled,
// the agent receives a preamble line like:
//
//	[cc-connect sender_id=ou_abc123 platform=feishu]
//
// This allows the agent to identify who sent the message and adjust behavior
// accordingly (e.g. personal task views, role-based access control).
func (e *Engine) SetInjectSender(v bool) {
	e.injectSender = v
}

// SetAttachmentSendEnabled controls whether side-channel image/file delivery is allowed.
func (e *Engine) SetAttachmentSendEnabled(v bool) {
	e.attachmentSendEnabled = v
}

// SetObserveConfig enables terminal session observation.
// projectDir is the Claude Code project directory containing session JSONL files.
// sessionKey identifies the Slack channel to forward messages to.
func (e *Engine) SetObserveConfig(projectDir, sessionKey string) {
	e.observeEnabled = true
	e.observeProjectDir = projectDir
	e.observeSessionKey = sessionKey
}

func (e *Engine) SetLanguageSaveFunc(fn func(Language) error) {
	e.i18n.SetSaveFunc(fn)
}

// findObserverTarget returns the first platform that implements ObserverTarget,
// or nil if none do.
func (e *Engine) findObserverTarget() ObserverTarget {
	for _, p := range e.platforms {
		if ot, ok := p.(ObserverTarget); ok {
			return ot
		}
	}
	return nil
}

func (e *Engine) SetProviderSaveFunc(fn func(providerName string) error) {
	e.providerSaveFunc = fn
}

func (e *Engine) SetProviderAddSaveFunc(fn func(ProviderConfig) error) {
	e.providerAddSaveFunc = fn
}

func (e *Engine) SetProviderRemoveSaveFunc(fn func(string) error) {
	e.providerRemoveSaveFunc = fn
}

func (e *Engine) SetProviderModelSaveFunc(fn func(providerName, model string) error) {
	e.providerModelSaveFunc = fn
}

func (e *Engine) SetProviderRefsSaveFunc(fn func(refs []string) error) {
	e.providerRefsSaveFunc = fn
}

func (e *Engine) SetListGlobalProvidersFunc(fn func(agentType string) ([]ProviderConfig, error)) {
	e.listGlobalProvidersFunc = fn
}

// SetReasoningEffortSaveFunc persists the project agent's reasoning effort, so a
// restart does not fall back to the config default (2026-10-22 23:21 G哥 cutover).
func (e *Engine) SetReasoningEffortSaveFunc(fn func(effort string) error) {
	e.effortSaveFunc = fn
}

func (e *Engine) SetModelSaveFunc(fn func(model string) error) {
	e.modelSaveFunc = fn
}

// AddPlatform appends a platform to the engine after construction.
// The platform is started and wired during the next Engine.Start call,
// or if the engine is already running, it is started immediately.
func (e *Engine) AddPlatform(p Platform) {
	e.platforms = append(e.platforms, p)
}

// Platforms returns a copy of the engine's platform list.
func (e *Engine) Platforms() []Platform {
	return append([]Platform(nil), e.platforms...)
}

func (e *Engine) SetCronScheduler(cs *CronScheduler) {
	e.cronScheduler = cs
}

func (e *Engine) SetTimerScheduler(ts *TimerScheduler) {
	e.timerScheduler = ts
}

func (e *Engine) SetHeartbeatScheduler(hs *HeartbeatScheduler) {
	e.heartbeatScheduler = hs
}

func (e *Engine) SetCommandSaveAddFunc(fn func(name, description, prompt, exec, workDir string) error) {
	e.commandSaveAddFunc = fn
}

func (e *Engine) SetCommandSaveDelFunc(fn func(name string) error) {
	e.commandSaveDelFunc = fn
}

func (e *Engine) SetDisplaySaveFunc(fn func(mode *string, thinkingMessages *bool, thinkingMaxLen, toolMaxLen *int, toolMessages *bool) error) {
	e.displaySaveFunc = fn
}

// ConfigReloadResult describes what was updated by a config reload.
type ConfigReloadResult struct {
	DisplayUpdated   bool
	ProvidersUpdated int
	CommandsUpdated  int
	// RestartKeys lists platform options ("<platform>.<key>") that changed in config.toml
	// but only take effect after a restart.
	RestartKeys []string
}

// OptionsReloader is implemented by platforms that can take some options from a
// reloaded config.toml while running. ReloadOptions returns the changed keys that still
// need a restart.
type OptionsReloader interface {
	ReloadOptions(opts map[string]any) []string
}

// AllowFromUpdater is optionally implemented by platforms that can update allow_from
// in memory while running (e.g. from management API PATCH).
type AllowFromUpdater interface {
	SetAllowFrom(allowFrom string)
}

// ParseLiveStringOption reads key from opts during live reload. An absent key
// clears to "" (matching startup defaults); a present non-string keeps cur so a
// malformed config edit cannot silently drop allowlist restrictions.
func ParseLiveStringOption(opts map[string]any, key, cur string) (string, bool) {
	raw, exists := opts[key]
	if !exists {
		return "", true
	}
	s, ok := raw.(string)
	if !ok {
		slog.Warn("config reload: ignoring non-string allowlist option", "key", key, "type", fmt.Sprintf("%T", raw))
		return cur, false
	}
	return strings.TrimSpace(s), true
}

// ReadLiveString safely reads a string field guarded by mu.
func ReadLiveString(mu *sync.RWMutex, src *string) string {
	mu.RLock()
	defer mu.RUnlock()
	return *src
}

// WriteLiveString safely writes a trimmed string field guarded by mu.
func WriteLiveString(mu *sync.RWMutex, dst *string, val string) {
	mu.Lock()
	*dst = strings.TrimSpace(val)
	mu.Unlock()
}

// ChangedOptionKeys returns sorted option keys whose value in opts differs from
// startOpts, excluding keys in liveKeys (applied without restart) and internal "cc_*" keys.
func ChangedOptionKeys(startOpts, opts map[string]any, liveKeys ...string) []string {
	skip := make(map[string]bool, len(liveKeys))
	for _, k := range liveKeys {
		skip[k] = true
	}
	seen := make(map[string]bool, len(startOpts)+len(opts))
	var changed []string
	for _, m := range []map[string]any{startOpts, opts} {
		for k := range m {
			if seen[k] || skip[k] || strings.HasPrefix(k, "cc_") {
				continue
			}
			seen[k] = true
			a, inStart := startOpts[k]
			b, inNew := opts[k]
			if inStart != inNew || fmt.Sprint(a) != fmt.Sprint(b) {
				changed = append(changed, k)
			}
		}
	}
	sort.Strings(changed)
	return changed
}

// ReloadAllowFromOption applies opts["allow_from"] to dst under mu and returns
// ChangedOptionKeys(startOpts, opts, "allow_from", extraLiveKeys...).
func ReloadAllowFromOption(mu *sync.RWMutex, dst *string, startOpts, opts map[string]any, extraLiveKeys ...string) []string {
	mu.Lock()
	if val, ok := ParseLiveStringOption(opts, "allow_from", *dst); ok {
		*dst = val
	}
	mu.Unlock()
	live := make([]string, 0, 1+len(extraLiveKeys))
	live = append(live, "allow_from")
	live = append(live, extraLiveKeys...)
	return ChangedOptionKeys(startOpts, opts, live...)
}

var accessReloadMu sync.Mutex

// WithAccessReloadLock serializes config reload and management save+apply steps
// so an older snapshot cannot overwrite a newer allowlist or admin_from update.
func WithAccessReloadLock(fn func()) {
	accessReloadMu.Lock()
	defer accessReloadMu.Unlock()
	fn()
}

func platformConfigType(p Platform) string {
	if pt, ok := p.(interface{ PlatformType() string }); ok {
		return pt.PlatformType()
	}
	return p.Name()
}

func lookupPlatformAllowFrom(byType map[string]string, name, cfgType string) (string, bool) {
	name = strings.TrimSpace(name)
	if name != "" && !strings.EqualFold(name, cfgType) {
		for k, v := range byType {
			if strings.EqualFold(strings.TrimSpace(k), name) {
				return v, true
			}
		}
	}
	for k, v := range byType {
		if strings.EqualFold(strings.TrimSpace(k), cfgType) {
			return v, true
		}
	}
	return "", false
}

func setPlatformAllowFrom(e *Engine, byType map[string]string) {
	if len(byType) == 0 {
		return
	}
	for _, p := range e.platforms {
		u, ok := p.(AllowFromUpdater)
		if !ok {
			continue
		}
		if af, matched := lookupPlatformAllowFrom(byType, p.Name(), platformConfigType(p)); matched {
			u.SetAllowFrom(af)
		}
	}
}

func hasRunningPlatform(e *Engine, platType string) bool {
	for _, p := range e.platforms {
		if strings.EqualFold(p.Name(), platType) || strings.EqualFold(platformConfigType(p), platType) {
			return true
		}
	}
	return false
}

// StartOptionsProvider is optionally implemented by platforms that retain their
// startup options so reload dispatch can match each running instance stably.
type StartOptionsProvider interface {
	StartOptions() map[string]any
}

var platformIdentityKeys = []string{
	"agent_id",
	"app_id",
	"app_token",
	"base_url",
	"bot_id",
	"bot_token",
	"callback_path",
	"corp_id",
	"domain",
	"dsh_member_name",
	"guild_id",
	"http_url",
	"listen",
	"mode",
	"port",
	"token",
	"transport",
	"webhook_path",
	"ws_url",
	LocalDSHRoomOption,
}

// platformIdentityHashChars is the short hex prefix of SHA-256 used to identify
// platform instances without exposing secrets in map keys or restart notices.
// source: 6-byte SHA-256 prefix provides collision-safe per-project instance keys.
const platformIdentityHashChars = 12

// PlatformInstanceBaseKey returns a deterministic instance key for a platform
// configuration based on its explicit name or immutable identity options,
// falling back to the normalized platform type.
func PlatformInstanceBaseKey(platType string, opts map[string]any) string {
	normType := strings.ToLower(strings.TrimSpace(platType))
	if opts != nil {
		if name, _ := opts["name"].(string); strings.TrimSpace(name) != "" {
			return strings.TrimSpace(name)
		}
		h := sha256.New()
		hasField := false
		for _, k := range platformIdentityKeys {
			v, ok := opts[k]
			if !ok || v == nil {
				continue
			}
			s := strings.TrimSpace(fmt.Sprint(v))
			if s == "" {
				continue
			}
			if !hasField {
				h.Write([]byte(normType))
				h.Write([]byte{0})
				hasField = true
			}
			h.Write([]byte(k))
			h.Write([]byte{'='})
			h.Write([]byte(s))
			h.Write([]byte{0})
		}
		if hasField {
			sum := hex.EncodeToString(h.Sum(nil))
			return normType + "#" + sum[:platformIdentityHashChars]
		}
	}
	return normType
}

func platformInstanceLookupKey(p Platform) (cfgType, baseKey string) {
	cfgType = strings.ToLower(strings.TrimSpace(platformConfigType(p)))
	if sp, ok := p.(StartOptionsProvider); ok {
		return cfgType, PlatformInstanceBaseKey(cfgType, sp.StartOptions())
	}
	if name := strings.TrimSpace(p.Name()); name != "" && !strings.EqualFold(name, cfgType) {
		return cfgType, name
	}
	return cfgType, cfgType
}

// PlatformReloadEntry describes one configured platform entry for hot-reload matching.
type PlatformReloadEntry struct {
	Type     string
	Disabled bool
	Options  map[string]any
}

type reloadRunMeta struct {
	plat            Platform
	isInternal      bool
	cfgType         string
	platName        string
	hasCustomName   bool
	baseKey         string
	baseOrd         int
	typeOrd         int
	keyPrefix       string
	startIdx        int
	startAllBaseOrd int
	startOpts       map[string]any
}

type reloadEntryMeta struct {
	entry         PlatformReloadEntry
	cfgType       string
	customName    string
	hasCustomName bool
	baseKey       string
	allBaseOrd    int
	typeOrd       int
}

func platformHasCustomName(p Platform, cfgType string) bool {
	if sp, ok := p.(StartOptionsProvider); ok {
		if n, _ := sp.StartOptions()["name"].(string); strings.TrimSpace(n) != "" {
			return true
		}
		return false
	}
	name := strings.TrimSpace(p.Name())
	return name != "" && !strings.EqualFold(name, cfgType)
}

func platformTypeKey(cfgType, baseKey string) string {
	return cfgType + "\x00" + baseKey
}

func buildReloadEntryMetas(entries []PlatformReloadEntry) (metas []reloadEntryMeta, allBaseCount, activeBaseCount, typeCount map[string]int) {
	metas = make([]reloadEntryMeta, len(entries))
	allBaseCount = make(map[string]int, len(entries))
	activeBaseCount = make(map[string]int, len(entries))
	typeCount = make(map[string]int, len(entries))
	for i, ent := range entries {
		cfgType := strings.ToLower(strings.TrimSpace(ent.Type))
		var customName string
		if ent.Options != nil {
			customName, _ = ent.Options["name"].(string)
			customName = strings.TrimSpace(customName)
		}
		baseKey := PlatformInstanceBaseKey(cfgType, ent.Options)
		tKey := platformTypeKey(cfgType, baseKey)
		allOrd := allBaseCount[tKey]
		allBaseCount[tKey]++
		if !ent.Disabled {
			activeBaseCount[tKey]++
		}
		tOrd := typeCount[cfgType]
		typeCount[cfgType]++
		metas[i] = reloadEntryMeta{
			entry:         ent,
			cfgType:       cfgType,
			customName:    customName,
			hasCustomName: customName != "",
			baseKey:       baseKey,
			allBaseOrd:    allOrd,
			typeOrd:       tOrd,
		}
	}
	return metas, allBaseCount, activeBaseCount, typeCount
}

func buildReloadRunMetas(e *Engine, started []PlatformReloadEntry) (runs []reloadRunMeta, runBaseCount, runTypeCount, startBaseCount map[string]int) {
	runs = make([]reloadRunMeta, len(e.platforms))
	runBaseCount = make(map[string]int, len(e.platforms))
	runTypeCount = make(map[string]int, len(e.platforms))
	var nonInternalIdx []int
	for i, p := range e.platforms {
		if _, isBridge := p.(*BridgePlatform); isBridge {
			runs[i] = reloadRunMeta{plat: p, isInternal: true, startIdx: -1, startAllBaseOrd: -1}
			continue
		}
		cfgType, baseKey := platformInstanceLookupKey(p)
		tKey := platformTypeKey(cfgType, baseKey)
		platName := strings.TrimSpace(p.Name())
		bOrd := runBaseCount[tKey]
		runBaseCount[tKey]++
		tOrd := runTypeCount[cfgType]
		runTypeCount[cfgType]++
		runs[i] = reloadRunMeta{
			plat:            p,
			cfgType:         cfgType,
			platName:        platName,
			hasCustomName:   platformHasCustomName(p, cfgType),
			baseKey:         baseKey,
			baseOrd:         bOrd,
			typeOrd:         tOrd,
			startIdx:        -1,
			startAllBaseOrd: -1,
		}
		nonInternalIdx = append(nonInternalIdx, i)
	}
	for i := range runs {
		if runs[i].isInternal {
			continue
		}
		keyPrefix := runs[i].platName
		if keyPrefix == "" {
			keyPrefix = runs[i].cfgType
		}
		if runTypeCount[runs[i].cfgType] > 1 && strings.EqualFold(keyPrefix, runs[i].cfgType) {
			keyPrefix = fmt.Sprintf("%s#%d", keyPrefix, runs[i].typeOrd)
		}
		runs[i].keyPrefix = keyPrefix
	}
	if len(started) > 0 {
		startedMetas, sAllBaseCount, _, _ := buildReloadEntryMetas(started)
		startBaseCount = sAllBaseCount
		var activeStarted []int
		for idx, sm := range startedMetas {
			if !sm.entry.Disabled {
				activeStarted = append(activeStarted, idx)
			}
		}
		if len(activeStarted) == len(nonInternalIdx) {
			aligned := true
			for k, rIdx := range nonInternalIdx {
				if runs[rIdx].cfgType != startedMetas[activeStarted[k]].cfgType {
					aligned = false
					break
				}
			}
			if aligned {
				for k, rIdx := range nonInternalIdx {
					sIdx := activeStarted[k]
					runs[rIdx].startIdx = sIdx
					runs[rIdx].startAllBaseOrd = startedMetas[sIdx].allBaseOrd
					runs[rIdx].startOpts = startedMetas[sIdx].entry.Options
				}
			}
		}
	}
	return runs, runBaseCount, runTypeCount, startBaseCount
}

func applyReloadToPlatform(run reloadRunMeta, opts, startOpts map[string]any, restart *[]string) {
	if r, ok := run.plat.(OptionsReloader); ok {
		emitted := r.ReloadOptions(opts)
		seen := make(map[string]bool, len(emitted))
		for _, k := range emitted {
			seen[k] = true
			*restart = append(*restart, run.keyPrefix+"."+k)
		}
		if startOpts != nil {
			for _, k := range platformIdentityKeys {
				if seen[k] {
					continue
				}
				a, inStart := startOpts[k]
				b, inNew := opts[k]
				if inStart != inNew || fmt.Sprint(a) != fmt.Sprint(b) {
					*restart = append(*restart, run.keyPrefix+"."+k)
				}
			}
		}
		return
	}
	if startOpts != nil && fmt.Sprint(startOpts) != fmt.Sprint(opts) {
		*restart = append(*restart, run.keyPrefix)
	}
}

// ReloadPlatformEntries matches configured platform entries (including disabled ones)
// against e's running platforms without shifting duplicate ordinals or letting a disabled
// instance take over another entry's policy. Unmatched active entries always report restart keys.
func ReloadPlatformEntries(e *Engine, entries, started []PlatformReloadEntry) []string {
	runs, runBaseCount, runTypeCount, startBaseCount := buildReloadRunMetas(e, started)
	entryMetas, allBaseCount, activeBaseCount, entryTypeCount := buildReloadEntryMetas(entries)

	// Duplicate groups whose membership changed (entry removed or identity edited) have shifted
	// ordinals and cannot be disambiguated safely; hold live updates and report restart instead.
	ambiguousDup := make(map[string]bool)
	expectedBaseCount := runBaseCount
	if startBaseCount != nil {
		expectedBaseCount = startBaseCount
	}
	for tKey, expCount := range expectedBaseCount {
		if expCount > 1 && allBaseCount[tKey] != expCount {
			ambiguousDup[tKey] = true
		}
	}

	matchedRun := make([]bool, len(runs))
	disabledRun := make([]bool, len(runs))
	matchedEntry := make([]bool, len(entryMetas))
	var restart []string

	// Pass 1a: match custom-named active entries first (same platform type) so a disabled shadow cannot win.
	for r, run := range runs {
		if run.isInternal || !run.hasCustomName {
			continue
		}
		tKey := platformTypeKey(run.cfgType, run.baseKey)
		if activeBaseCount[tKey] != 1 {
			continue
		}
		for c, em := range entryMetas {
			if matchedEntry[c] || em.entry.Disabled || em.cfgType != run.cfgType || em.baseKey != run.baseKey {
				continue
			}
			matchedRun[r] = true
			matchedEntry[c] = true
			applyReloadToPlatform(run, em.entry.Options, run.startOpts, &restart)
			break
		}
	}

	// Pass 1b: match remaining platforms by (cfgType, baseKey) and unshifted all-entry ordinal for duplicates.
	for r, run := range runs {
		if run.isInternal || matchedRun[r] {
			continue
		}
		tKey := platformTypeKey(run.cfgType, run.baseKey)
		if ambiguousDup[tKey] {
			continue
		}
		wantOrd := run.baseOrd
		if run.startAllBaseOrd >= 0 {
			wantOrd = run.startAllBaseOrd
		}
		multi := allBaseCount[tKey] > 1 || runBaseCount[tKey] > 1
		for c, em := range entryMetas {
			if matchedEntry[c] || em.cfgType != run.cfgType || em.baseKey != run.baseKey {
				continue
			}
			if multi && em.allBaseOrd != wantOrd {
				continue
			}
			matchedRun[r] = true
			matchedEntry[c] = true
			if em.entry.Disabled {
				disabledRun[r] = true
			} else {
				applyReloadToPlatform(run, em.entry.Options, run.startOpts, &restart)
			}
			break
		}
	}

	// Pass 2: only when a single non-disabled unnamed platform and a single active unnamed entry
	// of the same type remain (and neither belongs to an ambiguous duplicate group), pair them
	// so editing one instance's identity option (e.g. token) updates its allowlist and signals restart.
	// Multi-instance simultaneous changes remain unmatched to avoid swapping policies across reordered entries.
	unmatchedRunsByType := make(map[string][]int)
	for r, run := range runs {
		if run.isInternal || matchedRun[r] || disabledRun[r] || run.hasCustomName {
			continue
		}
		if ambiguousDup[platformTypeKey(run.cfgType, run.baseKey)] {
			continue
		}
		unmatchedRunsByType[run.cfgType] = append(unmatchedRunsByType[run.cfgType], r)
	}
	unmatchedEntriesByType := make(map[string][]int)
	for c, em := range entryMetas {
		if matchedEntry[c] || em.entry.Disabled || em.hasCustomName {
			continue
		}
		if ambiguousDup[platformTypeKey(em.cfgType, em.baseKey)] {
			continue
		}
		unmatchedEntriesByType[em.cfgType] = append(unmatchedEntriesByType[em.cfgType], c)
	}
	for cfgType, rList := range unmatchedRunsByType {
		cList := unmatchedEntriesByType[cfgType]
		if len(rList) == 1 && len(cList) == 1 {
			r, c := rList[0], cList[0]
			matchedRun[r] = true
			matchedEntry[c] = true
			applyReloadToPlatform(runs[r], entryMetas[c].entry.Options, runs[r].startOpts, &restart)
		}
	}

	// Pass 3: never drop an unmatched active entry silently; signal restart required.
	for c, em := range entryMetas {
		if matchedEntry[c] || em.entry.Disabled {
			continue
		}
		key := em.customName
		if key == "" {
			key = em.cfgType
			if entryTypeCount[em.cfgType] > 1 || runTypeCount[em.cfgType] > 0 {
				key = fmt.Sprintf("%s#%d", em.cfgType, em.typeOrd)
			}
		}
		restart = append(restart, key)
	}
	return restart
}

func lookupPlatformOptions(m map[string]map[string]any, p Platform, cfgType, baseKey string, baseOrd, baseCount, typeCount int) (string, map[string]any, bool) {
	if len(m) == 0 {
		return "", nil, false
	}
	if baseCount > 1 {
		k := fmt.Sprintf("%s#%d", baseKey, baseOrd)
		opts, ok := m[k]
		return k, opts, ok
	}
	if opts, ok := m[baseKey]; ok {
		return baseKey, opts, true
	}
	if name := strings.TrimSpace(p.Name()); name != "" && name != baseKey {
		if opts, ok := m[name]; ok {
			return name, opts, true
		}
	}
	if typeCount != 1 {
		return "", nil, false
	}
	if opts, ok := m[cfgType]; ok {
		return cfgType, opts, true
	}
	var matchedKey string
	var matched map[string]any
	matchCount := 0
	prefix := cfgType + "#"
	for k, v := range m {
		if strings.HasPrefix(k, prefix) {
			matchedKey = k
			matched = v
			matchCount++
		}
	}
	if matchCount == 1 {
		return matchedKey, matched, true
	}
	return "", nil, false
}

// ReloadPlatformOptions hands each running platform its options from the reloaded config
// (keyed by platform instance identity or platform type). It returns "<key>.<opt>" for every change
// that needs a restart; a platform without OptionsReloader reports "<key>" when its options changed at all.
func (e *Engine) ReloadPlatformOptions(byInstance map[string]map[string]any, started map[string]map[string]any) []string {
	typeCount := make(map[string]int, len(e.platforms))
	baseCount := make(map[string]int, len(e.platforms))
	type platformKeyMeta struct {
		cfgType       string
		baseKey       string
		hasCustomName bool
		baseOrd       int
		typeOrd       int
		keyPrefix     string
	}
	metas := make([]platformKeyMeta, len(e.platforms))
	for i, p := range e.platforms {
		cfgType, baseKey := platformInstanceLookupKey(p)
		metas[i] = platformKeyMeta{
			cfgType:       cfgType,
			baseKey:       baseKey,
			hasCustomName: platformHasCustomName(p, cfgType),
		}
		typeCount[cfgType]++
		baseCount[baseKey]++
	}
	seenBase := make(map[string]int, len(e.platforms))
	seenType := make(map[string]int, len(e.platforms))
	for i, p := range e.platforms {
		metas[i].baseOrd = seenBase[metas[i].baseKey]
		seenBase[metas[i].baseKey]++
		metas[i].typeOrd = seenType[metas[i].cfgType]
		seenType[metas[i].cfgType]++
		keyPrefix := strings.TrimSpace(p.Name())
		if keyPrefix == "" {
			keyPrefix = metas[i].cfgType
		}
		if typeCount[metas[i].cfgType] > 1 && strings.EqualFold(keyPrefix, metas[i].cfgType) {
			keyPrefix = fmt.Sprintf("%s#%d", keyPrefix, metas[i].typeOrd)
		}
		metas[i].keyPrefix = keyPrefix
	}

	consumed := make(map[string]bool, len(byInstance))
	matchedRun := make([]bool, len(e.platforms))
	var restart []string
	for i, p := range e.platforms {
		meta := metas[i]
		matchedKey, opts, ok := lookupPlatformOptions(byInstance, p, meta.cfgType, meta.baseKey, meta.baseOrd, baseCount[meta.baseKey], typeCount[meta.cfgType])
		if !ok {
			continue
		}
		consumed[matchedKey] = true
		matchedRun[i] = true
		_, startOpts, _ := lookupPlatformOptions(started, p, meta.cfgType, meta.baseKey, meta.baseOrd, baseCount[meta.baseKey], typeCount[meta.cfgType])
		applyReloadToPlatform(reloadRunMeta{plat: p, keyPrefix: meta.keyPrefix}, opts, startOpts, &restart)
	}

	// Handle any remaining unconsumed keys in byInstance (e.g. an identity option changed on one
	// of multiple same-type instances, or a new instance added) so they are never silently dropped.
	if len(consumed) < len(byInstance) {
		unconsumedByType := make(map[string][]string)
		var otherUnconsumed []string
		for k := range byInstance {
			if consumed[k] {
				continue
			}
			ct := k
			if prefix, _, ok := strings.Cut(k, "#"); ok {
				ct = prefix
			}
			if typeCount[ct] > 0 {
				unconsumedByType[ct] = append(unconsumedByType[ct], k)
			} else {
				otherUnconsumed = append(otherUnconsumed, k)
			}
		}
		for ct, keys := range unconsumedByType {
			sort.Strings(keys)
			var unmatched []int
			for i := range e.platforms {
				if !matchedRun[i] && !metas[i].hasCustomName && metas[i].cfgType == ct {
					unmatched = append(unmatched, i)
				}
			}
			if len(unmatched) > 0 && len(unmatched) == len(keys) {
				for kIdx, rIdx := range unmatched {
					k := keys[kIdx]
					consumed[k] = true
					matchedRun[rIdx] = true
					_, startOpts, _ := lookupPlatformOptions(started, e.platforms[rIdx], metas[rIdx].cfgType, metas[rIdx].baseKey, metas[rIdx].baseOrd, baseCount[metas[rIdx].baseKey], typeCount[metas[rIdx].cfgType])
					applyReloadToPlatform(reloadRunMeta{plat: e.platforms[rIdx], keyPrefix: metas[rIdx].keyPrefix}, byInstance[k], startOpts, &restart)
				}
				continue
			}
			for _, k := range keys {
				restart = append(restart, k)
			}
		}
		sort.Strings(otherUnconsumed)
		restart = append(restart, otherUnconsumed...)
	}
	return restart
}

func (e *Engine) SetConfigReloadFunc(fn func() (*ConfigReloadResult, error)) {
	e.configReloadFunc = fn
}

// SetChannelIsolationEnabled applies [channel_isolation].enabled from config.
func (e *Engine) SetChannelIsolationEnabled(enabled bool) {
	if e == nil {
		return
	}
	e.channelIsolationEnabled.Store(enabled)
	e.channelIsolationConfigured.Store(true)
}

// ChannelIsolationEnabled reports the configured [channel_isolation].enabled flag.
func (e *Engine) ChannelIsolationEnabled() bool {
	if e == nil {
		return false
	}
	return e.channelIsolationEnabled.Load()
}

// GetAgent returns the engine's agent (for type assertions like ProviderSwitcher).
func (e *Engine) GetAgent() Agent {
	return e.agent
}

// GetSessions returns the Engine's session manager (for testing).
func (e *Engine) GetSessions() *SessionManager {
	return e.sessions
}

// AddCommand registers a custom slash command.
func (e *Engine) AddCommand(name, description, prompt, exec, workDir, source string) {
	e.commands.Add(name, description, prompt, exec, workDir, source)
}

// ClearCommands removes all commands from the given source.
func (e *Engine) ClearCommands(source string) {
	e.commands.ClearSource(source)
}

// AddAlias registers a command alias.
func (e *Engine) AddAlias(name, command string) {
	e.aliasMu.Lock()
	defer e.aliasMu.Unlock()
	e.aliases[name] = command
}

func (e *Engine) SetAliasSaveAddFunc(fn func(name, command string) error) {
	e.aliasSaveAddFunc = fn
}

func (e *Engine) SetAliasSaveDelFunc(fn func(name string) error) {
	e.aliasSaveDelFunc = fn
}

// ClearAliases removes all aliases (for config reload).
func (e *Engine) ClearAliases() {
	e.aliasMu.Lock()
	defer e.aliasMu.Unlock()
	e.aliases = make(map[string]string)
}

// resolveDisabledCmds resolves a list of command names (including "*" wildcard)
// to a set of canonical command IDs.
func resolveDisabledCmds(cmds []string) map[string]bool {
	m := make(map[string]bool, len(cmds))
	for _, c := range cmds {
		c = strings.ToLower(strings.TrimPrefix(c, "/"))
		if c == "*" {
			for _, bc := range builtinCommands {
				m[bc.id] = true
			}
			return m
		}
		if id := matchPrefix(c, builtinCommands); id != "" {
			m[id] = true
		} else {
			m[c] = true
		}
	}
	return m
}

// GetDisabledCommands returns the list of disabled command IDs for this project.
func (e *Engine) GetDisabledCommands() []string {
	e.userRolesMu.RLock()
	defer e.userRolesMu.RUnlock()
	out := make([]string, 0, len(e.disabledCmds))
	for k := range e.disabledCmds {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// SetDisabledCommands sets the list of command IDs that are disabled for this project.
func (e *Engine) SetDisabledCommands(cmds []string) {
	e.userRolesMu.Lock()
	defer e.userRolesMu.Unlock()
	e.disabledCmds = resolveDisabledCmds(cmds)
}

// SetUserRoles configures per-user role-based policies. Pass nil to disable.
func (e *Engine) SetUserRoles(urm *UserRoleManager) {
	e.userRolesMu.Lock()
	defer e.userRolesMu.Unlock()
	if e.userRoles != nil {
		e.userRoles.Stop()
	}
	e.userRoles = urm
}

// EngineUserRolesSnapshot returns a normalized snapshot of the engine's currently applied user role policies.
func EngineUserRolesSnapshot(e *Engine) map[string]any {
	e.userRolesMu.RLock()
	urm := e.userRoles
	e.userRolesMu.RUnlock()
	return urm.Snapshot()
}

// EngineAdminFrom returns the engine's currently applied admin allowlist string.
func EngineAdminFrom(e *Engine) string {
	e.userRolesMu.RLock()
	defer e.userRolesMu.RUnlock()
	return e.adminFrom
}

// SetAdminFrom sets the admin allowlist for privileged commands.
// "*" means all users who pass allow_from are admins.
// Empty string means privileged commands are denied for everyone.
func (e *Engine) SetAdminFrom(adminFrom string) {
	e.userRolesMu.Lock()
	e.adminFrom = strings.TrimSpace(adminFrom)
	af := e.adminFrom
	shellDisabled := e.disabledCmds["shell"]
	e.userRolesMu.Unlock()
	if af == "" && !shellDisabled {
		slog.Warn("admin_from is not set — privileged commands (/shell, /show, /dir, /restart, /upgrade) are blocked. "+
			"Set admin_from (your user ID, see /whoami) at the [[projects]] level of config.toml — not under "+
			"[projects.platforms.options] — to enable them, or use disabled_commands to hide them.",
			"project", e.name)
	}
}

// privilegedCommands are commands that require admin_from authorization.
var privilegedCommands = map[string]bool{
	"shell":   true,
	"show":    true,
	"dir":     true,
	"restart": true,
	"upgrade": true,
	"web":     true,
	"diff":    true,
}

// isPrivilegedCommandInvocation extends the privilegedCommands map to
// also gate specific destructive subcommands. Currently:
//
//   - /commands addexec ...    — registers a custom shell-exec command
//   - /cron    addexec ...     — schedules a recurring shell-exec
//
// Both effectively create new admin-only commands at runtime; if a
// non-admin can call addexec, they can install arbitrary shell commands
// for any future user to trigger. Sibling subcommands (list, add, del,
// etc.) remain non-privileged.
//
// Returns true when the cmdID itself is in privilegedCommands, or when
// the (cmdID, args[0]) pair matches one of the explicitly-gated
// subcommands above.
func isPrivilegedCommandInvocation(cmdID string, args []string) bool {
	if privilegedCommands[cmdID] {
		return true
	}
	if len(args) == 0 {
		return false
	}
	sub := strings.ToLower(args[0])
	switch cmdID {
	case "commands":
		return matchSubCommand(sub, []string{
			"list", "add", "addexec", "del", "delete", "rm", "remove",
		}) == "addexec"
	case "cron":
		return matchSubCommand(sub, []string{
			"add", "addexec", "list", "del", "delete", "rm", "remove", "enable", "disable", "mute", "unmute", "setup",
		}) == "addexec"
	default:
		return false
	}
}

// isAdmin checks whether the given user ID is authorized for privileged commands.
// Unlike AllowList, empty adminFrom means deny-all (fail-closed).
func (e *Engine) isAdmin(userID string) bool {
	e.userRolesMu.RLock()
	af := e.adminFrom
	e.userRolesMu.RUnlock()
	if af == "" {
		return false
	}
	if af == "*" {
		return true
	}
	for _, id := range strings.Split(af, ",") {
		if strings.EqualFold(strings.TrimSpace(id), userID) {
			return true
		}
	}
	return false
}

// SetBannedWords replaces the banned words list.
func (e *Engine) SetBannedWords(words []string) {
	e.bannedMu.Lock()
	defer e.bannedMu.Unlock()
	lower := make([]string, len(words))
	for i, w := range words {
		lower[i] = strings.ToLower(w)
	}
	e.bannedWords = lower
}

// SetRateLimitCfg configures per-session message rate limiting.
// It stops the previous rate limiter's background goroutine before replacing it.
func (e *Engine) SetRateLimitCfg(cfg RateLimitCfg) {
	next := NewRateLimiter(cfg.MaxMessages, cfg.Window)
	if old := e.rateLimiter.Load(); old != nil {
		if old.maxMessages == next.maxMessages && old.windowMs == next.windowMs {
			next.Stop() // unchanged on a reload: keep the counts collected so far
			return
		}
		defer old.Stop()
	}
	e.rateLimiter.Store(next)
}

// SetOutgoingRateLimitCfg configures per-platform outgoing message throttling.
func (e *Engine) SetOutgoingRateLimitCfg(defaults OutgoingRateLimitCfg, overrides map[string]OutgoingRateLimitCfg) {
	if old := e.outgoingRL.Load(); old != nil && old.defaults == defaults && maps.Equal(old.overrides, overrides) {
		return // unchanged on a reload: keep the token buckets
	}
	e.outgoingRL.Store(NewOutgoingRateLimiter(defaults, overrides))
}

// checkRateLimit returns true if the message is allowed, false if rate-limited.
// It checks per-user role-based limits first, then falls back to the global limiter.
func (e *Engine) checkRateLimit(msg *Message) bool {
	e.userRolesMu.RLock()
	urm := e.userRoles
	e.userRolesMu.RUnlock()

	// Try role-specific rate limit first
	if urm != nil {
		// Use userID if available, else fall back to sessionKey for unidentified users.
		// NOTE: sessionKey fallback means anonymous users get separate buckets per
		// session, which is less strict than per-user limiting. Platforms should
		// provide UserID for effective rate limiting.
		rateKey := msg.UserID
		if rateKey == "" {
			rateKey = msg.SessionKey
			slog.Debug("rate limit: no UserID, falling back to sessionKey", "session_key", msg.SessionKey)
		}
		allowed, handled := urm.AllowRate(rateKey)
		if handled {
			return allowed
		}
		// Role has no rate_limit config — fall through to global, keyed by user
	}
	// Global rate limiter
	rl := e.rateLimiter.Load()
	if rl == nil {
		return true
	}
	// When users config active: key by userID (per-user); otherwise sessionKey (legacy)
	key := msg.SessionKey
	if urm != nil && msg.UserID != "" {
		key = msg.UserID
	}
	return rl.Allow(key)
}

// SetStreamPreviewCfg configures the streaming preview behavior.
func (e *Engine) SetStreamPreviewCfg(cfg StreamPreviewCfg) {
	e.streamPreview = cfg
}

// SetMaxTurnTime sets an absolute wall-clock limit on how long a single agent turn
// may run. Unlike SetEventIdleTimeout (which resets on every event), this timer is
// not reset by tool-call activity. When it fires, the session is terminated and the
// user is notified. A value of 0 disables the limit (default).
//
// This is the primary mitigation for #1091: long-running bash commands that generate
// periodic tool events keep the idle timer alive indefinitely; the turn timer caps them.
func (e *Engine) SetMaxTurnTime(d time.Duration) {
	e.maxTurnTime = d
}

// SetEventIdleTimeout sets the maximum time to wait between consecutive agent events.
// 0 disables the timeout entirely.
func (e *Engine) SetEventIdleTimeout(d time.Duration) {
	e.eventIdleTimeout = d
}

// SetMaxQueuedMessages sets the per-session message queue depth.
// Values <= 0 mean the default depth.
func (e *Engine) SetMaxQueuedMessages(n int) {
	if n <= 0 {
		n = defaultMaxQueuedMessages
	}
	e.maxQueuedMessages = n
}

func (e *Engine) SetRelayManager(rm *RelayManager) {
	e.relayManager = rm
}

func (e *Engine) RelayManager() *RelayManager {
	return e.relayManager
}

func (e *Engine) SetDirHistory(dh *DirHistory) {
	e.dirHistory = dh
}

func (e *Engine) SetBaseWorkDir(dir string) {
	e.baseWorkDir = dir
}

func (e *Engine) SetProjectStateStore(store *ProjectStateStore) {
	e.projectState = store
	if store != nil {
		e.pendingSwitch = maps.Clone(store.state.PendingModelSwitches)
	}
}

func (e *Engine) SetDataDir(dir string) {
	e.dataDir = dir
	if dir == "" {
		return
	}
	managedSkillMu.Lock()
	if state, err := readManagedSkillState(dir); err == nil {
		if err := refreshManagedSkillView(dir, e.name, state); err != nil {
			slog.Warn("refresh managed skill view", "project", e.name, "error", err)
		}
	}
	managedSkillMu.Unlock()
	dirs := e.skills.Dirs()
	e.skills.SetDirs(append(dirs, ManagedSkillViewDir(dir, e.name)))
}

// RemoveCommand removes a custom command by name. Returns false if not found.
func (e *Engine) RemoveCommand(name string) bool {
	return e.commands.Remove(name)
}

func (e *Engine) ProjectName() string {
	return e.name
}

// ListSkills returns all discovered skills for this engine's project.
func (e *Engine) ListSkills() []*Skill {
	return e.skills.ListAll()
}

// SkillDirs returns the configured skill directories for this engine.
func (e *Engine) SkillDirs() []string {
	return e.skills.Dirs()
}

// agentHookExtra (maomao fork) names the runtime ("agent": claudecode, codex, …) and its session
// ("agent_session_id", when known) on message.received / message.sent, so a hook can keep one record of
// every conversation whatever runtime runs it (sessionlog; user 2026-10-20 「万一别人不用了claude code，他这个
// 就有个能力缺口」). extra is kept (trigger_message_ids); nil is fine.
func (e *Engine) agentHookExtra(agentSessionID string, extra map[string]any) map[string]any {
	out := make(map[string]any, len(extra)+2)
	for k, v := range extra {
		out[k] = v
	}
	if e.agent != nil {
		out["agent"] = e.agent.Name()
	}
	if agentSessionID != "" {
		out["agent_session_id"] = agentSessionID
	}
	return out
}

// activeAgentSessionID is the agent session of sessionKey's active session without creating one ("" when there is
// none yet, e.g. a channel's first message, or in multi-workspace mode where sessions live per workspace).
func (e *Engine) activeAgentSessionID(sessionKey string) string {
	if e.sessions == nil {
		return ""
	}
	if s := e.sessions.FindByID(e.sessions.ActiveSessionID(sessionKey)); s != nil {
		return s.GetAgentSessionID()
	}
	return ""
}

// AgentTypeName returns the agent type name (e.g. "claudecode", "codex").
func (e *Engine) AgentTypeName() string {
	if e.agent != nil {
		return e.agent.Name()
	}
	return ""
}

// ActiveSessionKeys returns the session keys of all active interactive sessions.
func (e *Engine) ActiveSessionKeys() []string {
	e.interactiveMu.Lock()
	defer e.interactiveMu.Unlock()
	var keys []string
	for key, state := range e.interactiveStates {
		if state.platform != nil {
			keys = append(keys, key)
		}
	}
	return keys
}
