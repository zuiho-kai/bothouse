package core

import (
	"context"
	"fmt"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"time"
)

func (e *Engine) cmdModel(p Platform, msg *Message, args []string) {
	agent, sessions, interactiveKey, err := e.commandContext(p, msg)
	if err != nil {
		e.reply(p, msg.ReplyCtx, e.i18n.Tf(MsgWsResolutionError, err))
		return
	}

	switcher, ok := agent.(ModelSwitcher)
	if !ok {
		e.reply(p, msg.ReplyCtx, e.i18n.T(MsgModelNotSupported))
		return
	}

	if len(args) == 0 {
		if !supportsCards(p) {
			fetchCtx, cancel := context.WithTimeout(e.ctx, 10*time.Second)
			defer cancel()
			models := switcher.AvailableModels(fetchCtx)

			var sb strings.Builder
			current := e.currentSessionModel(msg.SessionKey, agent)
			if current == "" {
				sb.WriteString(e.i18n.T(MsgModelDefault))
			} else {
				sb.WriteString(e.i18n.Tf(MsgModelCurrent, current))
				sb.WriteString("\n")
			}
			sb.WriteString("\n")
			sb.WriteString(e.i18n.T(MsgModelListTitle))
			var buttons [][]ButtonOption
			var row []ButtonOption
			for i, m := range models {
				marker := "  "
				if m.Name == current {
					marker = "> "
				}
				var line string
				if m.Alias != "" {
					line = fmt.Sprintf("%s%d. %s - %s\n", marker, i+1, m.Alias, m.Name)
				} else {
					desc := m.Desc
					if desc != "" {
						desc = " — " + desc
					}
					line = fmt.Sprintf("%s%d. %s%s\n", marker, i+1, m.Name, desc)
				}
				sb.WriteString(line)

				label := m.Name
				if m.Alias != "" {
					label = m.Alias
				}
				if m.Name == current {
					label = "▶ " + label
				}
				row = append(row, ButtonOption{Text: label, Data: fmt.Sprintf("cmd:/model switch %d", i+1)})
				if len(row) >= 3 {
					buttons = append(buttons, row)
					row = nil
				}
			}
			if len(row) > 0 {
				buttons = append(buttons, row)
			}
			sb.WriteString("\n")
			sb.WriteString(e.i18n.T(MsgModelUsage))
			e.replyWithButtons(p, msg.ReplyCtx, sb.String(), buttons)
			return
		}
		e.replyWithCard(p, msg.ReplyCtx, e.renderModelCard(msg.SessionKey))
		return
	}

	targetInput, ok := parseModelSwitchArgs(args)
	if !ok {
		e.reply(p, msg.ReplyCtx, e.i18n.T(MsgModelUsage))
		return
	}

	target := strings.TrimSpace(targetInput)
	if aliased, ok := configuredModelAlias(target); ok {
		target = aliased
	} else if modelSwitchNeedsLookup(target) {
		fetchCtx, cancel := context.WithTimeout(e.ctx, 10*time.Second)
		defer cancel()
		models := switcher.AvailableModels(fetchCtx)
		target = resolveModelSwitchTarget(target, models)
		if !modelListed(target, models) {
			if detail, missing := upstreamLacksModel(e.ctx, switcher, target); missing {
				e.reply(p, msg.ReplyCtx, e.i18n.Tf(MsgModelSwitchNotFound, target, modelOptionNames(models), detail))
				return
			}
		}
	}

	target, err = e.selectSessionModel(msg.SessionKey, target)
	if err != nil {
		e.reply(p, msg.ReplyCtx, e.i18n.Tf(MsgModelChangeFailed, err))
		return
	}
	e.cleanupInteractiveState(interactiveKey)
	// The switch is applied and the old session is gone, so the cooldown that was
	// waiting on the old model can release its messages (review P1).
	e.capacityRecover("channel model switch")

	// Keep the existing agent session ID so the next StartSession uses
	// --resume <id> --model <new>, which lets the CLI agent restore context
	// natively without replaying history (no extra token cost).
	sessions.Save()

	e.reply(p, msg.ReplyCtx, e.i18n.Tf(MsgModelChanged, target))
}

