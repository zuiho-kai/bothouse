package acp

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"strings"

	"github.com/chenhg5/cc-connect/core"
)

// maomao fork: model and reasoning-effort switching for ACP agents.
//
// ACP servers advertise these differently, so the session records what it saw and picks the
// matching call:
//   - Cursor (`agent acp`): a "models" block → session/set_model; effort is part of the model id.
//   - Grok (`grok agent stdio`): "models" → session/set_model, plus a "reasoning_effort" config
//     option → session/set_config_option.
//   - dsh (DeepSeek): only a "model" config option (values like ["provider","model"]) →
//     session/set_config_option. The catalog lists it by model id; the pair goes back on the wire.

type acpModelsBlock struct {
	CurrentModelID  string `json:"currentModelId"`
	AvailableModels []struct {
		ModelID     string `json:"modelId"`
		Name        string `json:"name"`
		Description string `json:"description"`
	} `json:"availableModels"`
}

type acpConfigChoice struct {
	Value       string            `json:"value"`
	Name        string            `json:"name"`
	Description string            `json:"description"`
	Group       string            `json:"group"`
	Options     []acpConfigChoice `json:"options"` // grouped selects nest their choices
}

type acpConfigOption struct {
	ID           string            `json:"id"`
	Category     string            `json:"category"`
	CurrentValue json.RawMessage   `json:"currentValue"`
	Options      []acpConfigChoice `json:"options"`
}

// acpModelInfo is what one session/new (or session/load) told us.
type acpModelInfo struct {
	viaSetModel  bool // models block present → session/set_model
	viaConfig    bool // "model" config option present → session/set_config_option
	effortConfig string
	models       []core.ModelOption
	efforts      []string
	currentModel string
	currentEff   string
	// configValues maps the catalog id we show (ModelOption.Name) to the opaque value the
	// server advertised. DSH encodes a route as ["provider","model"], which is not an id.
	configValues map[string]string
}

// modelRoute reads an opaque model config value: DSH sends ["provider","model"]. A plain id
// is returned unchanged as the model, with no provider.
func modelRoute(value string) (provider, model string) {
	var parts []string
	if json.Unmarshal([]byte(value), &parts) != nil || len(parts) != 2 ||
		strings.TrimSpace(parts[0]) == "" || strings.TrimSpace(parts[1]) == "" {
		return "", value
	}
	return strings.TrimSpace(parts[0]), strings.TrimSpace(parts[1])
}

// catalogName turns an opaque value the server just reported back into the id we advertise.
func (i acpModelInfo) catalogName(value string) string {
	for name, raw := range i.configValues {
		if raw == value {
			return name
		}
	}
	return value
}

type modelInfoReporter interface {
	reportModelInfo(info acpModelInfo)
}

func flattenChoices(in []acpConfigChoice, group string) []acpConfigChoice {
	var out []acpConfigChoice
	for _, c := range in {
		if len(c.Options) > 0 {
			g := c.Name
			if g == "" {
				g = c.Group
			}
			out = append(out, flattenChoices(c.Options, g)...)
			continue
		}
		if c.Value == "" {
			continue
		}
		if c.Group == "" {
			c.Group = group
		}
		out = append(out, c)
	}
	return out
}

func rawString(r json.RawMessage) string {
	var s string
	if json.Unmarshal(r, &s) == nil {
		return s
	}
	return strings.TrimSpace(string(r))
}

func parseModelInfo(models *acpModelsBlock, opts []acpConfigOption) acpModelInfo {
	var info acpModelInfo
	if models != nil && len(models.AvailableModels) > 0 {
		info.viaSetModel = true
		info.currentModel = models.CurrentModelID
		for _, m := range models.AvailableModels {
			info.models = append(info.models, core.ModelOption{Name: m.ModelID, Alias: m.Name, Desc: m.Description})
		}
	}
	for _, o := range opts {
		switch {
		case o.ID == "model" || o.Category == "model":
			if info.viaSetModel {
				continue // prefer set_model when both are advertised
			}
			info.viaConfig = true
			info.currentModel = rawString(o.CurrentValue)
			choices := flattenChoices(o.Options, "")
			// Two providers can serve the same model id; only then keep the provider in the id.
			counts := map[string]int{}
			for _, c := range choices {
				_, model := modelRoute(c.Value)
				counts[model]++
			}
			info.configValues = map[string]string{}
			for _, c := range choices {
				provider, model := modelRoute(c.Value)
				if counts[model] > 1 && provider != "" {
					model = provider + "/" + model
				}
				label := strings.TrimSpace(c.Group + " " + c.Name)
				info.models = append(info.models, core.ModelOption{Name: model, Alias: label, Desc: c.Description})
				info.configValues[model] = c.Value
			}
			info.currentModel = info.catalogName(info.currentModel)
		case o.ID == "reasoning_effort" || o.Category == "thought_level":
			info.effortConfig = o.ID
			info.currentEff = rawString(o.CurrentValue)
			for _, c := range flattenChoices(o.Options, "") {
				info.efforts = append(info.efforts, c.Value)
			}
		}
	}
	return info
}

