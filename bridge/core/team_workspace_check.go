package core

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"regexp"
	"sort"
	"strings"
)

type TeamWorkspaceCheckRequest struct {
	Board      int    `json:"board"`
	Action     string `json:"action"`
	Project    string `json:"project"`
	SessionKey string `json:"session_key"`
	Handoff    string `json:"handoff"`
}

type TeamWorkspaceCheckResult struct {
	Allowed   bool           `json:"allowed"`
	Message   string         `json:"message"`
	State     string         `json:"state"`
	Board     map[string]any `json:"board"`
	Verdict   map[string]any `json:"verdict"`
	Remaining any            `json:"remaining"`
	Task      *TeamTask      `json:"task"`
	Handoff   *TeamHandoff   `json:"handoff"`
}

type workspaceStateChecker struct {
	*Engine
}

func (e workspaceStateChecker) taskBoardSnapshot(id int) (map[string]any, error) {
	dir := taskBoardDir(e.Engine)
	if dir == "" {
		return nil, fmt.Errorf("任务板来源未知")
	}
	found, source, active, err := readRawBoardRowByID(dir, id)
	if err != nil || found == nil {
		return nil, err
	}
	delete(found, "closure_original")
	delete(found, "closure_original_file")
	delete(found, "closure_changes")
	found["source"] = source
	found["active"] = active
	return found, nil
}

func (e workspaceStateChecker) CheckTeamWorkspace(req TeamWorkspaceCheckRequest) TeamWorkspaceCheckResult {
	res := TeamWorkspaceCheckResult{State: "unknown", Verdict: map[string]any{"recorded": false}, Remaining: map[string]any{"recorded": false, "message": "未记录"}}
	if e.Engine == nil || e.dataDir == "" {
		res.Message = "任务状态来源不可用"
		return res
	}
	board, err := e.taskBoardSnapshot(req.Board)
	res.Board = board
	if err != nil {
		res.Message = "任务板读取失败 " + err.Error()
		return res
	}
	teamWorkspaceStore.mu.Lock()
	defer teamWorkspaceStore.mu.Unlock()
	st, err := readTeamWorkspaceCheckState(teamWorkspacePath(e.dataDir))
	if err != nil {
		res.Message = "任务状态读取失败 " + err.Error()
		return res
	}
	return e.checkTeamWorkspaceLocked(req, res, st)
}

func (e workspaceStateChecker) checkTeamWorkspaceClaimLocked(request TeamWorkspaceCheckRequest, st *teamWorkspaceState) TeamWorkspaceCheckResult {
	row, err := e.taskBoardSnapshot(request.Board)
	res := TeamWorkspaceCheckResult{State: "unknown", Board: row, Verdict: map[string]any{"recorded": false}, Remaining: map[string]any{"recorded": false, "message": "未记录"}}
	if err != nil {
		res.Message = "任务板读取失败 " + err.Error()
		return res
	}
	return e.checkTeamWorkspaceLocked(request, res, st)
}

func readTeamWorkspaceCheckState(path string) (*teamWorkspaceState, error) {
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return &teamWorkspaceState{}, nil
	}
	if err != nil {
		return nil, err
	}
	var state teamWorkspaceState
	if err := json.Unmarshal(data, &state); err != nil {
		return nil, err
	}
	return &state, nil
}

