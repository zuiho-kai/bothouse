package core

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/core/team"
)

func readBoardRow(t *testing.T, dir string, id int) map[string]any {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(dir, team.TaskBoardFile))
	if err != nil {
		t.Fatal(err)
	}
	for _, ln := range strings.Split(string(data), "\n") {
		var row map[string]any
		if json.Unmarshal([]byte(ln), &row) == nil && row["id"] == float64(id) {
			return row
		}
	}
	t.Fatalf("board has no row %d", id)
	return nil
}

func teamBoardItems(t *testing.T, f *inboxFixture, path string) []map[string]any {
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
	return env.Data.Items
}

// #3253: a claim made through the API alone (bothouse workspace claim --board) moves the board
// row to the new workspace: board list and the chat page read the row, which kept the old
// workspace, owner and pause.
func TestClaimBindsTheBoardRow(t *testing.T) {
	e, _, _ := exitFixture(t, nil)
	e.SetTeam(t.TempDir(), "橘", true)
	writeBoardRows(t, e.team.dir, team.TaskBoardFile,
		map[string]any{"id": 8, "what": "改错别字", "status": "在做：Bash sed", "who": "工作区1橘", "chat": "discord:chatA",
			"ws_was": "discord:ws1", "paused": "12-11 19:14", "pause_why": "换工作区", "returned_at": "12-11 19:00"})
	if err := e.ClaimTeamWorkspaceTask("discord:chatA", "ws4", "工作区4", "", "#8 改错别字", 8); err != nil {
		t.Fatal(err)
	}
	row := readBoardRow(t, e.team.dir, 8)
	if row["ws"] != "discord:ws4" || row["sk"] != "discord:ws4" || row["ch"] != "ws4" || row["who"] != "工作区4橘" || row["status"] != "已交接" {
		t.Fatalf("row after the claim = %v, want bound to 工作区4", row)
	}
	for _, k := range []string{"ws_was", "paused", "pause_why", "returned_at"} {
		if _, ok := row[k]; ok {
			t.Fatalf("row after the claim keeps %s: %v", k, row)
		}
	}
	if _, err := time.Parse(time.RFC3339Nano, row["bound"].(string)); err != nil {
		t.Fatalf("bound %v: %v", row["bound"], err)
	}
}

// #3253: ?done=1 placed today's done items with the open handoffs too; a handoff whose item was
// not in that list came back as a 「未登记任务板」 row under the item's id, marked done, and the
// page (rows keyed by id) showed the live item under 今天做完.
func TestTeamBoardDoneListAddsNoHandoffRows(t *testing.T) {
	f := newInboxFixture(t)
	now := time.Now()
	writeBoardRows(t, f.e.team.dir, team.TaskBoardFile,
		map[string]any{"id": 7, "what": "修登录", "status": "已交接", "who": "工作区1橘", "chat": "discord:chat1"})
	writeBoardRows(t, f.e.team.dir, team.TaskBoardDoneFile,
		map[string]any{"id": 5, "what": "做完了", "status": "完成", "who": "龙娘", "chat": "discord:chat1", "done_at": now.Format("01-02 15:04")})
	if err := f.e.ClaimTeamWorkspaceTask("discord:chat1", "ws1", "工作区1", "", "#7 修登录", 7); err != nil {
		t.Fatal(err)
	}
	var states []any
	for _, it := range teamBoardItems(t, f, "/api/v1/team/board?done=1") {
		if it["id"] == float64(7) {
			states = append(states, it["state"])
		}
	}
	if len(states) != 1 || states[0] != "running" {
		t.Fatalf("done=1 rows of #7 = %v, want one running row", states)
	}
}

// #3253: a paused row on the page carries its reason, so it shows whether it still needs someone.
func TestTeamBoardPausedRowHasItsReason(t *testing.T) {
	f := newInboxFixture(t)
	writeBoardRows(t, f.e.team.dir, team.TaskBoardFile,
		map[string]any{"id": 6, "what": "改错别字", "status": "已交接", "who": "工作区1橘", "chat": "discord:chat1",
			"paused": "12-11 18:00", "pause_why": "等 #5 合并后再做"})
	for _, it := range teamBoardItems(t, f, "/api/v1/team/board") {
		if it["id"] == float64(6) {
			if it["state"] != "paused" || it["note"] != "等 #5 合并后再做" {
				t.Fatalf("paused row = %v, want its reason as the note", it)
			}
			return
		}
	}
	t.Fatal("paused row missing")
}
