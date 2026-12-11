package core

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"strings"
)

// /tap: every call of a bridge tool (the MCP server `bothouse mcp-tap`, package scope) comes
// through here, so the bridge records which project, session and channel used which tool.
// A tool that needs the user's approval is meant to go through the engine's existing permission
// flow (engine_permission.go: handlePendingPermission); there is no approval of its own here.

// TapRequest is one bridge tool call, as `bothouse mcp-tap` sends it.
type TapRequest struct {
	Project    string `json:"project"`
	SessionKey string `json:"session_key"`
	Tool       string `json:"tool"`
}

// TapResult is who called and the folder rules the bridge holds for that session.
type TapResult struct {
	Project    string   `json:"project"`
	SessionKey string   `json:"session_key"`
	Platform   string   `json:"platform,omitempty"`
	Channel    string   `json:"channel,omitempty"`
	WorkDir    string   `json:"work_dir,omitempty"`
	AddDirs    []string `json:"add_dirs,omitempty"`
	Mode       string   `json:"mode,omitempty"`
}

func (s *APIServer) handleTap(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	var req TapRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid JSON: "+err.Error(), http.StatusBadRequest)
		return
	}
	req.SessionKey = strings.TrimSpace(req.SessionKey)
	if req.SessionKey == "" {
		http.Error(w, "session_key is required", http.StatusBadRequest)
		return
	}
	e, err := s.engineFor(req.Project)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	res := tapCaller(e, req.SessionKey)
	slog.Info("bridge tool call", "project", res.Project, "session", res.SessionKey, "platform", res.Platform, "channel", res.Channel, "tool", req.Tool)
	apiJSON(w, http.StatusOK, res)
}

// tapCaller resolves a session key to its project, channel and channel folder.
func tapCaller(e *Engine, sessionKey string) TapResult {
	res := TapResult{Project: e.name, SessionKey: sessionKey, Channel: extractChannelID(sessionKey)}
	if p, _, ok := strings.Cut(sessionKey, ":"); ok {
		res.Platform = p
	}
	e.sendWorkDirMu.RLock()
	poolKey := e.sendWorkDirs[sessionKey]
	e.sendWorkDirMu.RUnlock()
	if folder, ok := channelFolderSpec(poolKey); ok {
		res.WorkDir, res.AddDirs = folder.primary, folder.adds
	}
	if ma, ok := e.agent.(interface{ GetMode() string }); ok {
		res.Mode = ma.GetMode()
	}
	return res
}
