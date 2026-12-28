package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/config"
	"github.com/chenhg5/cc-connect/core"
	"github.com/chenhg5/cc-connect/platform/livestream"
)

func TestStageActorsAcrossInputs(t *testing.T) {
	room := config.LivestreamRoom{Pet: "main", Platforms: []config.PlatformConfig{
		{Type: "twitch", Options: map[string]any{"public_pets": "claude, main"}},
		{Type: "youtube", Options: map[string]any{"public_pets": "main, deepseek"}},
	}}
	if got := strings.Join(stageActors(room), ","); got != "claude,main,deepseek" {
		t.Fatal(got)
	}
	room.Platforms[0].Disabled = true
	if got := strings.Join(stageActors(room), ","); got != "main,deepseek" {
		t.Fatal(got)
	}
}

func TestStageManualRejectsReusedPort(t *testing.T) {
	t.Setenv("DSH_HOME", t.TempDir())
	host := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.URL.Path != "/live/events" || r.Header.Get("X-DSH-Pet-Token") != "" {
			t.Error("sent viewer content or credentials to an unknown host")
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprintln(w, `data: {"type":"start","actor":{"id":"other"}}`)
	}))
	defer host.Close()
	s := newRoomStages(&config.Config{})
	s.configure("studio", "main", host.Listener.Addr().(*net.TCPAddr).Port)
	send := s.broadcast("studio")
	if send(t.Context(), livestream.PublicReply{Text: "private fixture"}) == nil {
		t.Fatal("accepted wrong actor")
	}
	s.configure("studio", "main", 0)
	host.Close()
	if send(t.Context(), livestream.PublicReply{Text: "hello"}) == nil {
		t.Fatal("unexpected desktop fallback")
	}
}