func (e workspaceStateChecker) checkTeamWorkspaceLocked(req TeamWorkspaceCheckRequest, res TeamWorkspaceCheckResult, st *teamWorkspaceState) (result TeamWorkspaceCheckResult) {
	defer func() {
		verdict := "未记录"
		if recorded, _ := result.Verdict["recorded"].(bool); recorded {
			data, _ := json.Marshal(result.Verdict)
			verdict = string(data)
		}
		if failure, exists := result.Verdict["read_error"]; exists {
			verdict += fmt.Sprintf("（验收记录读取失败 %v）", failure)
		}
		remaining := "未记录"
		if value, ok := result.Remaining.(map[string]any); ok {
			if recorded, _ := value["recorded"].(bool); recorded {
				data, _ := json.Marshal(value)
				remaining = string(data)
			}
		}
		result.Message += "\n最近验收 " + verdict + "\n未完成项 " + remaining
	}()
	current, known := st.Tasks[req.Board]
	if known {
		res.State, res.Task = string(current.State), &current
	}
	for _, rows := range st.Handoffs {
		for _, handoff := range rows {
			if handoff.Board == req.Board && (res.Handoff == nil || handoff.At.After(res.Handoff.At)) {
				copy := handoff
				res.Handoff = &copy
			}
		}
	}
	for key, value := range res.Board {
		if strings.HasPrefix(key, "review_") || key == "reject_reasons" {
			res.Verdict[key] = value
			res.Verdict["recorded"] = true
		}
	}
	verdictPath := taskVerdictPath(e.dataDir)
	if data, err := os.ReadFile(verdictPath); err == nil {
		var verdicts map[int]taskVerdict
		if err := json.Unmarshal(data, &verdicts); err != nil {
			res.Verdict["read_error"] = err.Error()
		} else if verdict, exists := verdicts[req.Board]; exists {
			res.Verdict["recorded"] = true
			res.Verdict["action"] = verdict.Action
			res.Verdict["verdict"] = verdict.Verdict
			res.Verdict["at"] = verdict.At
			res.Verdict["source"] = verdictPath
		}
	} else if !os.IsNotExist(err) {
		res.Verdict["read_error"] = err.Error()
	}
	for _, key := range []string{"remaining", "remaining_items", "unfinished", "unfinished_items"} {
		if value, exists := res.Board[key]; exists {
			res.Remaining = map[string]any{"recorded": true, "field": key, "items": value}
			break
		}
	}
	deny := func(message string) TeamWorkspaceCheckResult {
		res.Message = fmt.Sprintf("#%d %s（当前状态 %s）", req.Board, message, res.State)
		return res
	}
	if req.Board <= 0 || req.Project == "" || req.Project != e.name || req.SessionKey == "" {
		return deny("缺少有效任务号或当前 project/session_key 身份")
	}
	if res.Board == nil {
		return deny("任务板记录未知，无法确认归属")
	}
	key := teamChatKey(req.SessionKey)
	workspace := isTeamWorkspaceChannelLocked(st, key, "") || req.Handoff != ""
	boardChat, _ := res.Board["chat"].(string)
	chat := taskOwnerOf(teamTaskBoardItem{Chat: boardChat})
	if known {
		if current.Chat == "" {
			return deny("任务归属未记录")
		}
		// A board move changes the owner before the next claim refreshes the task.
		// Returns still belong to the handoff that is currently running.
		if req.Action == "return" || boardChat == "" {
			chat = current.Chat
		}
	} else if boardChat == "" {
		chat, _ = res.Board["sk"].(string)
	}
	if chat == "" {
		return deny("任务板来源聊天未记录")
	}
	if req.Action == "resume" || req.Action == "take" {
		// The caller that resumes a task and the worker claiming it can differ.
		iso := channelIsolatorForStateLocked(e.Engine, st)
		if iso.IsDenied(e.name, chat, nil) || iso.IsDenied(e.name, req.SessionKey, nil) {
			return deny("当前频道已对本角色隔离，不能恢复或接手")
		}
	}
	if req.Action == "take" || req.Action == "return" {
		if goal := goalOfStep(e.Engine, req.Board); goal != nil && followHalted(*goal) {
			return deny(fmt.Sprintf("所属目标 #%d 已叫停", goal.ID))
		}
	}
	switch req.Action {
	case "take":
		if workspace || key != teamChatKey(chat) {
			return deny("仅所属聊天可接手")
		}
		if active, _ := res.Board["active"].(bool); !active {
			return deny("任务板已归档，需要显式恢复")
		}
		if known && current.State == TeamTaskClosed {
			return deny("任务已关闭，需要显式恢复")
		}
		if known && teamTaskInWork(current.State) {
			return deny("任务已有当前工作区，不能重复接手")
		}
		if !known {
			what, _ := res.Board["what"].(string)
			who, _ := res.Board["who"].(string)
			at, _ := res.Board["at"].(string)
			if what == "" || who == "" || at == "" {
				return deny("新任务板来源不完整")
			}
		}
	case "resume":
		dispatcher, _ := res.Board["dispatcher"].(string)
		executor, _ := res.Board["executor"].(string)
		dispatcher = strings.TrimSpace(dispatcher)
		executor = strings.TrimSpace(executor)
		if workspace || key != teamChatKey(chat) || (!e.isTeamLead() && dispatcher != e.name && executor != e.name) {
			return deny("显式恢复仅允许所属聊天的当前主角色、原委派者或执行者")
		}
		if !known {
			return deny("任务状态未知，不能从旧交接推定恢复权限")
		}
	case "return":
		if res.Board["halted"] == true || res.Board["user_paused"] == true {
			return deny("用户已叫停，不能交回")
		}
		if !known {
			return deny("任务状态未知，不能从旧交接推定可交回")
		}
		if !teamTaskInWork(current.State) && !teamTaskParkedByWatch(current) {
			return deny("当前状态不允许交回")
		}
		if res.Handoff == nil || req.Handoff == "" || req.Handoff != teamHandoffID(*res.Handoff) {
			return deny("CC_HANDOFF 缺失或属于旧轮次")
		}
		if current.WS != key && !(teamTaskParkedByWatch(current) && current.SessionWS == key) {
			return deny("当前工作区不持有此任务")
		}
		if res.Handoff.Chat != current.Chat || !res.Handoff.Closed.IsZero() {
			return deny("当前交接已经结束或归属不符")
		}
		owner := res.Handoff.Owner
		platform, _, _ := strings.Cut(key, ":")
		if owner == "" || (owner != e.name && !e.watchOwns(e.lookupReadyPlatform(platform), owner)) {
			return deny("当前角色不持有此任务")
		}
	default:
		return deny("action 必须为 take、resume 或 return")
	}
	res.Allowed = true
	res.Message = fmt.Sprintf("#%d 允许 %s（当前状态 %s）", req.Board, req.Action, res.State)
	return res
}

