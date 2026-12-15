package core

import (
	"fmt"
	"log/slog"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Held for a central release (user 2026-11-04 「可以」 to: 集中发布前主动保存停点的活标「为发布暂停」，
// 发布切完自动续，不计失败). board hold marks the board item; while it is marked the idle watch neither
// counts the item's failed turns nor wakes it, and the board shows it under 等发布 instead of 卡住.
// The release ends with a bridge restart: the next process wakes each item that was marked before
// it started, from its saved stop point, and clears the mark. A release called off is undone by
// hand (board unhold).
type teamReleaseHold struct {
	At  string `json:"at"` // RFC 3339, as board.py wrote it; passed back verbatim to board unhold --at
	By  string `json:"by,omitempty"`
	Why string `json:"why,omitempty"`
}

// before: the mark was made before t. An unparsable time is not before anything: it cannot be
// told apart from a mark made for the coming release, so it is left for board unhold (#984 review:
// counting it as old woke and cleared a fresh mark).
func (h *teamReleaseHold) before(t time.Time) bool {
	at, err := time.Parse(time.RFC3339Nano, h.At)
	return err == nil && at.Before(t)
}

// activeReleaseHold: the item is held for a release that has not happened yet. A mark made
// before this process started belongs to a release already done (the restart is the release):
// it no longer holds the watch, even while resumeReleaseHolds has not cleared it yet.
func activeReleaseHold(it teamTaskBoardItem) bool {
	return it.ReleaseHold != nil && !it.ReleaseHold.before(StartTime)
}

// handoffBoardID: the board item a workspace handoff works on — the one its claim named (h.Board).
// #699 D: no longer guessed from the workspace binding or a #N in the title (design §4: on 11-11
// that guess wrote #679's renewals onto #677). A handoff claimed without a board id has none (0).
func handoffBoardID(_ string, h TeamHandoff, _ []teamTaskBoardItem) int {
	return h.Board
}

// boardReleaseHeld: the board item of handoff h in workspace key is held for a coming release.
func (e *Engine) boardReleaseHeld(key string, h TeamHandoff) bool {
	if e.team == nil {
		return false
	}
	items := readTeamTaskBoard(e.team.dir)
	id := handoffBoardID(key, h, items)
	if id == 0 {
		return false
	}
	for _, it := range items {
		if it.ID == id {
			return activeReleaseHold(it)
		}
	}
	return false
}

// releaseHoldResumeDelay: wait after the first platform is ready before waking held items, so
// interrupted turns resume first (turn_resume.go) and a woken item is not handed a second turn.
// Source: 沿用 turnResumeStagger (one resume slot apart).
var releaseHoldResumeDelay = turnResumeStagger

// releaseHoldRetryEvery: how often an item that could not be resumed yet is tried again (its
// workspace's platform not ready, the workspace busy, the mark not cleared).
// Source: 沿用 teamWorkspaceReconcileEvery (the hourly roundup that already re-checks the board).
var releaseHoldRetryEvery = teamWorkspaceReconcileEvery

// releaseHoldMu: one pass at a time across the engines of this process (each engine runs its
// own pass for its own handoffs; the team lead's pass also clears marks nobody covers).
var releaseHoldMu sync.Mutex

// releaseHoldMisses: marks whose item has no open handoff, counted per pass. The first pass only
// says so and keeps the mark (a handoff of another engine may not be loaded yet); a mark still
// uncovered on the next pass is cleared (#984 review: not deleting it on the first miss).
var releaseHoldMisses = map[string]int{}

// resumeReleaseHolds runs once per engine, after its first platform is ready: every item held
// before this process started is woken in the workspace that holds its handoff, by the engine
// that owns that handoff, and then unmarked. What cannot be done yet is retried every
// releaseHoldRetryEvery until nothing of this engine's is left.
func (e *Engine) resumeReleaseHolds() {
	if e.team == nil || e.dataDir == "" || !e.sleepCtx(releaseHoldResumeDelay) {
		return
	}
	// The commit now running is a deployment: items waiting for it move to 待上线验收 first, so a
	// held one is resumed under the state the release leaves it in.
	e.markDeployed()
	for e.resumeReleaseHoldsPass() > 0 {
		if !e.sleepCtx(releaseHoldRetryEvery) {
			return
		}
	}
}

// resumeReleaseHoldsPass handles every mark made before this process; it returns how many are
// left for this engine to retry.
func (e *Engine) resumeReleaseHoldsPass() int {
	releaseHoldMu.Lock()
	defer releaseHoldMu.Unlock()
	left := 0
	for _, it := range readTeamTaskBoard(e.team.dir) {
		if it.ReleaseHold == nil || !it.ReleaseHold.before(StartTime) {
			continue
		}
		chat := taskOwnerOf(it) // the owner chat only, no sk fallback (11-25 #2010)
		if chat == "" {
			slog.Error("release hold: task has no owner chat; its notices are not posted", "board", it.ID)
		}
		a, ok := e.releaseHoldAssignment(it.ID)
		if !ok {
			if !e.isTeamLead() || e.releaseHoldCovered(it.ID) {
				continue // another engine's handoff (or one not ready yet): its own pass resumes it
			}
			// Nobody holds a handoff for it: nothing to wake. Keep the mark for the next pass (a
			// handoff of another engine may not be loaded yet); a mark still uncovered then is
			// cleared. The release it was held for has gone live (this process is that release), so
			// the item moves to 待上线验收 for its dispatcher, like board deployed does for an
			// AwaitDeploy item — not a 「②停了…工作区已释放」 to the user, and no 「还要做请重新交活」
			// in the user's chat on the first miss (#2095: #2069 was done and live at 16:24; the user
			// got both lines, user 11-25「有些比如做完了，你还催个屁用，也特别吵」).
			miss := strconv.Itoa(it.ID) + "|" + it.ReleaseHold.At
			if releaseHoldMisses[miss] == 0 {
				releaseHoldMisses[miss] = 1
				slog.Warn("release hold: not resumed yet, no open handoff for it", "board", it.ID)
				left++
				continue
			}
			delete(releaseHoldMisses, miss)
			landed := strings.TrimSpace(CurrentCommit)
			if !deployCommitRE.MatchString(landed) {
				landed = "" // dev build: only clear the mark
			}
			if err := releaseHoldUnhold(e, chat, it.ID, it.ReleaseHold.At, landed); err != nil {
				slog.Warn("release hold: unhold failed", "board", it.ID, "error", err)
				left++
				continue
			}
			slog.Warn("release hold: cleared, no open handoff left for it; moved to review after deploy", "board", it.ID, "commit", landed)
			continue
		}
		delete(releaseHoldMisses, strconv.Itoa(it.ID)+"|"+it.ReleaseHold.At)
		if e.watchBusy(a.key) {
			left++ // the workspace is running a turn (an interrupted one resumed): try again later
			continue
		}
		// A fresh start for the resumed item: errors and wakes during the release do not count.
		// Reset and wake before unmarking: if the wake does not go out, the mark stays and the
		// next pass tries again (#984 review: unmarking first lost both).
		h, saved := e.updateIdle(a, func(h *TeamHandoff) {
			h.Idle.Fails, h.Idle.Wakes, h.Idle.Reported, h.Idle.Returned = 0, 0, false, false
			h.Idle.Ended = time.Now()
		})
		if !saved {
			left++
			continue
		}
		a.h = h
		if !e.sendIdleWake(a, h) {
			left++
			continue
		}
		slog.Info("release hold: resuming", "board", it.ID, "workspace", a.key)
		if err := releaseHoldUnhold(e, chat, it.ID, it.ReleaseHold.At, ""); err != nil {
			// Woken already; the stale mark no longer holds the watch (activeReleaseHold), so the
			// item is watched normally. Only the board row keeps showing it until cleared.
			slog.Warn("release hold: unhold failed after resume", "board", it.ID, "error", err)
		}
	}
	return left
}

// releaseHoldCovered: some open handoff or script watch, of any engine, works on board item id.
func (e *Engine) releaseHoldCovered(id int) bool {
	items := readTeamTaskBoard(e.team.dir)
	teamWorkspaceStore.mu.Lock()
	st, err := loadTeamWorkspacesLocked(teamWorkspacePath(e.dataDir))
	teamWorkspaceStore.mu.Unlock()
	if err != nil {
		// Unknown: the hold stays (a release would free work that may be live).
		slog.Error("release hold: workspace state unreadable; hold kept", "board", id, "error", err)
		return true
	}
	for _, all := range []map[string][]TeamHandoff{st.Handoffs, st.ScriptWatches} {
		for key, rows := range all {
			for _, h := range rows {
				if teamHandoffOpen(h) && handoffBoardID(key, h, items) == id {
					return true
				}
			}
		}
	}
	return false
}

// releaseHoldUnhold clears one release mark through board.py (it owns board.jsonl's lock); landed
// (a commit, or ""): the release went live in it with nobody to resume the item, so board.py moves
// it to 待上线验收 for its dispatcher. A variable so tests need no Python.
var releaseHoldUnhold = func(e *Engine, chat string, id int, at, landed string) error {
	args := []string{"unhold", strconv.Itoa(id), "--at", at}
	if landed != "" {
		args = append(args, "--landed", landed)
	}
	out, err := e.runLeadScript(chat, "board", args...)
	if err != nil {
		return fmt.Errorf("%w: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

// releaseHoldAssignment: this engine's open handoff (or script watch) for board item id.
func (e *Engine) releaseHoldAssignment(id int) (idleAssignment, bool) {
	items := readTeamTaskBoard(e.team.dir)
	teamWorkspaceStore.mu.Lock()
	defer teamWorkspaceStore.mu.Unlock()
	st, err := loadTeamWorkspacesLocked(teamWorkspacePath(e.dataDir))
	if err != nil {
		slog.Error("release hold: workspace state unreadable", "board", id, "error", err)
		return idleAssignment{}, false
	}
	for _, script := range []bool{false, true} {
		all := st.Handoffs
		if script {
			all = st.ScriptWatches
		}
		for key, rows := range all {
			plat, _, _ := strings.Cut(key, ":")
			p := e.lookupReadyPlatform(plat)
			if p == nil {
				continue
			}
			for _, h := range rows {
				if handoffBoardID(key, h, items) == id && teamHandoffOpen(h) && e.watchOwns(p, h.Owner) {
					return idleAssignment{key, h, script}, true
				}
			}
		}
	}
	return idleAssignment{}, false
}

// markDeployed: the team lead's check that merged items waiting on a release (AwaitDeploy) are in
// the build this bridge runs (CurrentCommit); board.py moves those to 待上线验收 and the review
// scan then assigns a non-author (user 2026-11-04 「可以」: 部署成功自动转「待上线验收」并派肥鱼验).
// Runs after a restart and on the hourly roundup (a failed GitHub lookup is retried there).
func (e *Engine) markDeployed() {
	commit := strings.TrimSpace(CurrentCommit)
	if e.team == nil || !e.isTeamLead() || !deployCommitRE.MatchString(commit) {
		return
	}
	announceDeployReports(e, commit)
	waiting := false
	for _, it := range readTeamTaskBoard(e.team.dir) {
		if it.AwaitDeploy != nil {
			waiting = true
			break
		}
	}
	if !waiting {
		return
	}
	if out, err := markDeployedRun(e, commit); err != nil {
		slog.Warn("release: board deployed failed", "commit", commit, "error", err, "output", string(out))
	}
}

// deployCommitRE: a git object name board deployed accepts (dev builds report "none" or "").
var deployCommitRE = regexp.MustCompile(`^[0-9a-f]{7,40}$`)

// markDeployedRun runs board deployed; a variable so tests need no Python or GitHub.
var markDeployedRun = func(e *Engine, commit string) ([]byte, error) {
	return e.runLeadScript(teamMainChat(e.dataDir), "board", "deployed", commit)
}
