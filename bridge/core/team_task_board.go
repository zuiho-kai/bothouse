package core

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/chenhg5/cc-connect/core/team"
)

// The lead's task board (contrib/gate/board.py, `board add/update/done/pause`) lives in
// <team_status_dir>/board.jsonl, one JSON object per line; finished items go to board-done.jsonl.
// The native team board renders them as one more section of each chat's board, so the item list
// shows on every platform with a BoardPoster and the script no longer posts its own pinned card
// with a platform token (#597 K9). Only open items are shown (four states, renderTeamTaskBoard);
// board-done.jsonl is read for lookups of finished items, not for the board.

type teamTaskBoardItem struct {
	ID     int    `json:"id"`
	What   string `json:"what"`
	Short  string `json:"short"` // board.py add --short / short_of: the name the board shows
	Status string `json:"status"`
	Who    string `json:"who"`
	Model  string `json:"model"`  // the model th give --model picked for this task (#2075)
	Effort string `json:"effort"` // and its reasoning effort, when given
	Where  string `json:"where"`
	At     string `json:"at"`
	// AtTS: the second the item started (epoch), written by boards that keep it (an app's own
	// board writer); "at" is only to the minute, so the page counts 用时 from AtTS when set.
	AtTS     float64 `json:"at_ts,omitempty"`
	Next     string  `json:"next"`
	NextTS   int64   `json:"next_ts"` // epoch of Next, written by board.py when set
	Paused   string  `json:"paused"`
	PauseWhy string  `json:"pause_why"`
	// Ask: the workspace's open question (th ask). The row keeps only its title and where it
	// went; the whole text is one file, <dir>/asks/<id>.md (board.py ask_save), loaded into
	// askText. The task post, the team board and the reply facts all show that one copy and none
	// cuts it (11-17 #1727: the question lived in pause_why cut to 300 runes, its options lost).
	Ask     *teamTaskAsk `json:"ask"`
	askText string
	// WaitKind: what the item waits on, written by board.py on every save of board.jsonl
	// (board.py wait_kind_of): "user", "release", "external", or "" for nothing. Flow decisions
	// read this field. nil = a row saved before the field existed; only those fall back to
	// matching the status and pause reason (teamTaskBoardLegacy*).
	WaitKind *string `json:"wait_kind"`
	// Probe: an internal probe (board add --probe). Its report and ask stay
	// in the workspace and the log, and it does not show on the board of the chat it came from.
	Probe bool `json:"probe"`
	// WaitUntil: epoch when a task paused as 「等外部：…」 (board.py wait) is handed to a workspace
	// again (team_wait_external.go retryWaitingExternal).
	WaitUntil int64 `json:"wait_until"`
	// WatchPR: pull requests watched while the item is paused as 「等外部」 (board.py wait / watch-pr).
	// PRNews: what board.py pr-events found new on them, one line with its link each; it set
	// WaitUntil to now, and the hand-back carries these lines (team_pr_events.go).
	WatchPR []string `json:"watch_pr,omitempty"`
	PRNews  []string `json:"pr_news,omitempty"`
	// WaitTask: other board items the 「等外部：」 line names (#2052); WaitNews: one line per one of them that
	// was handed back, closed or pruned — board.py set wait_until to now then (no timer, no polling).
	WaitTask []int    `json:"wait_task,omitempty"`
	WaitNews []string `json:"wait_news,omitempty"`
	// WaitEvent: board.py wait with a #编号 or a pull request and no 再看 time: only that event wakes it.
	WaitEvent bool `json:"wait_event,omitempty"`
	// DependsOn: board add --depends-on / board depends (#2619): the items this one waits for. Once
	// all of them are closed, the chat's lead is woken once to take this one on (wakeDepsReady).
	DependsOn []int `json:"depends_on,omitempty"`
	// Goal: a long-running goal (board goal / th give --goal, #2475). What holds the user's words,
	// DependsOn the current step, GoalSteps every step so far. When the step closes, wakeDepsReady
	// wakes the lead with goalStepPrompt to hand out the next step; board done ends the goal.
	Goal                bool           `json:"goal,omitempty"`
	Milestones          *milestonePlan `json:"milestones,omitempty"`
	WholeTask           bool           `json:"whole_task,omitempty"`
	ReviewAccepted      string         `json:"review_accepted_at,omitempty"`
	ClosureOriginal     string         `json:"closure_original,omitempty"`
	ClosureOriginalFile string         `json:"closure_original_file,omitempty"`
	ClosureChanges      []string       `json:"closure_changes,omitempty"`
	GoalOwner           string         `json:"goal_owner,omitempty"`
	GoalVersion         int            `json:"goal_version,omitempty"`
	UserPaused          bool           `json:"user_paused,omitempty"`
	GoalSteps           []int          `json:"goal_steps,omitempty"`
	StepGoal            int            `json:"step_goal,omitempty"`
	StepPending         bool           `json:"step_pending,omitempty"`
	SplitAnchor         int            `json:"split_anchor,omitempty"`
	// PauseReq: the workspace ran `board pause` on its own task inside its own turn (board.py
	// self_pause). Nothing was paused or parked; the turn owes a [report] (workspace_report.go).
	PauseReq string `json:"pause_req"`
	PausedBy string `json:"paused_by"`
	// Halted: someone stopped it with board pause (not an ask giving up its workspace, not a wait
	// outside); the lead is not woken to carry it on (stopWakesLead).
	Halted   bool   `json:"halted"`
	PausedAt string `json:"paused_at"`
	DoneAt   string `json:"done_at"` // board-done.jsonl: "MM-DD HH:MM", local time
	// Backlog: board.py backlog moved this item to 待办 (small fixes and non-blocking findings
	// queued behind bugs, user 2026-11-05 「任务板怎么还有一堆任务」). It stays in board.jsonl,
	// is never live work, and shows on no board but the trailing 「待办 N 件」 count; the board
	// command's `board backlog` lists it. Cleared by resume/update/returned/reject.
	Backlog    string `json:"backlog"`
	BacklogWhy string `json:"backlog_why"`
	BacklogAt  string `json:"backlog_at"`
	BacklogBy  string `json:"backlog_by"`
	// AutoPruned: board.py auto_prune moved this paused item to board-done.jsonl (the reason); not
	// work done, so it stays out of "done today" (board resume brings it back).
	AutoPruned   string          `json:"auto_pruned"`
	SupersededBy json.RawMessage `json:"superseded_by,omitempty"`
	ClosureFinal bool            `json:"closure_final,omitempty"`
	ReviewTarget int             `json:"review_target,omitempty"`
	TaskKind     string          `json:"task_kind,omitempty"`
	// Archived: board.py archive retired this obsolete or superseded item with an explicit reason;
	// like AutoPruned, it does not count as completed work.
	Archived   bool   `json:"archived,omitempty"`
	ArchiveWhy string `json:"archive_why,omitempty"`
	// SK: the chat the item was added in ("<platform>:<id>"); for a handoff, the workspace.
	SK string `json:"sk"`
	// WS: the workspace a handoff item is bound to; dropped when the item leaves it (pause).
	WS string `json:"ws"`
	// WSWas: the workspace a paused handoff item was bound to (board.py pause moves WS here).
	WSWas string `json:"ws_was"`
	// Bound: when the item was bound to WS (RFC 3339), just after the bridge recorded that handoff.
	Bound string `json:"bound"`
	// Chat: for a handoff, the chat it came from; the item also shows on that chat's board.
	Chat string `json:"chat"`
	// Ch: bare Discord channel ID, the only channel field of items written before sk existed.
	Ch string `json:"ch"`
	// ProgressAt: epoch of the workspace's last th back report (board.py progress); 0 = none yet.
	ProgressAt float64 `json:"progress_at"`
	// Card: the item's task card link (board.py link), for an item with no workspace task card.
	Card string `json:"card"`
	// Post: the item's task-forum post link (board post, written by team_task_forum.go).
	Post string `json:"post"`

	ReviewRejected string `json:"review_rejected"`
	Dispatcher     string `json:"dispatcher"`
	// Assigner: who set the task (th give, from the turn's caller identity); the final report and
	// the question call mention them (team_task_assigner.go, #988). nil on rows from before.
	Assigner *teamTaskAssigner `json:"assigner,omitempty"`
	Reviewer string `json:"reviewer"`
	// ReviewTier: "complex" sends the verification to the complex-tier role (board tier); anything
	// else, including unmarked, is simple (user 2026-11-04, 主角色代答 A+C).
	ReviewTier     string   `json:"review_tier,omitempty"`
	OriginalAuthor string   `json:"original_author,omitempty"`
	FixAuthor      string   `json:"fix_author,omitempty"`
	FixCommit      string   `json:"fix_commit,omitempty"`
	FixCommits     []string `json:"fix_commits,omitempty"`
	SwapCount      int      `json:"swap_count,omitempty"`
	SwapLimit      int      `json:"swap_limit,omitempty"`
	SwapState      string   `json:"swap_state,omitempty"`
	SwapNote       string   `json:"swap_note,omitempty"`
	SwapTarget     int      `json:"swap_target,omitempty"`
	SwapUpdatedAt  string   `json:"swap_updated_at,omitempty"`
	SwapResolvedAt string   `json:"swap_resolved_at,omitempty"`
	RelayReturns   []string `json:"relay_returns,omitempty"`
	PRBinding    *struct {
		URL      string `json:"url"`
		NoDeploy bool   `json:"no_deploy"`
		Bound    string `json:"bound"`
	} `json:"pr_binding,omitempty"`
	PRMerge map[string]string `json:"pr_merge,omitempty"`
	// ReleaseHold: board hold — saved its stop point for a central release; the watch neither
	// counts its errors nor wakes it, and the next bridge process resumes it (team_release_hold.go).
	ReleaseHold *teamReleaseHold `json:"release_hold,omitempty"`
	// AwaitDeploy: merged, waits for the central release (board merged on a deploy binding);
	// Deployed: board deployed saw it in the running build, now 待上线验收.
	AwaitDeploy  map[string]string `json:"await_deploy,omitempty"`
	Deployed     map[string]string `json:"deployed,omitempty"`
	ReturnedAt   time.Time         `json:"returned_at,omitzero"`
	reviewAfter  time.Duration
	reviewerName string
	// dispatcherName: the dispatcher's name for people (taskForumDisplayItem), "" = unknown.
	dispatcherName string
	// forumResult: the passed report the item's post remembers (taskForumPostState.Result).
	forumResult string
	// quoteWho/speakerNames: who said each 原话 line on the forum card (team_task_forum_quote.go).
	quoteWho     func(text string) string
	speakerNames map[string]string
	// Resolved by placeTeamTaskBoard, not stored.
	own    string // the chat the item is in
	parent string // for an item in a workspace: the chat the workspace belongs to
	wsName string // that workspace's name
	// wsEnded: WS has stopped working on the item's handoff (finished or paused there,
	// TeamHandoffEnded); the item waits for the lead (board done / resume) and is not live work.
	wsEnded  bool
	wsActive bool
	// wsParkedByWatch: wsEnded because the ten-minute watch nudged it, resumed it and then paused it.
	wsParkedByWatch bool
	// wsStuckWhy: watchdog/retry-exhaustion stuck reason from an open TeamHandoff; "" = none.
	wsStuckWhy string
	// idleByChat: chat key → sorted idle workspace names in that chat's pool.
	idleByChat map[string][]string
	// Internal metadata for loading externalized closure_original files.
	boardDir string
}

