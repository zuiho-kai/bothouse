package core

import (
	"bufio"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"github.com/chenhg5/cc-connect/core/team"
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
	for _, name := range []string{team.TaskBoardFile, team.TaskBoardDoneFile} {
		file, err := os.Open(filepath.Join(dir, name))
		if os.IsNotExist(err) {
			continue
		}
		if err != nil {
			return nil, err
		}
		scanner := bufio.NewScanner(file)
		scanner.Buffer(nil, teamBoardMaxRowBytes)
		var found map[string]any
		for scanner.Scan() {
			var row map[string]any
			if err = json.Unmarshal(scanner.Bytes(), &row); err != nil {
				break
			}
			if number, ok := row["id"].(float64); ok && int(number) == id {
				found = row
			}
		}
		if err == nil {
			err = scanner.Err()
		}
		file.Close()
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		if found != nil {
			delete(found, "closure_original")
			delete(found, "closure_changes")
			found["source"] = filepath.Join(dir, name)
			found["active"] = name == team.TaskBoardFile
			return found, nil
		}
	}
	return nil, nil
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
	chat, _ := res.Board["chat"].(string)
	if chat == "" {
		chat, _ = res.Board["sk"].(string)
	}
	if known {
		if current.Chat == "" {
			return deny("任务归属未记录")
		}
		chat = current.Chat
	}
	if chat == "" {
		return deny("任务板来源聊天未记录")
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
		if workspace || key != teamChatKey(chat) || (!e.isTeamLead() && dispatcher != e.name) {
			return deny("显式恢复仅允许所属聊天的当前主角色或原委派者")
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

func (e workspaceStateChecker) currentTaskStateBlock(sessionKey string, queries ...string) string {
	if e.Engine == nil || e.dataDir == "" || e.team == nil {
		return ""
	}
	key := teamChatKey(sessionKey)
	ids := map[int]bool{}
	referencedIDs := map[int]bool{}
	for _, query := range queries {
		for _, match := range taskStateReference.FindAllStringSubmatch(query, -1) {
			var id int
			if _, scanErr := fmt.Sscan(match[1], &id); scanErr == nil {
				referencedIDs[id] = true
			}
		}
	}
	teamWorkspaceStore.mu.Lock()
	st, err := readTeamWorkspaceCheckState(teamWorkspacePath(e.dataDir))
	if err == nil {
		latest := TeamTask{}
		for id, task := range st.Tasks {
			if task.Chat != key && task.WS != key && task.SessionWS != key {
				continue
			}
			if task.State != TeamTaskClosed {
				ids[id] = true
			}
			if latest.ID == 0 || task.Since.After(latest.Since) {
				latest = task
			}
		}
		if latest.ID > 0 {
			ids[latest.ID] = true
		}
		var latestHandoff *TeamHandoff
		for _, handoff := range st.Handoffs[key] {
			if handoff.Board > 0 && (latestHandoff == nil || handoff.At.After(latestHandoff.At)) {
				copy := handoff
				latestHandoff = &copy
			}
		}
		if latestHandoff != nil {
			ids[latestHandoff.Board] = true
		}
		for id := range referencedIDs {
			if task, exists := st.Tasks[id]; exists && (task.Chat == key || task.WS == key || task.SessionWS == key) {
				ids[id] = true
			}
		}
	}
	teamWorkspaceStore.mu.Unlock()
	if err != nil {
		return taskStateHead + "unknown，读取失败 " + err.Error()
	}
	items, err := readTeamTaskBoardStrict(taskBoardDir(e.Engine))
	if err != nil {
		return taskStateHead + "unknown，任务板读取失败 " + err.Error()
	}
	for _, item := range items {
		if item.Backlog != "" && !referencedIDs[item.ID] {
			delete(ids, item.ID)
			continue
		}
		if item.Chat == key || item.SK == key || item.WS == key {
			ids[item.ID] = true
		}
	}
	ordered := make([]int, 0, len(ids))
	for id := range ids {
		ordered = append(ordered, id)
	}
	sort.Ints(ordered)
	var lines []string
	hasWork := false
	for _, id := range ordered {
		res := e.CheckTeamWorkspace(TeamWorkspaceCheckRequest{Board: id, Action: "resume", Project: e.name, SessionKey: sessionKey})
		// Omit verdict and remaining here because res.Message already renders both.
		row := map[string]any{"board": id, "state": res.State, "message": res.Message}
		if res.Allowed && res.Task != nil && teamTaskInWork(res.Task.State) && res.Task.Chat == key && res.Board["active"] == true && res.Board["chat"] == key && res.Board["probe"] != true {
			goal, _ := res.Board["what"].(string)
			row["goal"] = taskIndexLabel(goal, 180)
			row["owner"] = res.Board["who"]
			row["post"] = res.Board["post"]
			hasWork = true
		}
		data, _ := json.Marshal(row)
		lines = append(lines, string(data))
	}
	if len(lines) == 0 {
		return taskStateHead + "unknown，当前聊天或工作区无任务状态记录。旧交接不构成接手、恢复或交回授权。"
	}
	header := taskStateHead + "以下为本轮只读快照，状态 unknown 表示未记录。操作前调用 workspace check，交回必须携带本进程 CC_HANDOFF。\n"
	if hasWork {
		header += "goal、owner、post 是本频道在办事项的目标、负责人和原卡链接，仅供识别。只问进度时按已核实的状态回答，不中断、不转交。用户改要求或叫停时按上下文匹配，明确属于一件时用 th say --user <编号> \"<用户原话>\" 转给原工作区，成功后再确认。该命令会中断原轮，不能用来查进度。歧义时问区别，不要求报编号。闲聊直接答，不建卡、不转交。\n"
	}
	return header + strings.Join(lines, "\n")
}
