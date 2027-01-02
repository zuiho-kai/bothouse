package core

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

func (m *ManagementServer) SetDefaultWikiDir(dir string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.defaultWikiDir = strings.TrimSpace(dir)
}

func (m *ManagementServer) resolveWikiDir(explicit string) (string, error) {
	if d := strings.TrimSpace(explicit); d != "" {
		return filepath.Abs(d)
	}
	m.mu.RLock()
	d := m.defaultWikiDir
	m.mu.RUnlock()
	if d != "" {
		return filepath.Abs(d)
	}
	if envDir := strings.TrimSpace(os.Getenv("WIKI_DIR")); envDir != "" {
		return filepath.Abs(envDir)
	}
	if envDir := strings.TrimSpace(os.Getenv("BOTHOUSE_WIKI_DIR")); envDir != "" {
		return filepath.Abs(envDir)
	}
	if dir, _ := FindWiki(); strings.TrimSpace(dir) != "" {
		return filepath.Abs(dir)
	}
	return "", errors.New("wiki_dir not configured")
}

func (m *ManagementServer) registerMemoryRoutes(mux *http.ServeMux, prefix string) {
	mux.HandleFunc(prefix+"/memory/pending", m.wrap(m.handleMemoryPending))
	mux.HandleFunc(prefix+"/memory/pending/approve", m.wrap(m.handleMemoryPendingApprove))
	mux.HandleFunc(prefix+"/memory/pending/reject", m.wrap(m.handleMemoryPendingReject))
	mux.HandleFunc(prefix+"/memory/forget/preview", m.wrap(m.handleMemoryForgetPreview))
	mux.HandleFunc(prefix+"/memory/forget/apply", m.wrap(m.handleMemoryForgetApply))
}

func (m *ManagementServer) handleMemoryPending(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet:
		wikiDir, err := m.resolveWikiDir(r.URL.Query().Get("wiki_dir"))
		if err != nil {
			mgmtError(w, http.StatusBadRequest, err.Error())
			return
		}
		status := r.URL.Query().Get("status")
		if status == "" {
			status = string(WikiPendingStatusPending)
		}
		items, err := ListWikiPending(wikiDir, status)
		if err != nil {
			mgmtError(w, http.StatusInternalServerError, err.Error())
			return
		}
		mgmtJSON(w, http.StatusOK, map[string]any{
			"wiki_dir": wikiDir,
			"items":    items,
		})
	case http.MethodPost:
		var body struct {
			WikiDir         string `json:"wiki_dir"`
			Page            string `json:"page"`
			Source          string `json:"source"`
			Summary         string `json:"summary"`
			ProposedContent string `json:"proposed_content"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			mgmtError(w, http.StatusBadRequest, "invalid json body")
			return
		}
		wikiDir, err := m.resolveWikiDir(body.WikiDir)
		if err != nil {
			mgmtError(w, http.StatusBadRequest, err.Error())
			return
		}
		item, err := EnqueueWikiPending(wikiDir, WikiPendingEnqueueInput{
			Page:            body.Page,
			Source:          body.Source,
			Summary:         body.Summary,
			ProposedContent: body.ProposedContent,
		})
		if err != nil {
			code := http.StatusBadRequest
			if errors.Is(err, ErrHumanZoneProtected) {
				code = http.StatusForbidden
			}
			mgmtError(w, code, err.Error())
			return
		}
		mgmtJSON(w, http.StatusOK, item)
	default:
		mgmtError(w, http.StatusMethodNotAllowed, "method not allowed")
	}
}

func (m *ManagementServer) handleMemoryPendingApprove(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		mgmtError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var body struct {
		WikiDir string `json:"wiki_dir"`
		ID      string `json:"id"`
		Note    string `json:"note"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		mgmtError(w, http.StatusBadRequest, "invalid json body")
		return
	}
	wikiDir, err := m.resolveWikiDir(body.WikiDir)
	if err != nil {
		mgmtError(w, http.StatusBadRequest, err.Error())
		return
	}
	item, err := ApproveWikiPending(wikiDir, body.ID, body.Note)
	if err != nil {
		code := http.StatusBadRequest
		switch {
		case errors.Is(err, ErrWikiPendingNotFound):
			code = http.StatusNotFound
		case errors.Is(err, ErrWikiPendingConflict):
			code = http.StatusConflict
		case errors.Is(err, ErrHumanZoneProtected):
			code = http.StatusForbidden
		}
		mgmtError(w, code, err.Error())
		return
	}
	mgmtJSON(w, http.StatusOK, item)
}

func (m *ManagementServer) handleMemoryPendingReject(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		mgmtError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var body struct {
		WikiDir string `json:"wiki_dir"`
		ID      string `json:"id"`
		Note    string `json:"note"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		mgmtError(w, http.StatusBadRequest, "invalid json body")
		return
	}
	wikiDir, err := m.resolveWikiDir(body.WikiDir)
	if err != nil {
		mgmtError(w, http.StatusBadRequest, err.Error())
		return
	}
	item, err := RejectWikiPending(wikiDir, body.ID, body.Note)
	if err != nil {
		code := http.StatusBadRequest
		if errors.Is(err, ErrWikiPendingNotFound) {
			code = http.StatusNotFound
		}
		mgmtError(w, code, err.Error())
		return
	}
	mgmtJSON(w, http.StatusOK, item)
}

func (m *ManagementServer) handleMemoryForgetPreview(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		mgmtError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var body struct {
		WikiDir   string `json:"wiki_dir"`
		SessionID string `json:"session_id"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		mgmtError(w, http.StatusBadRequest, "invalid json body")
		return
	}
	wikiDir, err := m.resolveWikiDir(body.WikiDir)
	if err != nil {
		mgmtError(w, http.StatusBadRequest, err.Error())
		return
	}
	res, err := ForgetSessionMemory(wikiDir, body.SessionID, true)
	if err != nil {
		mgmtError(w, http.StatusBadRequest, err.Error())
		return
	}
	mgmtJSON(w, http.StatusOK, res)
}

func (m *ManagementServer) handleMemoryForgetApply(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		mgmtError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	var body struct {
		WikiDir   string `json:"wiki_dir"`
		SessionID string `json:"session_id"`
		Confirm   bool   `json:"confirm"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		mgmtError(w, http.StatusBadRequest, "invalid json body")
		return
	}
	if !body.Confirm {
		mgmtError(w, http.StatusBadRequest, "explicit confirm=true is required to apply memory forget; use /memory/forget/preview for dry-run")
		return
	}
	wikiDir, err := m.resolveWikiDir(body.WikiDir)
	if err != nil {
		mgmtError(w, http.StatusBadRequest, err.Error())
		return
	}
	res, err := ForgetSessionMemory(wikiDir, body.SessionID, false)
	if err != nil {
		mgmtError(w, http.StatusBadRequest, err.Error())
		return
	}
	mgmtJSON(w, http.StatusOK, res)
}
