package core

import (
	"encoding/json"
	"net/http"
	"slices"
)

func (m *ManagementServer) handleLivestreamStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		mgmtError(w, http.StatusMethodNotAllowed, "GET only")
		return
	}
	rows := m.configuredModuleRows([]string{"youtube", "twitch"})
	for i := range rows {
		rooms := slices.Clone(rows[i].LivestreamRooms)
		for j, room := range rooms {
			if listener := m.listener(rows[i].Name, room); listener != nil {
				status := listener.LivestreamStatus()
				rooms[j].Runtime = &status
			}
		}
		rows[i].LivestreamRooms = rooms
	}
	w.Header().Set("Cache-Control", "no-store")
	mgmtJSON(w, http.StatusOK, rows)
}

// Only expose these snapshots on the authenticated livestream status endpoint.
// Never serialize raw platform errors, viewer IDs or rejected chat.
type LivestreamStatus struct {
	Refreshes uint64            `json:"refreshes"`
	State     string            `json:"state"`
	Problem   string            `json:"problem,omitempty"`
	Broadcast string            `json:"broadcast,omitempty"`
	LastEvent int64             `json:"last_event,omitempty"`
	Received  int               `json:"received"`
	Dropped   int               `json:"dropped"`
	Merged    int               `json:"merged"`
	Replied   int               `json:"replied"`
	Failed    int               `json:"failed"`
	Capacity  int               `json:"capacity"`
	Current   *LivestreamEntry  `json:"current,omitempty"`
	Pending   []LivestreamEntry `json:"pending,omitempty"`
}

type LivestreamEntry struct {
	Viewer string `json:"viewer,omitempty"`
	Text   string `json:"text"`
	Kind   string `json:"kind"`
	Count  int    `json:"count"`
}

type livestreamListener interface {
	LivestreamProfile() (kind, id string)
	LivestreamStatus() LivestreamStatus
	RefreshLivestream() error
}

func (m *ManagementServer) listener(platform string, room LivestreamRoomConfig) livestreamListener {
	if room.Disabled || room.ID == "" {
		return nil
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	engine := m.engines[room.Project]
	if engine == nil {
		return nil
	}
	for _, p := range engine.platforms {
		listener, ok := p.(livestreamListener)
		if !ok || p.Name() != platform {
			continue
		}
		if kind, id := listener.LivestreamProfile(); kind == room.Kind && id == room.ID {
			return listener
		}
	}
	return nil
}

func (m *ManagementServer) handleLivestreamRefresh(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		mgmtError(w, http.StatusMethodNotAllowed, "POST only")
		return
	}
	var target struct{ Project, Kind, ID string }
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&target); err != nil {
		mgmtError(w, http.StatusBadRequest, "Invalid livestream profile")
		return
	}
	for _, row := range m.configuredModuleRows([]string{"youtube", "twitch"}) {
		for _, room := range row.LivestreamRooms {
			if room.Project != target.Project || room.Kind != target.Kind || room.ID != target.ID {
				continue
			}
			if listener := m.listener(row.Name, room); listener != nil {
				if err := listener.RefreshLivestream(); err != nil {
					mgmtError(w, http.StatusConflict, err.Error())
					return
				}
				mgmtOK(w, "Connection refresh requested")
				return
			}
		}
	}
	mgmtError(w, http.StatusConflict, "Profile disabled, changed or not loaded. Check setup and restart Bothouse.")
}