// notCompleted reports whether a board-done.jsonl row is an auto-pruned pause or audited archive
// rather than normally completed work.
func (it teamTaskBoardItem) notCompleted() bool {
	return it.AutoPruned != "" || it.Archived
}

// boardItemSupersededByID parses a structured superseded_by field (integer or "#N" string).
func boardItemSupersededByID(it teamTaskBoardItem) int {
	if len(it.SupersededBy) == 0 {
		return 0
	}
	var n int
	if err := json.Unmarshal(it.SupersededBy, &n); err == nil && n > 0 {
		return n
	}
	var s string
	if err := json.Unmarshal(it.SupersededBy, &s); err == nil {
		s = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(s), "#"))
		if v, err := strconv.Atoi(s); err == nil && v > 0 {
			return v
		}
	}
	return 0
}

// teamTaskAsk is a board row's reference to its stored question. To: "lead" while the chat
// channel's lead decides it (the post is not 等你 and mentions nobody), "user" once the lead
// passed it on (th ask, with Kind one of 方向/花钱/成品/权限).
type teamTaskAsk struct {
	Title string `json:"title"`
	To    string `json:"to"`
	Kind  string `json:"kind"`
}

// askTitle: the question's one-line title, "" without a stored question.
func (it teamTaskBoardItem) askTitle() string {
	if it.Ask == nil {
		return ""
	}
	return strings.TrimSpace(it.Ask.Title)
}

