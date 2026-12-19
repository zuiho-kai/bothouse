package core

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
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
		query := r.URL.Query()
		req = NextRequest{Op: "list", Project: query.Get("project")}
		if strings.HasSuffix(r.URL.Path, "/revisions") {
			req.Op, req.ID = "revisions", query.Get("id")
			if id, err := hex.DecodeString(req.ID); err != nil || len(id) != 16 {
				mgmtError(w, http.StatusBadRequest, "full task ID required")
				return
			}
		} else if kind := query.Get("kind"); kind != "" || query.Has("offset") {
			if kind != "active" && kind != "pending" {
				mgmtError(w, http.StatusBadRequest, "expected active or pending")
				return
			}
			req.Kind, req.Limit = kind, 40
			if query.Has("offset") {
				offset, err := strconv.Atoi(query.Get("offset"))
				if err != nil || offset < 0 {
					mgmtError(w, http.StatusBadRequest, "invalid offset")
					return
				}
				req.Offset = offset
			}
		}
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