func waitStage(t *testing.T, s *roomStages, name, state string) core.StageStatus {
	t.Helper()
	deadline := time.Now().Add(12 * time.Second)
	for {
		status := s.status(name)
		if status.State == state {
			return status
		}
		if status.State == "offline" || time.Now().After(deadline) {
			t.Fatalf("%s expected %s, got %+v", name, state, status)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestStageMissingOrWrongPackage(t *testing.T) {
	root := t.TempDir()
	t.Setenv("BOTHOUSE_PET_DIR", root)
	t.Setenv("BOTHOUSE_LIVESTREAM_PET_DIR", root)
	t.Setenv("BOTHOUSE_PET_TOKEN", "desktopsecret")
	t.Setenv("DSH_HOME", "desktophome")
	s := newRoomStages(&config.Config{DataDir: root})
	defer s.close()
	room := config.LivestreamRoom{Name: "../studio", Pet: "main"}
	if err := s.control(t.Context(), room, "launch"); err != nil {
		t.Fatal(err)
	}
	if status := waitStage(t, s, room.Name, "offline"); status.Problem != "package" {
		t.Fatal(status)
	}
	if _, err := exec.LookPath("node"); err != nil {
		t.Skip("node is required for the handshake test")
	}
	if err := os.MkdirAll(filepath.Join(root, "lib"), 0700); err != nil {
		t.Fatal(err)
	}
	script := `console.log(JSON.stringify({protocol:'bothouse-stage-1',room:'wrong',instance:process.argv[3],port:4444})); process.stdin.resume();`
	if err := os.WriteFile(filepath.Join(root, "lib", "stage.js"), []byte(script), 0600); err != nil {
		t.Fatal(err)
	}
	if err := s.control(t.Context(), room, "launch"); err != nil {
		t.Fatal(err)
	}
	waitStage(t, s, room.Name, "offline")
	if strings.Contains(strings.Join(stageEnv("stage"), " "), "desktopsecret") {
		t.Fatal("inherited private environment")
	}
}

type stageEvent struct{ Type, Text, Audio, Ack, Reason string }

func stageStream(t *testing.T, endpoint, token string) (io.Closer, func(string) stageEvent) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	t.Cleanup(cancel)
	req, err := http.NewRequestWithContext(ctx, "GET", endpoint, nil)
	if err != nil {
		t.Fatal(err)
	}
	if token != "" {
		req.Header.Set("X-DSH-Pet-Token", token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { resp.Body.Close() })
	if resp.StatusCode != 200 {
		t.Fatalf("events: %d", resp.StatusCode)
	}
	lines := bufio.NewScanner(resp.Body)
	return resp.Body, func(want string) stageEvent {
		t.Helper()
		for lines.Scan() {
			data, ok := strings.CutPrefix(lines.Text(), "data: ")
			if !ok {
				continue
			}
			var event stageEvent
			if err := json.Unmarshal([]byte(data), &event); err != nil {
				t.Fatal(err)
			}
			if event.Type == want {
				return event
			}
			if event.Type == "say" || event.Reason == "local-voice-unavailable" {
				t.Fatalf("unexpected event %+v", event)
			}
		}
		t.Fatalf("missing event %s: %v", want, lines.Err())
		return stageEvent{}
	}
}

// Run against the bundled Node entry points with a local speech engine.
// The desktop fixture uses its web player so no Electron window opens.
func TestStageDesktopAndTwoRooms(t *testing.T) {
	if os.Getenv("BOTHOUSE_STAGE_INTEGRATION") != "1" {
		t.Skip("build the pet bundle and set BOTHOUSE_STAGE_INTEGRATION=1")
	}
	root := t.TempDir()
	dir, err := filepath.Abs("../../../plugins/desktop-pet")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("BOTHOUSE_LIVESTREAM_PET_DIR", dir)
	desktop := filepath.Join(root, "private")
	runtime := filepath.Join(desktop, "dsh-pet", "standalone-runtime.json")
	settings := filepath.Join(desktop, "dsh-pet", "main-config.jsonc")
	if err := os.MkdirAll(filepath.Dir(settings), 0700); err != nil {
		t.Fatal(err)
	}
	cfg := `{"pets":[{"id":"main","name":"Private","size":240,"display":"web","whisperEnabled":false,"workStatusEnabled":false,"balanceEnabled":false,"position":{"corner":"top-right","marginX":20,"marginY":20}}]}`
	if err := os.WriteFile(settings, []byte(cfg), 0600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("DSH_HOME", desktop)
	type registration struct {
		Port, PID int
		Token     string
	}
	startDesktop := func() (registration, func()) {
		ctx, cancel := context.WithCancel(t.Context())
		cmd := exec.CommandContext(ctx, "node", filepath.Join(dir, "lib", "standalone.js"), "--port", "48456")
		cmd.Env = stageEnv(desktop)
		cmd.Dir = desktop
		if err := cmd.Start(); err != nil {
			cancel()
			t.Fatal(err)
		}
		stop := func() { cancel(); _ = cmd.Wait() }
		t.Cleanup(func() {
			if ctx.Err() == nil {
				stop()
			}
		})
		for range 400 {
			var reg registration
			data, _ := os.ReadFile(runtime)
			if json.Unmarshal(data, &reg) == nil && reg.PID == cmd.Process.Pid && reg.Token != "" {
				return reg, stop
			}
			time.Sleep(25 * time.Millisecond)
		}
		t.Fatal("desktop runtime missing")
		return registration{}, nil
	}
	reg, stopDesktop := startDesktop()
	a := config.LivestreamRoom{Name: "alpha", Pet: "main", Platforms: []config.PlatformConfig{{Type: "youtube"}, {Type: "twitch"}}}
	b := config.LivestreamRoom{Name: "beta", Pet: "main"}
	s := newRoomStages(&config.Config{DataDir: root, LivestreamRooms: []config.LivestreamRoom{a, b}})
	defer s.close()
	control := func(room config.LivestreamRoom, action string) {
		t.Helper()
		if err := s.control(t.Context(), room, action); err != nil {
			t.Fatal(err)
		}
	}
	sendA, sendB := s.broadcast(a.Name), s.broadcast(b.Name)
	connect := func(room config.LivestreamRoom) (string, io.Closer, func(string) stageEvent) {
		status := waitStage(t, s, room.Name, "waiting")
		if status.Playing {
			t.Fatal("automatic playback")
		}
		base := strings.Split(status.PlayerURL, "/live?")[0]
		stream, next := stageStream(t, base+"/live/events?pet=main&playback=1", "")
		next("stop")
		waitStage(t, s, room.Name, "ready")
		if s.broadcast(room.Name)(t.Context(), livestream.PublicReply{Text: "off air"}) == nil {
			t.Fatal("delivered before play")
		}
		control(room, "play")
		next("start")
		return base, stream, next
	}
	control(a, "launch")
	control(a, "launch")
	control(b, "launch")
	baseA, streamA, nextA := connect(a)
	baseB, _, nextB := connect(b)
	control(a, "launch")
	if baseA == baseB || !strings.HasPrefix(s.status(a.Name).PlayerURL, baseA+"/") {
		t.Fatal("stage identity changed")
	}
	old, _ := url.Parse(baseA)
	other, _ := url.Parse(baseB)
	client := &http.Client{Timeout: 5 * time.Second}
	check := func(endpoint string, code int) {
		t.Helper()
		resp, err := client.Get(endpoint)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != code {
			t.Fatalf("got %d want %d for %s", resp.StatusCode, code, endpoint)
		}
	}
	check("http://"+other.Host+old.Path+"/live", 404)
	for _, route := range []string{"/replies/events", "/shutdown", "/live/cue", "/settings", "/broadcast"} {
		check(baseA+route, 404)
	}
	check(baseA+"/live", 200)
	check(baseA+"/dsh-pet-7340/thumb/main/idle.webm", 200)
	private := fmt.Sprintf("http://127.0.0.1:%d", reg.Port)
	_, nextPrivate := stageStream(t, private+"/replies/events?pet=main&playback=1", reg.Token)
	nextPrivate("ready")
	post := func(endpoint, body, token string, code int) {
		t.Helper()
		req, err := http.NewRequest("POST", endpoint, strings.NewReader(body))
		if err != nil {
			t.Fatal(err)
		}
		req.Header.Set("Content-Type", "application/json")
		if token != "" {
			req.Header.Set("X-DSH-Pet-Token", token)
		}
		resp, err := client.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != code {
			t.Fatalf("POST got %d want %d", resp.StatusCode, code)
		}
	}
	post(private+"/replies/queue", `{"pet":"main","text":"desktop"}`, reg.Token, 200)
	privateReply := nextPrivate("say")
	if privateReply.Text != "desktop" {
		t.Fatal("wrong private message")
	}
	// Leave the desktop cue unacknowledged. Both public rooms must still play.
	results := make(chan error, 2)
	go func() { results <- sendA(t.Context(), livestream.PublicReply{Text: "alpha"}) }()
	go func() { results <- sendB(t.Context(), livestream.PublicReply{Text: "beta"}) }()
	for range 2 {
		if err := <-results; err != nil {
			t.Fatal(err)
		}
	}
	first := nextA("say")
	second := nextB("say")
	if first.Text != "alpha" || second.Text != "beta" {
		t.Fatal("cross-room text")
	}
	check(baseA+first.Audio, 200)
	check(baseB+first.Audio, 404)
	receipt := fmt.Sprintf(`{"ack":%q,"played":true}`, first.Ack)
	post(baseB+"/live/played", receipt, "", 409)
	post(baseA+"/live/played", receipt, "", 200)
	control(a, "pause")
	nextA("stop")
	check(baseB+second.Audio, 200)
	streamA.Close()
	waitStage(t, s, a.Name, "waiting")
	control(a, "restart")
	newBase, _, nextNew := connect(a)
	if baseA == newBase {
		t.Fatal("old player URL reused")
	}
	restarted, _ := url.Parse(newBase)
	check("http://"+restarted.Host+old.Path+"/live", 404)
	if err := sendA(t.Context(), livestream.PublicReply{Text: "once"}); err != nil || nextNew("say").Text != "once" {
		t.Fatal("listener did not rebind", err)
	}
	data, _ := os.ReadFile(runtime)
	var current registration
	if json.Unmarshal(data, &current) != nil || current != reg {
		t.Fatal("desktop registration changed")
	}
	post(private+"/replies/played", fmt.Sprintf(`{"ack":%q,"played":true}`, privateReply.Ack), reg.Token, 200)
	stopDesktop()
	newReg, _ := startDesktop()
	if newReg.Token == reg.Token || !s.status(b.Name).Playing {
		t.Fatal("desktop restart affected a room")
	}
	control(a, "stop")
	check(baseB+second.Audio, 200)
	data, _ = os.ReadFile(settings)
	if string(data) != cfg {
		t.Fatal("private settings changed")
	}
	control(b, "stop")
	bad := config.LivestreamRoom{Name: "missing", Pet: "unknown-fixture"}
	control(bad, "launch")
	if waitStage(t, s, bad.Name, "offline").Problem != "assets" {
		t.Fatal("missing skin not reported")
	}
}
