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
	"time"

	"github.com/chenhg5/cc-connect/platform/livestream"
)

func TestLivestreamDeliveryFollowsReceipt(t *testing.T) {
	t.Setenv("DSH_HOME", t.TempDir())
	stage := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method + " " + r.URL.RequestURI() {
		case "POST /live/cue":
			io.WriteString(w, `{"ok":true,"type":"say","pet":"main","receivers":1,"id":"one"}`)
		case "GET /live/receipt?id=one":
			io.WriteString(w, `{"id":"one","status":"failed","reason":"local-voice-unavailable"}`)
		default:
			t.Error(r.Method, r.URL)
		}
	}))
	defer stage.Close()
	send := configuredLivestreamBroadcast(map[string]any{"public_pet_port": stage.Listener.Addr().(*net.TCPAddr).Port})
	receipt := new(livestream.StageReceipt)
	if err := send(t.Context(), livestream.PublicReply{Text: "hi", Receipt: receipt}); err != nil {
		t.Fatal(err)
	}
	if receipt.Pet != "main" || receipt.Wait == nil || receipt.Wait(t.Context()) != "voiceError" {
		t.Fatal("lost voice failure after enqueue")
	}
}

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

type liveReplySource struct{ stopped chan struct{} }

func (liveReplySource) Name() string { return "fixture" }
func (liveReplySource) Room() string { return "room" }
func (s liveReplySource) Run(ctx context.Context, ready func(), emit func(livestream.Message)) error {
	defer close(s.stopped)
	ready()
	for _, text := range []string{"model unavailable", "stage busy", "next reply"} {
		emit(livestream.Message{ViewerID: text, Text: text})
	}
	<-ctx.Done()
	return ctx.Err()
}

func TestLivestreamKeepsListeningAfterHTTPFailures(t *testing.T) {
	t.Setenv("DSH_HOME", t.TempDir())
	model := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
			return
		}
		if strings.Contains(string(body), "model unavailable") {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		text := "next reply"
		if strings.Contains(string(body), "stage busy") {
			text = "stage busy"
		}
		io.WriteString(w, `{"choices":[{"finish_reason":"stop","message":{"role":"assistant","content":"`+text+`"}}]}`)
	}))
	defer model.Close()
	cues := make(chan string, 3)
	stage := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var cue livestream.SayCue
		if err := json.NewDecoder(r.Body).Decode(&cue); err != nil {
			t.Error(err)
			return
		}
		cues <- cue.Text
		if cue.Text == "stage busy" {
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		io.WriteString(w, `{"ok":true,"pet":"main","type":"say","receivers":1,"status":"queued"}`)
	}))
	defer stage.Close()
	src := liveReplySource{stopped: make(chan struct{})}
	room := livestream.NewRoom(src, livestream.Options{
		AllowAll: true, Queue: livestream.Config{Capacity: 3},
		Model:     livestream.LocalModel{Name: "fixture", Port: model.Listener.Addr().(*net.TCPAddr).Port},
		Broadcast: configuredLivestreamBroadcast(map[string]any{"public_pet_port": stage.Listener.Addr().(*net.TCPAddr).Port}),
	})
	if err := room.Start(nil); err != nil {
		t.Fatal(err)
	}
	defer room.Stop()
	for _, want := range []string{"stage busy", "next reply"} {
		select {
		case got := <-cues:
			if got != want {
				t.Fatalf("got cue %q, want %q", got, want)
			}
		case <-src.stopped:
			t.Fatalf("listener stopped before %q", want)
		case <-time.After(5 * time.Second):
			t.Fatalf("timed out waiting for %q", want)
		}
	}
}
