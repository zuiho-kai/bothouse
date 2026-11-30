package core

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"
)

const desktopChatPlatformName = "desktop-pet"
const desktopChatKey = desktopChatPlatformName + ":local"

// A local chat already has a project. The normal ingress can use that
// project's workspace without starting a channel workspace setup flow.
type projectChatPlatform interface{ projectChat() }

type desktopChatPlatform struct {
	project string
	output  *roleEventBroker
}

func (p desktopChatPlatform) Name() string             { return desktopChatPlatformName }
func (desktopChatPlatform) Start(MessageHandler) error { return nil }
func (desktopChatPlatform) Stop() error                { return nil }
func (desktopChatPlatform) projectChat()               {}

func (p desktopChatPlatform) Send(_ context.Context, _ any, text string) error {
	p.output.publish(RoleEvent{Type: "desktop-reply", RoleKey: "bridge:" + p.project, SessionKey: desktopChatKey, Text: text})
	return nil
}

func (p desktopChatPlatform) Reply(ctx context.Context, replyCtx any, text string) error {
	return p.Send(ctx, replyCtx, text)
}

func (s *APIServer) handleDesktopChat(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		e := s.inputEngine(r.URL.Query().Get("project"))
		if e == nil {
			inputHTTPError(w, http.StatusNotFound, fmt.Errorf("project not found"))
			return
		}
		session := e.sessions.FindByID(e.sessions.ActiveSessionID(desktopChatKey))
		id, history := "", []HistoryEntry{}
		if session != nil {
			id = fmt.Sprintf("%s/%s/%d", e.name, session.ID, session.CreatedAt.UnixNano())
			history = session.GetHistory(400)
		}
		apiJSON(w, http.StatusOK, map[string]any{"ok": true, "conversation_id": id, "history": history})
		return
	}
	if r.Method != http.MethodPost {
		inputHTTPError(w, http.StatusMethodNotAllowed, fmt.Errorf("GET or POST required"))
		return
	}
	var req struct {
		Project string `json:"project"`
		Text    string `json:"text"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&req); err != nil {
		inputHTTPError(w, http.StatusBadRequest, fmt.Errorf("invalid desktop chat request: %w", err))
		return
	}
	text := strings.TrimSpace(req.Text)
	if req.Project == "" || text == "" {
		inputHTTPError(w, http.StatusBadRequest, fmt.Errorf("project and nonempty text are required"))
		return
	}
	e := s.inputEngine(req.Project)
	if e == nil {
		inputHTTPError(w, http.StatusNotFound, fmt.Errorf("project %q not found", req.Project))
		return
	}
	s.desktopChatEvents.mu.Lock()
	connected := len(s.desktopChatEvents.subscribers) > 0
	s.desktopChatEvents.mu.Unlock()
	if !connected {
		inputHTTPError(w, http.StatusServiceUnavailable, fmt.Errorf("desktop reply connection is unavailable"))
		return
	}
	p := desktopChatPlatform{project: e.name, output: s.desktopChatEvents}
	var id [16]byte
	_, _ = rand.Read(id[:])
	msg := &Message{
		SessionKey: desktopChatKey, Platform: p.Name(), MessageID: hex.EncodeToString(id[:]),
		UserID: desktopChatPlatformName, UserName: "Desktop user",
		Content: text, Direct: true, Mentioned: true,
	}
	if e.IsPaused() || e.ctx.Err() != nil {
		inputHTTPError(w, http.StatusServiceUnavailable, fmt.Errorf("engine %q is paused or stopped", req.Project))
		return
	}
	e.ReceiveMessage(p, msg)
	apiJSON(w, http.StatusAccepted, map[string]bool{"ok": true})
}

func (s *APIServer) handleDesktopChatEvents(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		inputHTTPError(w, http.StatusMethodNotAllowed, fmt.Errorf("GET only"))
		return
	}
	events, cancel := s.desktopChatEvents.subscribe()
	defer cancel()
	stream := pcSSE{w: w}
	stream.event("ready", struct{}{})
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-ticker.C:
			stream.event("ping", struct{}{})
		case event, ok := <-events:
			if !ok {
				return
			}
			stream.event(event.Type, event)
		}
	}
}
