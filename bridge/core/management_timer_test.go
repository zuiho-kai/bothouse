package core

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// The global tasks page lists pending one-shot timers soonest first and can cancel one (#2739).
func TestManagementTimersListAndDelete(t *testing.T) {
	store, err := NewTimerStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	for _, j := range []*TimerJob{
		{ID: "late", Project: "p", SessionKey: "discord:1", ScheduledAt: now.Add(2 * time.Hour), Prompt: "b"},
		{ID: "soon", Project: "p", SessionKey: "discord:1", ScheduledAt: now.Add(time.Hour), Prompt: "a"},
		{ID: "gone", Project: "p", SessionKey: "discord:1", ScheduledAt: now.Add(-time.Hour), Prompt: "c", Fired: true},
	} {
		if err := store.Add(j); err != nil {
			t.Fatal(err)
		}
	}
	m := &ManagementServer{timerScheduler: NewTimerScheduler(store)}

	rec := httptest.NewRecorder()
	m.handleTimers(rec, httptest.NewRequest(http.MethodGet, "/api/v1/timer", nil))
	var got struct {
		Data struct {
			Timers []TimerJob `json:"timers"`
		} `json:"data"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("%v: %s", err, rec.Body.String())
	}
	if len(got.Data.Timers) != 2 || got.Data.Timers[0].ID != "soon" || got.Data.Timers[1].ID != "late" {
		t.Fatalf("pending timers soonest first, got %s", rec.Body.String())
	}

	rec = httptest.NewRecorder()
	m.handleTimerByID(rec, httptest.NewRequest(http.MethodDelete, "/api/v1/timer/soon", nil))
	if rec.Code != http.StatusOK || store.Get("soon") != nil {
		t.Fatalf("delete: %d %s", rec.Code, rec.Body.String())
	}
	rec = httptest.NewRecorder()
	m.handleTimerByID(rec, httptest.NewRequest(http.MethodDelete, "/api/v1/timer/soon", nil))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("second delete: want 404, got %d", rec.Code)
	}
}