func workspaceCheckError(res TeamWorkspaceCheckResult) error {
	data, _ := json.Marshal(res)
	return fmt.Errorf("%w: %s", ErrTeamTaskTransition, data)
}

func (s *APIServer) handleTeamWorkspaceCheck(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	var req TeamWorkspaceCheckRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	s.mu.RLock()
	e := s.engines[req.Project]
	s.mu.RUnlock()
	if e == nil {
		apiJSON(w, http.StatusOK, TeamWorkspaceCheckResult{State: "unknown", Message: "当前 project 未知", Verdict: map[string]any{"recorded": false}, Remaining: map[string]any{"recorded": false, "message": "未记录"}})
		return
	}
	apiJSON(w, http.StatusOK, (workspaceStateChecker{e}).CheckTeamWorkspace(req))
}

var taskStateReference = regexp.MustCompile(`#([0-9]+)`)

// taskStateHead opens the per-turn task_state block; a handoff drops the old snapshot (stripStaleBlocks).
const taskStateHead = "【当前任务权威状态】"
const taskStateUnchanged = taskStateHead + "无变化"

func taskStateIndex(line string) string {
	var row struct {
		Board       int
		State, Goal string
		Stop        string `json:"停点"`
	}
	if json.Unmarshal([]byte(line), &row) != nil || row.Board == 0 {
		return line
	}
	return fmt.Sprintf("#%d %s %s %s", row.Board, row.State, taskIndexLabel(row.Goal, 40), taskIndexLabel(row.Stop, 40))
}

func (e workspaceStateChecker) currentTaskStateBlock(sessionKey string, queries ...string) string {
	return e.taskSnapshot(nil, sessionKey, queries...)
}

