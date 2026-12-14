package core

import (
	"testing"
	"time"
)

// #2838: the bridge names the models in use without a price when it starts: those the
// ledger saw in the last days and those only configured so far.
func TestUnpricedModelsInUse(t *testing.T) {
	prices := map[string]TokenPrice{"claude-fable-5-1": {Input: 1, Output: 5}, "known": {Input: 1}}
	l := NewUsageLedger(t.TempDir(), prices)
	now := time.Now()
	for i, m := range []string{"known", "brand-new", "brand-new", "claude-fable-5-2", syntheticModel} {
		if err := l.Record(UsageRecord{Key: string(rune('a' + i)), Time: now.Add(-time.Hour), Model: m, Output: 10, Known: true}); err != nil {
			t.Fatal(err)
		}
	}
	got := l.UnpricedModels(now.Add(-unpricedLookback), now, []string{"only-configured", "known", ""})
	want := []UnpricedModel{{"brand-new", 2, ""}, {"claude-fable-5-2", 1, "claude-fable-5-1"}, {"only-configured", 0, ""}}
	if len(got) != len(want) {
		t.Fatalf("got %+v, want %+v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("got %+v, want %+v", got, want)
		}
	}
	if rep := ReportUnpricedModels(l, nil, now); len(rep) != 2 {
		t.Fatalf("report listed %+v, want the two models the ledger saw", rep)
	}
}
