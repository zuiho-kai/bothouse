package core

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
)

// The existing authenticated management panel can inspect all projects.
// The browser cannot submit arbitrary IPC operations, start tools or select
// somebody else's IM identity.
func (m *ManagementServer) handleNext(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if m.token == "" || !strings.HasPrefix(r.Header.Get("Authorization"), "Bearer ") {
		mgmtError(w, http.StatusUnauthorized, "management login required")
		return
	}
	var req NextRequest
	if strings.HasSuffix(r.URL.Path, "/verdict") {
		if r.Method != http.MethodPost {
			mgmtError(w, http.StatusMethodNotAllowed, "POST only")
			return
		}
		var v struct {
			Project  string `json:"project"`
			ID       string `json:"id"`
			Revision int    `json:"revision"`
			Status   string `json:"status"`
			Text     string `json:"text"`
		}
		decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 32<<10))
		decoder.DisallowUnknownFields()
		if decoder.Decode(&v) != nil || v.ID == "" || v.Revision <= 0 {
			mgmtError(w, http.StatusBadRequest, "invalid verdict")
			return
		}
		req = NextRequest{Op: "verdict", Project: v.Project, ID: v.ID, Revision: v.Revision, Status: v.Status, Text: v.Text}
	} else {
		if r.Method != http.MethodGet {
			mgmtError(w, http.StatusMethodNotAllowed, "GET only")
			return
		}
		req = NextRequest{Op: "list", Project: r.URL.Query().Get("project")}
	}
	m.mu.RLock()
	e := m.engines[req.Project]
	m.mu.RUnlock()
	if e == nil || e.next == nil {
		mgmtError(w, http.StatusNotFound, "project unavailable")
		return
	}
	reply, err := e.next.Call(req)
	if errors.Is(err, errNextRejected) {
		mgmtError(w, http.StatusConflict, reply.Reply)
		return
	}
	if err != nil {
		mgmtError(w, http.StatusServiceUnavailable, "Next unavailable")
		return
	}
	mgmtJSON(w, http.StatusOK, reply)
}