// resolveModelAlias resolves a user-supplied string to a model name.
// It first checks for an exact alias match, then falls back to the original value
// (which may be a direct model name).
func resolveModelAlias(models []ModelOption, input string) string {
	for _, m := range models {
		if m.Alias != "" && strings.EqualFold(m.Alias, input) {
			return m.Name
		}
	}
	return input
}

func resolveModelSwitchTarget(input string, models []ModelOption) string {
	input = strings.TrimSpace(input)
	if idx, err := strconv.Atoi(input); err == nil && idx >= 1 && idx <= len(models) {
		return models[idx-1].Name
	}
	if resolved := resolveModelAlias(models, input); resolved != input {
		return resolved
	}
	for _, m := range models {
		if strings.EqualFold(m.Name, input) {
			return m.Name
		}
	}
	return input
}

func modelSwitchNeedsLookup(input string) bool {
	input = strings.TrimSpace(input)
	if input == "" {
		return false
	}
	if _, err := strconv.Atoi(input); err == nil {
		return true
	}
	return !strings.Contains(input, "/")
}

func parseModelSwitchArgs(args []string) (string, bool) {
	if len(args) == 0 {
		return "", false
	}
	if len(args) == 1 {
		if strings.EqualFold(strings.TrimSpace(args[0]), "switch") {
			return "", false
		}
		return args[0], true
	}
	if strings.EqualFold(strings.TrimSpace(args[0]), "switch") && len(args) >= 2 {
		return strings.TrimSpace(args[1]), true
	}
	return "", false
}

func activeProviderName(agent Agent) string {
	ps, ok := agent.(ProviderSwitcher)
	if !ok {
		return ""
	}
	if active := ps.GetActiveProvider(); active != nil {
		return active.Name
	}
	return ""
}

// switchModel applies a runtime model selection to the global engine agent,
// syncs eligible cached workspace agents, recycles affected live states, and
// persists the change so reloads keep the selected default.
func (e *Engine) switchModel(target string) (string, error) {
	resolved, err := e.switchModelOnAgent(e.agent, target, true)
	if err != nil {
		return "", err
	}
	globalProvider := activeProviderName(e.agent)
	affected := map[Agent]bool{e.agent: true}
	for wsDir, ws := range workspacePoolSnapshot(e) {
		if e.projectState != nil && e.projectState.WorkspaceModelOverride(wsDir) != "" {
			continue
		}
		ws.mu.Lock()
		wsAgent := ws.agent
		updated := applyModelToAgent(wsAgent, resolved, globalProvider)
		ws.mu.Unlock()
		if updated {
			affected[wsAgent] = true
		}
	}
	recycleInteractiveStates(e, func(st *interactiveState) bool {
		return affected[st.agent] && st.modelSettings.Model == ""
	})
	return resolved, nil
}

func applyModelToAgent(agent Agent, target, expectedProvider string) bool {
	switcher, ok := agent.(ModelSwitcher)
	if !ok {
		return false
	}
	if providerSwitcher, ok := agent.(ProviderSwitcher); ok {
		if active := providerSwitcher.GetActiveProvider(); active != nil {
			if active.Name != expectedProvider {
				return false
			}
			if updated, found := SetProviderModel(providerSwitcher.ListProviders(), active.Name, target); found {
				providerSwitcher.SetProviders(updated)
				switcher.SetModel(target)
				providerSwitcher.SetActiveProvider(active.Name)
				return true
			}
		} else if expectedProvider != "" {
			return false
		}
	}
	switcher.SetModel(target)
	return true
}