// absorbModelInfo keeps what the server advertised and hands it to the parent agent.
func (s *acpSession) absorbModelInfo(models *acpModelsBlock, opts []acpConfigOption) {
	info := parseModelInfo(models, opts)
	s.modelMu.Lock()
	s.modelInfo = info
	s.modelMu.Unlock()
	if r, ok := s.callbacks.(modelInfoReporter); ok {
		r.reportModelInfo(info)
	}
}

// applyModel selects model on the live session with whichever call this server supports.
func (s *acpSession) applyModel(model string) {
	model = strings.TrimSpace(model)
	if model == "" {
		return
	}
	sid := s.currentACPSessionID()
	var err error
	var res json.RawMessage
	callCtx, cancel := context.WithTimeout(s.ctx, handshakeTimeout)
	defer cancel()
	switch {
	case s.modelInfo.viaSetModel:
		res, err = s.tr.call(callCtx, "session/set_model", map[string]any{"sessionId": sid, "modelId": model})
	case s.modelInfo.viaConfig:
		value := model
		if raw, ok := s.modelInfo.configValues[model]; ok {
			value = raw // the server's opaque route, not the catalog id we show
		}
		res, err = s.tr.call(callCtx, "session/set_config_option", map[string]any{"sessionId": sid, "configId": "model", "value": value})
	default:
		slog.Warn("acp: model configured but this agent advertises no way to select one", "model", model)
		return
	}
	if err != nil {
		slog.Warn("acp: model could not be applied", "model", model, "session_id", sid, "error", err)
		return
	}
	slog.Info("acp: model applied", "model", model, "session_id", sid, "reported", reportedValue(res, "model"))
	s.modelMu.Lock()
	s.modelInfo.currentModel = model
	s.modelMu.Unlock()
	s.absorbConfigValues(res) // the server's own word, and the effort that goes with the new model
}

// GetModel and GetReasoningEffort report what this session runs. A per-conversation switch is
// applied to its session only, so it differs from the agent's value; the reply footer asks the
// session first.
func (s *acpSession) GetModel() string {
	s.modelMu.RLock()
	defer s.modelMu.RUnlock()
	return s.modelInfo.currentModel
}

func (s *acpSession) GetReasoningEffort() string {
	s.modelMu.RLock()
	defer s.modelMu.RUnlock()
	return s.modelInfo.currentEff
}

// absorbConfigValues takes the current model and effort from a configOptions list: the reply to
// session/set_config_option, or a config_option_update (the server announces every change, and
// its own commands can switch the model).
func (s *acpSession) absorbConfigValues(raw json.RawMessage) {
	var r struct {
		ConfigOptions []acpConfigOption `json:"configOptions"`
	}
	if json.Unmarshal(raw, &r) != nil {
		return
	}
	s.modelMu.Lock()
	defer s.modelMu.Unlock()
	for _, o := range r.ConfigOptions {
		switch {
		case s.modelInfo.viaConfig && (o.ID == "model" || o.Category == "model"):
			s.modelInfo.currentModel = s.modelInfo.catalogName(rawString(o.CurrentValue))
		case o.ID != "" && o.ID == s.modelInfo.effortConfig:
			s.modelInfo.currentEff = rawString(o.CurrentValue)
		}
	}
}

func (s *acpSession) maybeAbsorbConfigOptionUpdate(params json.RawMessage) {
	var wrap struct {
		Update json.RawMessage `json:"update"`
	}
	if json.Unmarshal(params, &wrap) != nil {
		return
	}
	var head struct {
		Kind string `json:"sessionUpdate"`
	}
	if json.Unmarshal(wrap.Update, &head) != nil || head.Kind != "config_option_update" {
		return
	}
	s.absorbConfigValues(wrap.Update)
}

// reportedValue pulls the server's current value for configID out of a set_config_option reply.
func reportedValue(res json.RawMessage, configID string) string {
	var r struct {
		ConfigOptions []acpConfigOption `json:"configOptions"`
	}
	if json.Unmarshal(res, &r) != nil {
		return ""
	}
	for _, o := range r.ConfigOptions {
		if o.ID == configID {
			return rawString(o.CurrentValue)
		}
	}
	return ""
}

// applyEffort sets reasoning effort when the server exposes it as a config option.
func (s *acpSession) applyEffort(effort string) {
	effort = strings.TrimSpace(effort)
	if effort == "" {
		return
	}
	if s.modelInfo.effortConfig == "" {
		slog.Warn("acp: reasoning effort configured but this agent has no such option", "effort", effort)
		return
	}
	sid := s.currentACPSessionID()
	callCtx, cancel := context.WithTimeout(s.ctx, handshakeTimeout)
	defer cancel()
	res, err := s.tr.call(callCtx, "session/set_config_option", map[string]any{
		"sessionId": sid, "configId": s.modelInfo.effortConfig, "value": effort,
	})
	if err != nil {
		slog.Warn("acp: reasoning effort could not be applied", "effort", effort, "session_id", sid, "error", err)
		return
	}
	slog.Info("acp: reasoning effort applied", "effort", effort, "session_id", sid, "reported", reportedValue(res, s.modelInfo.effortConfig))
	s.modelMu.Lock()
	s.modelInfo.currentEff = effort
	s.modelMu.Unlock()
	s.absorbConfigValues(res)
}

