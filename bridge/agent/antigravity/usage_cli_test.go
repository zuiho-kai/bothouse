package antigravity

import (
	"context"
	"testing"
)

// Shape of `agy usage --json` from agy 1.5.23 (captured 2026-12-04).
const agyUsageJSON = `{"status":"SUCCESS","command":{"name":"usage","data":{"groups":[
{"name":"Gemini Models","description":"Models within this group: Gemini 4 Hydrogen","buckets":[
{"id":"gemini-weekly","window":"weekly","remaining_fraction":0.72,"reset_time":"2030-12-08T06:01:15Z"},
{"id":"gemini-5h","window":"5h","remaining_fraction":0.94,"reset_time":"2030-12-03T18:19:26Z"}]},
{"name":"Claude and GPT models","description":"Models within this group: Claude Opus 5.5","buckets":[
{"id":"3p-weekly","window":"weekly","remaining_fraction":0,"reset_time":"2030-12-06T18:05:41Z"}]}]}}}`

func TestFetchViaCLIMapsAgyUsage(t *testing.T) {
	q := &quotaState{usageCLI: func(context.Context, string) ([]byte, error) { return []byte(agyUsageJSON), nil }}
	r, err := q.fetch(context.Background(), "agy", "gemini-4-hydrogen-medium")
	if err != nil {
		t.Fatal(err)
	}
	if len(r.Buckets) != 2 || r.Buckets[0].QuotaGroup != "gemini-" || !r.Buckets[0].Allowed || r.Buckets[0].Windows[0].UsedPercent != 28 {
		t.Fatalf("gemini bucket = %+v", r.Buckets)
	}
	if !r.Buckets[1].LimitReached {
		t.Fatalf("third-party bucket = %+v", r.Buckets[1])
	}
}