func (e workspaceStateChecker) taskSnapshot(session *Session, sessionKey string, queries ...string) string {
	if e.Engine == nil || e.dataDir == "" || e.team == nil || e.isChatDenied(sessionKey, nil) {
		return ""
	}
	key := teamChatKey(sessionKey)
	var previous map[int]string
	reuse := false
	if session != nil {
		session.UpdateTurnCtx(func(sent *TurnCtxSent) {
			if sent.delivery != nil {
				previous, reuse = sent.delivery.previousTasks, sent.delivery.reuse || sent.delivery.restoredTasks
			}
		})
	}
	wanted := map[int]bool{}
	for _, query := range queries {
		for _, match := range taskStateReference.FindAllStringSubmatch(query, -1) {
			var id int
			if _, err := fmt.Sscan(match[1], &id); err == nil {
				wanted[id] = true
			}
		}
	}
	iso := e.loadChannelIsolator()
	items, err := readTeamTaskBoardStrict(taskBoardDir(e.Engine))
	if err != nil {
		return taskStateHead + "unknown，任务板读取失败 " + err.Error()
	}
	excluded := map[int]bool{}
	for _, item := range items {
		if item.Chat == key || item.SK == key || item.WS == key {
			excluded[item.ID] = item.Probe || iso.IsDenied(e.name, item.Chat, nil) || (item.Backlog != "" && !wanted[item.ID] && previous[item.ID] == "")
		}
	}
	ids := map[int]bool{}
	visible := map[int]bool{}
	teamWorkspaceStore.mu.Lock()
	st, err := readTeamWorkspaceCheckState(teamWorkspacePath(e.dataDir))
	if err == nil {
		latest := TeamTask{}
		for id, task := range st.Tasks {
			if task.Chat != key && task.WS != key && task.SessionWS != key {
				continue
			}
			if excluded[id] || task.Chat != "" && iso.IsDenied(e.name, task.Chat, nil) {
				continue
			}
			visible[id] = true
			if teamTaskInWork(task.State) || task.State == TeamTaskAsking || task.State == TeamTaskReturned || wanted[id] || previous[id] != "" {
				ids[id] = true
			}
			if task.State != TeamTaskPaused && (latest.ID == 0 || task.Since.After(latest.Since) || task.Since.Equal(latest.Since) && id > latest.ID) {
				latest = task
			}
		}
		if latest.ID > 0 && (len(ids) == 0 || latest.State == TeamTaskFailed) {
			ids[latest.ID] = true
		}
		var latestHandoff *TeamHandoff
		for _, handoff := range st.Handoffs[key] {
			if handoff.Board > 0 && !excluded[handoff.Board] && !iso.IsDenied(e.name, handoff.Chat, nil) && (latestHandoff == nil || handoff.At.After(latestHandoff.At)) {
				copy := handoff
				latestHandoff = &copy
			}
		}
		if latestHandoff != nil && (len(ids) == 0 || wanted[latestHandoff.Board]) {
			ids[latestHandoff.Board] = true
			visible[latestHandoff.Board] = true
		}
	}
	teamWorkspaceStore.mu.Unlock()
	if err != nil {
		return taskStateHead + "unknown，读取失败 " + err.Error()
	}
	for _, item := range items {
		if item.Chat != key && item.SK != key && item.WS != key {
			continue
		}
		if excluded[item.ID] {
			continue
		}
		if _, exists := st.Tasks[item.ID]; exists && !visible[item.ID] {
			continue
		}
		if wanted[item.ID] || previous[item.ID] != "" || !visible[item.ID] && item.Status != "" && !item.Halted && item.Paused == "" && item.Backlog == "" && !item.statusClosed() {
			ids[item.ID] = true
		}
		visible[item.ID] = true
	}
	ordered := make([]int, 0, len(ids))
	for id := range ids {
		ordered = append(ordered, id)
	}
	sort.Ints(ordered)
	var lines []string
	delta := contextDelivery{previousTasks: previous, reuse: reuse}
	hasWork := false
	for _, id := range ordered {
		res := e.CheckTeamWorkspace(TeamWorkspaceCheckRequest{Board: id, Action: "resume", Project: e.name, SessionKey: sessionKey})
		if chat, _ := res.Board["chat"].(string); chat != "" && iso.IsDenied(e.name, chat, nil) {
			continue
		}
		row := map[string]any{"board": id, "state": res.State}
		if res.Board["status"] != nil {
			row["停点"] = res.Board["status"]
		}
		if res.Verdict["recorded"] == true || res.Verdict["read_error"] != nil {
			if text, ok := res.Verdict["verdict"].(string); ok && text != "" {
				if reasons, ok := res.Verdict["reject_reasons"].([]any); ok && len(reasons) == 1 && reasons[0] == text {
					delete(res.Verdict, "reject_reasons")
				}
				res.Verdict["结论"] = text
				delete(res.Verdict, "verdict")
			}
			row["验收"] = res.Verdict
		}
		if remaining, ok := res.Remaining.(map[string]any); ok && remaining["recorded"] == true {
			row["未完成项"] = remaining
		}
		if res.Task == nil && res.Board["active"] == true {
			row["goal"] = res.Board["what"]
		}
		if res.Allowed && res.Task != nil && teamTaskInWork(res.Task.State) && res.Task.Chat == key && res.Board["active"] == true && res.Board["chat"] == key && res.Board["probe"] != true {
			goal, _ := res.Board["what"].(string)
			row["goal"] = taskIndexLabel(goal, 180)
			row["owner"] = res.Board["who"]
			row["post"] = res.Board["post"]
		}
		data, _ := json.Marshal(row)
		line := string(data)
		if !delta.contextTaskState(id, line) && !wanted[id] {
			continue
		}
		if row["goal"] != nil && res.Task != nil {
			hasWork = true
		}
		lines = append(lines, line)
	}
	for id := range previous {
		if !visible[id] {
			lines = append(lines, fmt.Sprintf("#%d 状态未记录或不再可见，不按旧状态操作。", id))
		}
	}
	if session != nil {
		session.UpdateTurnCtx(func(sent *TurnCtxSent) {
			if sent.delivery != nil {
				sent.delivery.tasks = delta.tasks
			}
		})
	}
	if len(lines) == 0 {
		if reuse && len(delta.tasks) > 0 {
			return taskStateUnchanged
		}
		if reuse {
			return ""
		}
		return taskStateHead + "unknown，未记录。旧交接不授权；操作前调用 workspace check，交回须带本进程 CC_HANDOFF。"
	}
	sort.Strings(lines)
	header := taskStateHead + "只读；unknown 或缺少验收、未完成项表示未记录。操作前调用 workspace check，交回必须携带本进程 CC_HANDOFF。\n"
	if hasWork {
		header += "goal、owner、post 是本频道在办事项的目标、负责人和原卡链接，仅供识别。只问进度时按已核实的状态回答，不中断、不转交。用户改要求或叫停时按上下文匹配，明确属于一件时用 th say --user <编号> \"<用户原话>\" 转给原工作区，成功后再确认。该命令会中断原轮，不能用来查进度。歧义时问区别，不要求报编号。闲聊直接答，不建卡、不转交。\n"
	}
	return header + strings.Join(lines, "\n")
}
