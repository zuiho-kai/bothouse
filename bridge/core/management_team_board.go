package core

import (
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/chenhg5/cc-connect/core/team"
)

// teamBoardStateName: the board state as a word for API readers (the DSH channels page maps it to
// its own task statuses, dsh/collab/bridge-tasks.mjs). Hidden items are not listed.
var teamBoardStateName = map[teamTaskBoardState]string{
	teamTaskStuck:   "stuck",
	teamTaskRunning: "running",
	teamTaskWaiting: "waiting",
	teamTaskPaused:  "paused",
	teamTaskReview:  "review",
	teamTaskRelease: "release",
	teamTaskOnHold:  "on_hold",
}

// handleTeamBoard: GET /api/v1/team/board lists the open items of the team task board (board.jsonl):
// the desktop pet's 「待办事项」 menu reads it (bridge/cmd/cc-connect/pet_api.go). Finished and
// backlog items are left out, same as the board the leads see. Each item also says where it shows
// (chats: the same placement as the pinned board, placeTeamTaskBoard) and its board state, so the
// DSH channels page can draw one channel's board from it (#2404). ?done=1 adds the items finished
// today (board-done.jsonl, same day as channel_board.go 「今天做完的」) with state "done".
func (m *ManagementServer) handleTeamBoard(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		mgmtError(w, http.StatusMethodNotAllowed, "GET only")
		return
	}
	var eng *Engine
	m.mu.RLock()
	names := make([]string, 0, len(m.engines))
	for name := range m.engines {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		if e := m.engines[name]; e != nil && e.team != nil && e.team.dir != "" {
			eng = e
			break
		}
	}
	m.mu.RUnlock()
	type item struct {
		ID         int      `json:"id"`
		Name       string   `json:"name"`
		Status     string   `json:"status"`
		Who        string   `json:"who"`
		Paused     bool     `json:"paused"`
		What       string   `json:"what"`
		State      string   `json:"state"`
		Note       string   `json:"note,omitempty"`
		Chats      []string `json:"chats"`
		WSName     string   `json:"ws_name,omitempty"`
		At         string   `json:"at,omitempty"`
		AtTS       float64  `json:"at_ts,omitempty"`
		PausedAt   string   `json:"paused_at,omitempty"`
		DoneAt     string   `json:"done_at,omitempty"`
		ProgressAt float64  `json:"progress_at,omitempty"`
		Bound      string   `json:"bound,omitempty"`
		ReturnedAt int64    `json:"returned_at,omitempty"`
		Dispatcher string   `json:"dispatcher,omitempty"`
		Assigner   string   `json:"assigner,omitempty"`
		NextTS     int64    `json:"next_ts,omitempty"`
		WaitUntil  int64    `json:"wait_until,omitempty"`
	}
	row := func(it teamTaskBoardItem, state, note string) item {
		name := strings.TrimSpace(it.Short)
		if name == "" {
			name = strings.TrimSpace(it.What)
		}
		out := item{
			ID: it.ID, Name: name, Status: strings.TrimSpace(it.Status), Who: it.Who, Paused: it.Paused != "",
			What: strings.TrimSpace(it.What), State: state, Note: note, Chats: it.chats(), WSName: it.wsName,
			At: it.At, AtTS: it.AtTS, PausedAt: it.PausedAt, DoneAt: it.DoneAt, ProgressAt: it.ProgressAt, Bound: it.Bound,
			Dispatcher: strings.TrimSpace(it.Dispatcher), NextTS: it.NextTS, WaitUntil: it.WaitUntil,
		}
		if it.Assigner != nil {
			out.Assigner = strings.TrimSpace(it.Assigner.Name)
		}
		if out.Chats == nil {
			out.Chats = []string{}
		}
		if !it.ReturnedAt.IsZero() {
			out.ReturnedAt = it.ReturnedAt.Unix()
		}
		return out
	}
	items := []item{}
	if eng != nil {
		dir := eng.team.dir
		now := time.Now()
		for _, it := range placeTeamTaskBoard(eng.teamTaskBoardPlacer(), readTeamTaskBoard(dir)) {
			if it.Backlog != "" || it.statusClosed() {
				continue
			}
			state, note := teamTaskBoardStateOf(it, now)
			word, ok := teamBoardStateName[state]
			if !ok {
				continue
			}
			items = append(items, row(it, word, note))
		}
		if r.URL.Query().Get("done") == "1" {
			seen := map[int]bool{}
			for _, it := range items {
				seen[it.ID] = true
			}
			var today []teamTaskBoardItem
			done := readTeamTaskBoardFile(dir, team.TaskBoardDoneFile)
			for i := len(done) - 1; i >= 0; i-- {
				it := done[i]
				// An auto-pruned pause is not work done; a reopened item is listed open; the last
				// line of an item is its newest close.
				if seen[it.ID] || it.AutoPruned != "" {
					continue
				}
				seen[it.ID] = true
				if at, ok := teamTaskBoardLocal(it.DoneAt, now); ok && sameDay(at, now) {
					today = append(today, it)
				}
			}
			for _, it := range placeTeamTaskBoard(eng.teamTaskBoardPlacer(), today) {
				items = append(items, row(it, "done", ""))
			}
		}
	}
	mgmtJSON(w, http.StatusOK, map[string]any{"team": eng != nil, "items": items})
}

func sameDay(a, b time.Time) bool {
	ay, am, ad := a.Date()
	by, bm, bd := b.Date()
	return ay == by && am == bm && ad == bd
}
