package livestream

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestInstalledModelsAndPublicModelSample(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" || r.URL.RawQuery != "" || !strings.HasPrefix(r.Host, "127.0.0.1:") {
			t.Error("unexpected credentials or host")
		}
		switch r.Method + " " + r.URL.Path {
		case "GET /api/tags":
			fmt.Fprint(w, `{"models":[{"name":"qwen2.5:1.5b"},{"name":"qwen2.5:1.5b"},{"name":"remote","remote_host":"https://example.invalid"},{"name":"other:cloud"}]}`)
		case "POST /v1/chat/completions":
			var req struct {
				Model      string
				Stream     *bool
				ToolChoice string `json:"tool_choice"`
				Messages   []publicTurn
				Tools      json.RawMessage
			}
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Error(err)
				return
			}
			if req.Model != "qwen2.5:1.5b" || req.Stream == nil || *req.Stream || req.ToolChoice != "none" || req.Tools != nil || len(req.Messages) != 2 || req.Messages[0].Role != "system" || req.Messages[1] != (publicTurn{Role: "user", Content: "Greet the audience in one short sentence."}) {
				t.Errorf("unexpected sample: %+v", req)
			}
			fmt.Fprint(w, `{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"Welcome!"}}]}`)
		default:
			t.Errorf("unexpected request %s", r.URL)
			w.WriteHeader(404)
		}
	}))
	defer server.Close()
	port := server.Listener.Addr().(*net.TCPAddr).Port
	names, err := InstalledModels(t.Context(), port)
	if err != nil || len(names) != 1 || names[0] != "qwen2.5:1.5b" {
		t.Fatalf("models=%v err=%v", names, err)
	}
	if got, err := TestPublicModel(t.Context(), names[0], port); err != nil || got != "Welcome!" {
		t.Fatalf("sample=%q err=%v", got, err)
	}
	server.Close()
	if _, err := InstalledModels(t.Context(), port); err == nil {
		t.Error("offline catalog succeeded")
	}
	if _, err := TestPublicModel(t.Context(), names[0], port); err == nil {
		t.Error("offline sample succeeded")
	}
}

func TestInstalledModelsRejectsRedirect(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/tags" {
			t.Error("followed redirect")
			return
		}
		http.Redirect(w, r, "/other", http.StatusFound)
	}))
	defer server.Close()
	if _, err := InstalledModels(t.Context(), server.Listener.Addr().(*net.TCPAddr).Port); err == nil {
		t.Error("accepted redirect")
	}
}

func TestLivestreamPublicEndpointForBroadcast(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.URL.RequestURI() != "/gateway/chat?api-version=2" || r.Header.Get("Authorization") != "Bearer test" || r.Header.Get("X-Project") != "show" {
			t.Error("live request did not use the configured endpoint and headers")
		}
		var req struct {
			Messages   []publicTurn
			ToolChoice string `json:"tool_choice"`
			Stream     bool
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil || len(req.Messages) != 2 || !strings.Contains(req.Messages[0].Content, "music") || req.Messages[1].Content != "hello" || req.Stream || req.ToolChoice != "none" {
			t.Error("unexpected public request", err)
		}
		fmt.Fprint(w, `{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"Hi!"}}]}`)
	}))
	defer server.Close()
	model := LocalModel{Name: "chat", URL: server.URL + "/gateway/chat?api-version=2", Headers: map[string]string{"Authorization": "Bearer test", "X-Project": "show"}}
	var reply string
	err := broadcastTurn(t.Context(), Options{Model: model}, "music", Entry{Message: Message{Text: "hello"}}, []string{""}, func(_ context.Context, r PublicReply) error { reply = r.Text; return nil })
	if err != nil || reply != "Hi!" {
		t.Fatal("missing public response", err)
	}
}

func TestFailedGenerationClearsOnlyItsOwnThinking(t *testing.T) {
	var cues []SayCue
	options := Options{Model: LocalModel{Name: "test", URL: ":invalid"}, Activity: func(ctx context.Context, cue SayCue) error {
		cues = append(cues, cue)
		return ctx.Err()
	}}
	err := broadcastTurn(t.Context(), options, "", Entry{}, []string{"other", "main"}, func(context.Context, PublicReply) error { t.Fatal("failed model must not speak"); return nil })
	if err == nil || len(cues) != 2 || cues[0].Type != "thinking" || cues[1].Type != "cancel" || cues[0].Pet != "other" || cues[0].Turn == "" || cues[0].Turn != cues[1].Turn {
		t.Fatalf("unexpected generation cues %+v, err %v", cues, err)
	}
}
