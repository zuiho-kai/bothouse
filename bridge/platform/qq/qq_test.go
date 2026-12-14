package qq

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/core"

	"github.com/gorilla/websocket"
)

func TestPlatform_Name(t *testing.T) {
	p := &Platform{}
	if got := p.Name(); got != "qq" {
		t.Errorf("Name() = %q, want %q", got, "qq")
	}
}

func TestNew_DefaultWSURL(t *testing.T) {
	p, err := New(map[string]any{})
	if err != nil {
		t.Errorf("unexpected error: %v", err)
	}
	platform := p.(*Platform)
	if platform.wsURL != "ws://127.0.0.1:3001" {
		t.Errorf("wsURL = %q, want %q", platform.wsURL, "ws://127.0.0.1:3001")
	}
}

func TestNew_CustomWSURL(t *testing.T) {
	p, err := New(map[string]any{
		"ws_url": "ws://example.com:8080",
	})
	if err != nil {
		t.Errorf("unexpected error: %v", err)
	}
	platform := p.(*Platform)
	if platform.wsURL != "ws://example.com:8080" {
		t.Errorf("wsURL = %q, want %q", platform.wsURL, "ws://example.com:8080")
	}
}

func TestNew_WithToken(t *testing.T) {
	p, err := New(map[string]any{
		"token": "my-secret-token",
	})
	if err != nil {
		t.Errorf("unexpected error: %v", err)
	}
	platform := p.(*Platform)
	if platform.token != "my-secret-token" {
		t.Errorf("token = %q, want %q", platform.token, "my-secret-token")
	}
}

func TestNew_WithAllowFrom(t *testing.T) {
	p, err := New(map[string]any{
		"allow_from": "user1,user2,*",
	})
	if err != nil {
		t.Errorf("unexpected error: %v", err)
	}
	platform := p.(*Platform)
	if platform.allowFrom != "user1,user2,*" {
		t.Errorf("allowFrom = %q, want %q", platform.allowFrom, "user1,user2,*")
	}
}

func TestNew_ShareSessionInChannel(t *testing.T) {
	p, err := New(map[string]any{
		"share_session_in_channel": true,
	})
	if err != nil {
		t.Errorf("unexpected error: %v", err)
	}
	platform := p.(*Platform)
	if !platform.shareSessionInChannel {
		t.Error("shareSessionInChannel = false, want true")
	}
}

// verify Platform implements core.Platform
var _ core.Platform = (*Platform)(nil)

// TestStart_FetchesSelfIDWithoutTimeout verifies that Start() completes
// promptly with selfID populated from the get_login_info OneBot API call.
// Regression for a bug where Start invoked callAPI BEFORE launching readLoop,
// so the API response had no consumer and callAPI always timed out after 15s
// — leaving selfID=0 and disabling the self-message filter in handleMessage.
func TestStart_FetchesSelfIDWithoutTimeout(t *testing.T) {
	const botUserID = 999999

	upgrader := websocket.Upgrader{}
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer c.Close()
		for {
			_, msg, err := c.ReadMessage()
			if err != nil {
				return
			}
			var req map[string]any
			if err := json.Unmarshal(msg, &req); err != nil {
				continue
			}
			if req["action"] == "get_login_info" {
				echo, _ := req["echo"].(string)
				resp := map[string]any{
					"status":  "ok",
					"retcode": 0,
					"echo":    echo,
					"data":    map[string]any{"user_id": botUserID, "nickname": "TestBot"},
				}
				raw, _ := json.Marshal(resp)
				_ = c.WriteMessage(websocket.TextMessage, raw)
			}
		}
	}))
	defer ts.Close()

	p := &Platform{
		wsURL: "ws" + strings.TrimPrefix(ts.URL, "http"),
	}

	done := make(chan error, 1)
	go func() {
		done <- p.Start(func(core.Platform, *core.Message) {})
	}()

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("Start failed: %v", err)
		}
	case <-time.After(5 * time.Second):
		_ = p.Stop()
		t.Fatal("Start did not complete within 5s; readLoop likely starts after callAPI, so get_login_info never gets a response")
	}
	defer p.Stop()

	if p.selfID != botUserID {
		t.Errorf("selfID = %d, want %d (self-message filter would be disabled)", p.selfID, botUserID)
	}
}

