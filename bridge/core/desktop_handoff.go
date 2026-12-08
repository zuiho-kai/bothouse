package core

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"slices"
	"sort"
	"strings"
	"time"
)

const desktopHandoffMarker = "DESKTOP_HANDOFF"

type desktopHandoffRequest struct {
	ID      string `json:"id"`
	Text    string `json:"text"`
	Chinese bool   `json:"chinese,omitempty"`
}

type desktopHandoffOrigin struct {
	Project   string `json:"project"`
	Session   string `json:"session"`
	CreatedAt int64  `json:"created_at"`
	RequestID string `json:"request_id"`
	Chinese   bool   `json:"chinese,omitempty"`
}

func desktopHandoffText(chinese bool, english, translated string) string {
	if chinese {
		return translated
	}
	return english
}

func (p desktopChatPlatform) formatFinalReply(ctx context.Context, session *Session, reply string) string {
	if p.handoff == nil {
		return reply
	}
	return p.handoff(ctx, session, reply)
}

func (s *APIServer) desktopHandoffReply(ctx context.Context, actor *Engine, session *Session, request desktopHandoffRequest, reply string) string {
	session.mu.Lock()
	pending := session.DesktopHandoff
	session.mu.Unlock()
	choice := ""
	channelKey := false
	if _, id, ok := strings.Cut(request.Text, ":"); ok && id != "" &&
		len(strings.Fields(request.Text)) == 1 && !strings.Contains(id, "/") {
		if lead := s.teamWorkspaceEngine(); lead != nil {
			_, channelKey = lead.teamWorkspacePlatform(request.Text)
		}
	}
	if channelKey {
		if pending == nil {
			return desktopHandoffText(request.Chinese, "No desktop task is waiting for a team channel.", "没有等待选择团队频道的桌宠任务。")
		}
		choice = request.Text
		request = *pending
	} else if strings.TrimSpace(reply) != desktopHandoffMarker {
		return reply
	}
	return s.dispatchDesktopHandoff(ctx, actor, session, request, choice)
}

