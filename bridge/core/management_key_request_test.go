package core

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

const testSecretKey = "sk-test-secret-0123456789"

// lockedProviderAgent guards the stub's providers: the handler writes them on the server goroutine.
type lockedProviderAgent struct {
	stubProviderAgent
	mu sync.Mutex
}

func (a *lockedProviderAgent) ListProviders() []ProviderConfig {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]ProviderConfig(nil), a.providers...)
}

func (a *lockedProviderAgent) SetProviders(p []ProviderConfig) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.providers = p
}

func (a *lockedProviderAgent) GetActiveProvider() *ProviderConfig {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.stubProviderAgent.GetActiveProvider()
}

func (h *keyReqHarness) snapshot() (saved, opened []string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]string(nil), h.saved...), append([]string(nil), h.opened...)
}

type keyReqHarness struct {
	ts     *httptest.Server
	agent  *lockedProviderAgent
	mu     sync.Mutex
	saved  []string // "project/provider=key"
	opened []string
	failOn bool
}

func newKeyReqHarness(t *testing.T) *keyReqHarness {
	t.Helper()
	h := &keyReqHarness{agent: &lockedProviderAgent{stubProviderAgent: stubProviderAgent{
		providers: []ProviderConfig{{Name: "relay", BaseURL: "https://relay.example/v1", Model: "m1"}, {Name: "other"}},
		active:    "relay",
	}}}
	e := NewEngine("demo", h.agent, nil, "", LangEnglish)
	mgmt := NewManagementServer(0, "tok", nil)
	mgmt.RegisterEngine("demo", e)
	mgmt.SetKeyRequestOpener(func(path string) {
		h.mu.Lock()
		h.opened = append(h.opened, path)
		h.mu.Unlock()
	})
	mgmt.SetSaveProviderAPIKey(func(project, provider, key string) error {
		h.mu.Lock()
		defer h.mu.Unlock()
		if h.failOn {
			return errors.New("disk full")
		}
		h.saved = append(h.saved, project+"/"+provider+"="+key)
		return nil
	})
	h.ts = httptest.NewServer(mgmt.buildHandler(http.NewServeMux()))
	t.Cleanup(h.ts.Close)
	return h
}

func (h *keyReqHarness) do(t *testing.T, method, path string, body any) (int, string) {
	t.Helper()
	var rd io.Reader
	if body != nil {
		b, _ := json.Marshal(body)
		rd = bytes.NewReader(b)
	}
	req, _ := http.NewRequest(method, h.ts.URL+"/api/v1"+path, rd)
	req.Header.Set("Authorization", "Bearer tok")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(b)
}

