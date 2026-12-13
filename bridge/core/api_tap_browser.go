package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Browser tools wrap a bridge-managed isolated Chrome instance via chrome-devtools-mcp@1.16.0
// (benchmarked against cua-driver: preserves HttpOnly cookies across restarts with zero steady-state focus steals).
const (
	chromeDevToolsMCPVersion = "1.16.0"
	// 来源：实测 Windows 首次冷跑 npx -y 拉取 chrome-devtools-mcp 超过 20s（约 22s），留 60s 缓冲。
	chromeDevToolsInitTimeout = 60 * time.Second
)

func init() {
	pageProp := map[string]any{"type": "integer", "description": "Optional page ID from bothouse_browser_tabs."}
	uidProp := map[string]any{"type": "string", "description": "Element uid from the latest snapshot."}
	schema := func(req []string, props map[string]any) map[string]any {
		s := map[string]any{"type": "object", "properties": props}
		if len(req) > 0 {
			s["required"] = req
		}
		return s
	}

	RegisterTapTool(TapTool{
		Name:        "bothouse_browser_open",
		Description: "Open a URL in the Bothouse-managed isolated Chrome browser (persists login state across restarts, does not touch the user's Chrome) and return the page snapshot.",
		DesktopOnly: true,
		InputSchema: schema([]string{"url"}, map[string]any{
			"url":     map[string]any{"type": "string", "description": "HTTP/HTTPS URL to open."},
			"new_tab": map[string]any{"type": "boolean", "description": "Open in a new background tab instead of the active tab."},
			"page_id": pageProp,
		}),
		Approval: func(args json.RawMessage) (string, bool) {
			var a struct {
				URL string `json:"url"`
			}
			_ = json.Unmarshal(args, &a)
			if u := strings.TrimSpace(a.URL); u != "" {
				return "要用浏览器打开 " + u, true
			}
			return "要用浏览器", true
		},
		Handle: handleBrowserOpen,
	})

	RegisterTapTool(TapTool{
		Name:        "bothouse_browser_snapshot",
		Description: "Read the accessibility snapshot (with uid refs) of a page. Call bothouse_browser_open first.",
		DesktopOnly: true,
		InputSchema: schema(nil, map[string]any{
			"page_id": pageProp,
			"verbose": map[string]any{"type": "boolean", "description": "Include full accessibility details."},
		}),
		Handle: handleBrowserSnapshot,
	})

	RegisterTapTool(TapTool{
		Name:        "bothouse_browser_click",
		Description: "Click an element by uid from the latest snapshot, returning the updated snapshot. Call bothouse_browser_open first.",
		DesktopOnly: true,
		InputSchema: schema([]string{"uid"}, map[string]any{
			"uid":       uidProp,
			"page_id":   pageProp,
			"dbl_click": map[string]any{"type": "boolean", "description": "Double-click instead of single-click."},
		}),
		Handle: handleBrowserClick,
	})

	RegisterTapTool(TapTool{
		Name:        "bothouse_browser_fill",
		Description: "Fill text into an input/select element by uid, returning the updated snapshot. Never ask for or enter user passwords; use bothouse_browser_request_login instead.",
		DesktopOnly: true,
		InputSchema: schema([]string{"uid", "value"}, map[string]any{
			"uid":     uidProp,
			"value":   map[string]any{"type": "string", "description": "Text or value to fill."},
			"page_id": pageProp,
		}),
		Handle: handleBrowserFill,
	})

	RegisterTapTool(TapTool{
		Name:        "bothouse_browser_press_key",
		Description: "Press a key or key combination (e.g. Enter, Tab, Escape) in the active page, returning the updated snapshot.",
		DesktopOnly: true,
		InputSchema: schema([]string{"key"}, map[string]any{
			"key":     map[string]any{"type": "string", "description": "Key or combination such as Enter, Tab, Control+A."},
			"page_id": pageProp,
		}),
		Handle: handleBrowserPressKey,
	})

	RegisterTapTool(TapTool{
		Name:        "bothouse_browser_wait",
		Description: "Wait for text to appear on the active page.",
		DesktopOnly: true,
		InputSchema: schema([]string{"text"}, map[string]any{
			"text":       map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "Texts to wait for (resolves when any matches)."},
			"timeout_ms": map[string]any{"type": "integer", "description": "Optional timeout in milliseconds."},
			"page_id":    pageProp,
		}),
		Handle: handleBrowserWait,
	})

	RegisterTapTool(TapTool{
		Name:        "bothouse_browser_tabs",
		Description: "List, select, or close tabs in the Bothouse browser.",
		DesktopOnly: true,
		InputSchema: schema(nil, map[string]any{
			"action":  map[string]any{"type": "string", "enum": []string{"list", "select", "close"}, "description": "Tab action (default list)."},
			"page_id": pageProp,
		}),
		Handle: handleBrowserTabs,
	})

	RegisterTapTool(TapTool{
		Name:        "bothouse_browser_request_login",
		Description: "Pause and send a channel login-handoff card when the page requires login or CAPTCHA. Clicking brings the isolated browser to the foreground so the user signs in directly without sharing passwords.",
		DesktopOnly: true,
		InputSchema: schema([]string{"site"}, map[string]any{
			"site":   map[string]any{"type": "string", "description": "Website name or host needing login."},
			"reason": map[string]any{"type": "string", "description": "Short reason, e.g. login or verification required."},
			"url":    map[string]any{"type": "string", "description": "Optional URL to open before handing off."},
		}),
		Handle: handleBrowserRequestLogin,
	})
}

