package core

import (
	"encoding/json"
	"net/http"
	"os"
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
	)
	read := func(path string) map[int]map[string]any {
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
			out[int(it["id"].(float64))] = it
		}
		return out
	}
	open := read("/api/v1/team/board")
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
	if open[8]["state"] != "waiting" {
		t.Fatalf("item 8 state = %v, want waiting", open[8]["state"])
	}
	all := read("/api/v1/team/board?done=1")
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
