package core

import (
	"fmt"
	"net/http"
	"sort"
	"strings"
)

// One-shot timers (bothouse timer add) for the global tasks page (#2739), next to the cron jobs:
//
//	GET    /api/v1/timer[?project=x]  pending timers (not fired yet), soonest first
//	DELETE /api/v1/timer/<id>         cancel one, same as `bothouse timer del`
func (m *ManagementServer) handleTimers(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		mgmtError(w, http.StatusMethodNotAllowed, "GET only")
		return
	}
	if m.timerScheduler == nil {
		mgmtJSON(w, http.StatusOK, map[string]any{"timers": []*TimerJob{}})
		return
	}
	var jobs []*TimerJob
	if project := r.URL.Query().Get("project"); project != "" {
		jobs = m.timerScheduler.Store().ListByProject(project)
	} else {
		jobs = m.timerScheduler.Store().List()
	}
	pending := []*TimerJob{}
	for _, j := range jobs {
		if !j.Fired {
			pending = append(pending, j)
		}
	}
	sort.SliceStable(pending, func(a, b int) bool { return pending[a].ScheduledAt.Before(pending[b].ScheduledAt) })
	mgmtJSON(w, http.StatusOK, map[string]any{"timers": pending})
}

func (m *ManagementServer) handleTimerByID(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodDelete {
		mgmtError(w, http.StatusMethodNotAllowed, "DELETE only")
		return
	}
	if m.timerScheduler == nil {
		mgmtError(w, http.StatusServiceUnavailable, "timer scheduler not available")
		return
	}
	id := strings.Trim(strings.TrimPrefix(r.URL.Path, "/api/v1/timer/"), "/")
	if id == "" || strings.Contains(id, "/") {
		mgmtError(w, http.StatusBadRequest, "timer id required")
		return
	}
	if !m.timerScheduler.RemoveJob(id) {
		mgmtError(w, http.StatusNotFound, fmt.Sprintf("timer not found: %s", id))
		return
	}
	mgmtOK(w, "timer deleted")
}