var (
	tapBrowsersMu sync.Mutex
	tapBrowsers   = map[string]*tapBrowserManager{}
)

func getTapBrowserManager(dataDir string) *tapBrowserManager {
	key := strings.TrimSpace(dataDir)
	if key == "" {
		key = "."
	}
	tapBrowsersMu.Lock()
	defer tapBrowsersMu.Unlock()
	m := tapBrowsers[key]
	if m == nil {
		m = &tapBrowserManager{
			profileDir: filepath.Join(key, "browser-profile"),
			opened:     map[string]bool{},
		}
		tapBrowsers[key] = m
	}
	return m
}

// stopTapBrowsersForDataDir gracefully stops the managed browser for dataDir on bridge shutdown so
// Chrome flushes cookies and storage to disk.
func stopTapBrowsersForDataDir(dataDir string) {
	tapBrowsersMu.Lock()
	var targets []*tapBrowserManager
	if dataDir == "" {
		for k, m := range tapBrowsers {
			targets = append(targets, m)
			delete(tapBrowsers, k)
		}
	} else if m := tapBrowsers[dataDir]; m != nil {
		targets = append(targets, m)
		delete(tapBrowsers, dataDir)
	}
	tapBrowsersMu.Unlock()
	for _, m := range targets {
		m.stop()
	}
}

type tapBrowserManager struct {
	profileDir string

	mu         sync.Mutex
	chromeCmd  *exec.Cmd
	chromeExit chan struct{}
	debugPort  int
	mcp        *stdioMCPClient
	opened     map[string]bool
}

func (m *tapBrowserManager) markOpened(sessionKey string) {
	m.mu.Lock()
	m.opened[sessionKey] = true
	m.mu.Unlock()
}

func (m *tapBrowserManager) requireOpened(sessionKey string) error {
	m.mu.Lock()
	ok := m.opened[sessionKey]
	m.mu.Unlock()
	if !ok {
		return errors.New("call bothouse_browser_open first so the user approves opening the browser")
	}
	return nil
}

func (m *tapBrowserManager) stop() {
	m.mu.Lock()
	mcp, cmd, exitCh := m.mcp, m.chromeCmd, m.chromeExit
	m.mcp, m.chromeCmd, m.chromeExit, m.debugPort = nil, nil, nil, 0
	m.mu.Unlock()

	if mcp != nil {
		mcp.close()
	}
	if cmd != nil && cmd.Process != nil {
		_ = signalBrowserGraceful(cmd.Process)
		if exitCh != nil {
			select {
			case <-exitCh:
			case <-time.After(5 * time.Second):
				_ = cmd.Process.Kill()
				<-exitCh
			}
		}
	}
}

func (m *tapBrowserManager) ensureReady(ctx context.Context) (*stdioMCPClient, int, error) {
	m.mu.Lock()
	defer m.mu.Unlock()

	if !m.chromeAliveLocked() {
		if m.mcp != nil {
			m.mcp.close()
			m.mcp = nil
		}
		if err := m.startChromeLocked(ctx); err != nil {
			return nil, 0, err
		}
	}
	if m.mcp == nil || !m.mcp.alive() {
		if m.mcp != nil {
			m.mcp.close()
			m.mcp = nil
		}
		client, err := startBrowserMCPClient(ctx, m.debugPort)
		if err != nil {
			return nil, 0, err
		}
		m.mcp = client
	}
	pid := 0
	if m.chromeCmd != nil && m.chromeCmd.Process != nil {
		pid = m.chromeCmd.Process.Pid
	}
	return m.mcp, pid, nil
}