// start opens a request in the background and waits until the panel can see it.
func (h *keyReqHarness) start(t *testing.T, body map[string]any) (id string, result chan string) {
	t.Helper()
	result = make(chan string, 1)
	go func() {
		_, out := h.do(t, http.MethodPost, "/key-requests", body)
		result <- out
	}()
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		_, out := h.do(t, http.MethodGet, "/key-requests", nil)
		var list struct {
			Data struct {
				Requests []struct{ ID string } `json:"requests"`
			} `json:"data"`
		}
		_ = json.Unmarshal([]byte(out), &list)
		if len(list.Data.Requests) > 0 {
			return list.Data.Requests[0].ID, result
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("key request never showed up")
	return "", nil
}

func waitResult(t *testing.T, ch chan string) string {
	t.Helper()
	select {
	case out := <-ch:
		return out
	case <-time.After(5 * time.Second):
		t.Fatal("ask-key request did not return")
	}
	return ""
}

func TestKeyRequest_SubmitSavesAndNeverEchoesKey(t *testing.T) {
	h := newKeyReqHarness(t)
	id, res := h.start(t, map[string]any{"project": "demo"})

	_, list := h.do(t, http.MethodGet, "/key-requests", nil)
	for _, want := range []string{`"provider":"relay"`, `"base_url":"https://relay.example/v1"`, `"model":"m1"`} {
		if !strings.Contains(list, want) {
			t.Fatalf("pending list %s lacks %s", list, want)
		}
	}
	if _, opened := h.snapshot(); len(opened) != 1 || opened[0] != "/key-request?id="+id {
		t.Fatalf("opener got %v", opened)
	}

	code, out := h.do(t, http.MethodPost, "/key-requests/"+id+"/submit", map[string]string{"api_key": "  " + testSecretKey + "\n"})
	if code != http.StatusOK || strings.Contains(out, testSecretKey) {
		t.Fatalf("submit = %d %s", code, out)
	}
	got := waitResult(t, res)
	if !strings.Contains(got, `"status":"saved"`) || !strings.Contains(got, `"provider":"relay"`) || strings.Contains(got, testSecretKey) {
		t.Fatalf("ask result = %s", got)
	}
	if saved, _ := h.snapshot(); len(saved) != 1 || saved[0] != "demo/relay="+testSecretKey {
		t.Fatalf("saved = %v", saved)
	}
	if p := h.agent.ListProviders(); p[0].APIKey != testSecretKey || p[1].APIKey != "" {
		t.Fatalf("running providers = %+v", p)
	}
	if code, _ := h.do(t, http.MethodPost, "/key-requests/"+id+"/submit", map[string]string{"api_key": "x"}); code != http.StatusNotFound {
		t.Fatalf("second submit = %d, want 404", code)
	}
}

func TestKeyRequest_CancelLeavesConfig(t *testing.T) {
	h := newKeyReqHarness(t)
	id, res := h.start(t, map[string]any{"project": "demo", "provider": "other"})
	if code, _ := h.do(t, http.MethodPost, "/key-requests/"+id+"/cancel", nil); code != http.StatusOK {
		t.Fatalf("cancel = %d", code)
	}
	if got := waitResult(t, res); !strings.Contains(got, `"status":"cancelled"`) {
		t.Fatalf("ask result = %s", got)
	}
	if saved, _ := h.snapshot(); len(saved) != 0 {
		t.Fatalf("saved = %v", saved)
	}
}

func TestKeyRequest_Timeout(t *testing.T) {
	h := newKeyReqHarness(t)
	_, out := h.do(t, http.MethodPost, "/key-requests", map[string]any{"project": "demo", "timeout_sec": 1})
	if !strings.Contains(out, `"status":"timeout"`) {
		t.Fatalf("ask result = %s", out)
	}
	if saved, _ := h.snapshot(); len(saved) != 0 {
		t.Fatalf("saved = %v", saved)
	}
	if _, list := h.do(t, http.MethodGet, "/key-requests", nil); strings.Contains(list, `"id"`) {
		t.Fatalf("timed-out request still listed: %s", list)
	}
}

func TestKeyRequest_SaveFailureKeepsRequestOpen(t *testing.T) {
	h := newKeyReqHarness(t)
	h.mu.Lock()
	h.failOn = true
	h.mu.Unlock()
	id, res := h.start(t, map[string]any{"project": "demo"})
	code, out := h.do(t, http.MethodPost, "/key-requests/"+id+"/submit", map[string]string{"api_key": testSecretKey})
	if code != http.StatusInternalServerError || strings.Contains(out, testSecretKey) {
		t.Fatalf("submit = %d %s", code, out)
	}
	if h.agent.ListProviders()[0].APIKey != "" {
		t.Fatal("running provider changed although the save failed")
	}
	if code, _ := h.do(t, http.MethodPost, "/key-requests/"+id+"/cancel", nil); code != http.StatusOK {
		t.Fatalf("cancel after failed save = %d", code)
	}
	waitResult(t, res)
}

func TestKeyRequest_Refusals(t *testing.T) {
	h := newKeyReqHarness(t)
	for _, c := range []struct {
		body map[string]any
		code int
		want string
	}{
		{map[string]any{"project": "nope"}, http.StatusNotFound, "role not found"},
		{map[string]any{"project": "demo", "provider": "missing"}, http.StatusNotFound, "provider add --project demo --name missing"},
		{map[string]any{}, http.StatusBadRequest, "project is required"},
	} {
		code, out := h.do(t, http.MethodPost, "/key-requests", c.body)
		if code != c.code || !strings.Contains(out, c.want) {
			t.Fatalf("%v: %d %s", c.body, code, out)
		}
	}
	if _, opened := h.snapshot(); len(opened) != 0 {
		t.Fatalf("refused requests opened a window: %v", opened)
	}
}