// switchModelOnAgent applies a runtime model selection to the provided agent.
// When persistConfig is true, config-backed model/provider changes are saved so
// reloads keep the new default. Workspace-scoped runtime switches pass false.
func (e *Engine) switchModelOnAgent(agent Agent, target string, persistConfig bool) (res string, err error) {
	switcher, ok := agent.(ModelSwitcher)
	if !ok {
		return target, nil
	}

	providerSwitcher, ok := agent.(ProviderSwitcher)
	if !ok {
		if persistConfig && e.modelSaveFunc != nil {
			if err := e.modelSaveFunc(target); err != nil {
				return "", fmt.Errorf("save model: %w", err)
			}
		}
		switcher.SetModel(target)
		return target, nil
	}
	active := providerSwitcher.GetActiveProvider()
	if active == nil {
		if persistConfig && e.modelSaveFunc != nil {
			if err := e.modelSaveFunc(target); err != nil {
				return "", fmt.Errorf("save model: %w", err)
			}
		}
		switcher.SetModel(target)
		return target, nil
	}

	if _, found := SetProviderModel(providerSwitcher.ListProviders(), active.Name, target); !found || !persistConfig {
		switcher.SetModel(target)
		return target, nil
	}
	if e.providerModelSaveFunc != nil {
		if err := e.providerModelSaveFunc(active.Name, target); err != nil {
			return "", fmt.Errorf("save provider model %q: %w", active.Name, err)
		}
	}
	applyModelToAgent(agent, target, active.Name)
	return target, nil
}

func (e *Engine) cmdReasoning(p Platform, msg *Message, args []string) {
	agent, sessions, _, err := e.commandContext(p, msg)
	if err != nil {
		e.reply(p, msg.ReplyCtx, e.i18n.Tf(MsgWsResolutionError, err))
		return
	}

	switcher, ok := agent.(ReasoningEffortSwitcher)
	if !ok {
		e.reply(p, msg.ReplyCtx, e.i18n.T(MsgReasoningNotSupported))
		return
	}

	if len(args) == 0 {
		if !supportsCards(p) {
			efforts := switcher.AvailableReasoningEfforts()

			var sb strings.Builder
			current := e.sessionEffortFor(msg.SessionKey, agent)
			if current == "" {
				sb.WriteString(e.i18n.T(MsgReasoningDefault))
			} else {
				sb.WriteString(e.i18n.Tf(MsgReasoningCurrent, current))
				sb.WriteString("\n")
			}
			sb.WriteString("\n")
			sb.WriteString(e.i18n.T(MsgReasoningListTitle))
			var buttons [][]ButtonOption
			var row []ButtonOption
			for i, effort := range efforts {
				marker := "  "
				if effort == current {
					marker = "> "
				}
				sb.WriteString(fmt.Sprintf("%s%d. %s\n", marker, i+1, effort))

				label := effort
				if effort == current {
					label = "▶ " + label
				}
				row = append(row, ButtonOption{Text: label, Data: fmt.Sprintf("cmd:/reasoning %d", i+1)})
				if len(row) >= 3 {
					buttons = append(buttons, row)
					row = nil
				}
			}
			if len(row) > 0 {
				buttons = append(buttons, row)
			}
			sb.WriteString("\n")
			sb.WriteString(e.i18n.T(MsgReasoningUsage))
			e.replyWithButtons(p, msg.ReplyCtx, sb.String(), buttons)
			return
		}
		e.replyWithCard(p, msg.ReplyCtx, e.renderReasoningCard(msg.SessionKey))
		return
	}

	efforts := switcher.AvailableReasoningEfforts()
	target := strings.ToLower(strings.TrimSpace(args[0]))
	if idx, err := strconv.Atoi(target); err == nil && idx >= 1 && idx <= len(efforts) {
		target = efforts[idx-1]
	}

	valid := false
	for _, effort := range efforts {
		if effort == target {
			valid = true
			break
		}
	}
	if !valid {
		e.reply(p, msg.ReplyCtx, e.i18n.T(MsgReasoningUsage))
		return
	}

	if err := e.saveSessionSelection(msg.SessionKey, "", target); err != nil {
		e.reply(p, msg.ReplyCtx, e.i18n.Tf(MsgError, err))
		return
	}
	e.cleanupInteractiveState(e.interactiveKeyForSessionKey(msg.SessionKey))
	sessions.Save()

	e.reply(p, msg.ReplyCtx, e.i18n.Tf(MsgReasoningChanged, target))
}

