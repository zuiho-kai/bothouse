package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/chenhg5/cc-connect/core/team"
)

// #699 batch C: a workspace hands its task back, or reports it failed, only through this explicit
// command (th back → `bothouse workspace exit` → POST /team/workspace/exit). The bridge no
// longer reads a marker out of a turn's reply — not the first-line [report] either (design §7.2):
// reading the reply text was where handbacks were lost (10-28 on: 93 「marker is not on the first
// line」 on this machine, six fixes of the same symptom). The reply stays what the people in the
// workspace read; the command's text is what goes to the chat channel.
//
// Asking the user stays th ask (its own command, unchanged).

const (
	exitKindFailed = "failed"
	exitKindBatch  = "batch"
)

// ErrWorkspaceExitNoTask: the session is not a workspace with a task in work.
var ErrWorkspaceExitNoTask = errors.New("no task in work in this workspace")

// WorkspaceExitResult is the reply of POST /team/workspace/exit.
type WorkspaceExitResult struct {
	Workspace string `json:"workspace"`
	Board     int    `json:"board,omitempty"`
	State     string `json:"state,omitempty"` // the task's state after the command
	Posted    string `json:"posted,omitempty"`
}

// WorkspaceExit hands back the task of workspace sessionKey: kind report (final, for acceptance),
// batch (one delivery, task/workspace retained), or failed. text is the report as the skeleton has
// it, its first line 「[report] #id 背景：…」 (the marker may be left out). The task's state moves to
// returned/failed; the report itself goes through the same checks and the lead's acceptance as
// before (forwardWorkspaceExitKind).
func (e *Engine) WorkspaceExit(ctx context.Context, sessionKey, kind, text string, handoff ...string) (WorkspaceExitResult, error) {
	res := WorkspaceExitResult{Workspace: teamChatKey(sessionKey)}
	if e == nil || e.dataDir == "" {
		return res, errors.New("workspace exit: no data dir")
	}
	to := TeamTaskReturned
	switch kind {
	case team.ExitKindReport:
	case exitKindBatch:
	case exitKindFailed:
		to = TeamTaskFailed
	default:
		return res, fmt.Errorf("workspace exit: kind %q (want report, batch or failed)", kind)
	}
	text = strings.TrimSpace(text)
	if text == "" {
		return res, errors.New("workspace exit: empty report")
	}
	body := text
	if k, b, ok := team.ParseExitKind(text); ok && k == team.ExitKindReport {
		body = b // the command names the kind; a leading marker is only the skeleton's
	}
	res.Board, _, _ = team.ExitHeadline(body)
	claim := ""
	if len(handoff) > 0 {
		claim = handoff[0]
	}
	request := TeamWorkspaceCheckRequest{Board: res.Board, Action: "return", Project: e.name, SessionKey: sessionKey, Handoff: claim}
	var check TeamWorkspaceCheckResult
	if len(handoff) > 0 {
		check = (workspaceStateChecker{e}).CheckTeamWorkspace(request)
		if !check.Allowed {
			return res, workspaceCheckError(check)
		}
	}
	plat, _, _ := strings.Cut(res.Workspace, ":")
	p := e.lookupReadyPlatform(plat)
	if p == nil {
		p = e.platformForName(plat)
	}
	if p == nil {
		return res, fmt.Errorf("workspace exit: platform %q not connected", plat)
	}
	_, okKey := e.workspaceParent(res.Workspace)
	_, okID := e.workspaceParent(sessionChannel(sessionKey))
	if !okKey && !okID {
		return res, fmt.Errorf("workspace exit: %s: %w", res.Workspace, ErrWorkspaceExitNoTask)
	}
	if notWorkspaceOwner(e, p, res.Workspace, res.Board) {
		// #2094: 龙娘, called in by a quoted @, handed back 彩虹猫's task before it was on line.
		slog.Warn("team exit: refused, the caller is not the task's owner", "workspace", res.Workspace, "board", res.Board, "caller", e.name)
		return res, fmt.Errorf("workspace exit: %s #%d: %w", res.Workspace, res.Board, ErrWorkspaceExitNotOwner)
	}
	late := kind != exitKindBatch && lateHandbackAllowed(e, p, res.Workspace, res.Board)
	if kind != exitKindFailed {
		// products on disk, PR checks green: refused here, before the state moves and before the
		// lead is woken (team_report_precheck.go). A failed report says what did not come out.
		if pp := reportPrecheckProblems(ctx, body); pp != nil {
			slog.Info("team exit: handback refused by the precheck", "workspace", res.Workspace, "board", res.Board, "problems", strings.Join(pp, " / "))
			return res, fmt.Errorf("workspace exit: %w：\n- %s", ErrWorkspaceExitPrecheck, strings.Join(pp, "\n- "))
		}
	}

	// The draft's headline is also the forwarding path's task identity. Never select
	// a newer task from the workspace: an older report must not return that task.
	teamWorkspaceStore.mu.Lock()
	st, err := loadTeamWorkspacesLocked(teamWorkspacePath(e.dataDir))
	if err == nil {
		if len(handoff) > 0 {
			check = (workspaceStateChecker{e}).checkTeamWorkspaceClaimLocked(request, st)
			if !check.Allowed {
				teamWorkspaceStore.mu.Unlock()
				return res, workspaceCheckError(check)
			}
		}
		if t, tracked := st.Tasks[res.Board]; tracked {
			late = late && teamTaskParkedByWatch(t)
			if teamTaskInWork(t.State) && t.WS != res.Workspace {
				err = fmt.Errorf("workspace exit: task #%d belongs to %s: %w", res.Board, t.WS, ErrWorkspaceExitNoTask)
			} else if kind == exitKindBatch {
				if !teamTaskInWork(t.State) {
					err = fmt.Errorf("workspace exit: task #%d is %s: %w", res.Board, t.State, ErrTeamTaskTransition)
				}
				res.State = string(t.State)
			} else {
				t, err = transitionTeamTaskLocked(e.dataDir, teamTaskEvent{ID: res.Board, To: to, By: "exit command", LateReturn: late}, time.Now())
				res.State = string(t.State)
			}
		} else if kind == exitKindBatch {
			err = fmt.Errorf("workspace exit: a batch needs a task in work: %w", ErrWorkspaceExitNoTask)
		}
	}
	teamWorkspaceStore.mu.Unlock()
	if err != nil {
		return res, fmt.Errorf("workspace exit: %w", err)
	}
	if res.Board == 0 {
		// Handed back already: a second command for the same task is the duplicate the state
		// refuses (the text dedup of team_exit_headline.go stays only for tasks without a record).
		switch st := e.workspaceTaskStateAt(res.Workspace); st {
		case TeamTaskReturned, TeamTaskFailed, TeamTaskClosed:
			return res, fmt.Errorf("workspace exit: the task here is already %s: %w", st, ErrTeamTaskTransition)
		}
	}
	// A proactive task's turn keeps its scopes: the command it runs posts only what the turn may
	// (message.send), as the turn's own reply did before (PR808 review).
	if ref := e.workspaceTurnAuthorization(sessionKey); ref != nil {
		tctx, terr := e.turnOutputContext(ref)
		if terr != nil {
			return res, fmt.Errorf("workspace exit: %w", terr)
		}
		ctx = tctx
	}
	if err := checkProactiveExecution(ctx, "message.send"); err != nil {
		slog.Warn("team exit: task authorization refused the send; nothing forwarded", "session", sessionKey, "error", err)
		return res, nil
	}
	out := &exitOutcome{batch: kind == exitKindBatch, failed: kind == exitKindFailed}
	// One path for a report: held as written for the lead's one acceptance (team_thin.go). A probe,
	// a proactive task's turn and a report naming no board item keep the legacy forward.
	_, proactive := ctx.Value(proactiveExecutionKey{}).(proactiveExecution)
	if it := e.boardItemByID(res.Board); it != nil && !it.Probe && !proactive {
		res.Posted = forwardThinExit(e, context.WithValue(ctx, exitOutcomeKey{}, out), p, sessionKey, body, it)
	} else {
		res.Posted = e.forwardWorkspaceExitKind(context.WithValue(ctx, exitOutcomeKey{}, out), p, sessionKey, team.ExitKindReport, body)
	}
	if !out.batch && res.State != "" && (out.bounced || out.dropped != "") {
		// #1492 常识：没交到的不算交回。A report sent back for a repair turn, or one that found no
		// chat to go to, did not hand the task back: the task stays in this workspace, so the
		// repaired report is accepted (it got 409 「already returned」) and the turn's end does not
		// free the workspace under the repair turn.
		why := "report bounced for repair"
		if out.dropped != "" {
			why = "report not delivered: " + out.dropped
		}
		ev := teamTaskEvent{ID: res.Board, To: TeamTaskDispatched, WS: res.Workspace, By: "exit command", Why: why}
		if late {
			// it no longer holds this workspace: back to the pause it came from
			ev = teamTaskEvent{ID: res.Board, To: TeamTaskPaused, By: "park", Why: watchParkWhy}
		}
		teamWorkspaceStore.mu.Lock()
		t, terr := transitionTeamTaskLocked(e.dataDir, ev, time.Now())
		teamWorkspaceStore.mu.Unlock()
		if terr != nil {
			slog.Warn("team exit: could not put the task back", "board", res.Board, "error", terr)
		} else {
			res.State = string(t.State)
		}
	}
	if out.dropped != "" {
		return res, fmt.Errorf("workspace exit: %s", out.dropped)
	}
	// A late handback leaves the report state of the task that has the workspace now alone.
	if !out.bounced && out.dropped == "" && !(late && e.workspaceHasOpenHandoff(sessionKey)) {
		// The handback is done: the turn's end must not ask for the report again, and the reset
		// th back queued may run (#1500: 11-12 工作区6 was nagged 13–30 s after each command).
		// A workspace without a task record counts too: since #1802 the reply text no
		// longer stands in for the command, so without this its turn end asked for the report again.
		e.markWorkspaceReportDelivered(sessionKey)
	}
	slog.Info("team exit: handed back by command", "workspace", res.Workspace, "board", res.Board, "kind", kind, "state", res.State)
	return res, nil
}

