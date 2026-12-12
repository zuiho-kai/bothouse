package codex

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/chenhg5/cc-connect/core"
)

func TestProbeModel(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/responses" {
			t.Errorf("path %s", r.URL.Path)
		}
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = w.Write([]byte(`{"error":{"message":"分组 auto 下模型 astra 无可用渠道（distributor）","code":"model_not_found"}}`))
	}))
	defer srv.Close()
	a := &Agent{activeIdx: 0, providers: []core.ProviderConfig{{Name: "t", APIKey: "k", BaseURL: srv.URL}}}
	if nf, detail := a.ProbeModel(context.Background(), "astra"); !nf || detail == "" {
		t.Fatalf("not found = %v %q", nf, detail)
	}

	ok := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":{"message":"请求被拒绝"}}`))
	}))
	defer ok.Close()
	a = &Agent{activeIdx: 0, providers: []core.ProviderConfig{{Name: "t", APIKey: "k", BaseURL: ok.URL + "/v1"}}}
	if nf, _ := a.ProbeModel(context.Background(), "gpt-6.3-astra"); nf {
		t.Fatal("a 400 for the probe's shape is not 'no such model'")
	}
}
