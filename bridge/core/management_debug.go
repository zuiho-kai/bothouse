package core

import (
	"crypto/subtle"
	"net"
	"net/http"
	"net/http/pprof"
	"os"
	"runtime"
	"strings"
	"time"
)

var debugDisallowedProxyHeaders = []string{
	"X-Forwarded-For",
	"Forwarded",
	"X-Real-Ip",
	"X-Forwarded-Host",
	"X-Forwarded-Proto",
	"CF-Connecting-IP",
	"True-Client-IP",
}

// isLoopbackRequest reports whether r arrived directly from a loopback peer
// without any reverse-proxy forwarding header present.
func isLoopbackRequest(r *http.Request) bool {
	if r == nil {
		return false
	}
	for _, h := range debugDisallowedProxyHeaders {
		if _, ok := r.Header[http.CanonicalHeaderKey(h)]; ok {
			return false
		}
	}
	host := strings.TrimSpace(r.RemoteAddr)
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	ip := net.ParseIP(strings.Trim(host, "[]"))
	return ip != nil && ip.IsLoopback()
}

func (m *ManagementServer) authenticateDebugBearer(r *http.Request) bool {
	token := strings.TrimSpace(m.token)
	if token == "" {
		return false
	}
	auth := r.Header.Get("Authorization")
	if !strings.HasPrefix(auth, "Bearer ") {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(strings.TrimPrefix(auth, "Bearer ")), []byte(token)) == 1
}

// wrapLoopback restricts debug endpoints to direct loopback callers with a
// configured non-empty management token sent strictly via Authorization: Bearer.
// Query-string tokens and CORS headers are intentionally disallowed.
func (m *ManagementServer) wrapLoopback(handler http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		defer drainRequestBody(r)
		if !isLoopbackRequest(r) {
			mgmtError(w, http.StatusForbidden, "debug endpoints are restricted to loopback (127.0.0.1 / ::1)")
			return
		}
		if strings.TrimSpace(m.token) == "" {
			mgmtError(w, http.StatusForbidden, "debug endpoints require a configured management token")
			return
		}
		if !m.authenticateDebugBearer(r) {
			mgmtError(w, http.StatusUnauthorized, "unauthorized")
			return
		}
		handler(w, r)
	}
}

func (m *ManagementServer) registerDebugRoutes(mux *http.ServeMux, prefix string) {
	mux.HandleFunc(prefix+"/debug/memory", m.wrapLoopback(m.handleDebugMemory))
	mux.HandleFunc(prefix+"/debug/pprof/", m.wrapLoopback(m.handleDebugPprof))
}

func (m *ManagementServer) handleDebugMemory(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var ms runtime.MemStats
	runtime.ReadMemStats(&ms)

	m.mu.RLock()
	engineStats := make(map[string]any, len(m.engines))
	for name, e := range m.engines {
		if e == nil {
			continue
		}
		info := map[string]any{}
		if e.sessions != nil {
			sessions := e.sessions.AllSessions()
			histInMem, histOnDisk := 0, 0
			for _, s := range sessions {
				s.mu.Lock()
				histInMem += len(s.History)
				histOnDisk += s.histDiskCount
				s.mu.Unlock()
			}
			info["sessions"] = len(sessions)
			info["history_in_memory"] = histInMem
			info["history_on_disk"] = histOnDisk
		}
		e.teamExit.mu.Lock()
		info["team_reports_loaded"] = e.teamExit.reportsLoaded
		info["team_reports_count"] = len(e.teamExit.reports)
		e.teamExit.mu.Unlock()
		engineStats[name] = info
	}
	m.mu.RUnlock()

	mgmtJSON(w, http.StatusOK, map[string]any{
		"pid":            os.Getpid(),
		"uptime_seconds": int64(time.Since(m.startedAt).Seconds()),
		"goroutines":     runtime.NumGoroutine(),
		"mem": map[string]any{
			"heap_alloc_bytes":   ms.HeapAlloc,
			"heap_inuse_bytes":   ms.HeapInuse,
			"heap_idle_bytes":    ms.HeapIdle,
			"heap_released_bytes": ms.HeapReleased,
			"heap_sys_bytes":     ms.HeapSys,
			"heap_objects":       ms.HeapObjects,
			"stack_inuse_bytes":  ms.StackInuse,
			"sys_bytes":          ms.Sys,
			"total_alloc_bytes":  ms.TotalAlloc,
			"next_gc_bytes":      ms.NextGC,
			"num_gc":             ms.NumGC,
		},
		"engines": engineStats,
	})
}

func (m *ManagementServer) handleDebugPprof(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	sub := strings.TrimPrefix(r.URL.Path, "/api/v1/debug/pprof/")
	switch sub {
	case "":
		pprof.Index(w, r)
	case "cmdline":
		pprof.Cmdline(w, r)
	case "profile":
		pprof.Profile(w, r)
	case "symbol":
		pprof.Symbol(w, r)
	case "trace":
		pprof.Trace(w, r)
	case "allocs", "block", "goroutine", "heap", "mutex", "threadcreate":
		pprof.Handler(sub).ServeHTTP(w, r)
	default:
		http.NotFound(w, r)
	}
}
