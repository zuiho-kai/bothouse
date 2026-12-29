package core

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"golang.org/x/net/http/httpguts"
)

type RoomEdit struct {
	Action       string            `json:"action"`
	Name         string            `json:"name"`
	Project      string            `json:"project"`
	Kind         string            `json:"kind"`
	ID           string            `json:"id"`
	Model        string            `json:"public_model"`
	ModelPort    int               `json:"public_model_port"`
	ModelURL     string            `json:"public_model_url"`
	ModelHeaders map[string]string `json:"public_model_headers"`
	Pet          string            `json:"public_pet"`
	PetPort      int               `json:"public_pet_port"`
	PetURL       string            `json:"public_pet_url"`
	PetToken     *string           `json:"public_pet_token"`
	Topic        string            `json:"public_topic"`
}

type LiveStage struct {
	State     string `json:"state"`
	Port      int    `json:"port,omitempty"`
	PlayerURL string `json:"player_url,omitempty"`
}

type RoomView struct {
	Stage           *LiveStage  `json:"stage,omitempty"`
	Name            string      `json:"name"`
	Model           string      `json:"public_model"`
	ModelPort       int         `json:"public_model_port"`
	ModelURL        string      `json:"public_model_url,omitempty"`
	HasModelHeaders bool        `json:"has_model_headers,omitempty"`
	Pet             string      `json:"public_pet"`
	PetPort         int         `json:"public_pet_port"`
	PetURL          string      `json:"public_pet_url,omitempty"`
	HasPetToken     bool        `json:"has_pet_token,omitempty"`
	Topic           string      `json:"public_topic"`
	Inputs          []RoomInput `json:"inputs"`
}

type RoomInput struct {
	Runtime  *LivestreamStatus `json:"runtime,omitempty"`
	Type     string            `json:"type"`
	ID       string            `json:"id"`
	Kind     string            `json:"kind"`
	Disabled bool              `json:"disabled"`
}

type RoomActions struct {
	StageStatus  func(context.Context, RoomView, bool) LiveStage
	StageControl func(context.Context, string, string) error
	Listeners    map[LivestreamTarget]LivestreamListener
	Test         func(context.Context, RoomEdit) (string, error)
	List         func() ([]RoomView, error)
	Update       func(RoomEdit) error
	Store        func(name string) WizardStore
}

func (m *ManagementServer) SetLivestreamRooms(rooms RoomActions) { m.rooms = rooms }

// ValidModelEndpoint checks user-supplied endpoints. The HTTP client controls
// routing and message framing, including the Host and Content-Length fields.
func ValidModelEndpoint(endpoint string, headers map[string]string) bool {
	u, err := url.Parse(endpoint)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil ||
		strings.ContainsAny(endpoint, "#\\") || strings.Contains(endpoint, "${") || strings.IndexFunc(endpoint, unicode.IsSpace) >= 0 || strings.HasSuffix(u.Host, ":") {
		return false
	}
	if port := u.Port(); port != "" {
		if n, err := strconv.Atoi(port); err != nil || n < 1 || n > 65535 {
			return false
		}
	}
	seen := map[string]bool{}
	for key, value := range headers {
		if !httpguts.ValidHeaderFieldName(key) || !httpguts.ValidHeaderFieldValue(value) || strings.TrimSpace(value) == "" {
			return false
		}
		name := http.CanonicalHeaderKey(key)
		switch name {
		case "Host", "Content-Length", "Transfer-Encoding", "Connection", "Proxy-Authorization", "Proxy-Connection", "Upgrade", "Trailer", "Te", "Keep-Alive":
			return false
		}
		if seen[name] {
			return false
		}
		seen[name] = true
	}
	return true
}

// A stage exposes a fixed API. Accept either its server URL or a copied player link.
func PetServerURL(raw string) (string, bool) {
	if !ValidModelEndpoint(raw, nil) {
		return "", false
	}
	u, _ := url.Parse(raw)
	path := strings.TrimSuffix(u.EscapedPath(), "/")
	if path != "" && path != "/live" {
		return "", false
	}
	if u.RawQuery != "" {
		if path != "/live" {
			return "", false
		}
		query, err := url.ParseQuery(u.RawQuery)
		if err != nil {
			return "", false
		}
		for key := range query {
			if key != "pet" && key != "pets" {
				return "", false
			}
		}
	}
	return u.Scheme + "://" + u.Host, true
}

func ValidPetTarget(port int, endpoint string) bool {
	if endpoint == "" {
		return port >= 0 && port <= 65535
	}
	_, ok := PetServerURL(endpoint)
	return port == 0 && ok
}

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
		if change.Action == "stage" || (change.Action == "public" && (change.Pet != "" || change.PetPort != 0 || change.PetURL != "")) {
			if !ValidRoomName(change.Pet) || strings.ContainsAny(change.Pet, "/\\:,") || strings.IndexFunc(change.Pet, unicode.IsSpace) >= 0 || !ValidPetTarget(change.PetPort, change.PetURL) {
				mgmtError(w, 400, "invalid pet, port or pet server URL")
				return
			}
			if change.PetURL != "" {
				change.PetURL, _ = PetServerURL(change.PetURL)
			}
			if change.PetToken != nil && (change.PetURL == "" || !httpguts.ValidHeaderFieldValue(*change.PetToken)) {
				mgmtError(w, 400, "invalid pet token")
				return
			}
		}
		switch change.Action {
		case "start-stage", "stop-stage":
			if m.rooms.StageControl == nil || m.rooms.StageControl(r.Context(), change.Name, change.Action) != nil {
				mgmtError(w, 409, "livestream stage unavailable")
				return
			}
			mgmtOK(w, "Livestream stage request accepted")
			return
		case "create", "stage":
		case "move":
			if change.Project == "" || change.Kind == "" || change.ID == "" {
				mgmtError(w, 400, "missing connection")
				return
			}
		case "public", "test":
			change.Model = strings.TrimSpace(change.Model)
			change.ModelURL = strings.TrimSpace(change.ModelURL)
			legacy := change.ModelURL == "" && change.ModelPort >= 1 && change.ModelPort <= 65535 && len(change.ModelHeaders) == 0
			if !ValidPublicModelName(change.Model) || (!legacy && !ValidModelEndpoint(change.ModelURL, change.ModelHeaders)) {
				mgmtError(w, 400, "invalid model, API URL or headers")
				return
			}
			if change.Action == "test" {
				reply, err := m.rooms.Test(r.Context(), change)
				if err != nil {
					mgmtError(w, 502, "model test failed")
					return
				}
				mgmtJSON(w, 200, map[string]string{"reply": reply})
				return
			}
			if strings.Contains(change.Topic, "${") || utf8.RuneCountInString(change.Topic) > 72 || strings.IndexFunc(change.Topic, unicode.IsControl) >= 0 {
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
		mgmtJSON(w, 200, map[string]bool{"restart_required": change.Action != "stage"})
	default:
		mgmtError(w, 405, "GET or POST only")
	}
}