// readTeamTaskAsk reads the stored question of board item id, "" when there is none.
func readTeamTaskAsk(dir string, id int) string {
	b, err := os.ReadFile(filepath.Join(dir, "asks", strconv.Itoa(id)+".md"))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

// readTeamTaskBoardFile loads <dir>/<name>; a missing file or bad lines are skipped.
func readTeamTaskBoardFile(dir, name string) []teamTaskBoardItem {
	items, _ := readTeamTaskBoardFileStrict(dir, name)
	return items
}

const teamBoardMaxRowBytes = 16 << 20

// readTeamTaskBoardFileStrict loads <dir>/<name>; missing files yield nil, nil, while read/scan errors are returned.
func readTeamTaskBoardFileStrict(dir, name string) ([]teamTaskBoardItem, error) {
	snap, err := loadTeamTaskBoardSnapshot(dir, name)
	if snap == nil {
		return nil, err
	}
	return cloneTeamTaskBoardItems(snap.items), err
}

// readTeamTaskBoard loads the open items of <dir>/board.jsonl.
func readTeamTaskBoard(dir string) []teamTaskBoardItem {
	return readTeamTaskBoardFile(dir, team.TaskBoardFile)
}

// readTeamTaskBoardStrict loads open items of <dir>/board.jsonl, returning I/O or scan errors.
func readTeamTaskBoardStrict(dir string) ([]teamTaskBoardItem, error) {
	return readTeamTaskBoardFileStrict(dir, team.TaskBoardFile)
}

// Wait kinds of a board row (teamTaskBoardItem.WaitKind). board.py is the one place that decides
// them, when it saves the row; the bridge only reads the field.
const (
	teamWaitUser     = "user"     // waits on the user's answer or decision
	teamWaitRelease  = "release"  // merged, waits on the central release
	teamWaitExternal = "external" // waits on something outside (board.py wait)
	// teamWaitLead: a workspace question the chat channel's lead decides first (th ask).
	// Not 等你: nobody is mentioned until the lead passes it on (then the row waits on the user).
	teamWaitLead = "lead"
)

// waitsOn: the row waits on kind. A row without the field (saved by a board.py older than the
// field) falls back to the old text matching; that fallback goes one release after every
// installed board.py writes wait_kind (board.py rewrites every row on its next save).
func (it teamTaskBoardItem) waitsOn(kind string) bool {
	if it.WaitKind != nil && *it.WaitKind == teamWaitUser && (it.Ask == nil || it.Ask.To != teamWaitUser) {
		// Only a question the lead passed on (ask.to = user, th ask) waits on the
		// user; a row saved as user without it waits on its dispatcher, whichever board.py copy
		// saved it (board.py _user_or_lead; #1791: an older copy wrote user and the post flipped).
		return kind == teamWaitLead
	}
	return it.waitsOnRaw(kind)
}

// waitsOnRaw: the wait kind as the row stores it (wait_kind), else as an older row's text reads.
func (it teamTaskBoardItem) waitsOnRaw(kind string) bool {
	if it.WaitKind != nil {
		return *it.WaitKind == kind
	}
	switch kind {
	case teamWaitExternal:
		return it.Paused != "" && strings.HasPrefix(it.PauseWhy, team.WaitExternalWhy)
	case teamWaitUser:
		if it.Paused != "" {
			return teamTaskBoardLegacyWaitUser.MatchString(it.PauseWhy)
		}
		return teamTaskBoardLegacyStatusWaitUser.MatchString(it.Status)
	case teamWaitRelease:
		if it.Paused != "" {
			return false
		}
		_, ok := teamTaskBoardLegacyAwaitRelease(it.Status)
		return ok
	}
	return false
}

// waitsUser: the row is paused and waits on the user (th ask, 「等用户定」).
func (it teamTaskBoardItem) waitsUser() bool { return it.Paused != "" && it.waitsOn(teamWaitUser) }

// waitsAnswer: the row gave up its workspace on its own question and waits for the answer, from
// the lead or from the user. It was not stopped: the answer resumes it.
func (it teamTaskBoardItem) waitsAnswer() bool {
	return it.Paused != "" && (it.waitsOn(teamWaitUser) || it.waitsOn(teamWaitLead))
}

// statusClosed: only a row without wait_kind is still hidden by a status that starts 「完成」.
// A row saved by the current board.py is open until board done / accepted moves it to
// board-done.jsonl (#699 D: status text does not end a task).
func (it teamTaskBoardItem) statusClosed() bool {
	return it.WaitKind == nil && teamTaskBoardLegacyDone.MatchString(it.Status)
}

// releaseNote: what to show after 等发布 for a row that waits on the release.
func (it teamTaskBoardItem) releaseNote() string {
	if note, ok := teamTaskBoardLegacyAwaitRelease(it.Status); ok {
		return note
	}
	return ""
}

// Legacy text matching, only for rows without wait_kind (see waitsOn) and for the wording of
// the release note.
var (
	teamTaskBoardLegacyWaitUser       = regexp.MustCompile(`等待?用户`)
	teamTaskBoardLegacyStatusWaitUser = regexp.MustCompile(`等待?用户|待用户`)
	teamTaskBoardLegacyDone           = regexp.MustCompile(`^\s*已?完成`)
)

// teamTaskBoardLegacyAwaitRelease: the status says the item itself waits on the central release,
// and the note to show after 等发布 ("" = nothing to add). The same rule as board.py
// _status_awaits_release, which decides wait_kind; here it only serves rows without the field
// and cuts the note. The waiting word must lead, and 发布 must not be 发布会 (a meeting) or be
// followed by 后. 「随 … 集中发布 …」 counts anywhere in the sentence, and only the clause that
// says it is shown (#985 review 2).
func teamTaskBoardLegacyAwaitRelease(status string) (string, bool) {
	s := strings.TrimSpace(strings.ReplaceAll(status, "\u3000", " "))
	for _, text := range []string{s, strings.ReplaceAll(s, " ", "")} {
		m := teamTaskBoardReleaseLead.FindStringSubmatch(text)
		if m == nil {
			continue
		}
		rest := strings.TrimLeft(text[len(m[0]):], "：:，,、 ")
		if strings.HasPrefix(rest, "会") || strings.HasPrefix(rest, "后") {
			return "", false
		}
		return rest, true // rest "" = the status only says it waits: nothing to add
	}
	for _, clause := range strings.FieldsFunc(s, func(r rune) bool { return r == '，' || r == ',' || r == '；' || r == ';' || r == '。' }) {
		if !teamTaskBoardReleaseAny.MatchString(clause) || strings.Contains(clause, "发布会") {
			continue
		}
		return strings.TrimSpace(teamTaskBoardReleaseLeadPrefix.ReplaceAllString(clause, "")), true
	}
	return "", false
}

var (
	teamTaskBoardReleaseLead       = regexp.MustCompile(`^(?:等待?|待)(?:\s*(?:下次|这次|本次|下个|下轮))?\s*(?:集中|批量|统一)?\s*(?:发布|部署)`)
	teamTaskBoardReleaseLeadPrefix = regexp.MustCompile(`^(?:等待?|待)\s*(?:下次|这次|本次|下个|下轮)?\s*`)
	teamTaskBoardReleaseAny        = regexp.MustCompile(`(?:集中|批量|统一)(?:发布|部署)`)
)

// teamTaskBoardPlacer tells where items go: which chat a workspace belongs to and its name.
type teamTaskBoardPlacer struct {
	reviewerInfo func(string) (string, time.Duration)
	mainChat     string                         // for items with no chat recorded; "" = not shown
	parentOf     func(ws string) (string, bool) // workspace key → chat key
	wsName       func(ws string) string         // a workspace's name (TeamWorkspaceName); "" = not recorded
	// handoffEnded: TeamHandoffEnded (workspace, chat that handed off, bound); nil = unknown.
	handoffEnded func(ws, chat string, bound time.Time) bool
	// handoffOf: TeamHandoffOf (workspace, chat that handed off, bound); nil = unknown.
	handoffOf func(ws, chat string, bound time.Time) (TeamHandoff, bool)
	// openHandoffs: TeamOpenWorkspaceHandoffs; nil = no workspace handoff reconciliation.
	openHandoffs func() map[string]TeamHandoff
	// idleWorkspaces: TeamIdleWorkspaceNames (free workspace names in chat's pool); nil = unknown.
	idleWorkspaces func(chat string) []string
	// boardDoneIDs: the ids in board-done.jsonl; nil = unknown (only board.jsonl is consulted).
	boardDoneIDs func() map[int]bool
}

func (e *Engine) teamTaskBoardPlacer() teamTaskBoardPlacer {
	return teamTaskBoardPlacer{
		mainChat:       teamMainChat(e.dataDir),
		reviewerInfo:   e.taskReviewerInfo,
		parentOf:       e.WorkspaceParent,
		wsName:         e.TeamWorkspaceName,
		handoffEnded:   e.TeamHandoffEnded,
		handoffOf:      e.TeamHandoffOf,
		openHandoffs:   e.TeamOpenWorkspaceHandoffs,
		idleWorkspaces: e.TeamIdleWorkspaceNames,
		boardDoneIDs: func() map[int]bool {
			return boardDoneIDSet(e.teamStatusDir())
		},
	}
}

// teamHandoffStuckReason returns a short stuck reason when an open workspace handoff has
// exhausted wake/park retries or been nudged by the watchdog without subsequent th back progress.
func teamHandoffStuckReason(h TeamHandoff, progressAt float64) string {
	switch {
	case h.ParkFails > 0:
		return "看门暂停失败，待主角色处理"
	case h.Idle.Reported && !h.Idle.Returned:
		return "连续唤醒无响应，已升级主角色"
	case h.Nudged:
		ref := h.Since
		if ref.IsZero() {
			ref = h.At
		}
		if progressAt <= 0 || (!ref.IsZero() && !time.Unix(int64(progressAt), 0).After(ref)) {
			return "看门催促无进展"
		}
	}
	return ""
}

// teamMainChat: the main chat channel the setup wizard bound the roles to (conest-setup.json
// channel_id / feishu_chat_id, the same source as the wiki cron session); "" when none is
// recorded (cloud_web has no fixed channel). Not a pick among the lead's chats: that list holds
// workspaces and long-idle channels too (PR #377 review).
func teamMainChat(dataDir string) string {
	if dataDir == "" {
		return ""
	}
	st := LoadSetupState(dataDir)
	return wizardSessionKey(st.Platform, st.ChannelID, st.FeishuChatID)
}

// teamTaskBoardUnplaced: item ids already logged as not shown (no chat recorded, no main chat),
// so the 10s board loop logs each once.
var teamTaskBoardUnplaced sync.Map

// place resolves own/parent/wsName. Old items: sk, else the bare Discord channel ch; with neither
// the item shows in the main chat, or nowhere (logged once) when no main chat is recorded.
func (p teamTaskBoardPlacer) place(it *teamTaskBoardItem) {
	if p.reviewerInfo != nil {
		it.reviewerName, it.reviewAfter = p.reviewerInfo(it.Reviewer)
	}
	chat := it.Chat
	if chat != "" && !strings.Contains(chat, ":") {
		chat = "discord:" + chat // board.py writes the bare Discord channel ID, like ch
	}
	switch {
	case it.WS != "":
		it.own = chatOf(it.WS)
	case it.SK != "":
		it.own = chatOf(it.SK)
	case it.Ch != "":
		it.own = "discord:" + it.Ch
	case chat != "":
		it.own = chatOf(chat)
	default:
		it.own = p.mainChat
		if it.own == "" {
			if _, seen := teamTaskBoardUnplaced.LoadOrStore(it.ID, true); !seen {
				slog.Warn("team task board: item has no chat and no main chat is recorded; not shown", "id", it.ID, "what", it.What)
			}
			return
		}
	}
	if it.WS != "" {
		bound, _ := time.Parse(time.RFC3339Nano, it.Bound) // unparsable: zero, the chat's newest handoff
		if p.handoffOf != nil {
			if h, ok := p.handoffOf(it.WS, chat, bound); ok && teamHandoffBelongsToItem(h, *it, bound) {
				if !teamHandoffOpen(h) {
					it.wsEnded = true
					it.wsParkedByWatch = !h.Parked.IsZero() && h.Nudged && h.AutoResumed
				} else {
					it.wsActive = true
					it.wsStuckWhy = teamHandoffStuckReason(h, it.ProgressAt)
				}
			}
		} else if p.handoffEnded != nil {
			it.wsEnded = p.handoffEnded(it.WS, chat, bound)
		}
	}
	if chat != "" && chatOf(chat) != it.own {
		it.parent = chatOf(chat)
	} else if p.parentOf != nil {
		if parent, ok := p.parentOf(it.own); ok {
			it.parent = chatOf(parent)
		}
	}
	if it.parent == "" {
		if it.WSWas != "" && p.wsName != nil {
			if name := p.wsName(teamChatKey(it.WSWas)); name != "" {
				it.wsName = name
			}
		}
		return
	}
	// The name, also after the workspace was released (its chat no longer owns it; #597 G36: the
	// done row showed the internal id 「room-2·」 then).
	it.wsName = teamChannelID(it.own)
	if p.wsName != nil {
		if name := p.wsName(it.own); name != "" {
			it.wsName = name
		} else if it.WSWas != "" {
			if name := p.wsName(teamChatKey(it.WSWas)); name != "" {
				it.wsName = name
			}
		}
	}
}

// A timestamp selects a candidate handoff, not proof that it belongs to this task.
// A reused workspace can still carry a different task's closed/parked handoff.
// Even the same task may have been rebound after its previous execution ended.
func teamHandoffBelongsToItem(h TeamHandoff, it teamTaskBoardItem, bound time.Time) bool {
	if !bound.IsZero() && ((!h.Closed.IsZero() && !h.Closed.After(bound)) ||
		(!h.Parked.IsZero() && !h.Parked.After(bound))) {
		return false
	}
	// #699 design §4: a handoff is the item's by its board number only; the title fallbacks
	// (empty title, 60-rune cut, prefix match) are gone. A handoff without one belongs to no item.
	return h.Board > 0 && h.Board == it.ID
}

func placeTeamTaskBoard(p teamTaskBoardPlacer, items []teamTaskBoardItem) []teamTaskBoardItem {
	for i := range items {
		p.place(&items[i])
	}
	if p.openHandoffs != nil {
		open := p.openHandoffs()
		if len(open) > 0 {
			wsKeys := make([]string, 0, len(open))
			for wsKey := range open {
				wsKeys = append(wsKeys, wsKey)
			}
			sort.Strings(wsKeys)
			// The board is the item's one state: board.py writes board.jsonl first and only then
			// parks or closes the handoff (pause → park_workspace, done, th ask), and the bridge
			// re-reads the file within teamBoardFileCheck. A handoff that names a board item the board
			// already knows (open, paused, 待办, or in board-done) is that window, or a park that
			// failed; it must not show the item back as 在做 or add a 「未登记任务板」 row for it.
			onBoard := map[int]bool{}
			for _, it := range items {
				onBoard[it.ID] = true
			}
			var doneIDs map[int]bool
			for _, wsKey := range wsKeys {
				h := open[wsKey]
				if h.Board > 0 {
					if !onBoard[h.Board] && doneIDs == nil && p.boardDoneIDs != nil {
						doneIDs = p.boardDoneIDs()
					}
					if onBoard[h.Board] || doneIDs[h.Board] {
						continue
					}
				}
				hasLive := false
				for i := range items {
					it := &items[i]
					if it.Paused == "" && it.Backlog == "" && !it.wsEnded && (it.own == wsKey || chatOf(it.WS) == wsKey) {
						if h.Board > 0 && it.ID != h.Board {
							continue
						}
						if it.Chat != "" && h.Chat != "" && teamChatKey(it.Chat) != teamChatKey(h.Chat) {
							continue
						}
						if it.Bound != "" && !h.At.IsZero() {
							if bound, err := time.Parse(time.RFC3339Nano, it.Bound); err != nil || h.At.After(bound) {
								continue
							}
						}
						hasLive = true
						break
					}
				}
				if hasLive {
					continue
				}
				title := strings.TrimSpace(h.Title)
				if title == "" {
					if h.Board > 0 {
						title = fmt.Sprintf("工作区任务 #%d", h.Board)
					} else {
						title = "工作区任务"
					}
				}
				syn := teamTaskBoardItem{
					ID:     h.Board,
					What:   title,
					Short:  shortLabel(title, teamTaskBoardShortRunes),
					Status: "进行中（未登记任务板）",
					Who:    h.Name,
					WS:     wsKey,
					SK:     wsKey,
					Chat:   h.Chat,
				}
				if !h.At.IsZero() {
					syn.Bound = h.At.UTC().Format(time.RFC3339Nano)
					syn.At = h.At.Local().Format("01-02 15:04")
				}
				p.place(&syn)
				items = append(items, syn)
			}
		}
	}
	if p.idleWorkspaces != nil && len(items) > 0 {
		idleByChat := map[string][]string{}
		for i := range items {
			for _, c := range items[i].chats() {
				if _, ok := idleByChat[c]; !ok {
					idleByChat[c] = p.idleWorkspaces(c)
				}
			}
		}
		for i := range items {
			items[i].idleByChat = idleByChat
		}
	}
	return items
}

// shownIn: the item is on chat's board.
func (it teamTaskBoardItem) shownIn(chat string) bool {
	for _, c := range it.chats() {
		if c == chat {
			return true
		}
	}
	return false
}

// teamTaskBoardLive: chat has execution or pending verification. A returned task keeps the
// aggregate card open without claiming that its released workspace is busy. The card uses it,
// from the same placed items the section is rendered from.
func teamTaskBoardLive(items []teamTaskBoardItem, chat string, now time.Time) bool {
	for _, it := range items {
		if it.shownIn(chat) && it.Backlog == "" && (!it.ReturnedAt.IsZero() || it.Paused == "" && !it.wsEnded && !it.unowned(now)) {
			return true
		}
	}
	return false
}

// chats: the chats this item shows on (its own, and the chat its workspace belongs to). Test
// work shows only in its own chat, not on the board of the chat it came from (core/test_noise.go).
func (it teamTaskBoardItem) chats() []string {
	var out []string
	if it.own != "" {
		out = append(out, it.own)
	}
	if it.parent != "" && it.parent != it.own && !it.Probe {
		out = append(out, it.parent)
	}
	return out
}

// boardLabel: one line, no links or mentions (taskIndexLabel), not shortened.
func boardLabel(s string) string {
	if strings.TrimSpace(s) == "" {
		return "-"
	}
	return taskIndexLabel(s, len([]rune(s)))
}

// shortLabel: boardLabel cut to max runes with "…"; max < 0 = not cut, 0 = just "…".
func shortLabel(s string, max int) string {
	l := boardLabel(s)
	if max < 0 || l == "-" {
		return l
	}
	r := []rune(l)
	if len(r) <= max {
		return l
	}
	return string(r[:max]) + "…"
}

// The board shows each item in one of four states (user, 2026-10-28: 「就这样看着乱糟糟的」 — the
// free-text status went on every row): 卡住 first (user, 2026-10-25: 卡住要顶上，不能自动暂停藏起来),
// then 在做, then 等你 with a short reason taken from the item's own words; other paused items are
// only counted, and done ones are left off. The full text stays in the board command.
type teamTaskBoardState int

const (
	teamTaskStuck   teamTaskBoardState = iota // handed to a workspace, nobody reported in an hour
	teamTaskRunning                           // in work
	teamTaskWaiting                           // waits on the user (看片/拍板/答复)
	teamTaskPaused                            // paused for another reason: counted only
	teamTaskReview
	teamTaskRelease // waits on a central release: held for it (board hold) — not 卡住
	teamTaskHidden  // finished, or its workspace has ended the handoff
	// teamTaskOnHold: 在等 — paused on something with a set time or event, and the bridge carries it on
	// by itself then (等外部 with 再看, a #编号 or a pull request; 等上线). Not a stop (user 11-27:
	// 「是要更好的一个状态，不是说增加状态吗？怎么你还他妈卡了就一个状态」).
	teamTaskOnHold
)

// teamTaskHoldOverdue: how long after its time a 在等 item may still not be picked up before it is
// 卡住. The watch hands a due item on within a minute and retries every waitExternalRetryGap; three
// tries missed means nothing is carrying it.
const teamTaskHoldOverdue = 3 * waitExternalRetryGap

// teamTaskHoldWhatRunes: what a 在等 item waits on. Longer than a 等你 reason: the wait has to say
// what it is to be told from a stop (「今晚 23:00 JST 那份盘前帖」 does not fit in 20).
const teamTaskHoldWhatRunes = 30

const (
	// teamTaskBoardStuckAfter: a handoff with no th back report this long after it was bound is 卡住.
	// Source: the plan the user approved 2026-10-28 (「交出去一小时没人接」), same hour as board.py STALE_AFTER.
	teamTaskBoardStuckAfter = time.Hour
	// teamTaskBoardReasonRunes: the reason after 等你/卡住. Source: the approved plan, 「短理由（≤20 字）」.
	teamTaskBoardReasonRunes = 20
	// teamTaskBoardShortRunes: a short label (who holds an item). Source: the approved plan, 「短名（≤10 字）」.
	teamTaskBoardShortRunes = 10
	// teamTaskBoardNameRunes: an item's name where the dispatcher wrote none and it is cut from
	// the task sentence. Source: board.py SHORT_RUNES (#1732: 10 runes held only a code name).
	teamTaskBoardNameRunes = 20
)

var (
	// Same as board.py _SHORT_TAG/_SHORT_PREFIX (short_of); change both together.
	teamTaskBoardShortTag    = regexp.MustCompile(`[（(]用户点名[)）]`)
	teamTaskBoardShortPrefix = regexp.MustCompile(`^\s*(?:用户点名(?:「[^」]*」|（[^）]*）|\s*#\d+\s*\S{0,3})?[：:]|用户点名\s*|事故\s*#\d+[^：:]{0,8}[：:]|#\d+[^：:]{0,10}[：:])\s*`)
	teamTaskBoardShortCut    = regexp.MustCompile(`[：:，,；;（(]`)
	// teamTaskBoardWaitTag: the 「等用户[看片]」-style head of a waiting item's text, dropped from its reason.
	teamTaskBoardWaitTag = regexp.MustCompile(`^\s*(?:等待?用户(?:答复|确认|拍板|看片|定)?|待用户(?:定)?)(?:[\[［][^\]］]*[\]］])?\s*[：:，,]?\s*`)
)

// teamTaskBoardShort: the item's name on the board: board.py's short, else its what without
// 「用户点名：」「#N 续：」 heads, cut at an early colon or to teamTaskBoardShortRunes.
func teamTaskBoardShort(it teamTaskBoardItem) string {
	if s := strings.TrimSpace(it.Short); s != "" {
		return boardLabel(s)
	}
	s := strings.TrimSpace(teamTaskBoardShortTag.ReplaceAllString(boardLabel(it.What), ""))
	for {
		loc := teamTaskBoardShortPrefix.FindStringIndex(s)
		if loc == nil || loc[1] == 0 || loc[1] >= len(s) {
			break
		}
		s = s[loc[1]:]
	}
	if loc := teamTaskBoardShortCut.FindStringIndex(s); loc != nil {
		if n := len([]rune(s[:loc[0]])); n >= 2 && n <= teamTaskBoardNameRunes {
			return strings.TrimSpace(s[:loc[0]])
		}
	}
	r := []rune(s)
	if len(r) <= teamTaskBoardNameRunes {
		return s
	}
	return strings.TrimSpace(string(r[:teamTaskBoardNameRunes])) + "…"
}

// teamTaskBoardLocal parses a board.py "MM-DD HH:MM" local time without a year: this year, or last
// year when that is more than a day ahead (board.py _done_time).
func teamTaskBoardLocal(s string, now time.Time) (time.Time, bool) {
	at, err := time.ParseInLocation("2006-01-02 15:04", fmt.Sprintf("%d-%s", now.Year(), s), now.Location())
	if err != nil {
		return time.Time{}, false
	}
	if at.After(now.Add(24 * time.Hour)) {
		at = at.AddDate(-1, 0, 0)
	}
	return at, true
}

// teamTaskBoardLastActive: the newest of the item's th back report, last board update and binding.
func teamTaskBoardLastActive(it teamTaskBoardItem, now time.Time) time.Time {
	var last time.Time
	if it.ProgressAt > 0 {
		last = time.Unix(int64(it.ProgressAt), 0)
	}
	if at, ok := teamTaskBoardLocal(it.At, now); ok && at.After(last) {
		last = at
	}
	if b, err := time.Parse(time.RFC3339Nano, it.Bound); err == nil && b.After(last) {
		last = b
	}
	return last
}

// teamTaskBoardWorkspaceActive: the newest of a workspace item's th back report and its binding —
// what 卡住 is judged by. A lead's board edit (At) is not the workspace moving (user 2026-10-25:
// 卡住要顶上); only an item with neither falls back to At.
func teamTaskBoardWorkspaceActive(it teamTaskBoardItem, now time.Time) time.Time {
	var last time.Time
	if it.ProgressAt > 0 {
		last = time.Unix(int64(it.ProgressAt), 0)
	}
	if b, err := time.Parse(time.RFC3339Nano, it.Bound); err == nil && b.After(last) {
		last = b
	}
	if last.IsZero() {
		last, _ = teamTaskBoardLocal(it.At, now)
	}
	return last
}

// teamTaskBoardAgo: 「刚刚」「N 分钟前」「N 小时前」「N 天前」 (hours up to two days, then days).
func teamTaskBoardAgo(t, now time.Time) string {
	d := now.Sub(t)
	switch {
	case t.IsZero():
		return ""
	case d < time.Minute:
		return "刚刚"
	case d < time.Hour:
		return fmt.Sprintf("%d 分钟前", int(d/time.Minute))
	case d < 2*24*time.Hour:
		return fmt.Sprintf("%d 小时前", int(d/time.Hour))
	}
	return fmt.Sprintf("%d 天前", int(d/(24*time.Hour)))
}

// teamTaskBoardReason: the start of the item's own words, ≤ teamTaskBoardReasonRunes, with a
// leading 「等用户[看片]」 dropped; "" when nothing is left.
func teamTaskBoardReason(texts ...string) string {
	for _, t := range texts {
		t = strings.TrimSpace(teamTaskBoardWaitTag.ReplaceAllString(boardLabel(t), ""))
		if t == "" || t == "-" {
			continue
		}
		return shortLabel(t, teamTaskBoardReasonRunes)
	}
	return ""
}

// teamTaskBoardHumanStatus: the status a person wrote; "" for what the bridge fills in itself
// (「已交接」, 「在做：<工具步骤>」, team_board_progress.go). The step a workspace was on when it
// asked is not why the item waits (11-16: five posts said 「等你：在做：Bash …」).
func teamTaskBoardHumanStatus(status string) string {
	st := strings.TrimSpace(boardLabel(status))
	if st == "-" || st == boardHandedOff || strings.HasPrefix(st, boardStartedNoStep[:len("在做：")]) {
		return ""
	}
	return st
}

// teamTaskBoardOwnerPlaceholder: 「谁」 words that name nobody (board.py writes 待接手 for an unowned item).
var teamTaskBoardOwnerPlaceholder = regexp.MustCompile(`^(?:待接手|待安排|待定|没人|无人|无|-|—)$`)

// teamTaskBoardOwner: the item's owner as shown on the card, "" when 「谁」 is empty or a placeholder.
func teamTaskBoardOwner(who string) string {
	who = strings.TrimSpace(who)
	if who == "" || teamTaskBoardOwnerPlaceholder.MatchString(who) {
		return ""
	}
	return shortLabel(who, teamTaskBoardShortRunes)
}

// teamTaskBoardStateOf: the item's state and the text after it (reason or age).
func teamTaskBoardStateOf(it teamTaskBoardItem, now time.Time) (teamTaskBoardState, string) {
	switch {
	case it.Backlog != "":
		// 待办（board backlog）：主板不列，只在末尾计件（teamTaskBoardBacklogLine）。放在最前：挪进待办就是
		// 主动排后，既不算交回待验收，也不算暂停。
		return teamTaskHidden, ""
	case it.AwaitDeploy != nil && it.Paused == "":
		return teamTaskRelease, "已合并，等上线"
	// Paused before returned: board.py clears paused when a workspace returns, so an item with both
	// was paused after it came back (reassigned, shelved). It no longer waits on a reviewer and must
	// not hang as 「没人验收」 (user, 2026-11-08: 「为什么做不到及时更新置顶卡片」; #181 paused a minute
	// after its return showed 没人验收 for three days).
	case it.Paused != "":
		if it.waitsUser() {
			if title := it.askTitle(); title != "" {
				return teamTaskWaiting, title // the stored question's own title, not a cut of its text
			}
			return teamTaskWaiting, teamTaskBoardReason(it.PauseWhy, teamTaskBoardHumanStatus(it.Status))
		}
		if it.AwaitDeploy != nil {
			return teamTaskRelease, "已合并，等上线"
		}
		if state, note, ok := teamTaskBoardHold(it, now); ok {
			return state, note
		}
		return teamTaskPaused, ""
	case it.StepPending:
		return teamTaskOnHold, it.Status
	case !it.ReturnedAt.IsZero():
		return teamTaskReview, taskReviewNote(it, now)
	// A closing status wins over the release wording: 「已完成，等发布」/「完成后等发布」 say the item
	// is done and only mention the release (before this the first counted as 交出没人接, the second
	// was already hidden — #985 review 1). Same words as board.py CLOSED_RE.
	case it.statusClosed():
		return teamTaskHidden, ""
	case it.ReleaseHold != nil:
		return teamTaskRelease, "为发布暂停"
	case it.waitsOn(teamWaitRelease):
		// Hand-written 「等发布…」/「随集中发布上线…」 status: waits on the release, not 卡住.
		if note := teamTaskBoardReason(it.releaseNote()); note != "" {
			return teamTaskRelease, note
		}
		return teamTaskRelease, ""
	case it.waitsOn(teamWaitUser):
		return teamTaskWaiting, teamTaskBoardReason(it.Status)
	case it.wsEnded:
		// Releasing an execution workspace is not acceptance of its still-open board item.
		if it.wsParkedByWatch {
			why := "催过、重启过还是没动静，看门把它暂停了"
			if s := strings.TrimSpace(it.Status); s != "" && s != boardHandedOff && !strings.Contains(s, "{") {
				why += "；停前" + s
			}
			return teamTaskPaused, why
		}
		return teamTaskPaused, "工作区已释放，任务暂停"
	case it.wsStuckWhy != "":
		return teamTaskStuck, it.wsStuckWhy
	}
	last := teamTaskBoardLastActive(it, now)
	if it.unowned(now) {
		return teamTaskStuck, fmt.Sprintf("%s起没人在做", teamTaskBoardAgo(last, now))
	}
	if it.WS != "" {
		last = teamTaskBoardWorkspaceActive(it, now)
	}
	if it.WS != "" && !last.IsZero() && now.Sub(last) >= teamTaskBoardStuckAfter {
		hours := int(now.Sub(last) / time.Hour)
		if it.ProgressAt == 0 {
			return teamTaskStuck, fmt.Sprintf("交出 %d 小时没人接", hours)
		}
		return teamTaskStuck, fmt.Sprintf("%d 小时无进展", hours)
	}
	return teamTaskRunning, teamTaskBoardAgo(last, now)
}

// teamTaskUnownedAfter: an open item in no workspace with no update this long has nobody on it.
// Source: board.py PRUNE_IDLE_DEFAULT_H, the same day after which a paused item counts as idle.
const teamTaskUnownedAfter = 24 * time.Hour

// idleWithoutWorkspace reports whether an open non-workspace item (not paused, backlog, returned,
// goal, or waiting on user/release) has had no activity for at least teamTaskUnownedAfter.
func (it teamTaskBoardItem) idleWithoutWorkspace(now time.Time) bool {
	if it.WS != "" || it.Paused != "" || it.Backlog != "" || !it.ReturnedAt.IsZero() || it.ReleaseHold != nil ||
		it.AwaitDeploy != nil || it.Goal || it.waitsOn(teamWaitUser) || it.waitsOn(teamWaitRelease) {
		return false
	}
	last := teamTaskBoardLastActive(it, now)
	return !last.IsZero() && now.Sub(last) >= teamTaskUnownedAfter
}

// unowned: open on the board, but in no workspace and not touched for a day (#2486). The watch and
// the one-hour 卡住 rule only look at items in a workspace, so such a row read 「在做」 for a month
// (#1187, 11-07) and, counted as live, kept its chat's keep-running wake from ever firing. A goal
// and an item waiting on its prerequisites have their own wake (wakeDepsReady).
func (it teamTaskBoardItem) unowned(now time.Time) bool {
	return len(it.DependsOn) == 0 && it.idleWithoutWorkspace(now)
}

// teamTaskBoardHold: a paused item that waits on something with a set time or event, and what it
// waits on and when it carries on. Past its time and still not picked up it is 卡住, not 在等 (a
// wait nobody carries on must not read as fine). ok=false: a real pause — nothing set to carry it on.
func teamTaskBoardHold(it teamTaskBoardItem, now time.Time) (teamTaskBoardState, string, bool) {
	what := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(it.PauseWhy), team.WaitExternalWhy))
	what = shortLabel(teamTaskBoardWaitTag.ReplaceAllString(what, ""), teamTaskHoldWhatRunes)
	join := func(parts ...string) string {
		var out []string
		for _, p := range parts {
			if p != "" {
				out = append(out, p)
			}
		}
		return strings.Join(out, " · ")
	}
	if it.waitingExternal() {
		switch {
		case it.WaitUntil > 0:
			due := time.Unix(it.WaitUntil, 0)
			if now.Sub(due) >= teamTaskHoldOverdue {
				return teamTaskStuck, "约好 " + teamTaskBoardClock(due, now) + " 接着做，到点没接上", true
			}
			if len(it.WaitNews) > 0 || len(it.PRNews) > 0 || !due.After(now) {
				return teamTaskOnHold, join(what, "等到了，马上接着做"), true
			}
			return teamTaskOnHold, join(what, teamTaskBoardClock(due, now)+" 自己接着做"), true
		case len(it.WaitTask) > 0:
			refs := make([]string, len(it.WaitTask))
			for i, id := range it.WaitTask {
				refs[i] = "#" + strconv.Itoa(id)
			}
			return teamTaskOnHold, join(what, strings.Join(refs, "、")+" 交回就接着做"), true
		case len(it.WatchPR) > 0:
			return teamTaskOnHold, join(what, "合并请求有动静就接着做"), true
		}
		return 0, "", false
	}
	if teamTaskBoardPauseAwaitsDeploy.MatchString(strings.TrimSpace(it.PauseWhy)) {
		// 「等 12:00 整点装上线后复验」: once a newer bridge has run that long, the deploy came and nobody went on.
		if at, ok := teamTaskTableAsked(it, now); ok && StartTime.After(at) && now.Sub(StartTime) >= teamTaskHoldOverdue {
			return teamTaskStuck, "上线了，没接着复验", true
		}
		return teamTaskRelease, shortLabel(strings.TrimSpace(it.PauseWhy), teamTaskHoldWhatRunes), true
	}
	return 0, "", false
}

