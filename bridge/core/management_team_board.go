package core

import (
	"net/http"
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
	engines := m.inboxEngines()
	eng := inboxLead(engines)
	metrics := readTeamTaskMetrics(engines)
	type evidence struct {
		Name  string `json:"name"`
		Proof string `json:"proof"`
	}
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
		// Chat: the channel the item belongs to ("<platform>:<id>", the first of Chats); with
		// ?names=1 also its shown name and a link that opens it (the global tasks page, #2739).
		Chat     string `json:"chat,omitempty"`
		ChatName string `json:"chat_name,omitempty"`
		ChatURL  string `json:"chat_url,omitempty"`
		// Post / Card: the item's task-forum post and task card links (board post / board link).
		Post string `json:"post,omitempty"`
		Card string `json:"card,omitempty"`
		// Goal and its step links are the durable hierarchy already stored by the task board.
		Goal      bool   `json:"goal,omitempty"`
		WholeTask bool   `json:"whole_task,omitempty"`
		GoalOwner string `json:"goal_owner,omitempty"`
		GoalSteps []int  `json:"goal_steps,omitempty"`
		StepGoal  int    `json:"step_goal,omitempty"`
		DependsOn []int  `json:"depends_on,omitempty"`

		// Details for the global board only. Do not expose workspace paths or raw reports.
		Evidence       []evidence `json:"evidence,omitempty"`
		Remaining      string     `json:"remaining,omitempty"`
		PRURL          string     `json:"pr_url,omitempty"`
		ReviewAccepted string     `json:"review_accepted_at,omitempty"`
		ReviewRejected string     `json:"review_rejected,omitempty"`

		CanonicalState string   `json:"canonical_state,omitempty"`
		Checkpoint     string   `json:"checkpoint,omitempty"`
		ElapsedSeconds int64    `json:"elapsed_seconds,omitempty"`
		CostUSD        *float64 `json:"cost_usd,omitempty"`
		Unpriced       bool     `json:"unpriced,omitempty"`

		Metrics *teamTaskMetrics `json:"metrics,omitempty"`
	}
	withNames := r.URL.Query().Get("names") == "1"
	chatNames := map[string][2]string{}
	nowRef := time.Now()
	row := func(it teamTaskBoardItem, state, note string) item {
		name := strings.TrimSpace(it.Short)
		if name == "" {
			name = strings.TrimSpace(it.What)
		}
		itemMetrics := metrics[it.ID]
		costUSD, unpriced := boardCostInfo(m.usageLedger, eng, it)
		out := item{
			ID: it.ID, Name: name, Status: strings.TrimSpace(it.Status), Who: it.Who, Paused: it.Paused != "",
			What: strings.TrimSpace(it.What), State: state, Note: note, Chats: it.chats(), WSName: it.wsName,
			At: it.At, AtTS: it.AtTS, PausedAt: it.PausedAt, DoneAt: it.DoneAt, ProgressAt: it.ProgressAt, Bound: it.Bound,
			Dispatcher: strings.TrimSpace(it.Dispatcher), NextTS: it.NextTS, WaitUntil: it.WaitUntil,
			CanonicalState: canonicalBoardState(state),
			Checkpoint:     boardCheckpoint(it, state, note),
			ElapsedSeconds: boardElapsedSeconds(it, itemMetrics, nowRef),
			CostUSD:        costUSD,
			Unpriced:       unpriced,
			Metrics:        itemMetrics,
		}
		if it.Assigner != nil {
			out.Assigner = strings.TrimSpace(it.Assigner.Name)
		}
		if out.Chats == nil {
			out.Chats = []string{}
		}
		out.Post, out.Card = strings.TrimSpace(it.Post), strings.TrimSpace(it.Card)
		if withNames {
			out.Goal, out.WholeTask = it.Goal, it.WholeTask
			out.GoalOwner = strings.TrimSpace(it.GoalOwner)
			out.GoalSteps = append([]int(nil), it.GoalSteps...)
			out.StepGoal = it.StepGoal
			out.DependsOn = append([]int(nil), it.DependsOn...)
			out.ReviewRejected = strings.TrimSpace(it.ReviewRejected)
			// A legacy step can reach board-done without clearing its rejection.
			// Keep that failure visible even if another branch is still running.
			if out.ReviewRejected != "" && (state == "done" || state == "paused") {
				out.State, out.Status = "stuck", out.ReviewRejected
				out.CanonicalState = canonicalBoardState(out.State)
				out.Checkpoint = boardCheckpoint(it, out.State, out.Status)
			} else if state == "done" {
				out.ReviewAccepted = it.ReviewAccepted
			}
			if pr := it.PRBinding; pr != nil && pr.Bound == it.Bound && strings.HasPrefix(pr.URL, "https://github.com/") {
				out.PRURL = pr.URL
			}
			if it.Milestones != nil {
				for _, m := range it.Milestones.Items {
					if strings.TrimSpace(m.Evidence) != "" {
						out.Evidence = append(out.Evidence, evidence{m.Name, m.Evidence})
					}
				}
			}
			// A new handoff may reuse the board ID. Never borrow its predecessor's receipt.
			if protectedGoal(&it) && out.ReviewRejected == "" {
				receipt, err := readGoalReceipt(eng.team.dir, it.ID)
				if err == nil && receipt != nil && receipt.Posted && receipt.matches(&it) && receipt.validateArchived(nil) == nil {
					for _, name := range receipt.Required {
						if proof := receipt.Stages[name]; proof != "" {
							out.Evidence = append(out.Evidence, evidence{name, proof})
						}
					}
					out.Remaining = receipt.Remaining
				}
			}
		}
		if len(out.Chats) > 0 {
			out.Chat = out.Chats[0]
			if withNames && eng != nil {
				got, ok := chatNames[out.Chat]
				if !ok {
					got = [2]string{inboxChannelName(eng, out.Chat), teamBoardChatURL(eng, out.Chat)}
					chatNames[out.Chat] = got
				}
				out.ChatName, out.ChatURL = got[0], got[1]
			}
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
		placer := eng.teamTaskBoardPlacer()
		board := placeTeamTaskBoard(placer, readTeamTaskBoard(dir))
		for _, it := range board {
			if it.Backlog != "" || it.statusClosed() {
				continue
			}
			state, note := teamTaskBoardStateOf(it, now)
			if state == teamTaskPaused && note == "" {
				// The page shows whether a pause needs someone only through its reason (#3253).
				note = teamTaskBoardReason(it.PauseWhy)
			}
			word, ok := teamBoardStateName[state]
			if !ok {
				continue
			}
			items = append(items, row(it, word, note))
		}
		// Keep completed steps beside a live goal so its progress is visible. The open-board
		// projection above intentionally omits closed rows; read only the latest completed row
		// for step IDs referenced by an open goal.
		if withNames && r.URL.Query().Get("done") != "1" && len(items) > 0 {
			wanted := map[int]bool{}
			present := map[int]bool{}
			for _, it := range board {
				present[it.ID] = true // Even a reopened backlog item supersedes an old completion.
			}
			for _, out := range items {
				if out.Goal {
					for _, id := range out.GoalSteps {
						wanted[id] = true
					}
				}
			}
			done := readTeamTaskBoardFile(dir, team.TaskBoardDoneFile)
			latest := make([]teamTaskBoardItem, 0, len(done))
			seen := map[int]bool{}
			for i := len(done) - 1; i >= 0; i-- {
				it := done[i]
				if seen[it.ID] {
					continue
				}
				seen[it.ID] = true
				latest = append(latest, it)
			}
			// A completed step can itself be a Goal. Expand its references until no new
			// completed rows are found, independent of their order in board-done.jsonl.
			for changed := true; changed; {
				changed = false
				for _, it := range latest {
					// board.py done preserves wait_kind. statusClosed only applies to legacy open rows.
					if !wanted[it.ID] || present[it.ID] || it.notCompleted() {
						continue
					}
					placer.place(&it)
					items = append(items, row(it, "done", ""))
					present[it.ID] = true
					changed = true
					if it.Goal {
						for _, id := range it.GoalSteps {
							wanted[id] = true
						}
					}
				}
			}
		}
		if r.URL.Query().Get("done") == "1" {
			seen := map[int]bool{}
			for _, it := range items {
				seen[it.ID] = true
			}
			var today []teamTaskBoardItem
			if doneSnap, _ := loadTeamTaskBoardSnapshot(dir, team.TaskBoardDoneFile); doneSnap != nil {
				for i := len(doneSnap.items) - 1; i >= 0; i-- {
					it := doneSnap.items[i]
					// Auto-pruned or archived items are not completed work; a reopened item is listed open;
					// the last line of an item is its newest close, so mark seen before skipping.
					if seen[it.ID] {
						continue
					}
					seen[it.ID] = true
					if it.notCompleted() {
						continue
					}
					if at, ok := teamTaskBoardLocal(it.DoneAt, now); ok && sameDay(at, now) {
						today = append(today, cloneTeamTaskBoardItem(it))
					}
				}
			}
			// Done items only: the open handoffs were placed with the open list above. Placed here
			// they found no open item and came back as 「未登记」 rows under the same ids, marked
			// done, which replaced the live rows on the page (it keys rows by id, #3253).
			placer.openHandoffs = nil
			for _, it := range placeTeamTaskBoard(placer, today) {
				items = append(items, row(it, "done", ""))
			}
		}
	}
	mgmtJSON(w, http.StatusOK, map[string]any{"team": eng != nil, "items": items})
}

// teamBoardChatURL: the link that opens chat ("<platform>:<id>") in its platform's client, "" when
// the platform cannot say (DSH channels open from the desktop window's channels page instead).
func teamBoardChatURL(e *Engine, chat string) string {
	plat, id, ok := strings.Cut(chatOf(chat), ":")
	if !ok || id == "" {
		return ""
	}
	if r, isResolver := e.platformForName(plat).(ChannelURLResolver); isResolver {
		return r.ChannelURL(id)
	}
	return ""
}

func sameDay(a, b time.Time) bool {
	ay, am, ad := a.Date()
	by, bm, bd := b.Date()
	return ay == by && am == bm && ad == bd
}
