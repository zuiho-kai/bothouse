package main

import (
	"strings"
	"testing"

	"github.com/chenhg5/cc-connect/core"
)

func TestHotLoadRejectedHeartbeatLeavesProjectRetryable(t *testing.T) {
	rt, head := newHotRuntime(t, "beat-old")
	old := rt.engines["beat-old"]
	clock := core.NewNextClock(nil)
	defer clock.Close()
	rt.hbSched.UseNextClock(clock)
	if err := rt.hbSched.Start(); err != nil {
		t.Fatal(err)
	}
	defer rt.hbSched.Stop()
	config := head + hotProject("beat-old", "", false) + hotProject("beat-new", "", false)
	writeHotConfig(t, rt.configPath, config+`
[projects.heartbeat]
enabled = true
session_key = "hotfake:room"
interval_mins = 1
`)
	res := rt.HotLoad()
	if len(res.Added) != 0 || !strings.Contains(res.Failed["beat-new"], "heartbeat") {
		t.Fatalf("heartbeat was rejected, got %+v", res)
	}
	if rt.engines["beat-old"] != old || rt.engines["beat-new"] != nil || rt.hbSched.Status("beat-new") != nil {
		t.Fatal("hot load disturbed an existing project or kept a failed one")
	}
	for _, p := range hotFakePlatformsOf("beat-new") {
		if !p.stopped {
			t.Fatal("failed project still connected")
		}
	}
	// The same project may be retried without a heartbeat.
	writeHotConfig(t, rt.configPath, config)
	if got := rt.HotLoad(); len(got.Added) != 1 || got.Added[0] != "beat-new" || len(got.Failed) != 0 {
		t.Fatalf("could not retry project: %+v", got)
	}
}