func (m *tapBrowserManager) chromeAliveLocked() bool {
	if m.chromeCmd == nil || m.debugPort == 0 {
		return false
	}
	select {
	case <-m.chromeExit:
		return false
	default:
	}
	return browserDebugReady(m.debugPort)
}

func (m *tapBrowserManager) startChromeLocked(ctx context.Context) error {
	bin, err := findBrowserBinary()
	if err != nil {
		return err
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	port := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()

	if err := os.MkdirAll(m.profileDir, 0o700); err != nil {
		return fmt.Errorf("create browser profile dir: %w", err)
	}

	prevFront := currentFrontmostPID()
	args := []string{
		fmt.Sprintf("--remote-debugging-port=%d", port),
		"--user-data-dir=" + m.profileDir,
		"--no-first-run",
		"--no-default-browser-check",
		"--disable-default-apps",
		"--disable-background-networking",
		"--disable-component-update",
	}
	if runtime.GOOS == "darwin" {
		args = append(args, "--use-mock-keychain")
	}
	args = append(args, "about:blank")

	cmd := exec.Command(bin, args...)
	cmd.Stdout, cmd.Stderr = io.Discard, io.Discard
	if err := cmd.Start(); err != nil {
		return fmt.Errorf("start isolated browser: %w", err)
	}
	exitCh := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(exitCh)
	}()

	deadline := time.Now().Add(15 * time.Second)
	for !browserDebugReady(port) {
		if ctx.Err() != nil {
			_ = signalBrowserGraceful(cmd.Process)
			return ctx.Err()
		}
		select {
		case <-exitCh:
			return errors.New("isolated browser exited before remote debugging was ready")
		default:
		}
		if time.Now().After(deadline) {
			_ = signalBrowserGraceful(cmd.Process)
			return errors.New("timed out waiting for isolated browser remote debugging")
		}
		time.Sleep(150 * time.Millisecond)
	}

	if prevFront > 0 && prevFront != cmd.Process.Pid {
		restoreFrontmostPID(prevFront)
	}
	m.chromeCmd, m.chromeExit, m.debugPort = cmd, exitCh, port
	return nil
}

func findBrowserBinary() (string, error) {
	var candidates []string
	switch runtime.GOOS {
	case "darwin":
		candidates = []string{
			"/Applications/Google Chrome.app/Contents/MacOS/Google Chrome",
			"/Applications/Microsoft Edge.app/Contents/MacOS/Microsoft Edge",
			"/Applications/Chromium.app/Contents/MacOS/Chromium",
		}
	case "windows":
		for _, env := range []string{"PROGRAMFILES", "PROGRAMFILES(X86)", "LOCALAPPDATA"} {
			if base := os.Getenv(env); base != "" {
				candidates = append(candidates,
					filepath.Join(base, "Google", "Chrome", "Application", "chrome.exe"),
					filepath.Join(base, "Microsoft", "Edge", "Application", "msedge.exe"),
				)
			}
		}
	default:
		for _, name := range []string{"google-chrome", "chromium", "chromium-browser", "microsoft-edge"} {
			if p, err := exec.LookPath(name); err == nil {
				return p, nil
			}
		}
	}
	for _, p := range candidates {
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p, nil
		}
	}
	return "", errors.New("Google Chrome or Chromium not found on this machine")
}

func findChromeDevToolsMCPCmd(port int) (string, []string, error) {
	urlArg := fmt.Sprintf("http://127.0.0.1:%d", port)
	if p, err := exec.LookPath("chrome-devtools-mcp"); err == nil {
		return p, []string{"--browserUrl", urlArg, "--no-usage-statistics"}, nil
	}
	for _, cand := range npxCandidates(runtime.GOOS) {
		if p, err := exec.LookPath(cand); err == nil {
			return p, []string{"-y", "chrome-devtools-mcp@" + chromeDevToolsMCPVersion, "--browserUrl", urlArg, "--no-usage-statistics"}, nil
		}
	}
	return "", nil, errors.New("chrome-devtools-mcp or npx not found")
}

func npxCandidates(goos string) []string {
	if goos == "windows" {
		return []string{"npx", "npx.cmd"}
	}
	return []string{"npx", "/opt/homebrew/bin/npx", "/usr/local/bin/npx"}
}

