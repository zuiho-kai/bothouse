package core

import (
	"net/http"
	"testing"
	"time"
)

func TestExecutionChangeBlocksPassAndRetry(t *testing.T) {
	for _, scenario := range []string{"changed", "stopped", "goal stopped"} {
		t.Run(scenario, func(t *testing.T) {
			engine, platform, _, item := heldFixture(t)
			item.Bound = time.Now().Add(-time.Hour).UTC().Format(time.RFC3339Nano)
			writeReviewBoard(t, engine, *item)
			holdForTest(t, engine, platform, item, "")
			previous := engine.heldReportFor(item.ID)
			if previous == nil {
				t.Fatal("missing initial report")
			}
			switch scenario {
			case "changed":
				item.Bound = time.Now().UTC().Format(time.RFC3339Nano)
				writeReviewBoard(t, engine, *item)
			case "stopped":
				item.Paused, item.Halted = "12-15 00:10", true
				writeReviewBoard(t, engine, *item)
			case "goal stopped":
				writeReviewBoard(t, engine, *item, teamTaskBoardItem{ID: 47, Goal: true, GoalSteps: []int{item.ID}, UserPaused: true})
			}
			if result := verdictCall(t, engine, item.ID, "pass", "逐条：入口已核实"); result.Code != http.StatusConflict {
				t.Fatalf("stale pass returned %d", result.Code)
			}
			if _, ok := taskVerdictSince(engine.dataDir, item.ID, previous.CreatedAt); ok {
				t.Fatal("refused pass was saved")
			}
			if err := engine.deliverHeldReport(previous.Key, "先前放行", false); err == nil {
				t.Fatal("stale retry succeeded")
			}
			if scenario == "changed" {
				if engine.reportHeldForLead(platform.Name(), item.ID) {
					t.Fatal("old report blocks the new handoff")
				}
				holdForTest(t, engine, platform, item, "")
				current := engine.heldReportFor(item.ID)
				if current == nil || current.Key == previous.Key || current.HeldBound != item.Bound {
					t.Fatalf("new handoff did not get its own report: %+v", current)
				}
			} else {
				engine.recoverPendingReports(true)
				if engine.heldReportFor(item.ID) != nil {
					t.Fatal("recovery left a stopped report pending")
				}
			}
			if posts := platform.sentTo("discord:chat1"); len(posts) != 0 {
				t.Fatalf("unexpected delivery: %q", posts)
			}
		})
	}
}
