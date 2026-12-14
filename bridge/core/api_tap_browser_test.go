package core

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"slices"
	"strings"
	"testing"
	"time"
)

func TestBrowserToolsRegisteredAndApproval(t *testing.T) {
	want := map[string]bool{
		"bothouse_browser_open":          false,
		"bothouse_browser_snapshot":      false,
		"bothouse_browser_click":         false,
		"bothouse_browser_fill":          false,
		"bothouse_browser_press_key":     false,
		"bothouse_browser_wait":          false,
		"bothouse_browser_tabs":          false,
		"bothouse_browser_request_login": false,
	}
	var openTool TapTool
	for _, tl := range TapTools() {
		if _, ok := want[tl.Name]; ok {
			want[tl.Name] = true
			if tl.Probe {
				t.Errorf("%s must not be marked Probe", tl.Name)
			}
			if tl.Name == "bothouse_browser_open" {
				openTool = tl
			}
		}
	}
	for name, found := range want {
		if !found {
			t.Errorf("missing registered tool %s", name)
		}
	}
	if HasTapToolsFor("claudecode", false) {
		t.Fatal("non-desktop runtime must not expose desktop-only browser tools")
	}
	if !HasTapToolsFor("codex", true) {
		t.Fatal("codex on desktop should see browser tools")
	}
	if openTool.Approval == nil {
		t.Fatal("bothouse_browser_open.Approval is nil")
	}
	what, ask := openTool.Approval(json.RawMessage(`{"url":"https://example.com"}`))
	if !ask || what != "要用浏览器打开 https://example.com" {
		t.Fatalf("Approval = (%q, %v)", what, ask)
	}
}

func TestValidateBrowserURL(t *testing.T) {
	for _, okURL := range []string{"https://example.com", "http://127.0.0.1:8080/a", "about:blank"} {
		if _, err := validateBrowserURL(okURL); err != nil {
			t.Errorf("validateBrowserURL(%q) unexpected err: %v", okURL, err)
		}
	}
	for _, badURL := range []string{"", "file:///etc/passwd", "javascript:alert(1)", "chrome://settings"} {
		if _, err := validateBrowserURL(badURL); err == nil {
			t.Errorf("validateBrowserURL(%q) expected error", badURL)
		}
	}
}

func TestBrowserToolsRequireOpenFirst(t *testing.T) {
	dir := t.TempDir()
	eng := newTestEngine()
	call := func(tool, args string) TapCall {
		return TapCall{
			Caller:  TapResult{SessionKey: "cloud_web:room-1:user-1"},
			Tool:    tool,
			Args:    json.RawMessage(args),
			Engine:  eng,
			DataDir: dir,
		}
	}
	for _, tc := range []struct {
		tool string
		args string
	}{
		{"bothouse_browser_snapshot", `{}`},
		{"bothouse_browser_click", `{"uid":"1_1"}`},
		{"bothouse_browser_fill", `{"uid":"1_1","value":"x"}`},
		{"bothouse_browser_request_login", `{"site":"example.com"}`},
	} {
		tl, ok := tapTool(tc.tool)
		if !ok {
			t.Fatalf("missing %s", tc.tool)
		}
		if _, err := tl.Handle(context.Background(), call(tc.tool, tc.args)); err == nil || !strings.Contains(err.Error(), "bothouse_browser_open") {
			t.Fatalf("%s before open: got err=%v", tc.tool, err)
		}
	}
}

func TestNpxCandidatesIncludeCmdOnWindows(t *testing.T) {
	win := npxCandidates("windows")
	if !slices.Contains(win, "npx") || !slices.Contains(win, "npx.cmd") {
		t.Fatalf("windows npx candidates = %v", win)
	}
}

func TestBrowserToolRequiresDesktopAtRuntime(t *testing.T) {
	SetDesktopTray(false)
	SetDesktopHeadless(false)
	oldExe := installedProgramPath
	installedProgramPath = func() (string, error) { return "/usr/local/bin/bothouse", nil }
	t.Cleanup(func() { installedProgramPath = oldExe })

	tl, ok := tapTool("bothouse_browser_open")
	if !ok {
		t.Fatal("missing bothouse_browser_open")
	}
	_, err := runTapToolContent(context.Background(), nil, tl, TapCall{
		Caller: TapResult{SessionKey: "test:chat"},
		Tool:   tl.Name,
		Args:   json.RawMessage(`{"url":"https://example.com"}`),
	})
	if !errors.Is(err, ErrDesktopRequired) {
		t.Fatalf("err = %v, want ErrDesktopRequired", err)
	}
}

