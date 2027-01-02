package core

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
)

func (m *ManagementServer) snapshotEngines(project string) ([]*Engine, bool) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if project != "" {
		e, ok := m.engines[project]
		if !ok {
			return nil, false
		}
		return []*Engine{e}, true
	}
	out := make([]*Engine, 0, len(m.engines))
	for _, e := range m.engines {
		out = append(out, e)
	}
	return out, true
}

func (m *ManagementServer) handleAtomicStop(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		mgmtError(w, http.StatusMethodNotAllowed, "POST only")
		return
	}
	var req AtomicStopRequest
	if r.Body != nil {
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil && err != io.EOF {
			mgmtError(w, http.StatusBadRequest, "invalid JSON body: "+err.Error())
			return
		}
	}
	req.Project = strings.TrimSpace(req.Project)
	req.SessionKey = strings.TrimSpace(req.SessionKey)
	req.Channel = strings.TrimSpace(req.Channel)
	if req.Project == "" && req.SessionKey == "" && req.Channel == "" {
		mgmtError(w, http.StatusBadRequest, "at least one of project, session_key, or channel is required")
		return
	}
	engines, ok := m.snapshotEngines(req.Project)
	if !ok {
		mgmtError(w, http.StatusNotFound, "project not found: "+req.Project)
		return
	}
	res := AtomicStopSession(engines, req)
	mgmtJSON(w, http.StatusOK, res)
}

func (m *ManagementServer) handleProjectStop(w http.ResponseWriter, r *http.Request, projName string) {
	if r.Method != http.MethodPost {
		mgmtError(w, http.StatusMethodNotAllowed, "POST only")
		return
	}
	var req AtomicStopRequest
	if r.Body != nil {
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil && err != io.EOF {
			mgmtError(w, http.StatusBadRequest, "invalid JSON body: "+err.Error())
			return
		}
	}
	req.Project = projName
	engines, ok := m.snapshotEngines(projName)
	if !ok {
		mgmtError(w, http.StatusNotFound, "project not found: "+projName)
		return
	}
	res := AtomicStopSession(engines, req)
	mgmtJSON(w, http.StatusOK, res)
}

func (m *ManagementServer) handleStopHolds(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		mgmtError(w, http.StatusMethodNotAllowed, "GET only")
		return
	}
	mgmtJSON(w, http.StatusOK, map[string]any{
		"holds": ListWatchdogPauses(),
	})
}

func (m *ManagementServer) handleStopResume(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		mgmtError(w, http.StatusMethodNotAllowed, "POST only")
		return
	}
	var body struct {
		SessionKey string `json:"session_key"`
		Channel    string `json:"channel"`
		Key        string `json:"key"`
	}
	if r.Body != nil {
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil && err != io.EOF {
			mgmtError(w, http.StatusBadRequest, "invalid JSON body: "+err.Error())
			return
		}
	}
	target := strings.TrimSpace(body.Key)
	if target == "" {
		target = strings.TrimSpace(body.SessionKey)
	}
	if target == "" {
		target = strings.TrimSpace(body.Channel)
	}
	if target == "" {
		mgmtError(w, http.StatusBadRequest, "key, session_key, or channel is required (use \"*\" to resume all)")
		return
	}
	cleared := ClearWatchdogPause(target)
	mgmtJSON(w, http.StatusOK, map[string]any{
		"key":     target,
		"cleared": cleared,
		"holds":   ListWatchdogPauses(),
	})
}

func (m *ManagementServer) handleBotLoopStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		mgmtError(w, http.StatusMethodNotAllowed, "GET only")
		return
	}
	cfg := BotLoopProtectionStateConfig()
	mgmtJSON(w, http.StatusOK, map[string]any{
		"enabled":     cfg.Enabled,
		"max_rounds":  cfg.MaxRounds,
		"window_secs": int(cfg.Window.Seconds()),
		"channels":    BotLoopCircuitSnapshot(),
	})
}

func (m *ManagementServer) handleBotLoopReset(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		mgmtError(w, http.StatusMethodNotAllowed, "POST only")
		return
	}
	var body struct {
		Channel    string `json:"channel"`
		SessionKey string `json:"session_key"`
	}
	if r.Body != nil {
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil && err != io.EOF {
			mgmtError(w, http.StatusBadRequest, "invalid JSON body: "+err.Error())
			return
		}
	}
	target := strings.TrimSpace(body.Channel)
	if target == "" {
		target = strings.TrimSpace(body.SessionKey)
	}
	if target == "" {
		target = "*"
	}
	reset := ResetBotLoopCircuit(target)
	mgmtJSON(w, http.StatusOK, map[string]any{
		"channel":  target,
		"reset":    reset,
		"channels": BotLoopCircuitSnapshot(),
	})
}
