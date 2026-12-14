package core

import (
	"testing"
	"time"
)

// #3065: the first live goal escalations (#3038, #3053) were dropped at delivery as
// "goal follow-up superseded", but the record kept Escalated and EscalationID, so the goal could
// never escalate again. These tests replay a round where each review is claimed (runs) and gets
// no result, the way it happens live.

// stallRound claims every queued review without an answer until the round escalates.
func (r *followRig) stallRound(from, to int) {
	claimed := map[string]bool{}
	for minutes := from; minutes <= to; minutes += 10 {
		r.pass(minutes)
		for _, job := range r.reviews() {
			if !claimed[job.ID] {
				claimed[job.ID] = true
				followSuperseded(r.roles[job.Project], job, true)
			}
		}
	}
}

func rearmRig(t *testing.T) (*followRig, teamTaskBoardItem, teamTaskBoardItem, teamTaskBoardItem) {
	r := newFollowRig(t, t.TempDir(), t.TempDir(), followFlowBase(), "jingyu", "jingyu", "caihongmao")
	goal, step, other := followIncidentItems()
	step.WS, step.SK, step.Paused, step.PausedAt = "", "room:main", "12-14 12:08", r.base.Format(time.RFC3339Nano)
	r.board(goal, step, other)
	r.pass(0)
	r.stallRound(30, 300)
	if n := len(r.escalations()); n != 1 {
		t.Fatalf("stalled round: want one escalation, got %d", n)
	}
	return r, goal, step, other
}

// b) A real delivery wakes the lead exactly once. Live #3038: the claimed third review left
// Started set, so the escalation was dead on arrival.
func TestGoalEscalationDeliveredOnce3065(t *testing.T) {
	r, _, _, _ := rearmRig(t)
	esc := r.escalations()[0]
	runner := r.roles[esc.Project]
	if followSuperseded(runner, esc, false) || followSuperseded(runner, esc, true) {
		t.Fatal("escalation after claimed reviews was dropped at delivery (#3038)")
	}
	if !followSuperseded(runner, esc, true) {
		t.Fatal("the same escalation delivered twice")
	}
	for _, minutes := range []int{310, 400, 600} {
		r.pass(minutes)
	}
	if n := len(r.escalations()); n != 1 {
		t.Fatalf("a delivered escalation must not repeat while the goal stands still: %d", n)
	}
	if rec := r.record(2496); !rec.Escalated || rec.EscalationID != esc.ID {
		t.Fatalf("delivered escalation must stay recorded, got escalated=%v id=%q", rec.Escalated, rec.EscalationID)
	}
}

// a) An escalation dropped before delivery does not count: the stalled goal escalates again,
// and that one is delivered once. Live #3053: the goal's version moved while it was queued.
func TestGoalEscalationDroppedRearms3065(t *testing.T) {
	r, goal, step, other := rearmRig(t)
	old := r.escalations()[0]
	goal.Bound = "room:ws9"
	r.board(goal, step, other)
	r.pass(305)
	if !followSuperseded(r.roles[old.Project], old, false) {
		t.Fatal("an escalation for an old version must be dropped")
	}
	if rec := r.record(2496); rec.Escalated || rec.EscalationID != "" {
		t.Fatalf("dropped escalation still recorded: escalated=%v id=%q", rec.Escalated, rec.EscalationID)
	}
	r.stallRound(310, 600)
	esc := r.escalations()
	if len(esc) != 2 {
		t.Fatalf("still stalled after a dropped escalation: want a second escalation, got %d", len(esc))
	}
	fresh := esc[1]
	if fresh.ID == old.ID || followSuperseded(r.roles[fresh.Project], fresh, true) {
		t.Fatal("the re-armed escalation must be delivered")
	}
	if !followSuperseded(r.roles[fresh.Project], fresh, true) {
		t.Fatal("the re-armed escalation delivered twice")
	}
	r.pass(700)
	if n := len(r.escalations()); n != 2 {
		t.Fatalf("delivered escalation repeated: %d", n)
	}
}

// c) A user stop still voids a queued escalation, and nothing escalates while stopped.
func TestGoalEscalationVoidOnStop3065(t *testing.T) {
	r, goal, step, other := rearmRig(t)
	esc := r.escalations()[0]
	goal.UserPaused, goal.Halted, goal.Paused, goal.PauseWhy, goal.GoalVersion = true, true, "12-14 17:40", "用户叫停", 2
	goal.PausedAt = r.base.Add(305 * time.Minute).Format(time.RFC3339Nano)
	r.board(goal, step, other)
	r.pass(305)
	if !followSuperseded(r.roles[esc.Project], esc, false) || !followSuperseded(r.roles[esc.Project], esc, true) {
		t.Fatal("a queued escalation must not run after the user stopped the goal")
	}
	for _, minutes := range []int{310, 400, 700} {
		r.pass(minutes)
	}
	if n := len(r.escalations()); n != 1 {
		t.Fatalf("stopped goal escalated again: %d", n)
	}
}

// a, same version) A drop that does not change the version (here: the record was paused while
// queued) must re-arm with a new job ID; the timer store skips an ID it already holds.
func TestGoalEscalationRearmsSameVersion3065(t *testing.T) {
	r, _, _, _ := rearmRig(t)
	old := r.escalations()[0]
	setPaused := func(paused bool) {
		if err := followTransaction(r.dir, func(book followBook) bool { book[2496].Paused = paused; return true }); err != nil {
			t.Fatal(err)
		}
	}
	setPaused(true)
	if !followSuperseded(r.roles[old.Project], old, false) {
		t.Fatal("escalation must be dropped while the record is paused")
	}
	setPaused(false)
	r.pass(310)
	esc := r.escalations()
	if len(esc) != 2 || esc[1].ID == old.ID {
		t.Fatalf("same-version re-arm: want a second escalation with a new ID, got %d", len(esc))
	}
	if rec := r.record(2496); rec.Version != old.FollowVersion || rec.EscalationID != esc[1].ID {
		t.Fatalf("re-arm must stay on the same version and point at the new job, got version=%q id=%q", rec.Version, rec.EscalationID)
	}
	if followSuperseded(r.roles[esc[1].Project], esc[1], true) || !followSuperseded(r.roles[esc[1].Project], esc[1], true) {
		t.Fatal("the re-armed escalation must be delivered exactly once")
	}
}
