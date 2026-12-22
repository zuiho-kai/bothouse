package core

import (
	"net/http"
	"strings"
	"unicode"
	"unicode/utf8"
)

type RoomEdit struct {
	Action    string `json:"action"`
	Name      string `json:"name"`
	Project   string `json:"project"`
	Kind      string `json:"kind"`
	ID        string `json:"id"`
	Model     string `json:"public_model"`
	ModelPort int    `json:"public_model_port"`
	Pet       string `json:"public_pet"`
	PetPort   int    `json:"public_pet_port"`
	Topic     string `json:"public_topic"`
}

type RoomView struct {
	Name      string      `json:"name"`
	Model     string      `json:"public_model"`
	ModelPort int         `json:"public_model_port"`
	Pet       string      `json:"public_pet"`
	PetPort   int         `json:"public_pet_port"`
	Topic     string      `json:"public_topic"`
	Inputs    []RoomInput `json:"inputs"`
}

type RoomInput struct {
	Type     string `json:"type"`
	ID       string `json:"id"`
	Kind     string `json:"kind"`
	Disabled bool   `json:"disabled"`
}

type RoomActions struct {
	List   func() ([]RoomView, error)
	Update func(RoomEdit) error
	Store  func(name string) WizardStore
}

func (m *ManagementServer) SetLivestreamRooms(rooms RoomActions) { m.rooms = rooms }

func ValidRoomName(name string) bool {
	return name != "" && strings.TrimSpace(name) == name && utf8.RuneCountInString(name) <= 64 && !strings.Contains(name, "${") && strings.IndexFunc(name, unicode.IsControl) < 0
}

// Reserve a separate OAuth identity even if a room and role have the same label.
func RoomScope(name string) string { return "livestream:" + name }

func (m *ManagementServer) handleRooms(w http.ResponseWriter, r *http.Request) {
	if m.token == "" {
		mgmtError(w, 403, "management token required")
		return
	}
	if m.rooms.List == nil {
		mgmtError(w, 503, "rooms unavailable")
		return
	}
	switch r.Method {
	case http.MethodGet:
		rooms, err := m.rooms.List()
		if err != nil {
			mgmtError(w, 500, "could not read rooms")
			return
		}
		mgmtJSON(w, 200, map[string]any{"rooms": rooms})
	case http.MethodPost:
		var change RoomEdit
		r.Body = http.MaxBytesReader(w, r.Body, 8192)
		if !decodeBody(w, r, &change) {
			return
		}
		if !ValidRoomName(change.Name) {
			mgmtError(w, 400, "invalid room name")
			return
		}
		switch change.Action {
		case "create":
		case "move":
			if change.Project == "" || change.Kind == "" || change.ID == "" {
				mgmtError(w, 400, "missing connection")
				return
			}
		case "public":
			change.Model = strings.TrimSpace(change.Model)
			if !ValidPublicModelName(change.Model) || change.ModelPort < 1 || change.ModelPort > 65535 || change.PetPort < 1 || change.PetPort > 65535 ||
				change.Pet == "" || strings.ContainsAny(change.Pet, "/\\:,") || strings.IndexFunc(change.Pet, unicode.IsSpace) >= 0 ||
				!ValidRoomName(change.Pet) || strings.Contains(change.Topic, "${") || utf8.RuneCountInString(change.Topic) > 72 || strings.IndexFunc(change.Topic, unicode.IsControl) >= 0 {
				mgmtError(w, 400, "invalid public settings")
				return
			}
		default:
			mgmtError(w, 400, "unknown action")
			return
		}
		if err := m.rooms.Update(change); err != nil {
			mgmtError(w, 409, "could not update room, reload and check the name and connection")
			return
		}
		mgmtJSON(w, 200, map[string]bool{"restart_required": true})
	default:
		mgmtError(w, 405, "GET or POST only")
	}
}