// teamTaskBoardPauseAwaitsDeploy: a pause reason that waits on the bridge going live (「等 12:00 整点装上线后复验」,
// 「等发布后验」), not a stop.
var teamTaskBoardPauseAwaitsDeploy = regexp.MustCompile(`^等待?[^，,；;。]{0,16}?(?:装上线|上线|发布|部署|重启)`)

// teamTaskBoardClock: 「23:14」 today, 「11-28 10:04」 another day.
func teamTaskBoardClock(t, now time.Time) string {
	t = t.In(now.Location())
	if y1, m1, d1 := t.Date(); y1 == now.Year() && m1 == now.Month() && d1 == now.Day() {
		return t.Format("15:04")
	}
	return t.Format("01-02 15:04")
}

// Reuse board.py's explicit merge notation. Consolidation is a view: pending review,
// rejection, and source records remain intact. A missing/foreign target or a cycle
// must not hide the only visible copy of unfinished work; user decisions stay visible.
var teamTaskBoardMergeRef = regexp.MustCompile(`并入(?:主线)?\s*#(\d+)`)

func teamTaskBoardDisplayItems(items []teamTaskBoardItem, chat string, now time.Time) []teamTaskBoardItem {
	byID := make(map[int]teamTaskBoardItem)
	for _, it := range items {
		if state, _ := teamTaskBoardStateOf(it, now); it.shownIn(chat) && state != teamTaskHidden {
			byID[it.ID] = it
		}
	}
	var out []teamTaskBoardItem
	for _, it := range items {
		if !it.shownIn(chat) {
			continue
		}
		current := it
		seen := map[int]bool{it.ID: true}
		merged := false
		for current.Paused != "" && !current.waitsAnswer() && !teamOtherQuiet.MatchString(current.Status) {
			ref := teamTaskBoardMergeRef.FindStringSubmatch(current.PauseWhy + " " + current.Status)
			if ref == nil {
				break
			}
			id, err := strconv.Atoi(ref[1])
			target, ok := byID[id]
			if err != nil || !ok || seen[id] {
				merged = false
				break
			}
			seen[id] = true
			current, merged = target, true
		}
		if !merged {
			out = append(out, it)
		}
	}
	return out
}