// lateHandbackAllowed: workspace key may still hand back task board, which the watch paused there
// for no progress: key is where the task was last handed to, e is the role that worked on it, and
// nobody paused or shelved the board item meanwhile. 12-08 23:41 #2582 finished after such a pause
// and its handback was refused (「paused → returned: transition not allowed」).
func lateHandbackAllowed(e *Engine, p Platform, key string, board int) bool {
	if board <= 0 {
		return false
	}
	teamWorkspaceStore.mu.Lock()
	st, err := loadTeamWorkspacesLocked(teamWorkspacePath(e.dataDir))
	var last TeamHandoff
	lastKey := ""
	if err == nil && teamTaskParkedByWatch(st.Tasks[board]) {
		for k, list := range st.Handoffs {
			for _, h := range list {
				if h.Board == board && (lastKey == "" || h.At.After(last.At)) {
					last, lastKey = h, k
				}
			}
		}
	}
	teamWorkspaceStore.mu.Unlock()
	if lastKey == "" || lastKey != key || last.Parked.IsZero() {
		return false
	}
	if it := e.boardItemByID(board); it != nil && (it.Paused != "" || it.Backlog != "") {
		return false
	}
	plat, _, _ := strings.Cut(key, ":")
	return ownsHandoff(e, p, plat, last)
}