// --- Agent side: core.ModelSwitcher and core.ReasoningEffortSwitcher ---

func (a *Agent) reportModelInfo(info acpModelInfo) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(info.models) > 0 {
		a.modelOptions = info.models
	}
	a.effortOptions = info.efforts
	if a.model == "" {
		a.advertisedModel = info.currentModel
	}
	if a.effort == "" {
		a.advertisedEffort = info.currentEff
	}
}

// SetModel takes effect on the next session (the engine restarts the agent process after a switch).
func (a *Agent) SetModel(model string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.model = strings.TrimSpace(model)
	slog.Info("acp: model changed", "model", a.model)
}

func (a *Agent) GetModel() string {
	a.mu.RLock()
	defer a.mu.RUnlock()
	if a.model != "" {
		return a.model
	}
	return a.advertisedModel
}

// AvailableModels returns what the server advertised in the last session handshake. Right after
// start-up nothing has been seen yet, so it starts a throwaway session to ask (a few seconds;
// Cursor takes ~10s because it authenticates first).
func (a *Agent) AvailableModels(ctx context.Context) []core.ModelOption {
	a.mu.RLock()
	cached := append([]core.ModelOption(nil), a.modelOptions...)
	a.mu.RUnlock()
	if len(cached) > 0 {
		return cached
	}
	s, err := a.startSession(probeOnly(ctx), "", false)
	if err != nil {
		slog.Warn("acp: could not probe available models", "error", err)
		return nil
	}
	_ = s.Close()
	a.mu.RLock()
	defer a.mu.RUnlock()
	return append([]core.ModelOption(nil), a.modelOptions...)
}

// probeOnly marks a throwaway handshake that only reads what the server advertises. A probe
// must not select a model or effort: that would change the server's own state behind the
// user's back. startSessionWithEnv skips those calls when it sees this marker.
type probeOnlyKey struct{}

func probeOnly(ctx context.Context) context.Context {
	return context.WithValue(ctx, probeOnlyKey{}, true)
}

func isProbeOnly(ctx context.Context) bool {
	_, ok := ctx.Value(probeOnlyKey{}).(bool)
	return ok
}

// RefreshModels asks the server for its model catalog again on a fresh session. AvailableModels
// answers from the last handshake for the rest of the process's life, so a provider or model
// added in the agent's own settings never appears in a picker until restart. The settings
// page's reload button uses this; a failed probe reports the error instead of the stale cache.
func (a *Agent) RefreshModels(ctx context.Context) ([]core.ModelOption, error) {
	session, err := a.startSession(probeOnly(ctx), "", false)
	if err != nil {
		return nil, err
	}
	defer session.Close()
	s := session.(*acpSession)
	s.modelMu.RLock()
	models := append([]core.ModelOption(nil), s.modelInfo.models...)
	s.modelMu.RUnlock()
	if len(models) == 0 {
		return nil, fmt.Errorf("acp: the agent reported no selectable models")
	}
	return models, nil
}

// ProbeModelValues reads a fresh catalog, keeping the opaque model values from the ACP server.
// The channel picker needs DSH's provider/model pairs, which AvailableModels exposes as user-facing IDs.
func (a *Agent) ProbeModelValues(ctx context.Context) ([]core.ModelOption, error) {
	session, err := a.startSession(probeOnly(ctx), "", false)
	if err != nil {
		return nil, err
	}
	defer session.Close()
	s := session.(*acpSession)
	s.modelMu.RLock()
	defer s.modelMu.RUnlock()
	models := append([]core.ModelOption(nil), s.modelInfo.models...)
	for i := range models {
		if value, ok := s.modelInfo.configValues[models[i].Name]; ok {
			models[i].Name = value
		}
	}
	return models, nil
}

func (a *Agent) SetReasoningEffort(effort string) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.effort = strings.TrimSpace(effort)
	slog.Info("acp: reasoning effort changed", "effort", a.effort)
}

func (a *Agent) GetReasoningEffort() string {
	a.mu.RLock()
	defer a.mu.RUnlock()
	if a.effort != "" {
		return a.effort
	}
	return a.advertisedEffort
}

// AvailableReasoningEfforts is empty for servers that don't expose effort (e.g. Cursor, where
// effort is baked into the model id).
func (a *Agent) AvailableReasoningEfforts() []string {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return append([]string(nil), a.effortOptions...)
}

var (
	_ core.ModelSwitcher           = (*Agent)(nil)
	_ core.ModelRefresher          = (*Agent)(nil)
	_ core.ReasoningEffortSwitcher = (*Agent)(nil)
)

// TurnPreamble is the model-control instructions; the engine sends them once per agent context
// (core.TurnPreambleAgent, #1903).
func (a *Agent) TurnPreamble() string { return core.ModelSwitchInstructions() }
