package core

import (
	"io"
	"net/http"
	"reflect"
	"time"
)

func (m *ManagementServer) handleLivestreamEvents(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		mgmtError(w, http.StatusMethodNotAllowed, "GET only")
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		mgmtError(w, http.StatusInternalServerError, "streaming unavailable")
		return
	}

	w.Header().Set("X-Accel-Buffering", "no")
	stream := pcSSE{w: w}
	names := []string{"youtube", "twitch"}
	previous := m.configuredModuleRows(names)
	stream.event("snapshot", previous)

	check := time.NewTicker(2 * time.Second)
	defer check.Stop()
	heartbeat := time.NewTicker(15 * time.Second)
	defer heartbeat.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-check.C:
			current := m.configuredModuleRows(names)
			if !reflect.DeepEqual(current, previous) {
				stream.event("snapshot", current)
				previous = current
			}
		case <-heartbeat.C:
			if _, err := io.WriteString(w, ": keepalive\n\n"); err != nil {
				return
			}
			flusher.Flush()
		}
	}
}
