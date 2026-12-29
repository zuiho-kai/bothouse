package core

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"time"
)

// #699 batch D: the task board (board.py) is a client of the task state. Its done / reject /
// wait / pause-without-workspace call this; a pause of a task in a workspace still goes through
// the park (POST /team/workspace/park), which stops the turn and frees the workspace in the same
// commit. The board's own status column is display only.

// TeamTaskTransitionResult is the reply of POST /team/task/transition.
type TeamTaskTransitionResult struct {
	ID    int    `json:"id"`
	Known bool   `json:"known"`           // the bridge has a state record for it
	State string `json:"state,omitempty"` // after the transition (or the current one when unknown/unchanged)
}

// handleTeamTaskTransition: POST /team/task/transition {id, to, by, why}. A task the bridge has no
// record of (never claimed into a workspace) is not an error: 200 with known=false, nothing written.
// 409: the transition does not apply (e.g. paused while it is in a workspace: use the park).
func (s *APIServer) handleTeamTaskTransition(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		ID         int    `json:"id"`
		To         string `json:"to"`
		By         string `json:"by"`
		Why        string `json:"why"`
		Project    string `json:"project"`
		SessionKey string `json:"session_key"`
		Handoff    string `json:"handoff"`
		// Reopen: rework of a completed task (board resume of a done row), closed → paused.
		Reopen bool `json:"reopen"`
		// Archive: audited retirement of an obsolete or superseded task (board archive), closed only.
		Archive         bool   `json:"archive"`
		CrossChannelWhy string `json:"cross_channel_why"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid JSON: "+err.Error(), http.StatusBadRequest)
		return
	}
	to := TeamTaskState(req.To)
	switch to {
	case TeamTaskClosed, TeamTaskPaused, TeamTaskReturned, TeamTaskFailed:
	default:
		http.Error(w, "to must be closed, paused, returned or failed (dispatched is a workspace claim)", http.StatusBadRequest)
		return
	}
	if req.Archive {
		if to != TeamTaskClosed || req.Reopen {
			http.Error(w, "archive only applies to closed", http.StatusBadRequest)
			return
		}
		if strings.TrimSpace(req.Why) == "" {
			http.Error(w, "archive requires a non-empty reason", http.StatusBadRequest)
			return
		}
	}
	e := s.teamWorkspaceEngine()
	if e == nil || e.dataDir == "" {
		http.Error(w, "team workspaces are off", http.StatusServiceUnavailable)
		return
	}
	res := TeamTaskTransitionResult{ID: req.ID}
	s.mu.RLock()
	caller := s.engines[req.Project]
	s.mu.RUnlock()
	guarded := req.Reopen || to == TeamTaskReturned || to == TeamTaskFailed
	if (guarded || req.Archive) && caller == nil {
		http.Error(w, "current project is required", http.StatusForbidden)
		return
	}
	request := TeamWorkspaceCheckRequest{Board: req.ID, Action: "resume", Project: req.Project, SessionKey: req.SessionKey, Handoff: req.Handoff}
	if to == TeamTaskReturned || to == TeamTaskFailed {
		request.Action = "return"
	}
	if guarded {
		check := (workspaceStateChecker{caller}).CheckTeamWorkspace(request)
		if !check.Allowed {
			apiJSON(w, http.StatusConflict, check)
			return
		}
	}
	var item *teamTaskBoardItem
	var iso *ChannelIsolator
	var archiveKey string
	if to == TeamTaskClosed {
		item = e.boardItemByID(req.ID)
	}
	if req.Archive {
		rawSession := strings.TrimSpace(req.SessionKey)
		if rawSession != "" {
			archiveKey = teamChatKey(rawSession)
		}
		if rawSession == "" || strings.TrimSpace(teamChannelID(archiveKey)) == "" {
			http.Error(w, "session_key is required for archive", http.StatusConflict)
			return
		}
		iso = caller.loadChannelIsolator()
	} else if to == TeamTaskClosed {
		if protectedGoal(item) && item.DoneAt == "" && (!finalGoalReady(taskBoardDir(e), item) || !boardDepsClosed(item.DependsOn, closedBoardIDs(taskBoardDir(e)), 0)) {
			http.Error(w, "目标尚未通过独立终验", http.StatusConflict)
			return
		}
	}
	teamWorkspaceStore.mu.Lock()
	defer teamWorkspaceStore.mu.Unlock()
	st, err := loadTeamWorkspacesLocked(teamWorkspacePath(e.dataDir))
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	if guarded {
		check := (workspaceStateChecker{caller}).checkTeamWorkspaceClaimLocked(request, st)
		if !check.Allowed {
			apiJSON(w, http.StatusConflict, check)
			return
		}
	}
	cur, ok := st.Tasks[req.ID]
	if req.Archive {
		if code, msg := checkArchiveTransitionLocked(caller.name, iso, st, item, cur, ok, archiveKey, req.Handoff, req.CrossChannelWhy); code != 0 {
			http.Error(w, msg, code)
			return
		}
	}
	by := req.By
	if by == "" {
		by = "board"
	}
	if !ok {
		if !req.Archive || item == nil {
			apiJSON(w, http.StatusOK, res)
			return
		}
		ownerChat := boardItemOwnerChat(item)
		if ownerChat == "" {
			http.Error(w, "task owner chat is required for archive", http.StatusConflict)
			return
		}
		t, err := transitionTeamTaskLocked(e.dataDir, teamTaskEvent{
			ID:      req.ID,
			To:      to,
			Chat:    ownerChat,
			By:      by,
			Why:     req.Why,
			Archive: true,
		}, time.Now())
		if errors.Is(err, ErrTeamTaskTransition) {
			http.Error(w, err.Error(), http.StatusConflict)
			return
		}
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		res.Known, res.State = true, string(t.State)
		apiJSON(w, http.StatusOK, res)
		return
	}
	res.Known, res.State = true, string(cur.State)
	if cur.State == to {
		apiJSON(w, http.StatusOK, res) // already there (a repeated done)
		return
	}
	if to == TeamTaskPaused && teamTaskInWork(cur.State) {
		http.Error(w, "task is in a workspace: pause it with the workspace park", http.StatusConflict)
		return
	}
	t, err := transitionTeamTaskLocked(e.dataDir, teamTaskEvent{ID: req.ID, To: to, By: by, Why: req.Why, Reopen: req.Reopen}, time.Now())
	if errors.Is(err, ErrTeamTaskTransition) {
		http.Error(w, err.Error(), http.StatusConflict)
		return
	}
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	res.State = string(t.State)
	apiJSON(w, http.StatusOK, res)
}

func boardItemOwnerChat(item *teamTaskBoardItem) string {
	if item == nil || strings.TrimSpace(item.Chat) == "" {
		return ""
	}
	if key := teamChatKey(item.Chat); strings.TrimSpace(teamChannelID(key)) != "" {
		return key
	}
	return ""
}

func checkArchiveTransitionLocked(bot string, iso *ChannelIsolator, st *teamWorkspaceState, item *teamTaskBoardItem, cur TeamTask, known bool, key, handoff, crossChannelWhy string) (int, string) {
	var taskChat, taskWS string
	if item != nil {
		taskChat = boardItemOwnerChat(item)
		taskWS = item.WS
	}
	if known {
		taskChat = firstNonEmpty(cur.Chat, taskChat)
		taskWS = firstNonEmpty(cur.WS, taskWS)
	}
	if (taskChat != "" && iso.IsDenied(bot, taskChat, nil)) || (taskWS != "" && iso.IsDenied(bot, taskWS, nil)) || (item != nil && item.SK != "" && iso.IsDenied(bot, item.SK, nil)) {
		return http.StatusForbidden, "channel isolation denies archive"
	}
	if known && teamTaskInWork(cur.State) && cur.WS != "" && teamChatKey(cur.WS) == key {
		return http.StatusConflict, "task cannot be archived from its active workspace"
	}
	if handoff != "" || isTeamWorkspaceChannelLocked(st, key, "") {
		return http.StatusConflict, "task cannot be archived from a workspace"
	}
	if item != nil && item.ReturnedAt.IsZero() && key != teamChatKey(taskChat) {
		for _, ws := range []string{item.WS, item.WSWas} {
			if ws != "" && teamChatKey(ws) == key {
				return http.StatusConflict, "task cannot be archived from an unreturned workspace"
			}
		}
	}
	if taskChat != "" && key != teamChatKey(taskChat) && strings.TrimSpace(crossChannelWhy) == "" {
		return http.StatusConflict, "cross-channel archive requires cross_channel_why"
	}
	return 0, ""
}