func (e *Engine) cmdMode(p Platform, msg *Message, args []string) {
	agent, sessions, _, err := e.commandContext(p, msg)
	if err != nil {
		e.reply(p, msg.ReplyCtx, e.i18n.Tf(MsgWsResolutionError, err))
		return
	}

	switcher, ok := agent.(ModeSwitcher)
	if !ok {
		e.reply(p, msg.ReplyCtx, e.i18n.T(MsgModeNotSupported))
		return
	}

	if level, mode := effectiveChannelAccess(e, agent, msg.SessionKey, msg.Access); mode != "" {
		text := e.i18n.Tf(MsgModeControlledByChannel, level, modeDisplayName(switcher.PermissionModes(), mode, e.i18n.IsZhLike()))
		if len(args) == 0 && supportsCards(p) {
			e.replyWithCard(p, msg.ReplyCtx, NewCard().Title(e.i18n.T(MsgCardTitleMode), "violet").Markdown(text).Buttons(e.cardBackButton()).Build())
			return
		}
		e.reply(p, msg.ReplyCtx, text)
		return
	}

	if len(args) == 0 {
		if !supportsCards(p) {
			current := switcher.GetMode()
			modes := switcher.PermissionModes()
			var sb strings.Builder
			zhLike := e.i18n.IsZhLike()
			for _, m := range modes {
				suffix := ""
				if m.Key == current {
					if zhLike {
						suffix = "（当前）"
					} else {
						suffix = " (current)"
					}
				}
				if zhLike {
					sb.WriteString(fmt.Sprintf("**%s**%s — %s\n", m.NameZh, suffix, m.DescZh))
				} else {
					sb.WriteString(fmt.Sprintf("**%s**%s — %s\n", m.Name, suffix, m.Desc))
				}
			}
			sb.WriteString(e.modeUsageText(modes))

			var buttons [][]ButtonOption
			var row []ButtonOption
			for _, m := range modes {
				label := m.Name
				if zhLike {
					label = m.NameZh
				}
				row = append(row, ButtonOption{Text: label, Data: "cmd:/mode " + m.Key})
				if len(row) >= 2 {
					buttons = append(buttons, row)
					row = nil
				}
			}
			if len(row) > 0 {
				buttons = append(buttons, row)
			}
			e.replyWithButtons(p, msg.ReplyCtx, sb.String(), buttons)
			return
		}
		e.replyWithCard(p, msg.ReplyCtx, e.renderModeCard(msg.SessionKey))
		return
	}

	target := strings.ToLower(args[0])
	newMode := setAgentMode(e, agent, sessions, switcher, target)
	appliedLive := e.applyLiveModeChange(msg.SessionKey, newMode)

	if !appliedLive {
		e.cleanupInteractiveState(e.interactiveKeyForSessionKey(msg.SessionKey))
	}

	displayName := modeDisplayName(switcher.PermissionModes(), newMode, e.i18n.IsZhLike())
	reply := fmt.Sprintf(e.i18n.T(MsgModeChanged), displayName)
	if appliedLive {
		reply += "\n\n(Current session updated immediately.)"
	}
	e.reply(p, msg.ReplyCtx, reply)
}

