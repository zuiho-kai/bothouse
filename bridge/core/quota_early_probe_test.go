package core

import (
	"context"
	"testing"
	"time"
)

// #2310: a week-long deadline from one error line is lifted once the measured
// quota is usable, one retry interval after the cooldown starts.
func TestQuotaEarlyProbeLiftsLongCooldownWhenMeasuredUsable(t *testing.T) {
	e := setupQuotaTestEngine(t)
	now := time.Now()
	until := now.Add(166 * time.Hour)
	e.quotaState.Until, e.quotaUntil = until, until
	usable := false
	calls := 0
	e.quotaProbeFn = func(context.Context) (bool, time.Duration, error) {
		calls++
		return usable, 0, nil
	}
	e.quotaTick(now)
	if calls != 0 || !e.quotaCooling().Equal(until) {
		t.Fatalf("fresh cooldown probed at once: calls=%d cooling=%v", calls, e.quotaCooling())
	}
	e.quotaTick(now.Add(quotaProbeBackoffMax + time.Second))
	if calls != 1 || !e.quotaCooling().Equal(until) {
		t.Fatalf("exhausted measurement changed the deadline: calls=%d cooling=%v", calls, e.quotaCooling())
	}
	usable = true
	e.quotaTick(now.Add(2*quotaProbeBackoffMax + 2*time.Second))
	if calls != 2 || !e.quotaCooling().IsZero() || e.quotaState.ProbeStatus != "available" {
		t.Fatalf("usable measurement did not lift: calls=%d state=%+v", calls, e.quotaState)
	}
}
