package core

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func newTestDebugServer(token string) (*ManagementServer, http.Handler) {
	m := NewManagementServer(0, token, nil)
	mux := http.NewServeMux()
	m.registerDebugRoutes(mux, "/api/v1")
	return m, mux
}

func TestDebugMemoryEndpointLoopbackAndAuth(t *testing.T) {
	const token = "secret-debug-token"
	m, mux := newTestDebugServer(token)

	// Attach a minimal engine with a session so engine metrics are populated.
	sm := NewSessionManager(t.TempDir() + "/sessions.json")
	s := sm.GetOrCreateActive("chat:1")
	s.AddHistory("user", "hello")
	s.AddHistory("assistant", "world")
	m.RegisterEngine("demo", &Engine{name: "demo", sessions: sm})

	t.Run("loopback IPv4 with valid bearer token succeeds", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/debug/memory", nil)
		req.RemoteAddr = "127.0.0.1:54321"
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
		}
		var payload struct {
			Data struct {
				PID        int            `json:"pid"`
				Goroutines int            `json:"goroutines"`
				Mem        map[string]any `json:"mem"`
				Engines    map[string]struct {
					Sessions        int `json:"sessions"`
					HistoryInMemory int `json:"history_in_memory"`
					HistoryOnDisk   int `json:"history_on_disk"`
				} `json:"engines"`
			} `json:"data"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &payload); err != nil {
			t.Fatalf("decode json: %v", err)
		}
		if payload.Data.PID <= 0 || payload.Data.Goroutines <= 0 {
			t.Fatalf("unexpected pid/goroutines: %+v", payload.Data)
		}
		if _, ok := payload.Data.Mem["heap_alloc_bytes"]; !ok {
			t.Fatalf("missing heap_alloc_bytes in mem: %+v", payload.Data.Mem)
		}
		eng, ok := payload.Data.Engines["demo"]
		if !ok || eng.Sessions != 1 || eng.HistoryInMemory != 2 {
			t.Fatalf("unexpected engine stats: %+v", payload.Data.Engines)
		}
	})

	t.Run("loopback IPv6 succeeds", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/debug/memory", nil)
		req.RemoteAddr = "[::1]:54321"
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
		}
	})

	t.Run("non-loopback RemoteAddr rejected with 403", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/debug/memory", nil)
		req.RemoteAddr = "10.0.0.42:54321"
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Fatalf("expected 403 for non-loopback peer, got %d", rec.Code)
		}
	})

	t.Run("proxy headers rejected with 403 even from loopback or with empty value", func(t *testing.T) {
		for _, hdr := range []string{
			"X-Forwarded-For",
			"Forwarded",
			"X-Real-Ip",
			"X-Forwarded-Host",
			"X-Forwarded-Proto",
			"CF-Connecting-IP",
			"True-Client-IP",
		} {
			for _, val := range []string{"203.0.113.9", ""} {
				req := httptest.NewRequest(http.MethodGet, "/api/v1/debug/memory", nil)
				req.RemoteAddr = "127.0.0.1:54321"
				req.Header.Set("Authorization", "Bearer "+token)
				req.Header.Set(hdr, val)
				rec := httptest.NewRecorder()
				mux.ServeHTTP(rec, req)
				if rec.Code != http.StatusForbidden {
					t.Fatalf("expected 403 when %s=%q set, got %d", hdr, val, rec.Code)
				}
			}
		}
	})

	t.Run("missing, invalid, or query-param token rejected with 401", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodGet, "/api/v1/debug/memory", nil)
		req.RemoteAddr = "127.0.0.1:54321"
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("expected 401 without token, got %d", rec.Code)
		}

		// Query-string token must not be accepted on debug routes.
		req = httptest.NewRequest(http.MethodGet, "/api/v1/debug/memory?token="+token, nil)
		req.RemoteAddr = "127.0.0.1:54321"
		rec = httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("expected 401 for query token, got %d", rec.Code)
		}
	})

	t.Run("empty server token rejected with 403", func(t *testing.T) {
		for _, emptyTok := range []string{"", "   "} {
			_, emptyMux := newTestDebugServer(emptyTok)
			for _, path := range []string{"/api/v1/debug/memory", "/api/v1/debug/pprof/heap?debug=1"} {
				req := httptest.NewRequest(http.MethodGet, path, nil)
				req.RemoteAddr = "127.0.0.1:54321"
				rec := httptest.NewRecorder()
				emptyMux.ServeHTTP(rec, req)
				if rec.Code != http.StatusForbidden {
					t.Fatalf("expected 403 for empty token %q on %s, got %d", emptyTok, path, rec.Code)
				}
			}
		}
	})

	t.Run("CORS headers are not emitted on debug endpoints", func(t *testing.T) {
		corsSrv := NewManagementServer(0, token, []string{"*"})
		corsMux := http.NewServeMux()
		corsSrv.registerDebugRoutes(corsMux, "/api/v1")
		req := httptest.NewRequest(http.MethodGet, "/api/v1/debug/memory", nil)
		req.RemoteAddr = "127.0.0.1:54321"
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Origin", "https://example.invalid")
		rec := httptest.NewRecorder()
		corsMux.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("status=%d body=%s", rec.Code, rec.Body.String())
		}
		if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "" {
			t.Fatalf("expected no CORS header on debug route, got %q", got)
		}
	})

	t.Run("POST rejected with 405", func(t *testing.T) {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/debug/memory", nil)
		req.RemoteAddr = "127.0.0.1:54321"
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusMethodNotAllowed {
			t.Fatalf("expected 405 for POST, got %d", rec.Code)
		}
	})
}

func TestDebugPprofEndpoints(t *testing.T) {
	const token = "secret-pprof-token"
	_, mux := newTestDebugServer(token)

	for _, path := range []string{
		"/api/v1/debug/pprof/",
		"/api/v1/debug/pprof/heap?debug=1",
		"/api/v1/debug/pprof/goroutine?debug=1",
		"/api/v1/debug/pprof/allocs?debug=1",
	} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.RemoteAddr = "127.0.0.1:12345"
		req.Header.Set("Authorization", "Bearer "+token)
		rec := httptest.NewRecorder()
		mux.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("GET %s: status=%d body=%s", path, rec.Code, rec.Body.String())
		}
		if rec.Body.Len() == 0 {
			t.Fatalf("GET %s: empty body", path)
		}
	}

	// Heap debug=1 should include runtime heap header.
	req := httptest.NewRequest(http.MethodGet, "/api/v1/debug/pprof/heap?debug=1", nil)
	req.RemoteAddr = "127.0.0.1:12345"
	req.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if !strings.Contains(rec.Body.String(), "heap profile:") {
		t.Fatalf("expected heap profile output, got: %.120s", rec.Body.String())
	}

	// Unknown sub-route returns 404.
	req = httptest.NewRequest(http.MethodGet, "/api/v1/debug/pprof/unknown", nil)
	req.RemoteAddr = "127.0.0.1:12345"
	req.Header.Set("Authorization", "Bearer "+token)
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for unknown pprof profile, got %d", rec.Code)
	}

	// Remote caller blocked on pprof as well.
	req = httptest.NewRequest(http.MethodGet, "/api/v1/debug/pprof/heap", nil)
	req.RemoteAddr = "192.168.1.50:12345"
	req.Header.Set("Authorization", "Bearer "+token)
	rec = httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("expected 403 for remote pprof caller, got %d", rec.Code)
	}
}
