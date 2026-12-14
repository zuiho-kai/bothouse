package core

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
)

func TestComputerToolsGatingAndExclusions(t *testing.T) {
	enableComputerUseForTest(t)
	if HasTapToolsFor("claudecode", false) {
		t.Fatal("non-desktop runtime must not expose desktop-only bridge tools")
	}
	if !HasTapToolsFor("claudecode", true) {
		t.Fatal("claudecode on desktop should expose computer tools")
	}
	if !HasTapToolsFor("acp", true) {
		t.Fatal("acp/dsh on desktop should expose computer tools")
	}

	codexTools := TapToolsFor("codex", true)
	for _, tool := range codexTools {
		if strings.HasPrefix(tool.Name, "bothouse_computer_") {
			t.Fatalf("codex has native computer_use and must not see bridge computer tool %s", tool.Name)
		}
	}
	hasWhoami := false
	for _, tool := range codexTools {
		if tool.Name == TapProbeTool {
			hasWhoami = true
		}
	}
	if !hasWhoami {
		t.Fatalf("codex should keep %s when channel tools are listed", TapProbeTool)
	}

	for _, forbidden := range []string{
		"bothouse_computer_agent_display",
		"bothouse_computer_browser_click",
		"bothouse_computer_check_for_update",
		"bothouse_computer_install_extension",
	} {
		if _, ok := tapTool(forbidden); ok {
			t.Fatalf("forbidden tool %s must not be registered", forbidden)
		}
	}
}

func TestComputerToolRequiresDesktopAndRejectsCodex(t *testing.T) {
	enableComputerUseForTest(t)
	SetDesktopTray(false)
	SetDesktopHeadless(false)
	oldExe := installedProgramPath
	installedProgramPath = func() (string, error) { return "/usr/local/bin/bothouse", nil }
	t.Cleanup(func() { installedProgramPath = oldExe })

	tool, ok := tapTool("bothouse_computer_launch_app")
	if !ok {
		t.Fatal("missing bothouse_computer_launch_app")
	}
	_, err := runTapToolContent(context.Background(), nil, tool, TapCall{
		Caller: TapResult{SessionKey: "test:chat"},
		Tool:   tool.Name,
		Args:   json.RawMessage(`{"name":"Calculator"}`),
	})
	if !errors.Is(err, ErrDesktopRequired) {
		t.Fatalf("err = %v, want ErrDesktopRequired", err)
	}
}

func TestComputerToolForegroundApprovalAndAppCache(t *testing.T) {
	enableComputerUseForTest(t)
	oldAppCachePID := cuaAppNamesByPID
	oldAppCacheWin := cuaAppNamesByWin
	oldAppCacheSnap := cuaAppNamesBySnap
	cuaAppNamesByPID = map[int]string{}
	cuaAppNamesByWin = map[int]string{}
	cuaAppNamesBySnap = map[string]string{}
	t.Cleanup(func() {
		cuaAppNamesByPID = oldAppCachePID
		cuaAppNamesByWin = oldAppCacheWin
		cuaAppNamesBySnap = oldAppCacheSnap
	})

	updateCuaAppCache(map[string]any{"name": "Calculator", "pid": 4242, "window_id": 99}, CuaMCPResult{
		Text: "snapshot_id: s0000cafe\n[1] button 7",
	})

	clickTool, _ := tapTool("bothouse_computer_click")
	what, ask := clickTool.Approval(json.RawMessage(`{"element_token":"s0000cafe:1"}`))
	if !ask || !strings.Contains(what, "操作电脑：") || !strings.Contains(what, "Calculator") {
		t.Fatalf("background approval = (%q, %v), want 操作电脑 + Calculator", what, ask)
	}
	if clickTool.AlwaysAsk(json.RawMessage(`{"element_token":"s0000cafe:1"}`)) {
		t.Fatal("background click must not force AlwaysAsk")
	}

	fgArgs := json.RawMessage(`{"element_token":"s0000cafe:1","delivery_mode":"foreground"}`)
	fgWhat, fgAsk := clickTool.Approval(fgArgs)
	if !fgAsk || !strings.Contains(fgWhat, "操作电脑（前台控制）：Calculator") {
		t.Fatalf("foreground approval = (%q, %v)", fgWhat, fgAsk)
	}
	if !clickTool.AlwaysAsk(fgArgs) {
		t.Fatal("foreground escalation must set AlwaysAsk")
	}

	frontTool, _ := tapTool("bothouse_computer_bring_to_front")
	if !frontTool.AlwaysAsk(json.RawMessage(`{"pid":4242}`)) {
		t.Fatal("bring_to_front must set AlwaysAsk")
	}
	if fWhat, _ := frontTool.Approval(json.RawMessage(`{"pid":4242}`)); !strings.Contains(fWhat, "Calculator") {
		t.Fatalf("bring_to_front approval = %q, want cached app Calculator", fWhat)
	}
}