// teamTaskBoardMarks: the row mark of each listed state.
var teamTaskBoardMarks = map[teamTaskBoardState]string{teamTaskStuck: "⚠", teamTaskRunning: "▶", teamTaskWaiting: "⏸", teamTaskReview: "🟡", teamTaskPaused: "⏸", teamTaskRelease: "📦", teamTaskOnHold: "⏳"}

// teamTaskBoardNames: the state's word on the board.
var teamTaskBoardNames = map[teamTaskBoardState]string{teamTaskStuck: "卡住", teamTaskRunning: "在做", teamTaskWaiting: "等你", teamTaskReview: "待验收", teamTaskPaused: "暂停", teamTaskRelease: "等发布", teamTaskOnHold: "在等"}

// teamTaskBoardItemVisible matches board.py visible_here isolation rules for a rendered board.
func teamTaskBoardItemVisible(it teamTaskBoardItem, chat, bot string, iso *ChannelIsolator) bool {
	if !it.shownIn(chat) {
		return false
	}
	if iso == nil || len(iso.rules) == 0 {
		return true
	}
	if bot != "" && iso.IsItemDenied(bot, it.Chat, it.WS, it.Ch) {
		return false
	}
	if iso.IsItemDenied("", it.Chat, it.WS, it.Ch) {
		owner := normIsoChat(it.Chat)
		if owner == "" && strings.TrimSpace(it.Ch) != "" {
			owner = "discord:" + strings.TrimSpace(it.Ch)
		}
		ws := normIsoChat(it.WS)
		target := normIsoChat(chat)
		if target != owner && (ws == "" || target != ws) {
			return false
		}
	}
	return true
}