func (s *APIServer) dispatchDesktopHandoff(ctx context.Context, actor *Engine, session *Session, request desktopHandoffRequest, selected string) string {
	text := func(english, translated string) string {
		return desktopHandoffText(request.Chinese, english, translated)
	}
	lead := s.teamWorkspaceEngine()
	if lead == nil || lead.IsPaused() || lead.ctx.Err() != nil {
		return text("I couldn't start the task because the team workspace service is unavailable.", "团队工作区服务当前不可用，任务未启动。")
	}
	teamWorkspaceStore.mu.Lock()
	state, err := readTeamWorkspacesLocked(teamWorkspacePath(lead.dataDir), false)
	var workspaces map[string]bool
	if err == nil {
		workspaces = workspaceChannelKeysLocked(state)
	}
	teamWorkspaceStore.mu.Unlock()
	if err != nil {
		slog.Warn("desktop handoff: workspace state unavailable", "error", err)
		return text("I couldn't check the current team workspace state.", "暂时无法查询团队工作区状态。")
	}
	isolation := LoadChannelIsolator(lead.dataDir)
	var channels []string
	for _, channel := range lead.teamLeadChats() {
		if !workspaces[channel] && !isolation.IsDenied(lead.name, channel, nil) && !isolation.IsDenied(actor.name, channel, nil) {
			channels = append(channels, channel)
		}
	}
	if len(channels) == 0 {
		return text("I couldn't find an accessible team channel for this task.", "没有找到可接收此任务的团队频道。")
	}
	if selected == "" {
		var choices []string
		for _, word := range strings.Fields(request.Text) {
			if slices.Contains(channels, word) && !slices.Contains(choices, word) {
				choices = append(choices, word)
			}
		}
		if len(choices) == 1 {
			selected = choices[0]
		} else if len(channels) == 1 {
			selected = channels[0]
		}
	}
	if !slices.Contains(channels, selected) {
		session.mu.Lock()
		session.DesktopHandoff = &request
		session.mu.Unlock()
		sort.Strings(channels)
		return fmt.Sprintf(text("Which team channel should run this task? Reply with a channel key. %s", "要在哪个团队频道执行？请回复频道键。%s"), strings.Join(channels, ", "))
	}

	lookupCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	pool, err := lead.teamWorkspacePool(lookupCtx, selected, false)
	if err != nil {
		slog.Warn("desktop handoff: workspace lookup failed", "channel", selected, "error", err)
		return text("I couldn't check workspace availability for that team channel.", "暂时无法查询该团队频道的工作区。")
	}
	platform, _, _ := strings.Cut(selected, ":")
	var eligible []string
	for _, workspace := range pool {
		if workspace.Open >= teamWorkspaceBusy || (workspace.Owner != "" && workspace.Owner != selected) ||
			(workspace.Home != "" && workspace.Home != selected) {
			continue
		}
		key := platform + ":" + workspace.ID
		if isolation.IsDenied(lead.name, key, nil) || isolation.IsDenied(actor.name, key, nil) ||
			lead.capacityWait(lead.admissionQuotaScope(lead.agent, selected, key)) > 0 {
			continue
		}
		eligible = append(eligible, workspace.ID)
	}
	if len(eligible) == 0 {
		return text("No workspace in that team channel can take a new task right now.", "该团队频道暂时没有可接新任务的工作区。")
	}

	// Consume the choice before dispatch. The team workflow persists the originating
	// request with the task, so a second choice cannot start it again.
	session.mu.Lock()
	session.DesktopHandoff = nil
	session.mu.Unlock()
	actor.sessions.Save()
	input, err := json.Marshal(struct {
		Origin   desktopHandoffOrigin `json:"origin"`
		Text     string               `json:"text"`
		Eligible []string             `json:"eligible"`
	}{
		Origin: desktopHandoffOrigin{Project: actor.name, Session: session.ID, CreatedAt: session.CreatedAt.UnixNano(), RequestID: request.ID, Chinese: request.Chinese},
		Text:   request.Text, Eligible: eligible,
	})
	if err != nil {
		slog.Error("desktop handoff: encode request", "error", err)
		return text("I couldn't start the workspace task.", "无法启动工作区任务。")
	}
	output, err := lead.runLeadScriptWithInput(selected, bytes.NewReader(input), "ws-handoff", "--desktop")
	if err != nil {
		slog.Warn("desktop handoff: dispatch failed", "channel", selected, "error", err)
		return text("I couldn't confirm the workspace handoff. Check the task board before retrying.", "无法确认工作区交接，请查看任务板后再试。")
	}
	for _, line := range strings.Split(string(output), "\n") {
		if raw, ok := strings.CutPrefix(line, "DESKTOP_HANDOFF_RECEIPT "); ok {
			var receipt struct {
				Board     int    `json:"board"`
				Workspace string `json:"workspace"`
			}
			if json.Unmarshal([]byte(raw), &receipt) == nil && receipt.Board > 0 && receipt.Workspace != "" {
				return fmt.Sprintf(text("Task #%d is queued in %s. I'll post its workspace report here.", "任务 #%d 已交给 %s，我会在这里带回工作区汇报。"), receipt.Board, receipt.Workspace)
			}
		}
	}
	slog.Warn("desktop handoff: dispatch returned no receipt", "channel", selected)
	return text("I couldn't confirm the workspace handoff. Check the task board before retrying.", "无法确认工作区交接，请查看任务板后再试。")
}

func (s *APIServer) returnDesktopWorkspaceReport(worker *Engine, board int, kind, report string) {
	item := worker.boardItemByID(board)
	if item == nil || item.Desktop == nil {
		return
	}
	origin := item.Desktop
	actor := s.inputEngine(origin.Project)
	if actor == nil {
		return
	}
	session := actor.sessions.FindByID(origin.Session)
	if session == nil || session.CreatedAt.UnixNano() != origin.CreatedAt {
		return
	}
	workspaceReport := &desktopWorkspaceReport{Task: board, Kind: kind, Body: report}
	reply := workspaceReport.summary(origin.Chinese)
	legacy := workspaceReport.legacyTitle(origin.Chinese) + "\n\n" + strings.TrimSpace(report)
	session.mu.Lock()
	duplicate := slices.ContainsFunc(session.History, func(entry HistoryEntry) bool {
		if entry.WorkspaceReport != nil {
			previous := entry.WorkspaceReport
			return previous.Task == board && previous.Kind == kind && strings.TrimSpace(previous.Body) == strings.TrimSpace(report)
		}
		return entry.Role == "assistant" && entry.Content == legacy
	})
	if !duplicate {
		session.History = append(session.History, HistoryEntry{
			Role: "assistant", Content: reply, Timestamp: time.Now(), WorkspaceReport: workspaceReport,
		})
	}
	session.mu.Unlock()
	if duplicate {
		return
	}
	actor.sessions.Save()
	if actor.sessions.ActiveSessionID(desktopChatKey) == origin.Session && s.desktopChatEvents != nil {
		s.desktopChatEvents.publish(RoleEvent{
			Type: "desktop-reply", RoleKey: "bridge:" + actor.name, SessionKey: desktopChatKey,
			Text: reply, WorkspaceReport: true,
		})
	}
}