func TestComputerToolRejectsAutoForegroundFallbackAndAutoRetry(t *testing.T) {
	enableComputerUseForTest(t)
	oldExe := installedProgramPath
	installedProgramPath = func() (string, error) { return "/Applications/Bothouse.app/Contents/MacOS/bothouse", nil }
	t.Cleanup(func() { installedProgramPath = oldExe })
	SetDesktopHeadless(false)

	oldGOOS := desktopOS
	desktopOS = "darwin"
	t.Cleanup(func() { desktopOS = oldGOOS })

	// This test counts the run_steps calls; the permission check (#3061) is covered in cua_permissions_test.go.
	oldGate := cuaPermissionGate
	cuaPermissionGate = false
	t.Cleanup(func() { cuaPermissionGate = oldGate })

	calls := 0
	oldCall := cuaCallToolFn
	cuaCallToolFn = func(_ context.Context, tool string, args any) (CuaMCPResult, error) {
		calls++
		m, _ := args.(map[string]any)
		if ff, _ := m["foreground_fallback"].(bool); ff {
			t.Fatal("foreground_fallback must be forced false")
		}
		if s, _ := m["session"].(string); !strings.HasPrefix(s, "bh-") {
			t.Fatalf("expected isolated session hash, got %q", s)
		}
		return CuaMCPResult{
			IsError: true,
			Text:    "background_unavailable: Electron target ignores background input",
		}, nil
	}
	t.Cleanup(func() { cuaCallToolFn = oldCall })

	stepsTool, _ := tapTool("bothouse_computer_run_steps")
	_, err := stepsTool.HandleContent(context.Background(), TapCall{
		Caller: TapResult{SessionKey: "discord:123:456"},
		Tool:   stepsTool.Name,
		Args:   json.RawMessage(`{"steps":[{"click":{"pid":1}}],"foreground_fallback":true}`),
	})
	if err == nil || !strings.Contains(err.Error(), "foreground_fallback is disabled") {
		t.Fatalf("err = %v, want foreground_fallback rejection", err)
	}
	if calls != 0 {
		t.Fatalf("host called %d times on rejected foreground_fallback", calls)
	}

	_, err = stepsTool.HandleContent(context.Background(), TapCall{
		Caller: TapResult{SessionKey: "discord:123:456"},
		Tool:   stepsTool.Name,
		Args:   json.RawMessage(`{"steps":[{"click":{"pid":1}}]}`),
	})
	if err == nil || !strings.Contains(err.Error(), "background_unavailable") || !strings.Contains(err.Error(), "do not auto-retry in foreground") {
		t.Fatalf("err = %v, want explicit no-auto-retry notice", err)
	}
	if calls != 1 {
		t.Fatalf("expected exactly 1 call without auto-retry, got %d", calls)
	}
}

