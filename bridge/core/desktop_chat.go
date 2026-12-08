package core

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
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
	handoff func(context.Context, *Session, string) string
}

func (p desktopChatPlatform) Name() string             { return desktopChatPlatformName }
func (desktopChatPlatform) Start(MessageHandler) error { return nil }
func (desktopChatPlatform) Stop() error                { return nil }
func (desktopChatPlatform) projectChat()               {}

func (desktopChatPlatform) quietChat() {}

func (desktopChatPlatform) ChannelReplyGuidance() string {
	return "This request came from the desktop pet. " +
		"Answer simple questions in one to three sentences, using existing context or a read-only wiki or status lookup. " +
		"When the user explicitly asks you to do work that requires commands, edits, outside research, or several steps, reply with only " + desktopHandoffMarker + ". " +
		"This starts a workspace task. For advice, hypothetical questions, or a request to check availability, answer without this marker. " +
		"Leave reasoning and raw tool output out of the reply."
}

func (p desktopChatPlatform) Send(_ context.Context, _ any, text string) error {
	p.output.publish(RoleEvent{Type: "desktop-reply", RoleKey: "bridge:" + p.project, SessionKey: desktopChatKey, Text: text})
	return nil
}

func (p desktopChatPlatform) Reply(ctx context.Context, replyCtx any, text string) error {
	return p.Send(ctx, replyCtx, text)
}

func (s *APIServer) handleDesktopChat(w http.ResponseWriter, r *http.Request) {
	chinese := r.Header.Get("Accept-Language") == "zh"
	reject := func(status int, english, translated string) {
		if chinese {
			english = translated
		}
		inputHTTPError(w, status, errors.New(english))
	}
	if r.Method == http.MethodGet {
		e := s.inputEngine(r.URL.Query().Get("project"))
		if e == nil {
			reject(http.StatusNotFound, "project not found", "找不到这个项目")
			return
		}
		session := e.sessions.FindByID(e.sessions.ActiveSessionID(desktopChatKey))
		id, history := "", []HistoryEntry{}
		if session != nil {
			id = fmt.Sprintf("%s/%s/%d", e.name, session.ID, session.CreatedAt.UnixNano())
			history = session.GetHistory(400)
			for i, entry := range history {
				if report, chinese := legacyDesktopWorkspaceReport(entry); report != nil {
					history[i].Content = report.summary(chinese)
					history[i].WorkspaceReport = report
				}
			}
		}
		apiJSON(w, http.StatusOK, map[string]any{"ok": true, "conversation_id": id, "history": history})
		return
	}
	if r.Method != http.MethodPost {
		reject(http.StatusMethodNotAllowed, "GET or POST required", "请使用 GET 或 POST 请求")
		return
	}
	var req struct {
		Project string `json:"project"`
		Text    string `json:"text"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 16<<10)).Decode(&req); err != nil {
		reject(http.StatusBadRequest, "invalid desktop chat request: "+err.Error(), "桌宠对话请求格式无效")
		return
	}
	text := strings.TrimSpace(req.Text)
	if req.Project == "" || text == "" {
		reject(http.StatusBadRequest, "project and nonempty text are required", "必须填写项目和消息内容")
		return
	}
	e := s.inputEngine(req.Project)
	if e == nil {
		reject(http.StatusNotFound, fmt.Sprintf("project %q not found", req.Project), fmt.Sprintf("找不到项目 %q", req.Project))
		return
	}
	s.desktopChatEvents.mu.Lock()
	connected := len(s.desktopChatEvents.subscribers) > 0
	s.desktopChatEvents.mu.Unlock()
	if !connected {
		reject(http.StatusServiceUnavailable, "desktop reply connection is unavailable", "桌宠回复连接不可用")
		return
	}
	var id [16]byte
	_, _ = rand.Read(id[:])
	request := desktopHandoffRequest{ID: hex.EncodeToString(id[:]), Text: text, Chinese: chinese}
	p := desktopChatPlatform{
		project: e.name,
		output:  s.desktopChatEvents,
		handoff: func(ctx context.Context, session *Session, reply string) string {
			return s.desktopHandoffReply(ctx, e, session, request, reply)
		},
	}
	parts := strings.Fields(text)
	if parts[0] == "/wiki" {
		query := strings.TrimSpace(strings.TrimPrefix(text, "/wiki"))
		_ = p.Send(r.Context(), nil, desktopWikiReply(r.Context(), e.dataDir, query, chinese))
		apiJSON(w, http.StatusAccepted, map[string]bool{"ok": true})
		return
	}
	msg := &Message{
		SessionKey: desktopChatKey, Platform: p.Name(), MessageID: request.ID,
		UserID: desktopChatPlatformName, UserName: "Desktop user",
		Content: text, Direct: true, Mentioned: true,
	}
	if e.IsPaused() || e.ctx.Err() != nil {
		reject(http.StatusServiceUnavailable, fmt.Sprintf("engine %q is paused or stopped", req.Project),
			fmt.Sprintf("项目 %q 已暂停或停止", req.Project))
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
