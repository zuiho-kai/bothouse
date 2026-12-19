package main

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/chenhg5/cc-connect/platform/livestream"
)

func TestLivestreamChatReachesBoundPet(t *testing.T) {
	model := httptest.NewServer(http.HandlerFunc(func(output http.ResponseWriter, request *http.Request) {
		body, err := io.ReadAll(request.Body)
		if err != nil || request.URL.Path != "/v1/chat/completions" || request.Header.Get("Authorization") != "" ||
			!strings.Contains(string(body), `"tool_choice":"none"`) || strings.Contains(string(body), `"tools"`) ||
			strings.Contains(string(body), "viewer-42") || !strings.Contains(string(body), "/status") || !strings.Contains(string(body), "保护流浪动物。") {
			t.Error("unexpected local model request")
		}
		io.WriteString(output, `{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"我在听呢。说回保护流浪动物。"}}]}`)
	}))
	defer model.Close()
	if topLevelCommandHandlers["livestream-preview"] == nil {
		t.Fatal("preview command not registered")
	}
	t.Setenv("DSH_HOME", t.TempDir())
	client := newDshPetClient(3080)
	var calls int
	client.http.Transport = petTestTransport(func(request *http.Request) (*http.Response, error) {
		calls++
		if request.Method != http.MethodPost || request.URL.String() != "http://127.0.0.1:3080/live/cue" {
			t.Errorf("unexpected destination %s %s", request.Method, request.URL)
		}
		var cue map[string]string
		if err := json.NewDecoder(request.Body).Decode(&cue); err != nil {
			return nil, err
		}
		if len(cue) != 3 || cue["type"] != "say" || cue["pet"] != "main" || !strings.HasSuffix(cue["text"], "保护流浪动物。") ||
			strings.Contains(cue["text"], "/status") || strings.Contains(cue["text"], "viewer-42") {
			t.Errorf("unexpected public cue %+v", cue)
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"ok":true,"pet":"main","type":"say","receivers":1,"status":"queued"}`))}, nil
	})
	input := io.NopCloser(strings.NewReader(`{"viewer_id":"viewer-42","text":"/status"}`))
	options := livestream.PreviewOptions{AllowFrom: "viewer-42", Model: livestream.LocalModel{
		Name: "fixture", Port: model.Listener.Addr().(*net.TCPAddr).Port, Topic: "保护流浪动物。",
	}}
	if err := livestream.Preview(t.Context(), input, options, client.sayLive); err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatalf("got %d live cues, want 1", calls)
	}
}

func TestLivestreamCannotControlStageOrFallback(t *testing.T) {
	t.Setenv("DSH_HOME", t.TempDir())
	client := newDshPetClient(3080)
	var calls int
	client.http.Transport = petTestTransport(func(request *http.Request) (*http.Response, error) {
		calls++
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(`{"ok":true,"pet":"main","type":"say","receivers":0}`))}, nil
	})
	for _, action := range []string{"start", "stop", "interrupt", "transition", "say"} {
		if err := client.sayLive(context.Background(), livestream.SayCue{Type: action, Pet: "main", Text: "hello"}); err == nil {
			t.Errorf("unexpected success for %s", action)
		}
	}
	if calls != 1 {
		t.Fatalf("expected one say attempt with no fallback, got %d calls", calls)
	}
}

func TestLivestreamPreviewEnqueuesSelectedPublicPets(t *testing.T) {
	model := httptest.NewServer(http.HandlerFunc(func(output http.ResponseWriter, request *http.Request) {
		io.WriteString(output, `{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"Public reply"}}]}`)
	}))
	defer model.Close()
	targets := make(chan string, 4)
	stage := httptest.NewServer(http.HandlerFunc(func(output http.ResponseWriter, request *http.Request) {
		var cue livestream.SayCue
		if err := json.NewDecoder(request.Body).Decode(&cue); err != nil {
			t.Errorf("decode stage cue: %v", err)
			output.WriteHeader(http.StatusBadRequest)
			return
		}
		if request.URL.Path != "/live/cue" || cue.Type != "say" || cue.Text != "Public reply" {
			t.Errorf("unexpected stage cue: %+v", cue)
		}
		targets <- cue.Pet
		json.NewEncoder(output).Encode(map[string]any{"ok": true, "type": "say", "pet": cue.Pet, "receivers": 1})
	}))
	defer stage.Close()
	t.Setenv("DSH_HOME", t.TempDir())
	options := livestream.PreviewOptions{AllowFrom: "all", Pets: "main,other", Model: livestream.LocalModel{
		Name: "fixture", Port: model.Listener.Addr().(*net.TCPAddr).Port,
	}}
	input := io.NopCloser(strings.NewReader("{\"viewer_id\":\"first\",\"text\":\"@other @main discuss\"}\n{\"viewer_id\":\"second\",\"text\":\"@unknown hello\"}\n"))
	client := newLivePetClient(stage.Listener.Addr().(*net.TCPAddr).Port)
	if err := livestream.Preview(t.Context(), input, options, client.sayLive); err != nil {
		t.Fatal(err)
	}
	var got []string
	for len(targets) > 0 {
		got = append(got, <-targets)
	}
	if !slices.Equal(got, []string{"other", "main"}) {
		t.Fatalf("stage enqueue targets = %v", got)
	}
}
