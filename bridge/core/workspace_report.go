package core

import (
	"fmt"
	"log/slog"
	"strconv"
	"strings"

	"github.com/chenhg5/cc-connect/core/team"
)

// Per-turn board snapshots distinguish a new completion from an older item
// already waiting for the user. A missing report keeps a queued reset blocked
// until the recovery turn delivers its report or question.
type workspaceReportTurn struct {
	board    map[int]string
	valid    bool
	required bool
	wakes    int
	// delivered: a handback command (WorkspaceExit) went through during the running turn; the
	// turn's end counts it as the report even though the reply carries no marker (#1500).
	delivered bool
}

// markWorkspaceReportDelivered records a handback by command for sessionKey: the report is no
// longer owed, so the turn's end neither wakes for it nor keeps a queued session reset blocked.
func (e *Engine) markWorkspaceReportDelivered(sessionKey string) {
	e.pendingResetMu.Lock()
	defer e.pendingResetMu.Unlock()
	for _, k := range []string{sessionKey, teamChatKey(sessionKey)} {
		if r := e.workspaceReports[k]; r != nil {
			r.valid, r.required, r.wakes, r.delivered = true, false, 0, true
		}
	}
}

func (e *Engine) workspaceReportBoard(key string) map[int]string {
	out := make(map[int]string)
	if e.team == nil {
		return out
	}
	targetKey := teamChatKey(key)
	parent, _ := e.workspaceParent(targetKey)
	parentKey := teamChatKey(parent)
	wsName := e.TeamWorkspaceName(key)
	placer := e.teamTaskBoardPlacer()
	scan := func(name string) {
		snap, _ := loadTeamTaskBoardSnapshot(e.team.dir, name)
		if snap == nil {
			return
		}
		for _, it := range snap.items {
			if it.notCompleted() || it.Backlog != "" {
				continue
			}
			owner := it.WS
			if owner == "" {
				owner = it.SK
			}
			legacyWS := false
			if owner == "" && it.Ch != "" {
				owner = "discord:" + it.Ch
				// Older rows identify the workspace by its name in
				// who, while ch still points to the parent chat.
				if parent != "" && teamChatKey(owner) == parentKey &&
					wsName != "" && strings.HasPrefix(it.Who, wsName) {
					owner, legacyWS = key, true
				}
			}
			if teamChatKey(owner) != targetKey {
				continue
			}
			placer.place(&it)
			if legacyWS {
				it.wsName = wsName
			}
			who := whoInWorkspace(it)
			if who != e.name && who != e.DisplayName() {
				continue
			}
			if it.DoneAt != "" || it.waitsOn(teamWaitUser) {
				out[it.ID] = it.Status + "\n" + it.DoneAt
			} else if it.PauseReq != "" && it.DoneAt == "" && it.Paused == "" {
				// stopped itself this turn (board.py self_pause): a report is owed like for a done item
				out[it.ID] = selfPauseMark + it.PauseReq
			}
		}
	}
	scan(team.TaskBoardFile)
	scan(team.TaskBoardDoneFile)
	return out
}

func (e *Engine) beginWorkspaceReportTurn(key string) {
	if _, ok := e.workspaceParent(teamChatKey(key)); !ok {
		if _, ok := e.workspaceParent(sessionChannel(key)); !ok {
			return
		}
	}
	board := e.workspaceReportBoard(key)
	e.pendingResetMu.Lock()
	defer e.pendingResetMu.Unlock()
	if e.workspaceReports == nil {
		e.workspaceReports = make(map[string]*workspaceReportTurn)
	}
	r := e.workspaceReports[key]
	if r == nil {
		r = &workspaceReportTurn{}
		e.workspaceReports[key] = r
	}
	r.board, r.valid = board, false
}