func modeDisplayName(modes []PermissionModeInfo, key string, zhLike bool) string {
	for _, m := range modes {
		if m.Key == key {
			if zhLike && m.NameZh != "" {
				return m.NameZh
			}
			if m.Name != "" {
				return m.Name
			}
			break
		}
	}
	return key
}

func (e *Engine) modeUsageText(modes []PermissionModeInfo) string {
	keys := make([]string, 0, len(modes))
	for _, mode := range modes {
		keys = append(keys, "`"+mode.Key+"`")
	}
	return e.i18n.Tf(MsgModeUsage, strings.Join(keys, " / "))
}

func resetLiveApproveAll(e *Engine, agent Agent) {
	e.interactiveMu.Lock()
	states := make([]*interactiveState, 0, len(e.interactiveStates))
	for _, st := range e.interactiveStates {
		if st != nil && st.agent != nil && (agent == nil || st.agent == agent) {
			states = append(states, st)
		}
	}
	e.interactiveMu.Unlock()
	for _, st := range states {
		st.mu.Lock()
		st.approveAll = startApproveAll(st.agent, st.modelSettings)
		st.mu.Unlock()
	}
}

func setAgentMode(e *Engine, agent Agent, sessions *SessionManager, switcher ModeSwitcher, target string) string {
	switcher.SetMode(target)
	newMode := switcher.GetMode()
	sessions.clearAllApproveAll()
	resetLiveApproveAll(e, agent)
	return newMode
}

func workspacePoolSnapshot(e *Engine) map[string]*workspaceState {
	e.interactiveMu.Lock()
	pool := e.workspacePool
	e.interactiveMu.Unlock()
	if pool == nil {
		return nil
	}
	return pool.All()
}

func setProjectMode(e *Engine, switcher ModeSwitcher, target string) string {
	switcher.SetMode(target)
	newMode := switcher.GetMode()
	e.sessions.clearAllApproveAll()
	for _, ws := range workspacePoolSnapshot(e) {
		ws.mu.Lock()
		if wsSwitcher, ok := ws.agent.(ModeSwitcher); ok {
			wsSwitcher.SetMode(target)
		}
		wsSessions := ws.sessions
		ws.mu.Unlock()
		wsSessions.clearAllApproveAll()
	}
	resetLiveApproveAll(e, nil)
	return newMode
}

type interactiveRecycleItem struct {
	key   string
	state *interactiveState
	as    AgentSession
}

func collectInteractiveStates(e *Engine, match func(st *interactiveState) bool) []interactiveRecycleItem {
	e.interactiveMu.Lock()
	items := make([]interactiveRecycleItem, 0, len(e.interactiveStates))
	for iKey, st := range e.interactiveStates {
		if st == nil {
			continue
		}
		st.mu.Lock()
		hasProcess := st.agentSession != nil || st.agentStartDone != nil
		ok := hasProcess && match(st)
		as := st.agentSession
		st.mu.Unlock()
		if ok {
			items = append(items, interactiveRecycleItem{key: iKey, state: st, as: as})
		}
	}
	e.interactiveMu.Unlock()
	return items
}

func cleanupInteractiveItems(e *Engine, items []interactiveRecycleItem) {
	if len(items) == 0 {
		return
	}
	if len(items) == 1 {
		e.cleanupInteractiveState(items[0].key, items[0].state)
		return
	}
	var wg sync.WaitGroup
	for _, it := range items {
		wg.Add(1)
		go func(item interactiveRecycleItem) {
			defer wg.Done()
			e.cleanupInteractiveState(item.key, item.state)
		}(it)
	}
	wg.Wait()
}

func recycleInteractiveStates(e *Engine, match func(st *interactiveState) bool) {
	cleanupInteractiveItems(e, collectInteractiveStates(e, match))
}