func browserDebugReady(port int) bool {
	c := &http.Client{Timeout: 500 * time.Millisecond}
	resp, err := c.Get(fmt.Sprintf("http://127.0.0.1:%d/json/version", port))
	if err != nil {
		return false
	}
	resp.Body.Close()
	return resp.StatusCode == http.StatusOK
}

func currentFrontmostPID() int {
	if runtime.GOOS != "darwin" {
		return 0
	}
	out, err := exec.Command("/usr/bin/osascript", "-e", `tell application "System Events" to get unix id of first process whose frontmost is true`).Output()
	if err != nil {
		return 0
	}
	pid, _ := strconv.Atoi(strings.TrimSpace(string(out)))
	return pid
}

func restoreFrontmostPID(pid int) {
	if runtime.GOOS != "darwin" || pid <= 0 {
		return
	}
	script := fmt.Sprintf(`tell application "System Events" to set frontmost of (first process whose unix id is %d) to true`, pid)
	_ = exec.Command("/usr/bin/osascript", "-e", script).Run()
}

// ── chrome-devtools-mcp stdio client ──────────────────────────────────────────────────────────

func startBrowserMCPClient(ctx context.Context, port int) (*stdioMCPClient, error) {
	bin, args, err := findChromeDevToolsMCPCmd(port)
	if err != nil {
		return nil, err
	}
	var env []string
	if dir := filepath.Dir(bin); dir != "" && dir != "." {
		// Ensure child finds node in the same bin directory when launchd has a minimal PATH.
		env = MergeEnv(os.Environ(), []string{"PATH=" + dir + string(os.PathListSeparator) + os.Getenv("PATH")})
	}
	return startStdioMCPClient(ctx, stdioMCPConfig{
		Label:       "chrome-devtools-mcp",
		Bin:         bin,
		Args:        args,
		Env:         env,
		HideWindow:  true,
		InitTimeout: chromeDevToolsInitTimeout,
	})
}

func callBrowserTool(ctx context.Context, mcp *stdioMCPClient, name string, args map[string]any) (string, error) {
	if args == nil {
		args = map[string]any{}
	}
	res, err := mcp.callTool(ctx, name, args)
	if err != nil {
		return "", err
	}
	if res.IsError {
		out := strings.TrimSpace(res.Text)
		if out == "" {
			out = name + " failed"
		}
		return "", errors.New(out)
	}
	return res.Text, nil
}

// ── tool handlers ────────────────────────────────────────────────────────────────────────────

var pageLineRe = regexp.MustCompile(`(?m)^(\d+):.*`)

func resolvePageID(ctx context.Context, mcp *stdioMCPClient, explicit *int) (int, error) {
	if explicit != nil && *explicit > 0 {
		return *explicit, nil
	}
	listText, err := callBrowserTool(ctx, mcp, "list_pages", nil)
	if err != nil {
		return 0, err
	}
	var first int
	for _, line := range strings.Split(listText, "\n") {
		m := pageLineRe.FindStringSubmatch(strings.TrimSpace(line))
		if m == nil {
			continue
		}
		id, err := strconv.Atoi(m[1])
		if err != nil {
			continue
		}
		if first == 0 {
			first = id
		}
		if strings.Contains(line, "[selected]") {
			return id, nil
		}
	}
	if first == 0 {
		return 0, errors.New("no open pages in browser")
	}
	return first, nil
}

func validateBrowserURL(raw string) (string, error) {
	uStr := strings.TrimSpace(raw)
	if uStr == "" {
		return "", errors.New("url is required")
	}
	u, err := url.Parse(uStr)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https" && uStr != "about:blank") {
		return "", fmt.Errorf("unsupported URL %q: only http, https, or about:blank are allowed", uStr)
	}
	return uStr, nil
}

func browserSessionPage(ctx context.Context, call TapCall, pageID *int) (*stdioMCPClient, int, error) {
	bm := getTapBrowserManager(call.DataDir)
	if err := bm.requireOpened(call.Caller.SessionKey); err != nil {
		return nil, 0, err
	}
	mcp, _, err := bm.ensureReady(ctx)
	if err != nil {
		return nil, 0, err
	}
	pid, err := resolvePageID(ctx, mcp, pageID)
	return mcp, pid, err
}

