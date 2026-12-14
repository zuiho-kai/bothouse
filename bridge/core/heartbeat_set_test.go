package core

import "testing"

func TestHeartbeatSet(t *testing.T) {
	dir := t.TempDir()
	hs := NewHeartbeatScheduler(dir)
	hs.Register("m", HeartbeatConfig{}, nil, "")
	hs.Start()
	defer hs.Stop()
	if err := hs.Set("other", true, 60, "cloud_web:room-1"); err != ErrHeartbeatNoProject {
		t.Fatalf("unknown project: %v", err)
	}
	if err := hs.Set("m", true, 60, ""); err != ErrHeartbeatNoChannel {
		t.Fatalf("no channel: %v", err)
	}
	if hs.Status("m") != nil {
		t.Fatal("a refused heartbeat shows as set")
	}
	if err := hs.Set("m", true, 60, "cloud_web:room-1"); err != nil {
		t.Fatal(err)
	}
	if hs.entries["m"].ticker == nil {
		t.Fatal("not ticking")
	}

	// Off in config.toml, on in the UI: still on after a restart, off after it was switched off.
	restart := func() *HeartbeatStatus {
		next := NewHeartbeatScheduler(dir)
		next.Register("m", HeartbeatConfig{}, nil, "")
		return next.Status("m")
	}
	if st := restart(); st == nil || st.Paused || st.IntervalMins != 60 || st.SessionKey != "cloud_web:room-1" {
		t.Fatalf("after restart: %+v", st)
	}
	if err := hs.Set("m", true, 30, ""); err != nil {
		t.Fatal(err)
	}
	if st := restart(); st == nil || st.IntervalMins != 30 || st.SessionKey != "cloud_web:room-1" {
		t.Fatalf("after interval change: %+v", st)
	}
	if err := hs.Set("m", false, 0, ""); err != nil {
		t.Fatal(err)
	}
	if st := restart(); st == nil || !st.Paused {
		t.Fatalf("after switching off: %+v", st)
	}
}