func recycleInteractiveStatesForMode(e *Engine, newMode string) {
	candidates := collectInteractiveStates(e, func(st *interactiveState) bool {
		return st.modelSettings.Mode == ""
	})
	var toCleanup []interactiveRecycleItem
	for _, c := range candidates {
		if c.as != nil && c.as.Alive() {
			if lms, ok := c.as.(LiveModeSwitcher); ok && lms.SetLiveMode(newMode) {
				continue
			}
		}
		toCleanup = append(toCleanup, c)
	}
	cleanupInteractiveItems(e, toCleanup)
}

func (e *Engine) applyLiveModeChange(sessionKey, mode string) bool {
	iKey := e.interactiveKeyForSessionKey(sessionKey)
	e.interactiveMu.Lock()
	state, ok := e.interactiveStates[iKey]
	e.interactiveMu.Unlock()
	if !ok || state == nil {
		return false
	}
	state.mu.Lock()
	state.approveAll = isYoloModeStr(mode)
	sess := state.session
	state.mu.Unlock()
	if sess != nil {
		sess.clearApproveAll()
	}
	if state.agentSession == nil || !state.agentSession.Alive() {
		return false
	}
	switcher, ok := state.agentSession.(LiveModeSwitcher)
	if !ok {
		return false
	}
	return switcher.SetLiveMode(mode)
}

func (e *Engine) cmdQuiet(p Platform, msg *Message, args []string) {
	// /quiet [full|compact|quiet]
	// Without argument: cycle full → quiet → compact → full.
	// With argument: set mode directly.
	var newMode string
	if len(args) > 0 {
		switch strings.ToLower(args[0]) {
		case "full", "compact", "quiet":
			newMode = strings.ToLower(args[0])
		default:
			e.reply(p, msg.ReplyCtx, "Usage: /quiet [full|compact|quiet]")
			return
		}
	} else {
		switch e.display.Mode {
		case "full", "":
			newMode = "quiet"
		case "quiet":
			newMode = "compact"
		default: // "compact" or unknown
			newMode = "full"
		}
	}

	e.display.Mode = newMode
	switch newMode {
	case "compact", "quiet":
		e.display.ThinkingMessages = false
		e.display.ToolMessages = false
	default:
		e.display.ThinkingMessages = true
		e.display.ToolMessages = true
	}

	if e.save.Display != nil {
		tm := e.display.ThinkingMessages
		tool := e.display.ToolMessages
		if err := e.save.Display(&newMode, &tm, nil, nil, &tool); err != nil {
			slog.Error("failed to persist display config after /quiet", "error", err)
		}
	}

	switch newMode {
	case "quiet":
		e.reply(p, msg.ReplyCtx, e.i18n.T(MsgQuietOn))
	case "compact":
		e.reply(p, msg.ReplyCtx, e.i18n.T(MsgDisplayModeCompact))
	default:
		e.reply(p, msg.ReplyCtx, e.i18n.T(MsgQuietOff))
	}
}

func (e *Engine) cmdTTS(p Platform, msg *Message, args []string) {
	if e.tts == nil || !e.tts.Enabled || e.tts.TTS == nil {
		e.reply(p, msg.ReplyCtx, e.i18n.T(MsgTTSNotEnabled))
		return
	}
	if len(args) == 0 {
		providerStr := e.tts.Provider
		if providerStr == "" {
			providerStr = "unknown"
		}
		e.reply(p, msg.ReplyCtx, fmt.Sprintf(e.i18n.T(MsgTTSStatus), e.tts.GetTTSMode(), providerStr))
		return
	}
	switch args[0] {
	case "always", "voice_only":
		mode := args[0]
		e.tts.SetTTSMode(mode)
		if e.ttsSaveFunc != nil {
			if err := e.ttsSaveFunc(mode); err != nil {
				slog.Warn("tts: failed to persist mode", "error", err)
			}
		}
		e.reply(p, msg.ReplyCtx, fmt.Sprintf(e.i18n.T(MsgTTSSwitched), mode))
	default:
		e.reply(p, msg.ReplyCtx, e.i18n.T(MsgTTSUsage))
	}
}
