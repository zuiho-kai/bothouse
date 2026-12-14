package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/core"
	"github.com/chenhg5/cc-connect/platform/livestream"
	"github.com/chenhg5/cc-connect/tests/mocks/fake"
)

type petLivestreamSource string

func (s petLivestreamSource) Name() string { return string(s) }
func (petLivestreamSource) Room() string   { return "fixture-room" }

func (petLivestreamSource) Run(_ context.Context, ready func(), emit func(livestream.Message)) error {
	ready()
	emit(livestream.Message{ID: "message-1", ViewerID: "trusted-viewer", ViewerName: "Viewer", Text: "/status"})
	return nil
}

func TestLivestreamChatReachesBoundPet(t *testing.T) {
	for _, name := range []string{"youtube", "twitch"} {
		t.Run(name, func(t *testing.T) { testLivestreamChatReachesBoundPet(t, name) })
	}
}

func testLivestreamChatReachesBoundPet(t *testing.T, platformName string) {
	platform := livestream.NewRoom(petLivestreamSource(platformName), livestream.Options{
		Queue:   livestream.Config{Capacity: 1},
		Viewers: map[string]struct{}{"trusted-viewer": {}},
	})
	const reply = "Hello, livestream viewer."
	agentSession := fake.NewFakeAgentSession("fake-session-001").SetResponses(reply)
	agent := fake.NewFakeAgentWithSession("fake", "fake-session-001", agentSession)
	dir := t.TempDir()
	engine := core.NewEngine("live-role", agent, []core.Platform{platform}, filepath.Join(dir, "sessions.json"), core.LangEnglish)
	engine.SetDataDir(dir)
	engine.SetMultiWorkspace(dir, filepath.Join(dir, "workspaces.json"))
	t.Cleanup(func() { _ = engine.Stop() })

	const managementToken = "fixture-management-token"
	port := core.PickFreePort(0)
	mgmt := core.NewManagementServer(port, managementToken, nil)
	mgmt.SetHost("127.0.0.1")
	mgmt.RegisterEngine("live-role", engine)
	mgmt.Start()
	t.Cleanup(mgmt.Stop)

	initial := make(chan struct{}, 1)
	bubbles := make(chan string, 1)
	pet := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/work-status":
			select {
			case initial <- struct{}{}:
			default:
			}
		case "/broadcast":
			var body struct {
				Text string `json:"text"`
			}
			if r.Method != http.MethodPost || r.URL.Query().Get("pet") != "main" {
				t.Errorf("broadcast = %s %s, want POST to the bound pet", r.Method, r.URL)
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				t.Errorf("decode broadcast: %v", err)
			}
			select {
			case bubbles <- body.Text:
			default:
				t.Errorf("unexpected extra broadcast: %q", body.Text)
			}
		default:
			t.Errorf("unexpected pet route %s", r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	t.Cleanup(pet.Close)
	engine.SetGate(pet.URL+"/gate", 1000, "drop")

	relay := newPetRelay(&dshPetClient{base: pet.URL, port: -1, http: pet.Client()})
	relay.bound["bridge:live-role"] = ""
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	sseEnded := make(chan error, 1)
	go func() { sseEnded <- relay.stream(ctx, fmt.Sprintf("http://127.0.0.1:%d", port), managementToken) }()
	t.Cleanup(func() {
		cancel()
		select {
		case <-sseEnded:
		case <-time.After(5 * time.Second):
			t.Error("pet relay did not stop")
		}
	})

	select {
	case <-initial:
	case <-ctx.Done():
		t.Fatal("pet relay did not receive the initial role snapshot")
	}
	if err := engine.Start(); err != nil {
		t.Fatal(err)
	}

	select {
	case got := <-bubbles:
		if got != reply {
			t.Fatalf("pet bubble = %q, want %q", got, reply)
		}
	case <-ctx.Done():
		t.Fatal("livestream reply never reached the pet")
	}
	prompts := agentSession.GetPrompts()
	if len(prompts) != 1 || !strings.Contains(prompts[0], "/status") {
		t.Fatalf("agent prompts = %q, want one guest chat turn", prompts)
	}
}
