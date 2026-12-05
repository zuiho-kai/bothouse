package codex

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"

	"github.com/chenhg5/cc-connect/core"
)

const liveCatalogBody = `{"models":[
 {"slug":"gpt-6.2-sol","description":"Fast","visibility":"list","supported_in_api":true},
 {"slug":"gpt-6.2-astra","visibility":"list","supported_in_api":true},
 {"slug":"gpt-reserve","visibility":"hide","supported_in_api":true}
]}`

const staleCacheBody = `{"models":[{"slug":"gpt-6.1-sol","visibility":"list","supported_in_api":true}]}`

func setupLiveModels(t *testing.T, handler http.HandlerFunc) (home string, hits *int32) {
	t.Helper()
	hits = new(int32)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(hits, 1)
		handler(w, r)
	}))
	t.Cleanup(srv.Close)
	oldURL, oldClient := codexModelsURL, codexModelsHTTPClient
	codexModelsURL, codexModelsHTTPClient = srv.URL+"/backend-api/codex/models", srv.Client()
	t.Cleanup(func() { codexModelsURL, codexModelsHTTPClient = oldURL, oldClient })

	home = t.TempDir()
	auth := `{"tokens":{"access_token":"tok-1","account_id":"acct-1"}}`
	if err := os.WriteFile(filepath.Join(home, "auth.json"), []byte(auth), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(home, "models_cache.json"), []byte(staleCacheBody), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CODEX_HOME", home)
	t.Setenv("OPENAI_API_KEY", "")
	return home, hits
}

func modelNames(ms []core.ModelOption) []string {
	out := make([]string, len(ms))
	for i, m := range ms {
		out[i] = m.Name
	}
	return out
}

func TestAvailableModels_LiveChatGPTCatalogBeatsStaleCache(t *testing.T) {
	_, hits := setupLiveModels(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("client_version") != codexModelsClientVersion {
			t.Errorf("client_version = %q", r.URL.Query().Get("client_version"))
		}
		if r.Header.Get("Authorization") != "Bearer tok-1" || r.Header.Get("ChatGPT-Account-Id") != "acct-1" {
			t.Errorf("auth headers = %q / %q", r.Header.Get("Authorization"), r.Header.Get("ChatGPT-Account-Id"))
		}
		_, _ = w.Write([]byte(liveCatalogBody))
	})
	a := &Agent{activeIdx: -1}
	got := modelNames(a.AvailableModels(context.Background()))
	if len(got) != 2 || got[0] != "gpt-6.2-sol" || got[1] != "gpt-6.2-astra" {
		t.Fatalf("models = %v, want [gpt-6.2-sol gpt-6.2-astra]", got)
	}
	// Second call within the TTL reuses the catalog.
	_ = a.AvailableModels(context.Background())
	if n := atomic.LoadInt32(hits); n != 1 {
		t.Fatalf("catalog requests = %d, want 1 (cached)", n)
	}
}

func TestAvailableModels_LiveFailureFallsBackToCache(t *testing.T) {
	setupLiveModels(t, func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "unauthorized", http.StatusUnauthorized)
	})
	a := &Agent{activeIdx: -1}
	got := modelNames(a.AvailableModels(context.Background()))
	if len(got) != 1 || got[0] != "gpt-6.1-sol" {
		t.Fatalf("models = %v, want fallback [gpt-6.1-sol]", got)
	}
	if a.liveModels.models != nil {
		t.Fatalf("failed fetch must not be cached")
	}
}

func TestAvailableModels_ActiveProviderSkipsChatGPTCatalog(t *testing.T) {
	_, hits := setupLiveModels(t, func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(liveCatalogBody))
	})
	a := &Agent{activeIdx: 0, providers: []core.ProviderConfig{{Name: "relay", Models: []core.ModelOption{{Name: "relay-model"}}}}}
	got := modelNames(a.AvailableModels(context.Background()))
	if len(got) != 1 || got[0] != "relay-model" {
		t.Fatalf("models = %v, want [relay-model]", got)
	}
	a2 := &Agent{activeIdx: 0, providers: []core.ProviderConfig{{Name: "relay"}}}
	_ = a2.AvailableModels(context.Background())
	if n := atomic.LoadInt32(hits); n != 0 {
		t.Fatalf("catalog requests = %d, want 0 with an active bridge provider", n)
	}
}