func TestQQReloadAllowlistsLive(t *testing.T) {
	opts := map[string]any{
		"allow_from":         "10001",
		"command_allow_from": "10001",
		"allow_groups_with":  "90001",
	}
	pl, err := New(opts)
	if err != nil {
		t.Fatal(err)
	}
	p := pl.(*Platform)
	p.groupAnchorCache.Store(int64(777), groupAnchorEntry{ok: false, at: time.Now()})

	if !p.isAllowed(10001) || p.isAllowed(10002) {
		t.Fatal("initial allow_from mismatch")
	}
	next := map[string]any{
		"allow_from":         "10001,10002",
		"command_allow_from": "10002",
		"allow_groups_with":  "90001,90002",
	}
	if r := p.ReloadOptions(next); len(r) != 0 {
		t.Fatalf("restart keys = %v, want none", r)
	}
	if !p.isAllowed(10002) || !core.AllowList(p.commandAllowFromCSV(), "10002") {
		t.Fatal("reloaded allow_from / command_allow_from not applied")
	}
	if _, cached := p.groupAnchorCache.Load(int64(777)); cached {
		t.Fatal("groupAnchorCache must be cleared when allow_groups_with changes")
	}
	p.SetAllowFrom("10003")
	if !p.isAllowed(10003) || p.isAllowed(10001) {
		t.Fatalf("SetAllowFrom not applied: %q", p.allowFromCSV())
	}
}

func TestQQGroupAnchor_StaleInflightLookupIgnoredAfterReload(t *testing.T) {
	firstAnchorStarted := make(chan struct{})
	releaseFirstAnchor := make(chan struct{})

	upgrader := websocket.Upgrader{}
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		c, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		defer c.Close()
		for {
			_, msg, err := c.ReadMessage()
			if err != nil {
				return
			}
			var req map[string]any
			if err := json.Unmarshal(msg, &req); err != nil {
				continue
			}
			action, _ := req["action"].(string)
			echo, _ := req["echo"].(string)
			switch action {
			case "get_login_info":
				raw, _ := json.Marshal(map[string]any{
					"status": "ok", "retcode": 0, "echo": echo,
					"data": map[string]any{"user_id": 999999, "nickname": "Bot"},
				})
				_ = c.WriteMessage(websocket.TextMessage, raw)
			case "get_group_member_info":
				params, _ := req["params"].(map[string]any)
				uid, _ := params["user_id"].(float64)
				if int64(uid) == 90001 {
					close(firstAnchorStarted)
					<-releaseFirstAnchor
					raw, _ := json.Marshal(map[string]any{
						"status": "ok", "retcode": 0, "echo": echo,
						"data": map[string]any{"user_id": 90001},
					})
					_ = c.WriteMessage(websocket.TextMessage, raw)
				} else {
					raw, _ := json.Marshal(map[string]any{
						"status": "failed", "retcode": 1404, "echo": echo,
					})
					_ = c.WriteMessage(websocket.TextMessage, raw)
				}
			}
		}
	}))
	defer ts.Close()

	pl, err := New(map[string]any{
		"ws_url":            "ws" + strings.TrimPrefix(ts.URL, "http"),
		"allow_from":        "10001",
		"allow_groups_with": "90001",
	})
	if err != nil {
		t.Fatal(err)
	}
	p := pl.(*Platform)
	if err := p.Start(func(core.Platform, *core.Message) {}); err != nil {
		t.Fatal(err)
	}
	defer p.Stop()

	anchors0, gen0 := p.allowGroupsWithSnapshot()
	inflightDone := make(chan bool, 1)
	go func() {
		inflightDone <- p.groupHasAnchorWith(777, anchors0, gen0)
	}()
	<-firstAnchorStarted

	// Reload allow_groups_with while the old lookup is still in flight.
	p.ReloadOptions(map[string]any{
		"allow_from":        "10001",
		"allow_groups_with": "90002",
	})
	close(releaseFirstAnchor)
	if !<-inflightDone {
		t.Fatal("expected old in-flight lookup to finish with ok=true")
	}

	// A new lookup using the reloaded anchor list must ignore the stale gen0 entry.
	anchors1, gen1 := p.allowGroupsWithSnapshot()
	if p.groupHasAnchorWith(777, anchors1, gen1) {
		t.Fatal("stale gen0 groupAnchorCache entry re-admitted group 777 after reload")
	}
}