// teamTaskBoardBacklogCount: chat's items that board.py moved to 待办. They are not rows on any
// board: a board ends with 「待办 N 件」 instead, and `board backlog` lists them (user, 2026-11-05:
// 「任务板怎么还有一堆任务」 — 排在 bug 后面的小问题不该和在做的活挤在一起).
func teamTaskBoardBacklogCount(items []teamTaskBoardItem, chat string) int {
	return teamTaskBoardBacklogCountFor(items, chat, "", nil)
}

func teamTaskBoardBacklogCountFor(items []teamTaskBoardItem, chat, bot string, iso *ChannelIsolator) int {
	n := 0
	for _, it := range items {
		if it.Backlog != "" && teamTaskBoardItemVisible(it, chat, bot, iso) {
			n++
		}
	}
	return n
}

// teamTaskBoardBacklogLine: 「待办 N 件（board backlog 看）」, "" when the chat has none.
func teamTaskBoardBacklogLine(items []teamTaskBoardItem, chat string) string {
	return teamTaskBoardBacklogLineFor(items, chat, "", nil)
}

func teamTaskBoardBacklogLineFor(items []teamTaskBoardItem, chat, bot string, iso *ChannelIsolator) string {
	if n := teamTaskBoardBacklogCountFor(items, chat, bot, iso); n > 0 {
		return fmt.Sprintf("待办 %d 件（board backlog 看）", n)
	}
	return ""
}

// The chat channel's pinned task table (user, 2026-10-30: 「打开任务表一眼知道有几件事、每件在干什么、
// 哪件等你；点开一件能看到它一步步在做什么」; rows trimmed 2026-11-01: 「信息太杂乱了 不知道在说些什么
// 我只想知道有哪些工作在干，干了多久 什么工作区之类的」; A+B workspace alignment 2026-11-01:
// 「其实还是不太好 看不出哪个工作区在干啥」「ab结合下 在a也显示 忙的亮绿点、刚交回待核对的亮黄点」):
//
//	📋 任务表（11-01 12:20 更新）
//	**等你看 1**
//	  · [全双工权限卡回复稿](post) · 等了 2小时
//	**工作区 2**（空闲 3 个）
//	  🟢 工作区1 · [任务板重构PR](post) · 已做 25分钟
//	  🟡 工作区2 · [QQ断线修复](post) · 已交回待核对
//	  🟢 工作区4 · [搁置盘点](post) · 已做 15分钟
//	**待安排 1**
//	  · [强制汇报](post)
//	（另有 4 件搁置，超过一天没动或已暂停）
//
// The table is the directory, each item's forum post is the page: the item's name on every row
// links to its post (user, 2026-11-16: 「置顶的那个设计 直接让fable拍板」; the old 「→点进去」 used the
// workspace's newest task card, which for an older item is another item's card).
// Workspace rows put the workspace name and status dot (🟢 busy, 🟡 handed back awaiting check)
// at the start of the line, sorted by workspace number; progress words stay in the workspace.
// An open item no workspace is working on is 待安排. 搁置 (paused for another reason, or no
// activity for a day) is only counted; done items are left off. 卡住 is a busy row that says so.
const (
	teamTaskTableHead = "📋 任务表"
	// teamTaskTableShelveAfter: an item with no activity this long is 搁置. Source: the approved plan, 「超一天没动自动进搁置」.
	teamTaskTableShelveAfter = 24 * time.Hour
)

// teamTaskTableHeader: the table's first line with the day and time it last changed (an unchanged
// table keeps its header for days, so the time alone read as today's).
func teamTaskTableHeader(at time.Time) string {
	return teamTaskTableHead + "（" + at.Format("01-02 15:04") + " 更新）"
}

// teamTaskTableBody: the table without its first line.
func teamTaskTableBody(content string) string {
	if !strings.HasPrefix(content, teamTaskTableHead) {
		return ""
	}
	_, body, _ := strings.Cut(content, "\n")
	return body
}

// teamTaskItemCard: the task card that belongs to it: for a workspace handoff, the newest listed card
// in that workspace since it was bound; else none. Placed items only.
func teamTaskItemCard(it teamTaskBoardItem, links []teamTaskLink) *teamTaskLink {
	if it.WS == "" {
		return nil
	}
	bound, _ := time.Parse(time.RFC3339Nano, it.Bound)
	var best *teamTaskLink
	for i := range links {
		l := &links[i]
		if chatOf(l.SessionKey) != it.own || l.UpdatedAt.Before(bound) {
			continue
		}
		if best == nil || l.UpdatedAt.After(best.UpdatedAt) {
			best = l
		}
	}
	return best
}

// teamTaskTableSpan: how long since t, as 「25分钟」「1小时20分钟」「5小时」「3天」; "" for a zero t.
func teamTaskTableSpan(t, now time.Time) string {
	if t.IsZero() {
		return ""
	}
	d := now.Sub(t)
	switch {
	case d < time.Minute:
		return "不到1分钟"
	case d < time.Hour:
		return fmt.Sprintf("%d分钟", int(d/time.Minute))
	case d < 2*time.Hour:
		if m := int(d % time.Hour / time.Minute); m > 0 {
			return fmt.Sprintf("1小时%d分钟", m)
		}
		return "1小时"
	case d < 2*24*time.Hour:
		return fmt.Sprintf("%d小时", int(d/time.Hour))
	}
	return fmt.Sprintf("%d天", int(d/(24*time.Hour)))
}

// teamTaskTableSince: when the item's current stretch began: its binding to the workspace for a
// handoff (kept while it is paused there), else the time it was paused (a question to the user), else its last board update.
func teamTaskTableSince(it teamTaskBoardItem, now time.Time) time.Time {
	if b, err := time.Parse(time.RFC3339Nano, it.Bound); err == nil {
		return b
	}
	if at, ok := teamTaskBoardLocal(it.Paused, now); ok {
		return at
	}
	at, _ := teamTaskBoardLocal(it.At, now)
	return at
}

// teamTaskTableAsked: when a paused item started waiting on the user — board.py pause's paused_at
// (RFC 3339), else its paused ("MM-DD HH:MM" local); false when it is not paused.
func teamTaskTableAsked(it teamTaskBoardItem, now time.Time) (time.Time, bool) {
	if it.Paused == "" {
		return time.Time{}, false
	}
	if at, err := time.Parse(time.RFC3339Nano, it.PausedAt); err == nil {
		return at, true
	}
	return teamTaskBoardLocal(it.Paused, now)
}

// teamTaskTableRowURL returns the safe URL a pinned table row links to, or "": the item's forum
// post, else the card recorded on the item itself (board link), else card — the workspace task
// card, which the caller passes only when it is this item's own (teamTaskTableOwnCard).
func teamTaskTableRowURL(it teamTaskBoardItem, card *teamTaskLink) string {
	urls := []string{it.Post, it.Card}
	if card != nil {
		urls = append(urls, card.ThreadURL, card.URL)
	}
	for _, url := range urls {
		if url != "" && safeTaskURL(url) {
			return url
		}
	}
	return ""
}

// teamTaskTableOwnCard: card when it is the item's own task card, else nil. A workspace's newest
// card belongs to the item bound there last and still worked on there; for any other item it is a
// later item's card (2026-11-16: 「五PR复验」 and 「外壳需求清单」 both linked to a third item).
func teamTaskTableOwnCard(it teamTaskBoardItem, card *teamTaskLink, newestBound map[string]time.Time) *teamTaskLink {
	bound, err := time.Parse(time.RFC3339Nano, it.Bound)
	if card == nil || err != nil || it.wsEnded || !bound.Equal(newestBound[it.WS]) {
		return nil
	}
	return card
}

// teamTaskTableLinked: the row's item name, as a link to url when there is one.
func teamTaskTableLinked(short, url string) string {
	if url == "" {
		return short
	}
	return "[" + strings.NewReplacer("[", "［", "]", "］").Replace(short) + "](" + url + ")"
}

// teamTaskTableIdleSuffix: 「（空闲 3 个）」 — how many idle workspaces the chat has, not counting
// those shown in the table's workspace rows; "" for none. Their names are not listed: the heading
// is about the busy ones (2026-11-16: eight names took most of the line).
func teamTaskTableIdleSuffix(idle []string, used map[string]bool) string {
	n := 0
	for _, name := range idle {
		if name = boardLabel(name); name != "" && name != "-" && !used[name] {
			n++
		}
	}
	if n == 0 {
		return ""
	}
	return fmt.Sprintf("（空闲 %d 个）", n)
}

// renderTeamTaskTable renders the table body (no header line) for chat, "" when the chat has no
// open item. links: the task cards (readTeamFiles' Tasks), for a row's activity time and, when the
// item has no forum post, its link.
func renderTeamTaskTable(items []teamTaskBoardItem, links []teamTaskLink, chat string, now time.Time) string {
	return renderTeamTaskTableFor(items, links, chat, "", nil, now, true)
}

