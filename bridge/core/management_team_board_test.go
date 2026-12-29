package core

import (
	"encoding/json"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/core/team"
)

func writeBoardRows(t *testing.T, dir, name string, rows ...map[string]any) {
	t.Helper()
	fh, err := os.OpenFile(filepath.Join(dir, name), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer fh.Close()
	for _, row := range rows {
		b, _ := json.Marshal(row)
		fh.Write(append(b, '\n'))
	}
}

func (f *inboxFixture) boardRows(path string) map[int]map[string]any {
	t := f.t
	t.Helper()
	rec := f.do(http.MethodGet, path, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET %s: %d %s", path, rec.Code, rec.Body.String())
	}
	var env struct {
		Data struct {
			Items []map[string]any `json:"items"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatal(err)
	}
	out := map[int]map[string]any{}
	for _, it := range env.Data.Items {
		id := int(it["id"].(float64))
		if out[id] != nil {
			t.Fatalf("GET %s: duplicate board item #%d", path, id)
		}
		out[id] = it
	}
	return out
}

// #2404: the DSH channels page draws one channel's board from GET /team/board: every item says
// which chats it shows in and its board state; ?done=1 adds today's finished items.
func TestTeamBoardListsChatsAndState(t *testing.T) {
	f := newInboxFixture(t)
	now := time.Now()
	writeBoardRows(t, f.e.team.dir, team.TaskBoardFile,
		map[string]any{"id": 7, "what": "修登录", "short": "登录", "status": "在做", "who": "龙娘", "sk": "cloud_web:room-3", "at": now.Format("01-02 15:04"),
			"dispatcher": "longniang", "next_ts": 1700000000},
		map[string]any{"id": 8, "what": "定方案", "status": "等你看", "who": "鲸鱼娘", "sk": "cloud_web:room-3",
			"paused": now.Format("01-02 15:04"), "pause_why": "等用户定：用哪个", "wait_kind": "user",
			"ask": map[string]string{"title": "用哪个", "to": "user", "kind": "方向"}},
		map[string]any{"id": 9, "what": "别处", "status": "在做", "who": "龙娘", "sk": "discord:123"},
	)
	writeBoardRows(t, f.e.team.dir, team.TaskBoardDoneFile,
		map[string]any{"id": 5, "what": "做完了", "status": "完成", "who": "龙娘", "sk": "cloud_web:room-3", "done_at": now.Format("01-02 15:04")},
		map[string]any{"id": 6, "what": "先完成", "status": "完成", "who": "龙娘", "sk": "cloud_web:room-3", "done_at": now.Format("01-02 15:04")},
		map[string]any{"id": 6, "what": "后归档", "status": "已归档", "who": "龙娘", "sk": "cloud_web:room-3", "done_at": now.Format("01-02 15:04"), "archived": true, "archive_why": "已替代"},
		map[string]any{"id": 4, "what": "昨天的", "status": "完成", "who": "龙娘", "sk": "cloud_web:room-3", "done_at": now.Add(-48 * time.Hour).Format("01-02 15:04")},
		map[string]any{"id": 12, "what": "第一步已验收", "status": "完成", "who": "执行者B", "sk": "cloud_web:room-3", "goal": false},
		map[string]any{"id": 13, "what": "嵌套 Goal 已完成", "status": "完成", "who": "执行者C", "goal": true, "goal_steps": []int{14}},
		map[string]any{"id": 14, "what": "嵌套步骤已完成", "status": "完成", "who": "执行者D", "goal": false},
	)
	open := f.boardRows("/api/v1/team/board")
	if len(open) != 3 || open[5] != nil {
		t.Fatalf("open board = %v, want items 7 8 9 only", open)
	}
	if got := open[7]["chats"].([]any); len(got) != 1 || got[0] != "cloud_web:room-3" {
		t.Fatalf("item 7 chats = %v", got)
	}
	if open[7]["state"] != "running" || open[7]["name"] != "登录" {
		t.Fatalf("item 7 = %v", open[7])
	}
	if open[7]["dispatcher"] != "longniang" || open[7]["next_ts"] != float64(1700000000) {
		t.Fatalf("item 7 lacks its dispatcher / next_ts: %v", open[7])
	}
	writeBoardRows(t, f.e.team.dir, team.TaskBoardFile,
		map[string]any{"id": 10, "what": "整体验收", "short": "报告交付", "status": "汇总中", "who": "负责人", "goal": true,
			"goal_owner": "负责人", "goal_steps": []int{11, 12, 13}, "depends_on": []int{11, 12, 13}, "sk": "cloud_web:room-3"},
		map[string]any{"id": 11, "what": "收集数据", "short": "数据", "status": "在做", "who": "执行者A", "step_goal": 10, "depends_on": []int{7}, "sk": "cloud_web:room-3"},
	)
	plain := f.boardRows("/api/v1/team/board")
	if plain[10]["goal"] != nil || plain[11]["step_goal"] != nil || plain[12] != nil {
		t.Fatalf("default open-board projection included hierarchy fields or completed child: %v", plain)
	}
	rows := f.boardRows("/api/v1/team/board?names=1")
	if rows[10]["goal"] != true || rows[10]["goal_owner"] != "负责人" {
		t.Fatalf("goal identity / owner not exposed: %v", rows[10])
	}
	if got := rows[10]["goal_steps"].([]any); len(got) != 3 || got[0] != float64(11) || got[1] != float64(12) || got[2] != float64(13) {
		t.Fatalf("goal steps = %v", rows[10]["goal_steps"])
	}
	if got := rows[11]["depends_on"].([]any); len(got) != 1 || got[0] != float64(7) {
		t.Fatalf("step dependencies = %v", rows[11]["depends_on"])
	}
	if rows[12]["state"] != "done" || rows[12]["name"] != "第一步已验收" {
		t.Fatalf("completed goal step missing from hierarchy: %v", rows[12])
	}
	if rows[13]["state"] != "done" || rows[13]["goal"] != true {
		t.Fatalf("completed nested Goal missing from hierarchy: %v", rows[13])
	}
	if rows[14]["state"] != "done" || rows[14]["name"] != "嵌套步骤已完成" {
		t.Fatalf("completed child of nested Goal missing from hierarchy: %v", rows[14])
	}
	if open[8]["state"] != "waiting" {
		t.Fatalf("item 8 state = %v, want waiting", open[8]["state"])
	}
	all := f.boardRows("/api/v1/team/board?done=1")
	if all[5] == nil || all[5]["state"] != "done" {
		t.Fatalf("done=1 lacks today's item 5: %v", all)
	}
	if all[4] != nil {
		t.Fatalf("done=1 listed an item finished two days ago: %v", all[4])
	}
	if all[6] != nil {
		t.Fatalf("done=1 listed an archived item as completed: %v", all[6])
	}
}

// A milestone and its whole-task group both list the same leaves. board.py done
// copies wait_kind from the open row, even when its value is empty.
func TestTeamBoardNamedGoalKeepsSplitStepsAndCompletedChats(t *testing.T) {
	f := newInboxFixture(t)
	const chat = "cloud_web:room-3"
	writeBoardRows(t, f.e.team.dir, team.TaskBoardFile,
		map[string]any{"id": 1, "chat": chat, "goal": true, "milestones": map[string]int{"version": 5}, "goal_steps": []int{2, 46, 47, 48, 49}},
		map[string]any{"id": 2, "chat": chat, "goal": true, "whole_task": true, "goal_steps": []int{46, 47}},
		map[string]any{"id": 48, "chat": chat, "backlog": "待办"},
		map[string]any{"id": 47, "chat": chat, "step_goal": 2, "status": "在做", "wait_kind": ""},
	)
	yesterday := time.Now().AddDate(0, 0, -1).Format("01-02 15:04")
	writeBoardRows(t, f.e.team.dir, team.TaskBoardDoneFile,
		map[string]any{"id": 49, "status": "已完成", "done_at": yesterday},
		map[string]any{"id": 49, "status": "已归档", "done_at": yesterday, "archived": true},
		map[string]any{"id": 48, "status": "已完成", "done_at": yesterday},
		map[string]any{"id": 47, "status": "已完成", "done_at": yesterday},
		map[string]any{"id": 46, "chat": chat, "sk": "cloud_web:worker", "step_goal": 2, "status": "已完成",
			"done_at": yesterday, "wait_kind": "", "where": "/private/task.md"},
	)

	for _, path := range []string{"/api/v1/team/board", "/api/v1/team/board?names=1&done=1"} {
		rows := f.boardRows(path)
		if rows[46] != nil || rows[48] != nil || rows[49] != nil {
			t.Fatalf("%s included an old completion: %v", path, rows)
		}
	}
	rows := f.boardRows("/api/v1/team/board?names=1")
	if len(rows) != 4 || rows[48] != nil || rows[49] != nil || rows[46]["state"] != "done" || rows[47]["state"] != "running" {
		t.Fatalf("expected one row per step, including the completed step and the reopened step: %v", rows)
	}
	if rows[46]["step_goal"] != float64(2) || rows[47]["step_goal"] != float64(2) || rows[2]["whole_task"] != true {
		t.Errorf("lost direct split group: %v", rows)
	}
	step := rows[46]
	if step["chat"] != "cloud_web:worker" || step["chat_name"] != "worker" || step["where"] != nil {
		t.Errorf("completed step placement: %v", step)
	}
	if chats := step["chats"].([]any); len(chats) != 2 || chats[0] != step["chat"] || chats[1] != chat {
		t.Errorf("completed step chats = %v", chats)
	}
}

// Use the same writers as handback and board done. A rejected script must
// leave the parent open even when another step has a posted final receipt.
func TestTeamBoardNamedStepEvidence(t *testing.T) {
	f := newInboxFixture(t)
	dir := f.e.team.dir
	proof := goalReceipt{
		Board: 1, Version: 1, Original: "设计", Report: "sample", Coverage: "已核对",
		Worker: "worker", Reviewer: "reviewer",
		goalDecision: goalDecision{Result: "final", Required: []string{"R1"}, Stages: map[string]string{"R1": "选项卡可切换"}},
	}
	if err := saveGoalReceipt(dir, proof); err != nil {
		t.Fatal(err)
	}
	runBoard := func(script string) {
		t.Helper()
		cmd := exec.Command("python3", "-B", "-c", script)
		cmd.Dir = filepath.Join("..", "contrib", "gate")
		cmd.Env = append(os.Environ(), "BOARD_DIR="+dir, "CC_PROJECT=lead", "CC_SESSION_KEY=cloud_web:sample")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("board writes: %v\n%s", err, out)
		}
	}
	runBoard(`
import board
a = board.add("设计", "-", "在做", "甲", closure_original="设计")
b = board.add("脚本", "-", "在做", "乙")
g = board.add_goal("制作工具", "制作工具", step=a)
board.goal_step(g, b)
board.bind_pr(a, "https://github.com/example/repo/pull/1", True)
assert board.returned(a, "lead") and board.done(a)
assert board.returned(b, "lead") and board.reject(b, "脚本退出码 1")
try:
    board.done(g)
except SystemExit as e:
    assert "前置任务尚未全部完成" in str(e), e
else:
    raise AssertionError("closed goal after script rejection")
`)
	rows := f.boardRows("/api/v1/team/board?names=1")
	if rows[3] == nil || rows[3]["state"] == "done" || rows[2]["state"] != "stuck" || rows[2]["review_rejected"] != "脚本退出码 1" {
		t.Fatalf("rejected step or parent misreported: %v", rows)
	}
	step := rows[1]
	if step["state"] != "done" || step["review_accepted_at"] == nil || step["pr_url"] != "https://github.com/example/repo/pull/1" {
		t.Fatalf("missing board acceptance or artifact: %v", step)
	}
	evidence, _ := step["evidence"].([]any)
	if len(evidence) != 1 || evidence[0].(map[string]any)["proof"] != "选项卡可切换" {
		t.Fatalf("missing receipt evidence: %v", step)
	}
	if f.boardRows("/api/v1/team/board")[2]["review_rejected"] != nil {
		t.Fatal("plain board should not include review details")
	}
	// Legacy (unprotected) steps can be moved to board-done with a rejection still set.
	runBoard("import board; assert board.done(2)")
	rejected := f.boardRows("/api/v1/team/board?names=1")[2]
	if rejected["state"] != "stuck" || rejected["review_accepted_at"] != nil || rejected["status"] == "已完成" {
		t.Fatalf("counted rejected step as completed: %v", rejected)
	}
	proof.Version++
	if err := saveGoalReceipt(dir, proof); err != nil {
		t.Fatal(err)
	}
	if stale := f.boardRows("/api/v1/team/board?names=1")[1]["evidence"]; stale != nil {
		t.Fatalf("wrong version shown: %v", stale)
	}
}

func TestTeamBoardNamedPartialEvidence(t *testing.T) {
	f := newInboxFixture(t)
	dir := f.e.team.dir
	writeBoardRows(t, dir, team.TaskBoardFile, map[string]any{
		"id": 1, "goal": true, "what": "发布", "chat": "cloud_web:sample", "bound": "current",
		"pr_binding": map[string]string{"bound": "old", "url": "https://github.com/example/repo/pull/2"},
		"milestones": milestonePlan{Items: []milestoneItem{{Name: "文件", Evidence: "构建成功"}, {Name: "部署"}}},
	})
	proof := goalReceipt{Board: 1, Original: "发布", Bound: "current", Report: "sample", Worker: "worker", Reviewer: "reviewer",
		goalDecision: goalDecision{Result: "stage", Required: []string{"R1", "R2"}, Stages: map[string]string{"R1": "安装通过"}, Remaining: "未验证上线"}}
	if err := saveGoalReceipt(dir, proof); err != nil {
		t.Fatal(err)
	}
	row := f.boardRows("/api/v1/team/board?names=1")[1]
	evidence, _ := row["evidence"].([]any)
	if len(evidence) != 2 || row["remaining"] != "未验证上线" || row["pr_url"] != nil || row["review_accepted_at"] != nil || row["state"] == "done" {
		t.Fatalf("partial evidence or stale PR: %v", row)
	}
}
