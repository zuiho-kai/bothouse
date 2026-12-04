package core

import (
	"context"
	"encoding/json"
	"maps"
	"net/http"
	"sort"
	"strings"
)

// IsolationRoleOption describes one role selectable in a channel isolation rule.
type IsolationRoleOption struct {
	Project     string `json:"project"`
	DisplayName string `json:"display_name"`
	Source      string `json:"source,omitempty"`
}

// IsolationChannelOption describes a known channel discovered from sessions or existing rules.
type IsolationChannelOption struct {
	Key      string `json:"key"`
	Name     string `json:"name,omitempty"`
	Platform string `json:"platform,omitempty"`
}

// IsolationSettingsResp is the payload returned by GET and POST /api/v1/isolation.
type IsolationSettingsResp struct {
	Enabled       bool                     `json:"enabled"`
	RulesPath     string                   `json:"rules_path"`
	Rules         []ChannelIsolationRule   `json:"rules"`
	Roles         []IsolationRoleOption    `json:"roles"`
	Channels      []IsolationChannelOption `json:"channels"`
	ReloadError   string                   `json:"reload_error,omitempty"`
	FeatureSwitch string                   `json:"feature_switch"`
}

type isolationSaveReq struct {
	Enabled *bool                  `json:"enabled"`
	Rules   []ChannelIsolationRule `json:"rules"`
}

func (m *ManagementServer) isolationDataDir() string {
	if strings.TrimSpace(m.wizardDataDir) != "" {
		return m.wizardDataDir
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, e := range m.engines {
		if e != nil && strings.TrimSpace(e.dataDir) != "" {
			return e.dataDir
		}
	}
	return ""
}

func (m *ManagementServer) isolationEnabled(dataDir string) (bool, error) {
	if m.featureList != nil {
		list, err := m.featureList()
		if err != nil {
			return false, err
		}
		if on, ok := featureSwitchOnFromList(list.Features, "channel_isolation.enabled"); ok {
			return on, nil
		}
	}
	_, on := channelIsolationConfigEnabled(dataDir)
	return on, nil
}

func featureSwitchOnFromList(raw any, key string) (bool, bool) {
	switch v := raw.(type) {
	case map[string]bool:
		on, ok := v[key]
		return on, ok
	case []map[string]any:
		for _, row := range v {
			if row["key"] == key {
				on, _ := row["on"].(bool)
				return on, true
			}
		}
	}
	// Handle typed slices (e.g. []config.FeatureState) without importing config.
	if b, err := json.Marshal(raw); err == nil {
		var rows []struct {
			Key     string `json:"key"`
			Project string `json:"project"`
			On      bool   `json:"on"`
		}
		if json.Unmarshal(b, &rows) == nil {
			for _, row := range rows {
				if row.Key == key && row.Project == "" {
					return row.On, true
				}
			}
		}
	}
	return false, false
}

func (m *ManagementServer) isolationRoleOptions(ctx context.Context) []IsolationRoleOption {
	seen := make(map[string]IsolationRoleOption)
	add := func(project, display, source string) {
		p := strings.TrimPrefix(strings.TrimSpace(project), "dsh:")
		if p == "" {
			return
		}
		d := strings.TrimSpace(display)
		if d == "" {
			d = p
		}
		if cur, ok := seen[p]; !ok || (cur.DisplayName == cur.Project && d != p) {
			seen[p] = IsolationRoleOption{Project: p, DisplayName: d, Source: source}
		}
	}

	m.mu.RLock()
	engines := maps.Clone(m.engines)
	m.mu.RUnlock()
	for name, e := range engines {
		display := name
		if e != nil && e.DisplayName() != "" {
			display = e.DisplayName()
		}
		add(name, display, "bridge")
	}
	if m.wizardStore != nil {
		if snap, err := m.wizardStore.Snapshot(); err == nil {
			for _, p := range snap.Projects {
				add(p.Name, p.DisplayName, "bridge")
			}
		}
	}
	if dshRoles, _ := m.dshRoles(ctx); len(dshRoles) > 0 {
		for _, r := range dshRoles {
			add(r.Name, r.DisplayName, "dsh")
		}
	}

	out := make([]IsolationRoleOption, 0, len(seen))
	for _, r := range seen {
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Project < out[j].Project })
	return out
}

func (m *ManagementServer) isolationChannelOptions(rules []ChannelIsolationRule) []IsolationChannelOption {
	seen := make(map[string]IsolationChannelOption)
	add := func(rawKey, chatName string) {
		k := strings.TrimSpace(rawKey)
		if k == "" || strings.HasPrefix(k, "relay:") {
			return
		}
		norm := normIsoChat(k)
		if norm == "" {
			return
		}
		plat, _, _ := strings.Cut(norm, ":")
		name := strings.TrimSpace(chatName)
		if cur, ok := seen[norm]; !ok || (cur.Name == "" && name != "") {
			seen[norm] = IsolationChannelOption{Key: norm, Name: name, Platform: plat}
		}
	}

	m.mu.RLock()
	engines := maps.Clone(m.engines)
	m.mu.RUnlock()
	for _, e := range engines {
		if e == nil || e.sessions == nil {
			continue
		}
		for _, k := range e.sessions.UserKeys() {
			name := ""
			if meta := e.sessions.GetUserMeta(k); meta != nil {
				name = meta.ChatName
			}
			add(k, name)
		}
	}
	for _, r := range rules {
		add(r.Channel, "")
	}

	out := make([]IsolationChannelOption, 0, len(seen))
	for _, c := range seen {
		out = append(out, c)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Key < out[j].Key })
	return out
}

func (m *ManagementServer) handleIsolation(w http.ResponseWriter, r *http.Request) {
	dataDir := m.isolationDataDir()
	var reloadErr string

	if r.Method == http.MethodPost || r.Method == http.MethodPut {
		var req isolationSaveReq
		if !decodeBody(w, r, &req) {
			return
		}
		if req.Rules != nil {
			if err := SaveChannelIsolationRules(dataDir, req.Rules); err != nil {
				mgmtError(w, http.StatusBadRequest, err.Error())
				return
			}
		}
		if req.Enabled != nil {
			if m.featureSet == nil {
				mgmtError(w, http.StatusServiceUnavailable, "feature switches not available")
				return
			}
			if _, err := m.featureSet("", "channel_isolation.enabled", *req.Enabled); err != nil {
				mgmtError(w, http.StatusBadRequest, err.Error())
				return
			}
			if _, err := m.reloadRunning(); err != nil {
				reloadErr = err.Error()
			}
		}
	} else if r.Method != http.MethodGet {
		mgmtError(w, http.StatusMethodNotAllowed, "GET or POST only")
		return
	}

	rules, err := ListChannelIsolationRules(dataDir)
	if err != nil {
		mgmtError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if rules == nil {
		rules = []ChannelIsolationRule{}
	}
	enabled, err := m.isolationEnabled(dataDir)
	if err != nil {
		mgmtError(w, http.StatusInternalServerError, err.Error())
		return
	}
	mgmtJSON(w, http.StatusOK, IsolationSettingsResp{
		Enabled:       enabled,
		RulesPath:     ChannelIsolationRulesPath(dataDir),
		Rules:         rules,
		Roles:         m.isolationRoleOptions(r.Context()),
		Channels:      m.isolationChannelOptions(rules),
		ReloadError:   reloadErr,
		FeatureSwitch: "channel_isolation.enabled",
	})
}
