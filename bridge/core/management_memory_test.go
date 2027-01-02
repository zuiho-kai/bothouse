package core

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestManagementMemoryEndpoints(t *testing.T) {
	wikiDir := t.TempDir()
	pagePath := filepath.Join(wikiDir, "notes", "service.md")
	if err := os.MkdirAll(filepath.Dir(pagePath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(pagePath, []byte(sampleWikiZonesDoc), 0o644); err != nil {
		t.Fatal(err)
	}

	m := NewManagementServer(0, "", nil)
	m.SetDefaultWikiDir(wikiDir)

	mux := http.NewServeMux()
	m.registerMemoryRoutes(mux, "/api/v1")

	call := func(method, path string, body any) *httptest.ResponseRecorder {
		var buf bytes.Buffer
		if body != nil {
			_ = json.NewEncoder(&buf).Encode(body)
		}
		req := httptest.NewRequest(method, path, &buf)
		req.Header.Set("Content-Type", "application/json")
		rr := httptest.NewRecorder()
		mux.ServeHTTP(rr, req)
		return rr
	}

	// 1. Enqueue pending proposal.
	proposed := strings.Replace(sampleWikiZonesDoc, "<!-- bothouse:ai-end -->", "- API queued line\n<!-- bothouse:ai-end -->", 1)
	rr := call(http.MethodPost, "/api/v1/memory/pending", map[string]any{
		"page":             "notes/service.md",
		"source":           "nightly-ingest",
		"summary":          "add API queued line",
		"proposed_content": proposed,
	})
	if rr.Code != http.StatusOK {
		t.Fatalf("enqueue pending status=%d body=%s", rr.Code, rr.Body.String())
	}
	var enqueued struct {
		Data WikiPendingProposal `json:"data"`
	}
	_ = json.Unmarshal(rr.Body.Bytes(), &enqueued)
	if enqueued.Data.ID == "" {
		t.Fatalf("expected proposal ID, body=%s", rr.Body.String())
	}

	// 2. List pending proposals.
	rr = call(http.MethodGet, "/api/v1/memory/pending", nil)
	if rr.Code != http.StatusOK || !strings.Contains(rr.Body.String(), enqueued.Data.ID) {
		t.Fatalf("list pending unexpected: status=%d body=%s", rr.Code, rr.Body.String())
	}

	// 3. Approve proposal.
	rr = call(http.MethodPost, "/api/v1/memory/pending/approve", map[string]any{"id": enqueued.Data.ID})
	if rr.Code != http.StatusOK {
		t.Fatalf("approve pending status=%d body=%s", rr.Code, rr.Body.String())
	}
	afterRaw, _ := os.ReadFile(pagePath)
	if !strings.Contains(string(afterRaw), "API queued line") {
		t.Fatalf("expected approved content written to disk")
	}

	// 4. Forget preview (dry-run).
	rr = call(http.MethodPost, "/api/v1/memory/forget/preview", map[string]any{"session_id": "sess-alpha"})
	if rr.Code != http.StatusOK {
		t.Fatalf("forget preview status=%d body=%s", rr.Code, rr.Body.String())
	}
	var prevResp struct {
		Data WikiForgetResult `json:"data"`
	}
	_ = json.Unmarshal(rr.Body.Bytes(), &prevResp)
	if prevResp.Data.Applied || len(prevResp.Data.MatchedEntries) != 1 || len(prevResp.Data.ProtectedSkips) != 1 {
		t.Fatalf("unexpected forget preview: %+v", prevResp.Data)
	}

	// 5. Forget apply without confirm=true must fail with 400.
	rr = call(http.MethodPost, "/api/v1/memory/forget/apply", map[string]any{"session_id": "sess-alpha", "confirm": false})
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 without confirm=true, got %d body=%s", rr.Code, rr.Body.String())
	}

	// 6. Forget apply with confirm=true succeeds and keeps human zone.
	rr = call(http.MethodPost, "/api/v1/memory/forget/apply", map[string]any{"session_id": "sess-alpha", "confirm": true})
	if rr.Code != http.StatusOK {
		t.Fatalf("forget apply status=%d body=%s", rr.Code, rr.Body.String())
	}
	finalRaw, _ := os.ReadFile(pagePath)
	if strings.Contains(string(finalRaw), "Build cache hit rate") {
		t.Fatalf("expected sess-alpha AI entry removed after confirmed forget")
	}
	if !strings.Contains(string(finalRaw), "Keep production gateway untouched.") {
		t.Fatalf("human zone must survive confirmed forget")
	}
}

func TestResolveWikiDirPrefersConfiguredHomeWiki(t *testing.T) {
	home := t.TempDir()
	wiki := filepath.Join(home, "wiki")
	if err := os.MkdirAll(wiki, 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("HOME", home)
	t.Setenv("WIKI_DIR", "")
	t.Setenv("BOTHOUSE_WIKI_DIR", "")
	t.Setenv("BOTHOUSE_DATA_DIR", "")

	m := NewManagementServer(0, "", nil)
	m.wizardDataDir = t.TempDir()
	got, err := m.resolveWikiDir("")
	if err != nil {
		t.Fatalf("resolveWikiDir: %v", err)
	}
	if got != wiki {
		t.Fatalf("expected home wiki %q, got %q", wiki, got)
	}
}
