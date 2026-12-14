package core

// 桌宠开关 (#3091): the plugin page's 「开启桌宠」 starts and stops the desktop pet process and
// resizes a member's pet through these endpoints. core cannot spawn the pet itself (the relay
// lives in cmd/cc-connect), so the control comes in as funcs, like the feature switches.

import (
	"net/http"
	"strings"
)

// PetControlStatus is what GET /plugins/pet answers: whether the desktop pet process is up,
// since when, the last start failure, and — while it runs — each bound role's pet size in px.
type PetControlStatus struct {
	State string         `json:"state"` // running / starting / stopped
	Port  int            `json:"port,omitempty"`
	Since string         `json:"since,omitempty"`
	Error string         `json:"error,omitempty"`
	Log   string         `json:"log,omitempty"`
	Sizes map[string]int `json:"sizes,omitempty"`
}

// SetPetControlFuncs wires the plugin page's pet switch: status reads the process state, control
// runs "start" or "stop" (start is asynchronous — the first run installs the pet), setSize
// changes one bound role's pet size in px while the pet runs.
func (m *ManagementServer) SetPetControlFuncs(
	status func() PetControlStatus,
	control func(action string) error,
	setSize func(role string, size int) error,
) {
	m.petControlStatus = status
	m.petControl = control
	m.petControlSetSize = setSize
}

// handlePetControl: GET /plugins/pet reports the state; POST /plugins/pet {"action":"start"|"stop"}
// switches the desktop pet. Starting is slow the first time (npm install + Electron download), so
// POST answers the state right away and the page polls GET.
func (m *ManagementServer) handlePetControl(w http.ResponseWriter, r *http.Request) {
	if m.petControlStatus == nil || m.petControl == nil {
		mgmtError(w, http.StatusServiceUnavailable, "desktop pet control not available")
		return
	}
	switch r.Method {
	case http.MethodGet:
		mgmtJSON(w, http.StatusOK, m.petControlStatus())
	case http.MethodPost:
		if !m.requirePluginWrites(w) {
			return
		}
		var req struct {
			Action string `json:"action"`
		}
		if !decodeBody(w, r, &req) {
			return
		}
		if req.Action != "start" && req.Action != "stop" {
			mgmtError(w, http.StatusBadRequest, "action must be start or stop")
			return
		}
		if err := m.petControl(req.Action); err != nil {
			mgmtError(w, http.StatusBadGateway, err.Error())
			return
		}
		mgmtJSON(w, http.StatusOK, m.petControlStatus())
	default:
		mgmtError(w, http.StatusMethodNotAllowed, "GET or POST only")
	}
}

// handlePetSize: POST /plugins/pet/size {"role":"bridge:x","size":260} resizes that role's pet.
// Answers the fresh state so the page needs no second read.
func (m *ManagementServer) handlePetSize(w http.ResponseWriter, r *http.Request) {
	if m.petControlStatus == nil || m.petControlSetSize == nil {
		mgmtError(w, http.StatusServiceUnavailable, "desktop pet control not available")
		return
	}
	if r.Method != http.MethodPost {
		mgmtError(w, http.StatusMethodNotAllowed, "POST required")
		return
	}
	if !m.requirePluginWrites(w) {
		return
	}
	var req struct {
		Role string `json:"role"`
		Size int    `json:"size"`
	}
	if !decodeBody(w, r, &req) {
		return
	}
	if strings.TrimSpace(req.Role) == "" || req.Size <= 0 {
		mgmtError(w, http.StatusBadRequest, "role and a positive size are required")
		return
	}
	if err := m.petControlSetSize(req.Role, req.Size); err != nil {
		mgmtError(w, http.StatusBadGateway, err.Error())
		return
	}
	mgmtJSON(w, http.StatusOK, m.petControlStatus())
}
