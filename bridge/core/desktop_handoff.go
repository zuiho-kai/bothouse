package core

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"sort"
	"strings"
	"time"
)

const desktopHandoffMarker = "DESKTOP_HANDOFF"

func (p desktopChatPlatform) formatFinalReply(ctx context.Context, reply string) string {
	fields := strings.Fields(reply)
	if p.offer == nil || len(fields) == 0 || fields[0] != desktopHandoffMarker || len(fields) > 2 {
		return reply
	}
	selected := ""
	if len(fields) == 2 {
		selected = fields[1]
	}
	return p.offer(ctx, selected)
}

func (s *APIServer) desktopHandoffOffer(ctx context.Context, actor *Engine, selected string, chinese bool) string {
	text := func(english, translated string) string {
		if chinese {
			return translated
		}
		return english
	}
	lead := s.teamWorkspaceEngine()
	if lead == nil || lead.IsPaused() || lead.ctx.Err() != nil {
		return text("A workspace handoff would suit this request, but the team workspace service is unavailable.", "这项请求适合交给工作区，但团队工作区服务当前不可用。")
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
	if selected != "" && !slices.Contains(channels, selected) {
		return text("I can only suggest a workspace from an accessible team channel. Which team channel should I use?", "只能从有权访问的团队频道中推荐工作区。要用哪个团队频道？")
	}

	if selected == "" {
		switch len(channels) {
		case 0:
			return text("I couldn't find an accessible team channel for this task.", "没有找到可接收此任务的团队频道。")
		case 1:
			selected = channels[0]
		default:
			sort.Strings(channels)
			channels = channels[:min(len(channels), 5)]
			return fmt.Sprintf(text("Which team channel should I check? %s", "要查询哪个团队频道？%s"), strings.Join(channels, ", "))
		}
	}

	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	pool, err := lead.teamWorkspacePool(ctx, selected, false)
	if err != nil {
		slog.Warn("desktop handoff: workspace lookup failed", "channel", selected, "error", err)
		return text("I couldn't check workspace availability for that team channel.", "暂时无法查询该团队频道的工作区。")
	}
	platform, _, _ := strings.Cut(selected, ":")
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
		return fmt.Sprintf(text("Suggested workspace for this task: %s (%s).", "此任务推荐工作区：%s（%s）。"), workspace.Name, selected)
	}
	return text("No workspace in that team channel can take a new task right now.", "该团队频道暂时没有可接新任务的工作区。")
}
