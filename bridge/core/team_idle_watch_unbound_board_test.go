package core

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/core/team"
)

// When a task was claimed onto a workspace via workspace claim --board <id>
// without binding ws in board.jsonl (e.g. manual board add fallback when
// ws-handoff errored), fireIdleWake must not treat it.WS=="" as "left workspace"
// and mark Idle.Returned=true while the bridge task store still records the
// task as actively in work on this workspace.
func TestFireIdleWake_UnboundBoardRowStillActiveInTaskStoreIsNotMarkedReturned(t *testing.T) {
	e, _, _, h := watchFixture(t, "", "论文保版式翻译")
	forgetTurnFact("discord:ws1")

	h.Board = 74
	h.Idle = watchIdleState{Ended: time.Now().Add(-time.Minute), Fails: 1}
	if _, ok := e.updateIdle(idleAssignment{"discord:ws1", h, false}, func(row *TeamHandoff) {
		row.Board = 74
		row.Idle = h.Idle
	}); !ok {
		t.Fatal("seed handoff failed")
	}

	// Authoritative task store says #74 is actively working in discord:ws1.
	teamWorkspaceStore.mu.Lock()
	_, err := transitionTeamTaskLocked(e.dataDir, teamTaskEvent{
		ID: 74, To: TeamTaskDispatched, WS: "discord:ws1", Chat: "discord:chat1", By: "claim",
	}, time.Now())
	if err == nil {
		_, err = transitionTeamTaskLocked(e.dataDir, teamTaskEvent{
			ID: 74, To: TeamTaskWorking, WS: "discord:ws1", Chat: "discord:chat1", By: "turn start",
		}, time.Now())
	}
	teamWorkspaceStore.mu.Unlock()
	if err != nil {
		t.Fatalf("seed task state failed: %v", err)
	}

	// board.jsonl has #74 with Chat set, Status open, and empty WS (never bound by ws-handoff).
	e.team = &teamState{dir: t.TempDir(), name: "lead", seen: map[string]*teamSession{}}
	boardLine := `{"id":74,"what":"论文翻译","short":"论文保版式翻译","status":"排队","who":"待接手","chat":"discord:chat1","sk":"discord:chat1"}` + "\n"
	if err := os.WriteFile(filepath.Join(e.team.dir, team.TaskBoardFile), []byte(boardLine), 0o600); err != nil {
		t.Fatal(err)
	}

	e.fireIdleWake(idleAssignment{"discord:ws1", h, false})

	got := handoffsOf(e, "discord:ws1")[0]
	if got.Idle.Returned {
		t.Fatalf("active workspace task was falsely marked Returned=true: %+v", got.Idle)
	}
	if got.Idle.Wakes != 1 {
		t.Fatalf("wakes = %d, want 1 (watch should wake the worker instead of abandoning)", got.Idle.Wakes)
	}
}

// Counterpart: when the task store says the task moved to another workspace or
// paused, fireIdleWake still marks Returned=true as before (#855).
func TestFireIdleWake_UnboundBoardRowPausedOrMovedStillMarksReturned(t *testing.T) {
	e, _, _, h := watchFixture(t, "", "已移走的任务")
	forgetTurnFact("discord:ws1")

	h.Board = 75
	h.Idle = watchIdleState{Ended: time.Now().Add(-time.Minute)}
	if _, ok := e.updateIdle(idleAssignment{"discord:ws1", h, false}, func(row *TeamHandoff) {
		row.Board = 75
		row.Idle = h.Idle
	}); !ok {
		t.Fatal("seed handoff failed")
	}

	teamWorkspaceStore.mu.Lock()
	_, err := transitionTeamTaskLocked(e.dataDir, teamTaskEvent{
		ID: 75, To: TeamTaskDispatched, WS: "discord:ws2", Chat: "discord:chat1", By: "claim",
	}, time.Now())
	if err == nil {
		_, err = transitionTeamTaskLocked(e.dataDir, teamTaskEvent{
			ID: 75, To: TeamTaskWorking, WS: "discord:ws2", Chat: "discord:chat1", By: "turn start",
		}, time.Now())
	}
	teamWorkspaceStore.mu.Unlock()
	if err != nil {
		t.Fatalf("seed task state failed: %v", err)
	}

	e.team = &teamState{dir: t.TempDir(), name: "lead", seen: map[string]*teamSession{}}
	boardLine := `{"id":75,"what":"已移走","short":"已移走的任务","status":"在做","who":"待接手","chat":"discord:chat1","sk":"discord:chat1"}` + "\n"
	if err := os.WriteFile(filepath.Join(e.team.dir, team.TaskBoardFile), []byte(boardLine), 0o600); err != nil {
		t.Fatal(err)
	}

	e.fireIdleWake(idleAssignment{"discord:ws1", h, false})

	got := handoffsOf(e, "discord:ws1")[0]
	if !got.Idle.Returned {
		t.Fatalf("moved task should be marked Returned=true: %+v", got.Idle)
	}
}