func handleBrowserOpen(ctx context.Context, call TapCall) (string, error) {
	var a struct {
		URL    string `json:"url"`
		NewTab bool   `json:"new_tab"`
		PageID *int   `json:"page_id"`
	}
	if err := json.Unmarshal(call.Args, &a); err != nil {
		return "", err
	}
	targetURL, err := validateBrowserURL(a.URL)
	if err != nil {
		return "", err
	}
	bm := getTapBrowserManager(call.DataDir)
	mcp, _, err := bm.ensureReady(ctx)
	if err != nil {
		return "", err
	}
	bm.markOpened(call.Caller.SessionKey)

	var pid int
	if a.NewTab {
		if _, err := callBrowserTool(ctx, mcp, "new_page", map[string]any{"url": targetURL, "background": true}); err != nil {
			return "", err
		}
		pid, err = resolvePageID(ctx, mcp, nil)
	} else {
		if pid, err = resolvePageID(ctx, mcp, a.PageID); err == nil {
			_, err = callBrowserTool(ctx, mcp, "navigate_page", map[string]any{"pageId": pid, "type": "url", "url": targetURL})
		}
	}
	if err != nil {
		return "", err
	}
	snap, err := callBrowserTool(ctx, mcp, "take_snapshot", map[string]any{"pageId": pid})
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("page_id=%d\n%s", pid, snap), nil
}

func handleBrowserSnapshot(ctx context.Context, call TapCall) (string, error) {
	var a struct {
		PageID  *int `json:"page_id"`
		Verbose bool `json:"verbose"`
	}
	if len(call.Args) > 0 {
		if err := json.Unmarshal(call.Args, &a); err != nil {
			return "", err
		}
	}
	mcp, pid, err := browserSessionPage(ctx, call, a.PageID)
	if err != nil {
		return "", err
	}
	args := map[string]any{"pageId": pid}
	if a.Verbose {
		args["verbose"] = true
	}
	return callBrowserTool(ctx, mcp, "take_snapshot", args)
}

func handleBrowserClick(ctx context.Context, call TapCall) (string, error) {
	var a struct {
		UID      string `json:"uid"`
		PageID   *int   `json:"page_id"`
		DblClick bool   `json:"dbl_click"`
	}
	if err := json.Unmarshal(call.Args, &a); err != nil {
		return "", err
	}
	if strings.TrimSpace(a.UID) == "" {
		return "", errors.New("uid is required")
	}
	mcp, pid, err := browserSessionPage(ctx, call, a.PageID)
	if err != nil {
		return "", err
	}
	args := map[string]any{"pageId": pid, "uid": a.UID, "includeSnapshot": true}
	if a.DblClick {
		args["dblClick"] = true
	}
	return callBrowserTool(ctx, mcp, "click", args)
}

func handleBrowserFill(ctx context.Context, call TapCall) (string, error) {
	var a struct {
		UID    string `json:"uid"`
		Value  string `json:"value"`
		PageID *int   `json:"page_id"`
	}
	if err := json.Unmarshal(call.Args, &a); err != nil {
		return "", err
	}
	if strings.TrimSpace(a.UID) == "" {
		return "", errors.New("uid is required")
	}
	mcp, pid, err := browserSessionPage(ctx, call, a.PageID)
	if err != nil {
		return "", err
	}
	return callBrowserTool(ctx, mcp, "fill", map[string]any{"pageId": pid, "uid": a.UID, "value": a.Value, "includeSnapshot": true})
}

func handleBrowserPressKey(ctx context.Context, call TapCall) (string, error) {
	var a struct {
		Key    string `json:"key"`
		PageID *int   `json:"page_id"`
	}
	if err := json.Unmarshal(call.Args, &a); err != nil {
		return "", err
	}
	if strings.TrimSpace(a.Key) == "" {
		return "", errors.New("key is required")
	}
	mcp, pid, err := browserSessionPage(ctx, call, a.PageID)
	if err != nil {
		return "", err
	}
	return callBrowserTool(ctx, mcp, "press_key", map[string]any{"pageId": pid, "key": a.Key, "includeSnapshot": true})
}

func handleBrowserWait(ctx context.Context, call TapCall) (string, error) {
	var a struct {
		Text      []string `json:"text"`
		TimeoutMS int      `json:"timeout_ms"`
		PageID    *int     `json:"page_id"`
	}
	if err := json.Unmarshal(call.Args, &a); err != nil {
		return "", err
	}
	if len(a.Text) == 0 {
		return "", errors.New("text is required")
	}
	mcp, pid, err := browserSessionPage(ctx, call, a.PageID)
	if err != nil {
		return "", err
	}
	args := map[string]any{"pageId": pid, "text": a.Text}
	if a.TimeoutMS > 0 {
		args["timeout"] = a.TimeoutMS
	}
	return callBrowserTool(ctx, mcp, "wait_for", args)
}

