package core

import (
	"context"
	"net/http"
	"strings"
	"unicode"
)

// LivestreamModelActions connects management to the public inference client and
// the config writer. No role engine or platform credentials enter these calls.
type LivestreamModelActions struct {
	Catalog func(context.Context, int) ([]string, error)
	Test    func(context.Context, string, int) (string, error)
	Save    func(project, kind, id, name string, port int) error
}

func (m *ManagementServer) SetLivestreamModels(actions LivestreamModelActions) {
	m.livestreamModels = actions
}

// ValidPublicModelName excludes URLs and Ollama's cloud model tags from both
// manual entry and the local model picker.
func ValidPublicModelName(name string) bool {
	lower := strings.ToLower(name)
	return name != "" && len(name) <= 256 && !strings.Contains(name, "${") && strings.IndexFunc(name, unicode.IsControl) < 0 &&
		!strings.Contains(lower, "://") && !strings.HasSuffix(lower, "-cloud") && !strings.HasSuffix(lower, ":cloud")
}

func (m *ManagementServer) handleLivestreamModel(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		mgmtError(w, http.StatusMethodNotAllowed, "POST only")
		return
	}
	if m.token == "" {
		mgmtError(w, http.StatusForbidden, "management token required")
		return
	}
	actions := m.livestreamModels
	if actions.Catalog == nil {
		mgmtError(w, http.StatusServiceUnavailable, "livestream settings unavailable")
		return
	}
	var req struct {
		Action  string `json:"action"`
		Project string `json:"project"`
		Kind    string `json:"kind"`
		ID      string `json:"id"`
		Model   string `json:"model"`
		Port    int    `json:"port"`
	}
	r.Body = http.MaxBytesReader(w, r.Body, 8192)
	if !decodeBody(w, r, &req) {
		return
	}
	if req.Port < 1 || req.Port > 65535 {
		mgmtError(w, http.StatusBadRequest, "invalid model port")
		return
	}
	if req.Action == "catalog" {
		models, err := actions.Catalog(r.Context(), req.Port)
		if err != nil {
			mgmtError(w, http.StatusBadGateway, "local catalog unavailable")
			return
		}
		mgmtJSON(w, http.StatusOK, map[string]any{"models": models})
		return
	}
	req.Model = strings.TrimSpace(req.Model)
	if !ValidPublicModelName(req.Model) {
		mgmtError(w, http.StatusBadRequest, "invalid local model name")
		return
	}
	switch req.Action {
	case "test":
		reply, err := actions.Test(r.Context(), req.Model, req.Port)
		if err != nil {
			mgmtError(w, http.StatusBadGateway, "local model test failed")
			return
		}
		mgmtJSON(w, http.StatusOK, map[string]string{"reply": reply})
	case "save":
		if req.Project == "" || req.Kind == "" || req.ID == "" {
			mgmtError(w, http.StatusBadRequest, "missing room")
			return
		}
		if err := actions.Save(req.Project, req.Kind, req.ID, req.Model, req.Port); err != nil {
			mgmtError(w, http.StatusConflict, "could not update selected room")
			return
		}
		mgmtJSON(w, http.StatusOK, map[string]bool{"restart_required": true})
	default:
		mgmtError(w, http.StatusBadRequest, "invalid action")
	}
}
