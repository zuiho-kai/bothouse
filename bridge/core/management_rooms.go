package core

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"golang.org/x/net/http/httpguts"
)

type MessageRule struct {
	Disabled bool   `json:"disabled"`
	Priority string `json:"priority"`
	Cooldown string `json:"cooldown"`
}

type RoomFilters struct {
	BlockedTerms    []string    `json:"blocked_terms"`
	DuplicateWindow string      `json:"duplicate_window"`
	QueueCapacity   int         `json:"queue_capacity"`
	Chat            MessageRule `json:"chat"`
	Paid            MessageRule `json:"paid"`
	Gift            MessageRule `json:"gift"`
}

func (f *RoomFilters) valid() bool {
	if f.QueueCapacity < 1 || f.BlockedTerms == nil {
		return false
	}
	for _, term := range f.BlockedTerms {
		if strings.TrimSpace(term) == "" || strings.Contains(term, "${") || strings.ContainsAny(term, "\r\n") {
			return false
		}
	}
	for _, rule := range []MessageRule{f.Chat, f.Paid, f.Gift} {
		if rule.Priority != "low" && rule.Priority != "normal" && rule.Priority != "high" {
			return false
		}
	}
	for _, window := range []string{f.Chat.Cooldown, f.Paid.Cooldown, f.Gift.Cooldown, f.DuplicateWindow} {
		if d, err := time.ParseDuration(window); err != nil || d < 0 {
			return false
		}
	}
	return true
}

type RoomEdit struct {
	Filters      *RoomFilters      `json:"filters,omitempty"`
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
	Topic        string            `json:"public_topic"`
}

type RoomView struct {
	Name            string      `json:"name"`
	Model           string      `json:"public_model"`
	ModelPort       int         `json:"public_model_port"`
	ModelURL        string      `json:"public_model_url,omitempty"`
	HasModelHeaders bool        `json:"has_model_headers,omitempty"`
	Pet             string      `json:"public_pet"`
	PetPort         int         `json:"public_pet_port"`
	Topic           string      `json:"public_topic"`
	Inputs          []RoomInput `json:"inputs"`
}

type RoomInput struct {
	Filters  *RoomFilters      `json:"filters,omitempty"`
	Runtime  *LivestreamStatus `json:"runtime,omitempty"`
	Type     string            `json:"type"`
	ID       string            `json:"id"`
	Kind     string            `json:"kind"`
	Disabled bool              `json:"disabled"`
}

type RoomActions struct {
	Listeners map[LivestreamTarget]LivestreamListener
	Test      func(context.Context, RoomEdit) (string, error)
	List      func() ([]RoomView, error)
	Update    func(RoomEdit) error
	Store     func(name string) WizardStore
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
		case "filters":
			if change.Filters == nil || change.ID == "" || change.Kind == "" || !change.Filters.valid() {
				mgmtError(w, 400, "invalid message filters, priority, durations or queue capacity")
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
			if change.PetPort < 1 || change.PetPort > 65535 ||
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
		if change.Action == "filters" {
			target := LivestreamTarget{Room: change.Name, Kind: change.Kind, ID: change.ID}
			if listener, ok := m.rooms.Listeners[target].(interface{ ApplyLivestreamFilters(RoomFilters) }); ok {
				listener.ApplyLivestreamFilters(*change.Filters)
			}
		}
		mgmtJSON(w, 200, map[string]bool{"restart_required": change.Action != "filters"})
	default:
		mgmtError(w, 405, "GET or POST only")
	}
}