// renderTeamTaskTableAsks: the table with each 等你看 row's stored question below it in full
// (fullAsks), or with only its title on the row. The caller falls back to titles when the whole
// table does not fit one post: a question is shown whole or named with its post link, never cut.
func renderTeamTaskTableAsks(items []teamTaskBoardItem, links []teamTaskLink, chat string, now time.Time, fullAsks bool) string {
	return renderTeamTaskTableFor(items, links, chat, "", nil, now, fullAsks)
}

func renderTeamTaskTableFor(items []teamTaskBoardItem, links []teamTaskLink, chat, bot string, iso *ChannelIsolator, now time.Time, fullAsks bool) string {
	backlog := teamTaskBoardBacklogLineFor(items, chat, bot, iso)
	newestBound := map[string]time.Time{} // workspace → its newest binding, over every chat's items
	for _, it := range items {
		if b, err := time.Parse(time.RFC3339Nano, it.Bound); err == nil && it.WS != "" && b.After(newestBound[it.WS]) {
			newestBound[it.WS] = b
		}
	}
	items = teamTaskBoardDisplayItems(items, chat, now)
	type wsRow struct {
		where string
		ended bool
		line  string
	}
	type runRow struct {
		where, short, span string
		last, bound        time.Time
		stuck              bool
	}
	var waiting, idle, release, hold []string
	var wsRows []wsRow
	var running []runRow
	liveBound := map[string]time.Time{}
	usedWS := map[string]bool{}
	var idlePool []string
	shelved, open := 0, 0
	for _, it := range items {
		if !it.shownIn(chat) {
			continue
		}
		if idlePool == nil && it.idleByChat != nil {
			idlePool = it.idleByChat[chat]
		}
		state, stateNote := teamTaskBoardStateOf(it, now)
		if state == teamTaskHidden {
			continue
		}
		open++
		last := teamTaskBoardLastActive(it, now)
		card := teamTaskItemCard(it, links)
		if card != nil && card.UpdatedAt.After(last) {
			last = card.UpdatedAt
		}
		if state == teamTaskPaused && !it.wsEnded && it.ReviewRejected == "" && it.ReturnedAt.IsZero() || (state != teamTaskStuck && state != teamTaskWaiting && state != teamTaskReview && state != teamTaskRelease && state != teamTaskOnHold && it.ReviewRejected == "" && !it.wsEnded && !last.IsZero() && now.Sub(last) >= teamTaskTableShelveAfter) {
			shelved++
			continue
		}
		var where string
		if (it.parent == chat && it.own != chat || it.wsEnded || state == teamTaskReview) && it.wsName != "" {
			where = boardLabel(it.wsName)
		}
		url := teamTaskTableRowURL(it, teamTaskTableOwnCard(it, card, newestBound))
		short := teamTaskTableLinked(teamTaskBoardShort(it), url)
		span := teamTaskTableSpan(teamTaskTableSince(it, now), now)
		switch {
		case state == teamTaskRelease:
			parts := []string{short}
			if where != "" {
				parts = []string{where, short}
			}
			if stateNote != "" {
				parts = append(parts, stateNote) // no dangling 「· 」 when there is nothing to say
			}
			release = append(release, "  📦 "+strings.Join(parts, " · "))
		case state == teamTaskOnHold:
			// 在等: what it waits on and when it carries on by itself.
			hold = append(hold, "  ⏳ "+short+" · "+stateNote)
		case state == teamTaskStuck && it.Paused != "":
			// a 在等 past its time that nobody picked up: 卡住 with the other rows that need someone
			wsRows = append(wsRows, wsRow{ended: true, line: "  ⚠ " + short + " · " + stateNote + " · 卡住"})
		case state == teamTaskPaused:
			note := "暂停"
			if it.ReviewRejected != "" {
				note += " · " + teamTaskBoardReason(it.Status, it.ReviewRejected, it.PauseWhy)
			}
			parts := []string{short, note}
			if where != "" {
				parts = []string{where, short, note}
			}
			if strings.TrimSpace(it.Who) != "" {
				parts = append(parts, shortLabel(it.Who, teamTaskBoardShortRunes))
			}
			wsRows = append(wsRows, wsRow{where: where, ended: true, line: "  ⏸ " + strings.Join(parts, " · ")})
		case state == teamTaskReview:
			// The workspace handed it back; the lead still has to check it (not acceptance).
			note := taskReviewNote(it, now)
			mark := "🟡 "
			if taskReviewOverdue(it, now) {
				mark = "⚠ "
			}
			parts := []string{short, note}
			if where != "" {
				parts = []string{where, short, note}
			}
			wsRows = append(wsRows, wsRow{where: where, ended: true, line: "  " + mark + strings.Join(parts, " · ")})
		case state == teamTaskWaiting:
			parts := []string{short}
			if at, ok := teamTaskTableAsked(it, now); ok {
				span = teamTaskTableSpan(at, now) // 等了 X: since the question, not since the handoff
			}
			if it.askText != "" && !fullAsks && it.askTitle() != "" {
				parts = append(parts, it.askTitle())
			}
			if span != "" {
				parts = append(parts, "等了 "+span)
			}
			row := "  · " + strings.Join(parts, " · ")
			if it.askText != "" && fullAsks {
				row += "\n> " + strings.ReplaceAll(it.askText, "\n", "\n> ")
			}
			waiting = append(waiting, row)
		case where == "" && teamTaskBoardOwner(it.Who) != "":
			// Named owner outside a bound workspace (「肥鱼（409续办）」): someone is on it, so it is
			// not 待安排 (same report as above, 「找bug一路」 listed as 待安排).
			parts := []string{short, teamTaskBoardOwner(it.Who)}
			if span != "" {
				parts = append(parts, "已做 "+span)
			}
			wsRows = append(wsRows, wsRow{line: "  ▶ " + strings.Join(parts, " · ")})
		case where == "":
			row := "  · " + short
			if strings.TrimSpace(it.Who) != "" {
				row += " · " + shortLabel(it.Who, teamTaskBoardShortRunes)
			}
			idle = append(idle, row)
		default:
			usedWS[where] = true
			bound, _ := time.Parse(time.RFC3339Nano, it.Bound)
			if bound.After(liveBound[where]) {
				liveBound[where] = bound
			}
			// 上次进展 and 卡住 on a workspace row: the workspace's own reports and card, not a lead's edit.
			wsLast := teamTaskBoardWorkspaceActive(it, now)
			if card != nil && card.UpdatedAt.After(wsLast) {
				wsLast = card.UpdatedAt
			}
			if m := strings.TrimSpace(it.Model + " " + it.Effort); m != "" {
				short += " · " + m // #2075: which model this task runs on, to check against the handoff
			}
			running = append(running, runRow{where: where, short: short, span: span,
				last: wsLast, bound: bound, stuck: state == teamTaskStuck || !wsLast.IsZero() && now.Sub(wsLast) >= teamTaskBoardStuckAfter})
		}
	}
	if open == 0 {
		return "" // only 待办 here: 待办 never keeps a board of its own
	}
	// A workspace does one thing at a time: only its newest bound item is 🟢. The others, and any
	// item with no progress for teamTaskBoardStuckAfter, show when they last moved instead of
	// 「已做」 since binding (user, 2026-11-02: 「这种已做很久的怎么回事」).
	for _, r := range running {
		var parts []string
		mark, ended := "  🟢 ", false
		switch {
		case r.stuck || !r.bound.Equal(liveBound[r.where]):
			mark, ended = "  ⚠ ", true
			parts = []string{r.where, r.short}
			if ago := teamTaskTableSpan(r.last, now); ago != "" {
				parts = append(parts, "上次进展 "+ago+"前")
			}
			if r.stuck {
				parts = append(parts, "卡住")
			} else {
				parts = append(parts, "没在跑")
			}
		default:
			parts = []string{r.where, r.short}
			if r.span != "" {
				parts = append(parts, "已做 "+r.span)
			}
		}
		wsRows = append(wsRows, wsRow{where: r.where, ended: ended, line: mark + strings.Join(parts, " · ")})
	}
	sort.SliceStable(wsRows, func(i, j int) bool {
		ni, nj := teamWorkspaceNum(wsRows[i].where), teamWorkspaceNum(wsRows[j].where)
		if (ni > 0) != (nj > 0) {
			return ni > 0
		}
		if ni != nj {
			return ni < nj
		}
		if (wsRows[i].where != "") != (wsRows[j].where != "") {
			return wsRows[i].where != ""
		}
		if wsRows[i].where != wsRows[j].where {
			return wsRows[i].where < wsRows[j].where
		}
		if wsRows[i].ended != wsRows[j].ended {
			return !wsRows[i].ended
		}
		return false
	})
	var lines []string
	if len(waiting) > 0 {
		lines = append(lines, fmt.Sprintf("**等你看 %d**", len(waiting)))
		lines = append(lines, waiting...)
	}
	if len(wsRows) > 0 {
		header := fmt.Sprintf("**待处理 %d**", len(wsRows))
		if len(usedWS) > 0 {
			header = fmt.Sprintf("**工作区 %d**", len(usedWS))
		}
		lines = append(lines, header+teamTaskTableIdleSuffix(idlePool, usedWS))
		for _, r := range wsRows {
			lines = append(lines, r.line)
		}
	}
	if len(hold) > 0 {
		lines = append(lines, fmt.Sprintf("**在等 %d**（到点自己接着做）", len(hold)))
		lines = append(lines, hold...)
	}
	if len(release) > 0 {
		lines = append(lines, fmt.Sprintf("**等发布 %d**", len(release)))
		lines = append(lines, release...)
	}
	if len(idle) > 0 {
		lines = append(lines, fmt.Sprintf("**待安排 %d**", len(idle)))
		lines = append(lines, idle...)
	}
	if len(lines) == 0 {
		lines = append(lines, "现在没有在做或等你看的")
	}
	if shelved > 0 {
		lines = append(lines, fmt.Sprintf("（另有 %d 件搁置，超过一天没动或已暂停）", shelved))
	}
	if backlog != "" {
		lines = append(lines, backlog)
	}
	return strings.Join(lines, "\n")
}

// renderWorkspaceTaskBoardFit: a workspace's board answers only 「这里在干什么」: its own items one
// per line (卡住, 在做, 等你), paused ones counted. Nothing from other channels (user, 2026-10-28:
// 「不应该挂到其他频道，其他频道自己收敛」). "" when nothing to show.
func renderWorkspaceTaskBoardFit(items []teamTaskBoardItem, chat string, now time.Time, budget int) string {
	return renderWorkspaceTaskBoardFitFor(items, chat, "", nil, now, budget)
}