func handleBrowserTabs(ctx context.Context, call TapCall) (string, error) {
	var a struct {
		Action string `json:"action"`
		PageID int    `json:"page_id"`
	}
	if len(call.Args) > 0 {
		if err := json.Unmarshal(call.Args, &a); err != nil {
			return "", err
		}
	}
	bm := getTapBrowserManager(call.DataDir)
	if err := bm.requireOpened(call.Caller.SessionKey); err != nil {
		return "", err
	}
	mcp, _, err := bm.ensureReady(ctx)
	if err != nil {
		return "", err
	}
	action := strings.ToLower(strings.TrimSpace(a.Action))
	if action == "" || action == "list" {
		return callBrowserTool(ctx, mcp, "list_pages", nil)
	}
	if a.PageID <= 0 {
		return "", fmt.Errorf("page_id is required for %s", action)
	}
	switch action {
	case "select":
		return callBrowserTool(ctx, mcp, "select_page", map[string]any{"pageId": a.PageID, "bringToFront": false})
	case "close":
		return callBrowserTool(ctx, mcp, "close_page", map[string]any{"pageId": a.PageID})
	default:
		return "", fmt.Errorf("unknown action %q", a.Action)
	}
}

func handleBrowserRequestLogin(ctx context.Context, call TapCall) (string, error) {
	var a struct {
		Site   string `json:"site"`
		Reason string `json:"reason"`
		URL    string `json:"url"`
	}
	if err := json.Unmarshal(call.Args, &a); err != nil {
		return "", err
	}
	site := strings.TrimSpace(a.Site)
	if site == "" {
		return "", errors.New("site is required")
	}
	if call.Engine == nil {
		return "", errors.New("browser login handoff requires a running bridge engine")
	}
	bm := getTapBrowserManager(call.DataDir)
	if err := bm.requireOpened(call.Caller.SessionKey); err != nil {
		return "", err
	}
	mcp, chromePID, err := bm.ensureReady(ctx)
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(a.URL) != "" {
		targetURL, err := validateBrowserURL(a.URL)
		if err != nil {
			return "", err
		}
		pid, err := resolvePageID(ctx, mcp, nil)
		if err != nil {
			return "", err
		}
		if _, err := callBrowserTool(ctx, mcp, "navigate_page", map[string]any{"pageId": pid, "type": "url", "url": targetURL}); err != nil {
			return "", err
		}
	}

	prompt := fmt.Sprintf("需要你登录 %s", site)
	if r := strings.TrimSpace(a.Reason); r != "" {
		prompt += "（" + r + "）"
	}
	answer, err := askTapQuestion(ctx, call.Engine, call.Caller.SessionKey, UserQuestion{
		Question: prompt,
		Header:   "登录接手",
		Options: []UserQuestionOption{
			{Label: "打开登录窗口", Description: "把 Bothouse 专用浏览器带到前台以便手动登录"},
			{Label: "已完成登录", Description: "已经登录好，让 bot 立刻继续"},
			{Label: "取消", Description: "取消本次登录"},
		},
	})
	if err != nil {
		return "", err
	}
	if answer == "打开登录窗口" {
		if pid, err := resolvePageID(ctx, mcp, nil); err == nil {
			_, _ = callBrowserTool(ctx, mcp, "select_page", map[string]any{"pageId": pid, "bringToFront": true})
		}
		restoreFrontmostPID(chromePID)
		slog.Info("browser login handoff: brought isolated browser to foreground", "site", site, "pid", chromePID)
		answer, err = askTapQuestion(ctx, call.Engine, call.Caller.SessionKey, UserQuestion{
			Question: fmt.Sprintf("请在弹出的专用浏览器中完成 %s 的登录或验证，完成后点击「已完成登录」", site),
			Header:   "等待登录完成",
			Options: []UserQuestionOption{
				{Label: "已完成登录", Description: "登录完成，让 bot 继续操作"},
				{Label: "取消", Description: "取消本次登录"},
			},
		})
		if err != nil {
			return "", err
		}
	}
	if answer != "已完成登录" {
		return "", errors.New("user cancelled browser login handoff")
	}

	if pid, err := resolvePageID(ctx, mcp, nil); err == nil {
		if snap, err := callBrowserTool(ctx, mcp, "take_snapshot", map[string]any{"pageId": pid}); err == nil {
			return fmt.Sprintf("登录接手已完成。\npage_id=%d\n%s", pid, snap), nil
		}
	}
	return "登录接手已完成。", nil
}
