package core

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/core/team"
)

func TestReconcileArchivedWorkspace(tester *testing.T) {
	for _, scenario := range []string{"completed", "pruned", "running", "rebound", "other chat", "active row", "unreadable", "young"} {
		tester.Run(scenario, func(test *testing.T) {
			engine, _, _ := exitFixture(test, nil)
			engine.SetTeam(test.TempDir(), "lead", true)
			const key = "discord:ws1"
			for index, name := range []string{"工作区1", "工作区2"} {
				if err := engine.ClaimTeamWorkspaceTask("discord:chatA", []string{"ws1", "ws2"}[index], name, "", "work", 501+index); err != nil {
					test.Fatal(err)
				}
			}
			engine.teamTaskTurnStarted(key)
			claim := handoffsOf(engine, key)[0]
			now := claim.At.Add(time.Hour)
			row := teamTaskBoardItem{ID: 501, Chat: claim.Chat, WSWas: key, Bound: claim.At.Add(time.Millisecond).Format(time.RFC3339Nano), DoneAt: "12-07 20:12"}
			active := []teamTaskBoardItem{{ID: 502, Chat: claim.Chat, WS: "discord:ws2"}}
			want := TeamTaskWorking
			switch scenario {
			case "completed":
				want = TeamTaskClosed
			case "pruned":
				row.AutoPruned, row.Paused, want = "idle", "12-06 20:12", TeamTaskPaused
			case "running":
				defer beginTeamTurn(teamTurnFact{Chat: key, TaskID: 501})()
			case "rebound":
				row.Bound = claim.At.Add(-time.Second).Format(time.RFC3339Nano)
			case "other chat":
				row.Chat = "discord:chatB"
			case "active row":
				active = append(active, teamTaskBoardItem{ID: 501, Chat: claim.Chat})
			case "young":
				now = claim.At.Add(time.Minute)
			}
			writeReviewBoard(test, engine, active...)
			data, err := json.Marshal(row)
			if err != nil {
				test.Fatal(err)
			}
			if scenario == "unreadable" {
				data = append(data, '\n', '{')
			}
			writeTaskBoard(test, engine.team.dir, team.TaskBoardDoneFile, string(data))
			watch := newHandoffWatch(engine)
			freed := watch.reconcileTeamWorkspaces(now)
			if got, ok, err := engine.TeamTask(501); err != nil || !ok || got.State != want || (got.WS == key) != (want == TeamTaskWorking) {
				test.Fatalf("task = %+v, err = %v, want %s", got, err, want)
			}
			if want == TeamTaskWorking {
				if len(freed) != 0 || len(engine.workspaceOpenHandoffs(key)) != 1 {
					test.Fatalf("protected assignment released: %v", freed)
				}
				return
			}
			if len(freed) != 1 || freed[0] != key || len(watch.reconcileTeamWorkspaces(now)) != 0 {
				test.Fatalf("expected one release: %v", freed)
			}
			ended := handoffsOf(engine, key)[0]
			if teamHandoffOpen(ended) || (want == TeamTaskPaused) != !ended.Parked.IsZero() {
				test.Fatalf("incorrect archived handoff: %+v", ended)
			}
			if err := engine.ClaimTeamWorkspaceTask("discord:chatB", "ws1", "工作区1", "", "new work", 503); err != nil {
				test.Fatal(err)
			}
			if again := watch.reconcileTeamWorkspaces(now); len(again) != 0 {
				test.Fatalf("released after reuse: %v", again)
			}
			for workspace, id := range map[string]int{key: 503, "discord:ws2": 502} {
				if open := engine.workspaceOpenHandoffs(workspace); len(open) != 1 || open[0].Board != id {
					test.Fatalf("parallel assignment lost on %s: %+v", workspace, open)
				}
			}
		})
	}
}