func renderWorkspaceTaskBoardFitFor(items []teamTaskBoardItem, chat, bot string, iso *ChannelIsolator, now time.Time, budget int) string {
	backlog := teamTaskBoardBacklogLineFor(items, chat, bot, iso)
	items = teamTaskBoardDisplayItems(items, chat, now)
	rows := map[teamTaskBoardState][]string{}
	paused := 0
	for _, it := range items {
		// An ended execution awaits the lead on the parent table, not in a reused workspace.
		if !it.shownIn(chat) || it.wsEnded {
			continue
		}
		switch st, note := teamTaskBoardStateOf(it, now); st {
		case teamTaskPaused:
			if !it.ReturnedAt.IsZero() {
				// Returned then paused: its handback stays in view, marked paused.
				rows[st] = append(rows[st], teamTaskBoardMarks[st]+" "+teamTaskBoardShort(it)+" · "+teamTaskBoardNames[st])
				break
			}
			paused++
		case teamTaskHidden:
		default:
			line := teamTaskBoardMarks[st] + " " + teamTaskBoardShort(it) + " · " + teamTaskBoardNames[st]
			if note != "" {
				line += " · " + note
			}
			rows[st] = append(rows[st], line)
		}
	}
	if len(rows) == 0 {
		return "" // only paused or 待办 items here: no board (paused items alone never kept one either)
	}
	lines := []string{"**这里在做**"}
	for _, st := range []teamTaskBoardState{teamTaskStuck, teamTaskReview, teamTaskRelease, teamTaskRunning, teamTaskWaiting, teamTaskOnHold, teamTaskPaused} {
		lines = append(lines, rows[st]...)
	}
	if paused > 0 {
		lines = append(lines, fmt.Sprintf("暂停 %d 件（已收起）", paused))
	}
	if backlog != "" {
		lines = append(lines, backlog)
	}
	return cutTeamBoardLines(strings.Join(lines, "\n"), budget, "")
}

// teamOtherQuiet: statuses of items not in work, kept off 「其他频道」 (完成, 等用户看片/拍板).
var teamOtherQuiet = regexp.MustCompile(`^完成|等待?用户|待用户`)

// teamChatRef: how a board names another channel (a chat key or session key): on Discord the
// channel mention <#id>, which shows as a clickable 「#频道名」; elsewhere #name (the channel name
// the status file recorded), else #id.
func teamChatRef(chat, name string) string {
	plat, id, _ := strings.Cut(chatOf(chat), ":")
	switch {
	case plat == "discord" && id != "":
		return "<#" + id + ">"
	case strings.TrimSpace(name) != "":
		return "#" + taskIndexLabel(name, teamBoardTaskRunes)
	case id != "":
		return "#" + id
	}
	return "别的频道"
}

// withTeamTaskBoard appends the task-board section to a board and keeps the whole within one
// Discord post (backfillMaxMsgRunes, the same platform limit board.py's card used). section(budget)
// renders the section to fit budget runes (renderTeamTaskBoardFit). Cuts are by whole lines:
// the task section keeps its running items before the member board keeps its tail.
func withTeamTaskBoard(board string, section func(budget int) string) string {
	const limit = backfillMaxMsgRunes
	runes := func(s string) int { return len([]rune(s)) }
	sec := section(limit - runes(board) - 2)
	if sec == "" {
		return board
	}
	if board == "" {
		// A quiet board can be index-only; do not leave separator blank lines.
		return sec
	}
	if runes(sec) > limit {
		// Dozens running at once: even the last stage does not fit a post alone.
		return cutTeamBoardLines(sec, limit, "")
	}
	if room := limit - runes(sec) - 2; runes(board) > room {
		if room <= 0 {
			return sec
		}
		board = cutTeamBoardLines(board, room, "…")
	}
	return board + "\n\n" + sec
}

// teamBoardRowLine: a line that is one task row: an item of the four-state board (⚠/▶/⏸, #610)
// or an older "#…"/"- …" row.
func teamBoardRowLine(s string) bool {
	// #1492: the pinned table indents its rows ("  ⚠ ", "  ⏸ ", "  ▶ ", "  📦 ") and the workspace
	// board does not ("🟡 ", "📦 "): count them all, or the cut said 「还有 0 件」 while rows went.
	if strings.HasPrefix(s, "#") || strings.HasPrefix(s, "- ") {
		return true
	}
	t := strings.TrimLeft(s, " ")
	for _, p := range []string{"⚠ ", "▶ ", "⏸ ", "· ", "🟢 ", "🟡 ", "📦 "} {
		if strings.HasPrefix(t, p) {
			return true
		}
	}
	return false
}

// cutTeamBoardLines keeps whole lines of s within limit runes, ending with a note of what is cut
// ("…还有 N 件放不下" counting task rows (teamBoardRowLine), or note when given).
func cutTeamBoardLines(s string, limit int, note string) string {
	if len([]rune(s)) <= limit {
		return s
	}
	lines := strings.Split(s, "\n")
	var out []string
	for k, ln := range lines {
		n := note
		if n == "" {
			left := 0
			for _, x := range lines[k:] {
				if strings.HasPrefix(x, "**在做 ") {
					var running int
					if _, err := fmt.Sscanf(x, "**在做 %d**", &running); err == nil {
						left += running
					}
				} else if teamBoardRowLine(x) {
					left++
				}
			}
			n = fmt.Sprintf("…还有 %d 件放不下", left)
		}
		if len([]rune(strings.Join(append(append([]string{}, out...), ln, n), "\n"))) > limit {
			return strings.Join(append(out, n), "\n")
		}
		out = append(out, ln)
	}
	return strings.Join(out, "\n")
}

// whoInWorkspace: a workspace item's who with its workspace named elsewhere (heading or 「<name>·」).
// th give writes who as 「<workspace name><lead name>」 (board.py WS_NAME_RE), so the name is cut
// off: 「工作区1·橘」 not 「工作区1·工作区1橘」 (#597 G38, v0.1.25 web check).
func whoInWorkspace(it teamTaskBoardItem) string {
	if it.wsName != "" {
		if rest, ok := strings.CutPrefix(it.Who, it.wsName); ok {
			return boardLabel(strings.TrimSpace(rest))
		}
	}
	return boardLabel(it.Who)
}

// teamTaskBoardChannelsEvery: how often the board re-lists the guild's channels to notice deleted
// ones. Source: board loop runs every 10s; a channel list is one platform call, so once per
// handoff watch interval (the 10-minute watchdog the team rules use) is enough.
const teamTaskBoardChannelsEvery = 10 * time.Minute

// teamTaskBoardChannels: the last channel list of each platform's main-chat guild (id set), so the
// 10s board loop asks the platform at most once per teamTaskBoardChannelsEvery.
var teamTaskBoardChannels struct {
	sync.Mutex
	at  map[string]time.Time
	ids map[string]map[string]bool
	// gone: per platform, the verdict of TeamChannelGoneChecker for chats not in ids (true =
	// deleted); cleared with each new list, so a verdict is at most teamTaskBoardChannelsEvery old.
	gone map[string]map[string]bool
}

// dropGoneTeamTaskBoard leaves out items whose channel was deleted (plan the user approved
// 2026-10-28: 「所在频道已删的条目收起」). Only checked where the platform lists its channels
// (TeamWorkspaceChannels) from the main chat; on an error nothing is dropped. The item stays in
// board.jsonl, so the board command still lists it. That list holds only the guild's text
// channels; a chat that is not in it (a thread, forum post or DM, chat channels since 11-10) is
// dropped only when the platform confirms it deleted (TeamChannelGoneChecker), else kept.
func (e *Engine) dropGoneTeamTaskBoard(items []teamTaskBoardItem) []teamTaskBoardItem {
	main := teamMainChat(e.dataDir)
	plat, mainID, _ := strings.Cut(main, ":")
	if mainID == "" {
		return items
	}
	lister, ok := e.platformForName(plat).(TeamWorkspaceChannels)
	if !ok {
		return items
	}
	c := &teamTaskBoardChannels
	c.Lock()
	if c.at == nil {
		c.at, c.ids = map[string]time.Time{}, map[string]map[string]bool{}
	}
	if c.gone == nil {
		c.gone = map[string]map[string]bool{}
	}
	if time.Since(c.at[plat]) >= teamTaskBoardChannelsEvery {
		c.at[plat] = time.Now() // also on error: do not ask again every 10s
		ctx, cancel := context.WithTimeout(e.ctx, 15*time.Second)
		self, all, err := lister.TeamGuildChannels(ctx, mainID)
		cancel()
		if err != nil {
			slog.Warn("team task board: list channels failed; not hiding items of deleted channels", "platform", plat, "error", err)
			delete(c.ids, plat)
		} else {
			ids := map[string]bool{self.ID: true}
			for _, ch := range all {
				ids[ch.ID] = true
			}
			c.ids[plat] = ids
		}
		delete(c.gone, plat)
	}
	ids := c.ids[plat]
	if len(ids) == 0 {
		c.Unlock()
		return items
	}
	checker, canCheck := lister.(TeamChannelGoneChecker)
	if c.gone[plat] == nil {
		c.gone[plat] = map[string]bool{}
	}
	verdict := c.gone[plat]
	out := items[:0:0]
	for _, it := range items {
		p, id, _ := strings.Cut(it.own, ":")
		if p == plat && id != "" && !ids[id] {
			if !canCheck {
				continue // a platform that cannot tell: its list is the guild's chats (as before)
			}
			gone, known := verdict[id]
			if !known {
				ctx, cancel := context.WithTimeout(e.ctx, 15*time.Second)
				var err error
				gone, err = checker.TeamChannelGone(ctx, id)
				cancel()
				if err != nil {
					slog.Warn("team task board: cannot tell whether a chat is deleted; keeping its items", "chat", it.own, "error", err)
				}
				verdict[id] = gone // also on error: asked again with the next list, not every 10s
			}
			if gone {
				continue
			}
		}
		out = append(out, it)
	}
	c.Unlock()
	return out
}