// finishWorkspaceReportTurn returns true when recovery owns this terminal
// event, so the generic idle watcher cannot queue a duplicate continuation.
// text is the turn's reply; it is only passed on as the workspace's last words (selfPauseFallback),
// never read for a marker.
func (e *Engine) finishWorkspaceReportTurn(key, text string) bool {
	board := e.workspaceReportBoard(key)
	// The handback is the command (th back → WorkspaceExit), never the reply text (#699 C,
	// #1500): a turn delivered when the task's state says handed back, or WorkspaceExit ran in it.
	valid := false
	switch e.workspaceTaskStateAt(key) {
	case TeamTaskReturned, TeamTaskFailed, TeamTaskClosed:
		valid = true
	}
	// Nothing to hand back from here: the task went on in another workspace, or this workspace
	// is back in the pool (a report would have no chat to go to).
	if !valid && e != nil && workspaceTaskMovedAway(e.dataDir, key) {
		valid = true
	}
	if !valid {
		if free, err := e.teamWorkspaceFree(key); err == nil && free {
			valid = true
		}
	}
	e.pendingResetMu.Lock()
	r := e.workspaceReports[key]
	if r == nil {
		e.pendingResetMu.Unlock()
		return false
	}
	valid = valid || r.delivered // WorkspaceExit ran during this turn (markWorkspaceReportDelivered)
	r.delivered = false
	changed := false
	for id, status := range board {
		if r.board[id] != status {
			changed = true
			break
		}
	}
	r.board, r.valid = board, valid
	if valid {
		r.required, r.wakes = false, 0
		e.pendingResetMu.Unlock()
		return false
	}
	r.required = r.required || changed || e.pendingReset[key]
	if !r.required {
		e.pendingResetMu.Unlock()
		return false
	}
	// Match the existing idle watcher: two attempts, then stop re-enqueuing.
	wake := r.wakes < 2
	r.wakes++
	e.pendingResetMu.Unlock()
	if id, why := selfPauseOf(board); id > 0 {
		if wake {
			slog.Warn("workspace stopped itself without a report: requesting delivery", "session", key, "board_item", id)
			e.wakeWatchRole(key, fmt.Sprintf("你在工作区里给 #%d 记了停手（%s），但这一轮没交 [report]。保留当前会话，现在交回：把 [report] #%d 写进草稿文件（先用大白话写结果和影响；没结论就说做到哪、卡在哪、要谁定，第二行起写已核实的产物和证据），跑 th back --id %d --file <草稿文件>。不要再跑新命令，不要重做已完成的工作。", id, why, id, id), "补交停手汇报")
			return true
		}
		e.selfPauseFallback(key, id, why, text)
		return true
	}
	if wake {
		slog.Warn("workspace report missing: preserving session and requesting delivery", "session", key)
		e.wakeWatchRole(key, fmt.Sprintf("你把活标成完成或等用户，但没交 [report]。保留当前会话，请立即补交上一轮的结果；把 [report] #任务板编号 开头给用户的一两句结果和影响写进草稿文件（没结论写做到哪、卡在哪），第二行起写交付内容和证据，跑 th back --id <任务板编号> --file <草稿文件> 交回。需要用户决定时把问题和自验证据写进文件，跑 th ask --id <任务板编号> --file <问题文件>。不要重新做已经完成的工作。原会话：%s", key), "补交工作区结果")
	} else {
		slog.Error("workspace report recovery exhausted; session reset remains blocked", "session", key)
	}
	return true
}

const selfPauseMark = "pause_req\n"

// selfPauseOf returns the board item the workspace asked to stop on (board.py self_pause) and
// why, from a workspaceReportBoard snapshot; 0 when none.
func selfPauseOf(board map[int]string) (int, string) {
	best := 0
	for id, v := range board {
		if strings.HasPrefix(v, selfPauseMark) && (best == 0 || id < best) {
			best = id
		}
	}
	if best == 0 {
		return 0, ""
	}
	return best, strings.TrimPrefix(board[best], selfPauseMark)
}

// selfPauseFallback: the workspace stopped itself (board.py self_pause) and still wrote no
// [report] after the wakes. Its last words go to the chat channel's lead as the pause note (agentm
// #26, 11-09: the result never reached the chat), and then the task is paused for real from the
// chat side, which parks the workspace and resets its session.
func (e *Engine) selfPauseFallback(key string, id int, why, text string) {
	parent, ok := e.workspaceParent(teamChatKey(key))
	if !ok {
		parent, ok = e.workspaceParent(sessionChannel(key))
	}
	if !ok {
		slog.Error("workspace self-pause: no chat channel; nothing posted", "session", key, "board_item", id)
		return
	}
	plat, _, _ := strings.Cut(teamChatKey(key), ":")
	p := e.platformForName(plat)
	note := strings.TrimSpace(team.StripFillerLines(text))
	if note == "" {
		note = "（这一轮最后没说话）"
	}
	body := fmt.Sprintf("工作区自己停手（#%d）：%s\n最后一段话：\n%s", id, why, note)
	chatID := parent
	if _, cid, full := strings.Cut(parent, ":"); full {
		chatID = cid
	}
	posted := false
	if p != nil {
		posted = e.wakeChatLeadContext(e.ctx, p, chatID, sessionChannel(key), e.exitBotName(), team.ExitKindReport, body, key, e.boardItemByID(id), false, "")
	}
	slog.Warn("workspace self-pause: no report after the wakes; last words handed to the chat lead", "session", key, "board_item", id, "handed", posted)
	chat := parent
	if !strings.Contains(chat, ":") {
		chat = plat + ":" + chat
	}
	if out, err := e.runLeadScript(chat, "board", "pause", strconv.Itoa(id), "工作区自己停手："+pauseConclusionLine(why, "派活方")); err != nil {
		slog.Warn("workspace self-pause: board pause failed", "board_item", id, "error", err, "output", strings.TrimSpace(string(out)))
	}
}