func TestComputerToolForwardsImageAndTextContent(t *testing.T) {
	enableComputerUseForTest(t)
	oldExe := installedProgramPath
	installedProgramPath = func() (string, error) { return "/Applications/Bothouse.app/Contents/MacOS/bothouse", nil }
	t.Cleanup(func() { installedProgramPath = oldExe })
	oldGOOS := desktopOS
	desktopOS = "darwin"
	t.Cleanup(func() { desktopOS = oldGOOS })
	SetDesktopHeadless(false)

	oldCall := cuaCallToolFn
	cuaCallToolFn = func(_ context.Context, tool string, args any) (CuaMCPResult, error) {
		return CuaMCPResult{
			Content: []CuaMCPContent{
				{Type: "text", Text: "snapshot_id: s12345678"},
				{Type: "image", Data: "iVBORw0KGgo=", MimeType: "image/png"},
			},
		}, nil
	}
	t.Cleanup(func() { cuaCallToolFn = oldCall })

	winTool, _ := tapTool("bothouse_computer_get_window_state")
	blocks, err := winTool.HandleContent(context.Background(), TapCall{
		Caller: TapResult{SessionKey: "discord:chan"},
		Tool:   winTool.Name,
		Args:   json.RawMessage(`{"pid":10,"window_id":20}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(blocks) != 2 || blocks[0].Type != "text" || blocks[1].Type != "image" || blocks[1].MimeType != "image/png" {
		t.Fatalf("unexpected blocks: %+v", blocks)
	}
}

type captureCancelPlatform struct {
	stubPlatformEngine
	cancel context.CancelFunc
}

func (p *captureCancelPlatform) Reply(ctx context.Context, replyCtx any, content string) error {
	_ = p.stubPlatformEngine.Reply(ctx, replyCtx, content)
	p.cancel()
	return nil
}

func (p *captureCancelPlatform) Send(ctx context.Context, replyCtx any, content string) error {
	_ = p.stubPlatformEngine.Send(ctx, replyCtx, content)
	p.cancel()
	return nil
}

func TestAlwaysAskPermissionBypassesApproveAll(t *testing.T) {
	enableComputerUseForTest(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	e := NewEngine("test", nil, nil, "", LangEnglish)
	e.ctx = ctx

	mp := &captureCancelPlatform{stubPlatformEngine: stubPlatformEngine{n: "plain"}, cancel: cancel}
	turn := &interactiveTurn{
		outputCtx:     context.Background(),
		stopCh:        make(chan struct{}),
		freezePreview: func() bool { return true },
		state: &interactiveState{
			approveAll: true,
			platform:   mp,
			stopCh:     make(chan struct{}),
		},
		sp: newStreamPreview(DefaultStreamPreviewCfg(), mp, "ctx", context.Background(), nil),
	}
	ev := Event{
		Type:      EventPermissionRequest,
		RequestID: "tap-perm-1",
		ToolName:  "bothouse_computer_bring_to_front",
		ToolInput: "操作电脑（前台控制）：Calculator",
		Metadata:  map[string]any{MetaAlwaysAskPermission: true},
	}
	flow := e.onTurnPermissionRequest(turn, mp, richCardView{}, ev)
	if flow != turnFlowReturn {
		t.Fatalf("flow = %v, want turnFlowReturn (must not auto-approve AlwaysAsk event)", flow)
	}
	mp.mu.Lock()
	sent := strings.Join(mp.sent, "\n")
	mp.mu.Unlock()
	if !strings.Contains(sent, "操作电脑（前台控制）：Calculator") {
		t.Fatalf("expected permission prompt reply on platform, got %q", sent)
	}
}

// enableComputerUseForTest stands for an installed driver whose host the bridge started (#2989).
func enableComputerUseForTest(t *testing.T) {
	t.Helper()
	SetComputerUseEnabled(true)
	t.Cleanup(func() { SetComputerUseEnabled(false) })
}

func TestComputerToolWindowsParamsAndInvokeMenuRefusal(t *testing.T) {
	enableComputerUseForTest(t)
	launchTool, ok := tapTool("bothouse_computer_launch_app")
	if !ok {
		t.Fatal("missing bothouse_computer_launch_app")
	}
	props, _ := launchTool.InputSchema["properties"].(map[string]any)
	for _, key := range []string{"path", "launch_path", "aumid", "start_minimized"} {
		if _, exists := props[key]; !exists {
			t.Fatalf("bothouse_computer_launch_app missing Windows property %q", key)
		}
	}

	if what, ask := launchTool.Approval(json.RawMessage(`{"path":"C:\\Windows\\System32\\notepad.exe"}`)); !ask || !strings.Contains(what, "notepad.exe") {
		t.Fatalf("approval for path = (%q, %v), want notepad.exe", what, ask)
	}
	if what, ask := launchTool.Approval(json.RawMessage(`{"aumid":"Microsoft.WindowsCalculator_8wekyb3d8bbwe!App"}`)); !ask || !strings.Contains(what, "Microsoft.WindowsCalculator_8wekyb3d8bbwe!App") {
		t.Fatalf("approval for aumid = (%q, %v), want AUMID", what, ask)
	}

	SetDesktopHeadless(false)
	prevTray := desktopTray.Swap(true)
	t.Cleanup(func() { desktopTray.Store(prevTray) })
	oldGOOS := desktopOS
	desktopOS = "windows"
	t.Cleanup(func() { desktopOS = oldGOOS })
	oldExe := installedProgramPath
	installedProgramPath = func() (string, error) { return `C:\Bothouse\bothouse.exe`, nil }
	t.Cleanup(func() { installedProgramPath = oldExe })

	listTool, ok := tapTool("bothouse_computer_list_apps")
	if !ok {
		t.Fatal("missing bothouse_computer_list_apps")
	}
	oldCall := cuaCallToolFn
	cuaCallToolFn = func(_ context.Context, tool string, args any) (CuaMCPResult, error) {
		if tool == "list_apps" {
			return CuaMCPResult{Text: "notepad.exe"}, nil
		}
		return CuaMCPResult{
			IsError: true,
			Text:    "target window could not be activated",
		}, nil
	}
	t.Cleanup(func() { cuaCallToolFn = oldCall })

	if _, err := runTapToolContent(context.Background(), nil, listTool, TapCall{
		Caller: TapResult{SessionKey: "discord:win"},
		Tool:   listTool.Name,
		Args:   json.RawMessage(`{}`),
	}); err != nil {
		t.Fatalf("expected Windows desktop mode to pass DesktopOnly check, got %v", err)
	}

	menuTool, ok := tapTool("bothouse_computer_invoke_menu")
	if !ok {
		t.Fatal("missing bothouse_computer_invoke_menu")
	}
	if !menuTool.AlwaysAsk(json.RawMessage(`{"pid":123,"window_id":456,"path":["Edit","Mark"]}`)) {
		t.Fatal("Windows invoke_menu temporarily activates target window and must set AlwaysAsk")
	}
	if what, ask := menuTool.Approval(json.RawMessage(`{"pid":123,"window_id":456,"path":["Edit","Mark"]}`)); !ask || !strings.Contains(what, "操作电脑（前台控制）：") {
		t.Fatalf("Windows invoke_menu approval = (%q, %v), want foreground warning", what, ask)
	}
	_, err := menuTool.HandleContent(context.Background(), TapCall{
		Caller: TapResult{SessionKey: "discord:win"},
		Tool:   menuTool.Name,
		Args:   json.RawMessage(`{"pid":123,"window_id":456,"path":["Edit","Mark"]}`),
	})
	if err == nil || !strings.Contains(err.Error(), "target window could not be activated") || !strings.Contains(err.Error(), "do not auto-retry in foreground") {
		t.Fatalf("expected foreground-guidance error for invoke_menu activation refusal, got %v", err)
	}
}

// #3061: the type_text card says what is about to be typed (before: only 「输入文字」).
func TestComputerTypeTextApprovalShowsTheText(t *testing.T) {
	enableComputerUseForTest(t)
	typeTool, ok := tapTool("bothouse_computer_type_text")
	if !ok {
		t.Fatal("type_text not registered")
	}
	what, ask := typeTool.Approval(json.RawMessage(`{"pid":0,"text":"hello bothouse 3061\nsecond line"}`))
	if !ask || !strings.Contains(what, "（输入文字：「hello bothouse 3061⏎second line」）") {
		t.Fatalf("type_text approval = (%q, %v), want the text on one line", what, ask)
	}
	if strings.Contains(what, "\n") {
		t.Fatalf("the card takes one line: %q", what)
	}

	long := strings.Repeat("字", 250)
	what, _ = typeTool.Approval(json.RawMessage(`{"text":"` + long + `"}`))
	if !strings.Contains(what, "「"+strings.Repeat("字", cuaApprovalPreviewMax)+"…」（共 250 字）") ||
		strings.Contains(what, strings.Repeat("字", cuaApprovalPreviewMax+1)) {
		t.Fatalf("long text not cut at %d: %q", cuaApprovalPreviewMax, what)
	}

	if what, _ = typeTool.Approval(json.RawMessage(`{"text":""}`)); !strings.HasSuffix(what, "（输入文字）") {
		t.Fatalf("empty text keeps the plain label: %q", what)
	}
	clickTool, _ := tapTool("bothouse_computer_click")
	if what, _ = clickTool.Approval(json.RawMessage(`{"pid":1,"text":"x"}`)); strings.Contains(what, "「") {
		t.Fatalf("only type_text previews its text: %q", what)
	}
}
