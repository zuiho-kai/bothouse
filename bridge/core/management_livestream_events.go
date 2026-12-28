package core

import (
	"encoding/json"
	"net/http"
	"slices"
)

// Only expose these snapshots on the authenticated livestream status endpoint.
// Never serialize raw platform errors, viewer IDs or rejected chat.
type LivestreamStatus struct {
	Deliveries    []LivestreamDelivery `json:"deliveries,omitempty"`
	LastAdmission string               `json:"last_admission,omitempty"`
	Refreshes     uint64               `json:"refreshes"`
	State         string               `json:"state"`
	Problem       string               `json:"problem,omitempty"`
	Broadcast     string               `json:"broadcast,omitempty"`
	LastEvent     int64                `json:"last_event,omitempty"`
	Received      int                  `json:"received"`
	Dropped       int                  `json:"dropped"`
	Merged        int                  `json:"merged"`
	Replied       int                  `json:"replied"`
	Failed        int                  `json:"failed"`
	Capacity      int                  `json:"capacity"`
	Current       *LivestreamEntry     `json:"current,omitempty"`
	Pending       []LivestreamEntry    `json:"pending,omitempty"`
}

type LivestreamDelivery struct {
	ID      uint64          `json:"id"`
	Message LivestreamEntry `json:"message"`
	Pet     string          `json:"pet"`
	State   string          `json:"state"`
	At      int64           `json:"at"`
}

type LivestreamEntry struct {
	Viewer string `json:"viewer,omitempty"`
	Text   string `json:"text"`
	Kind   string `json:"kind"`
	Count  int    `json:"count"`
}

type LivestreamListener interface {
	LivestreamProfile() (kind, id string)
	LivestreamStatus() LivestreamStatus
	RefreshLivestream() error
}

// Room and Project are separate namespaces, even when their names match.
type LivestreamTarget struct {
	Room, Project, Kind, ID string
}

type livestreamDashboard struct {
	Rooms  []RoomView             `json:"rooms"`
	Legacy []LivestreamRoomConfig `json:"legacy"`
}

// Match the currently saved inputs before reading or refreshing a listener.
// A disabled, moved or replaced input must not control the old subscription.
func (m *ManagementServer) livestreamDashboard(w http.ResponseWriter, visit func(LivestreamTarget) *LivestreamStatus) *livestreamDashboard {
	if m.token == "" {
		mgmtError(w, http.StatusForbidden, "management token required")
		return nil
	}
	if m.rooms.List == nil {
		mgmtError(w, http.StatusServiceUnavailable, "rooms unavailable")
		return nil
	}
	rooms, err := m.rooms.List()
	if err != nil {
		mgmtError(w, http.StatusInternalServerError, "could not read rooms")
		return nil
	}
	dashboard := &livestreamDashboard{Rooms: slices.Clone(rooms), Legacy: []LivestreamRoomConfig{}}
	for i, room := range rooms {
		inputs := slices.Clone(room.Inputs)
		for j, input := range inputs {
			if !input.Disabled && input.ID != "" {
				inputs[j].Runtime = visit(LivestreamTarget{Room: room.Name, Kind: input.Kind, ID: input.ID})
			}
		}
		dashboard.Rooms[i].Inputs = inputs
	}
	for _, row := range m.configuredModuleRows([]string{"youtube", "twitch"}) {
		for _, room := range row.LivestreamRooms {
			if !room.Disabled && room.ID != "" {
				room.Runtime = visit(LivestreamTarget{Project: room.Project, Kind: room.Kind, ID: room.ID})
			}
			dashboard.Legacy = append(dashboard.Legacy, room)
		}
	}
	return dashboard
}

func (m *ManagementServer) handleLivestreamStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		mgmtError(w, http.StatusMethodNotAllowed, "GET only")
		return
	}
	dashboard := m.livestreamDashboard(w, func(target LivestreamTarget) *LivestreamStatus {
		if listener := m.rooms.Listeners[target]; listener != nil {
			status := listener.LivestreamStatus()
			return &status
		}
		return nil
	})
	if dashboard != nil {
		w.Header().Set("Cache-Control", "no-store")
		mgmtJSON(w, http.StatusOK, dashboard)
	}
}

func (m *ManagementServer) handleLivestreamRefresh(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		mgmtError(w, http.StatusMethodNotAllowed, "POST only")
		return
	}
	var target LivestreamTarget
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&target); err != nil {
		mgmtError(w, http.StatusBadRequest, "Invalid livestream profile")
		return
	}
	var listener LivestreamListener
	if m.livestreamDashboard(w, func(saved LivestreamTarget) *LivestreamStatus {
		if saved == target {
			listener = m.rooms.Listeners[target]
		}
		return nil
	}) == nil {
		return
	}
	if listener == nil {
		mgmtError(w, http.StatusConflict, "Profile disabled, changed or not loaded. Check setup and restart Bothouse.")
		return
	}
	if err := listener.RefreshLivestream(); err != nil {
		mgmtError(w, http.StatusConflict, err.Error())
		return
	}
	mgmtOK(w, "Connection refresh requested")
}