func TestAskTapQuestionLoginHandoff(t *testing.T) {
	e := newTestEngine()
	p := &stubInlineButtonPlatform{}
	state := &interactiveState{platform: p, agentSession: &stubAgentSession{}}
	const sessKey = "cloud_web:room-1:owner"
	e.interactiveStates[sessKey] = state
	line := state.openTapAsks()
	defer state.closeTapAsks(line)

	q1 := UserQuestion{
		Question: "需要你登录 example.com",
		Header:   "登录接手",
		Options: []UserQuestionOption{
			{Label: "打开登录窗口"},
			{Label: "已完成登录"},
			{Label: "取消"},
		},
	}
	q2 := UserQuestion{
		Question: "请完成后点击「已完成登录」",
		Header:   "等待登录完成",
		Options: []UserQuestionOption{
			{Label: "已完成登录"},
			{Label: "取消"},
		},
	}

	broughtToFront := false
	doneCh := make(chan string, 1)
	errCh := make(chan error, 1)
	go func() {
		ans, err := askTapQuestion(context.Background(), e, sessKey, q1)
		if err != nil {
			errCh <- err
			return
		}
		if ans == "打开登录窗口" {
			broughtToFront = true
			ans, err = askTapQuestion(context.Background(), e, sessKey, q2)
			if err != nil {
				errCh <- err
				return
			}
		}
		doneCh <- ans
	}()

	answerStep := func(opt string, beforeSend func()) {
		t.Helper()
		var ev Event
		select {
		case ev = <-line.ch:
		case <-time.After(3 * time.Second):
			t.Fatal("timed out waiting for question event")
		}
		if beforeSend != nil {
			beforeSend()
		}
		if ev.ToolName != "AskUserQuestion" || len(ev.Questions) != 1 {
			t.Fatalf("event = %+v", ev)
		}
		if alwaysAsk, _ := ev.Metadata[MetaAlwaysAskPermission].(bool); !alwaysAsk {
			t.Fatal("expected MetaAlwaysAskPermission=true on tap question event")
		}
		pending := &pendingPermission{
			ApprovalID: "a-" + ev.RequestID,
			RequestID:  ev.RequestID,
			ToolName:   ev.ToolName,
			Questions:  ev.Questions,
			Resolved:   make(chan struct{}),
		}
		state.mu.Lock()
		state.pending = pending
		state.mu.Unlock()

		msg := &Message{SessionKey: sessKey, ReplyCtx: "room-1", IsPermissionResponse: true}
		if !e.handlePendingPermission(p, msg, opt, sessKey) {
			t.Fatalf("step %s not handled", opt)
		}
	}

	answerStep("askq:0:1", nil) // 打开登录窗口
	answerStep("askq:0:1", func() {
		if !broughtToFront {
			t.Fatal("expected 打开登录窗口 to advance before step 2")
		}
	}) // 已完成登录

	select {
	case err := <-errCh:
		t.Fatalf("unexpected error: %v", err)
	case ans := <-doneCh:
		if ans != "已完成登录" {
			t.Fatalf("answer = %q, want 已完成登录", ans)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for login handoff result")
	}
}

func TestCallBrowserToolNormalizesNilArgs(t *testing.T) {
	pr, pw := io.Pipe()
	defer pr.Close()
	defer pw.Close()
	c := &stdioMCPClient{
		label:   "test",
		stdin:   pw,
		pending: make(map[int64]chan stdioRPCResponse),
		done:    make(chan struct{}),
		exited:  make(chan struct{}),
	}
	go func() {
		buf := make([]byte, 4096)
		n, _ := pr.Read(buf)
		var req struct {
			ID     int64          `json:"id"`
			Method string         `json:"method"`
			Params map[string]any `json:"params"`
		}
		_ = json.Unmarshal(buf[:n], &req)
		respBytes, _ := json.Marshal(map[string]any{"content": []MCPContent{{Type: "text", Text: "1: about:blank [selected]"}}})
		c.pendingMu.Lock()
		ch := c.pending[req.ID]
		delete(c.pending, req.ID)
		c.pendingMu.Unlock()
		if ch != nil {
			if _, ok := req.Params["arguments"].(map[string]any); !ok {
				ch <- stdioRPCResponse{Error: &struct {
					Code    int    `json:"code"`
					Message string `json:"message"`
				}{Code: -32602, Message: "arguments must be object, got null"}}
				return
			}
			ch <- stdioRPCResponse{Result: respBytes}
		}
	}()

	got, err := callBrowserTool(context.Background(), c, "list_pages", nil)
	if err != nil {
		t.Fatalf("callBrowserTool with nil args failed: %v", err)
	}
	if !strings.Contains(got, "about:blank") {
		t.Fatalf("unexpected result: %q", got)
	}
}
