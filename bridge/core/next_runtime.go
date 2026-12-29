package core

import (
	"context"
	"encoding/json"
)

// NextRuntime is the private interface to the bundled Next scheduler.
// The bridge alone owns platform credentials, native sessions and delivery.
type NextRuntime interface {
	Call(NextRequest) (NextReply, error)
}

type nextTarget struct {
	ID       string `json:"id"`
	Revision int    `json:"revision"`
	Status   string `json:"status"`
	Title    string `json:"title"`
}

type NextRequest struct {
	Action     string         `json:"action,omitempty"`
	CanDevelop bool           `json:"canDevelop,omitempty"`
	Plan       *nextPlan      `json:"plan,omitempty"`
	Metrics    *nextMetrics   `json:"metrics,omitempty"`
	Op         string         `json:"op"`
	Project    string         `json:"project,omitempty"`
	Platform   string         `json:"platform,omitempty"`
	Session    string         `json:"session,omitempty"`
	User       string         `json:"user,omitempty"`
	Event      string         `json:"event,omitempty"`
	Events     []string       `json:"events,omitempty"`
	Kind       string         `json:"kind,omitempty"`
	Agent      string         `json:"agent,omitempty"`
	Text       string         `json:"text,omitempty"`
	ID         string         `json:"id,omitempty"`
	Status     string         `json:"status,omitempty"`
	Result     string         `json:"result,omitempty"`
	Reason     string         `json:"reason,omitempty"`
	Revision   int            `json:"revision,omitempty"`
	Usage      map[string]int `json:"usage,omitempty"`
	Limit      int            `json:"limit,omitempty"`
	Offset     int            `json:"offset,omitempty"`
}

type NextReply struct {
	Targets   []nextTarget    `json:"targets,omitempty"`
	Plan      *nextPlan       `json:"plan,omitempty"`
	replayed  bool            // local only: the first dispatch returned no usable reply
	OK        bool            `json:"ok"`
	ID        string          `json:"id,omitempty"`
	Revision  int             `json:"revision,omitempty"`
	Reply     string          `json:"reply,omitempty"`
	Run       bool            `json:"run,omitempty"`
	Completed bool            `json:"completed,omitempty"`
	Events    []string        `json:"events,omitempty"`
	Text      string          `json:"text,omitempty"`
	Rows      json.RawMessage `json:"rows,omitempty"`
	Stats     json.RawMessage `json:"stats,omitempty"`
}

// NextReplySource rechecks the adapter's current policy and the exact address
// carried by its incoming event. A session key alone is not sender identity.
type NextReplySource interface {
	NextReplyAllowed(msg *Message) bool
}

// BindNextRuntime is called before the engine begins receiving messages.
func BindNextRuntime(e *Engine, next NextRuntime) { e.next = next }

type nextDeliveryKey struct{}

// WithNextDelivery identifies a task message without changing ordinary chat.
func WithNextDelivery(ctx context.Context, eventID, stage string) context.Context {
	return context.WithValue(ctx, nextDeliveryKey{}, [2]string{eventID, stage})
}

// NextDelivery identifies the native request and its acknowledgement or result.
func NextDelivery(ctx context.Context) (eventID, stage string) {
	v, _ := ctx.Value(nextDeliveryKey{}).([2]string)
	return v[0], v[1]
}

type nextAttachmentKey struct{}

// NextAttachment contains only the bytes captured for this final receipt.
func NextAttachment(ctx context.Context) *FileAttachment {
	file, _ := ctx.Value(nextAttachmentKey{}).(*FileAttachment)
	return file
}

// NextReceipt binds a Discord reply to the actual queue object. Content, titles
// and display identifiers are never parsed to decide which work may be changed.
type nextReceiptKey struct{}

func NextReceipt(ctx context.Context) (string, int) {
	t, _ := ctx.Value(nextReceiptKey{}).(nextTarget)
	return t.ID, t.Revision
}