// exitOutcome tells WorkspaceExit what forwardWorkspaceExitKind did with the report besides
// posting or holding it: sent back for a repair turn, or dropped with nowhere to go.
type exitOutcome struct {
	failed  bool
	batch   bool // A report batch retains the task and its workspace until final handback.
	bounced bool
	dropped string
}

type exitOutcomeKey struct{}

func workspaceBatchReport(ctx context.Context) bool {
	o, _ := ctx.Value(exitOutcomeKey{}).(*exitOutcome)
	return o != nil && o.batch
}

func noteExitOutcome(ctx context.Context, f func(*exitOutcome)) {
	if o, ok := ctx.Value(exitOutcomeKey{}).(*exitOutcome); ok && o != nil {
		f(o)
	}
}

// handleTeamWorkspaceExit: POST /team/workspace/exit {session_key, project, kind, text}.
func (s *APIServer) handleTeamWorkspaceExit(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		http.Error(w, "POST only", http.StatusMethodNotAllowed)
		return
	}
	var req struct {
		SessionKey string `json:"session_key"`
		Project    string `json:"project"`
		Kind       string `json:"kind"`
		Text       string `json:"text"`
		Handoff    string `json:"handoff"`
	}
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		http.Error(w, "invalid JSON: "+err.Error(), http.StatusBadRequest)
		return
	}
	if req.SessionKey == "" {
		http.Error(w, "session_key is required (the workspace channel)", http.StatusBadRequest)
		return
	}
	s.mu.RLock()
	e := s.engines[req.Project]
	s.mu.RUnlock()
	if e == nil {
		http.Error(w, "no engine for project "+req.Project, http.StatusNotFound)
		return
	}
	res, err := e.WorkspaceExit(e.ctx, req.SessionKey, req.Kind, req.Text, req.Handoff)
	switch {
	case errors.Is(err, ErrWorkspaceExitNoTask):
		http.Error(w, err.Error(), http.StatusNotFound)
	case errors.Is(err, ErrWorkspaceExitNotOwner):
		http.Error(w, err.Error(), http.StatusForbidden)
	case errors.Is(err, ErrTeamTaskTransition):
		http.Error(w, err.Error(), http.StatusConflict)
	case err != nil:
		http.Error(w, err.Error(), http.StatusBadRequest)
	default:
		apiJSON(w, http.StatusOK, res)
	}
}

// workspaceTurnAuthorization: the authorization of the turn running (or last run) in sessionKey's
// interactive state; nil for an ordinary turn.
func (e *Engine) workspaceTurnAuthorization(sessionKey string) *AuthorizationTurn {
	e.interactiveMu.Lock()
	state := e.interactiveStates[e.interactiveKeyForSessionKey(sessionKey)]
	e.interactiveMu.Unlock()
	if state == nil {
		return nil
	}
	state.mu.Lock()
	defer state.mu.Unlock()
	return state.authorization
}
