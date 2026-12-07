package core

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestQuotaWorkItems_SkipsStaleChatNoteReturnedBoardAndEndedWatches(t *testing.T) {
	dir := t.TempDir()
	p := newProgressPlatform()
	e := NewEngine("gpt", &stubAgent{}, []Platform{p}, "", LangChinese)
	e.dataDir = dir
	e.team = &teamState{dir: filepath.Join(dir, "team"), name: "GPT", seen: map[string]*teamSession{}}
	if err := os.MkdirAll(e.team.dir, 0o700); err != nil {
		t.Fatal(err)
	}

	now := time.Now()
	boardLines := strings.Join([]string{
		// #67: historical unclosed chat-channel note (no ws, no task store, no watch, no live turn) -> SKIP
		`{"id":67,"what":"三天前已交付但忘结单的活","status":"在做","who":"gpt","sk":"cloud_web:room-3","chat":"cloud_web:room-3","at":"12-01 16:16"}`,
		// #68: workspace item already handed back (returned_at set) -> SKIP
		`{"id":68,"what":"已交回待验收","status":"已交回","who":"gpt","ws":"cloud_web:room-20","sk":"cloud_web:room-20","chat":"cloud_web:room-3","returned_at":"` + now.Format(time.RFC3339) + `"}`,
		// #69: task store says returned -> SKIP
		`{"id":69,"what":"状态库已交回","status":"在做","who":"gpt","ws":"cloud_web:room-21","sk":"cloud_web:room-21","chat":"cloud_web:room-3"}`,
		// #74: unbound board row BUT actively working in task store -> KEEP
		`{"id":74,"what":"手动 claim 正在跑","status":"排队","who":"gpt","sk":"cloud_web:room-22","chat":"cloud_web:room-22"}`,
		// #75: normal active workspace row -> KEEP
		`{"id":75,"what":"正常在跑的工作区活","status":"在做","who":"gpt","ws":"cloud_web:room-23","sk":"cloud_web:room-23","chat":"cloud_web:room-3"}`,
	}, "\n") + "\n"
	if err := os.WriteFile(filepath.Join(e.team.dir, "board.jsonl"), []byte(boardLines), 0o600); err != nil {
		t.Fatal(err)
	}

	teamWorkspaceStore.mu.Lock()
	st, err := loadTeamWorkspacesLocked(teamWorkspacePath(dir))
	if err != nil {
		teamWorkspaceStore.mu.Unlock()
		t.Fatal(err)
	}
	st.Tasks = map[int]TeamTask{
		69: {ID: 69, State: TeamTaskReturned, WS: "cloud_web:room-21", Chat: "cloud_web:room-3"},
		74: {ID: 74, State: TeamTaskWorking, WS: "cloud_web:room-24", Chat: "cloud_web:room-22"},
	}
	st.Handoffs = map[string][]TeamHandoff{
		// Ended watches must NOT be transferred even if Closed is zero.
		"cloud_web:room-30": {{Chat: "cloud_web:room-3", At: now, Owner: "gpt", Title: "已交回watch", Idle: watchIdleState{Returned: true}}},
		"cloud_web:room-31": {{Chat: "cloud_web:room-3", At: now, Owner: "gpt", Title: "已升级watch", Idle: watchIdleState{Reported: true}}},
		// Active open watch with no board number -> KEEP
		"cloud_web:room-32": {{Chat: "cloud_web:room-3", At: now, Owner: "gpt", Title: "真正在跑watch"}},
	}
	err = saveTeamWorkspacesLocked(teamWorkspacePath(dir), st)
	teamWorkspaceStore.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}

	got := e.quotaWorkItems()
	seenBoards := map[int]bool{}
	seenTitles := map[string]bool{}
	for _, w := range got {
		if w.Board != 0 {
			seenBoards[w.Board] = true
		}
		seenTitles[w.Title] = true
	}

	for _, skip := range []int{67, 68, 69} {
		if seenBoards[skip] {
			t.Fatalf("board #%d should NOT be taken over, got %+v", skip, got)
		}
	}
	for _, skipTitle := range []string{"已交回watch", "已升级watch"} {
		if seenTitles[skipTitle] {
			t.Fatalf("watch %q should NOT be taken over, got %+v", skipTitle, got)
		}
	}
	for _, keep := range []int{74, 75} {
		if !seenBoards[keep] {
			t.Fatalf("active board #%d was not taken over, got %+v", keep, got)
		}
	}
	if !seenTitles["真正在跑watch"] {
		t.Fatalf("active watch was not taken over, got %+v", got)
	}
}
