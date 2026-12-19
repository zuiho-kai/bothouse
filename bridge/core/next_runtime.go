package core

import "encoding/json"

// NextRuntime is the private request channel to the bundled Next scheduler.
// The bridge alone owns platform credentials, native sessions and delivery.
type NextRuntime interface {
	Call(NextRequest) (NextReply, error)
}

type NextRequest struct {
	Op       string         `json:"op"`
	Project  string         `json:"project,omitempty"`
	Platform string         `json:"platform,omitempty"`
	Session  string         `json:"session,omitempty"`
	User     string         `json:"user,omitempty"`
	Event    string         `json:"event,omitempty"`
	Kind     string         `json:"kind,omitempty"`
	Agent    string         `json:"agent,omitempty"`
	Text     string         `json:"text,omitempty"`
	ID       string         `json:"id,omitempty"`
	Status   string         `json:"status,omitempty"`
	Result   string         `json:"result,omitempty"`
	Reason   string         `json:"reason,omitempty"`
	Revision int            `json:"revision,omitempty"`
	Usage    map[string]int `json:"usage,omitempty"`
	Limit    int            `json:"limit,omitempty"`
}

type NextReply struct {
	OK       bool            `json:"ok"`
	ID       string          `json:"id,omitempty"`
	Revision int             `json:"revision,omitempty"`
	Reply    string          `json:"reply,omitempty"`
	Run      bool            `json:"run,omitempty"`
	Text     string          `json:"text,omitempty"`
	Rows     json.RawMessage `json:"rows,omitempty"`
	Stats    json.RawMessage `json:"stats,omitempty"`
}

// NextReplySource rechecks the adapter's current policy and the exact address
// carried by its incoming event. A session key alone is not sender identity.
type NextReplySource interface {
	NextReplyAllowed(msg *Message) bool
}

// BindNextRuntime is called before the engine begins receiving messages.
func BindNextRuntime(e *Engine, next NextRuntime) { e.next = next }
