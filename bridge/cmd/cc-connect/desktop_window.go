//go:build darwin || windows

package main

import (
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// #2453: on macOS and Windows, opening bothouse shows its own window instead of a browser tab. The
// window loads the panel's /desktop page (web/src/pages/Desktop/DesktopShell.tsx), whose sidebar
// switches between the channels, the panel, device pairing and settings — the same pages a phone or
// another computer opens in a browser, so there is one UI. The windows themselves are thin:
// desktop_window_darwin.go + contrib/macos-window (WKWebView, BothouseWindow) and
// contrib/webview2-window (WebView2, BothouseWindow.exe).

var (
	desktopMu     sync.Mutex
	desktopShown  bool   // the in-process window (macOS) is open; closing it clears this
	desktopLoaded string // URL the window was last pointed at; "" until it is opened
	desktopConfig string // config path the tray reads the panel address from
)

// desktopQuery builds the /desktop query: page picks the sidebar entry, panel a panel path in it.
func desktopQuery(page, panel string) string {
	q := url.Values{}
	if page != "" {
		q.Set("page", page)
	}
	if panel != "" {
		q.Set("panel", panel)
	}
	if len(q) == 0 {
		return ""
	}
	return "?" + q.Encode()
}

func (c trayClient) desktopURL(query string) string { return c.loginURL("/desktop" + query) }

// showDesktopWindow opens the window on rawURL. "" brings the window forward on the page it last
// showed (or the default page the first time). When no window can be shown the page opens in the
// browser, as before.
func showDesktopWindow(rawURL string) {
	desktopMu.Lock()
	if rawURL == "" {
		rawURL = desktopLoaded
	}
	if rawURL == "" {
		c, _, err := trayManagement(desktopConfig)
		if err != nil {
			desktopMu.Unlock()
			slog.Warn("desktop window: no panel address", "error", err)
			return
		}
		rawURL = c.desktopURL("")
	}
	changed := rawURL != desktopLoaded
	desktopLoaded = rawURL
	desktopMu.Unlock()
	if err := openDesktopWindow(rawURL, changed); err != nil {
		slog.Warn("desktop window unavailable, opening the browser", "error", err)
		_ = openBrowser(rawURL)
		return
	}
	desktopMu.Lock()
	desktopShown = true
	desktopMu.Unlock()
}

// showKeyRequestWindow shows the "provider ask-key" page in the desktop window (key_request_open.go).
func showKeyRequestWindow(rawURL string) bool {
	go showDesktopWindow(rawURL)
	return true
}

func markDesktopWindowClosed() {
	desktopMu.Lock()
	desktopShown = false
	desktopMu.Unlock()
}

// reexecWindowEnv tells the image after a self-restart whether the window was open (#2463): exec
// replaces the macOS window with the process, so the new image reopens it — also under the service,
// which otherwise starts without a window — and keeps it closed when the user had closed it.
const reexecWindowEnv = "BOTHOUSE_REEXEC_WINDOW"

func rememberDesktopWindowForRestart() {
	desktopMu.Lock()
	shown := desktopShown
	desktopMu.Unlock()
	v := "0"
	if shown {
		v = "1"
	}
	_ = os.Setenv(reexecWindowEnv, v)
}

// desktopWindowAtLaunch: after a self-restart, open the window iff it was open before; otherwise
// only a start by hand (no CC_LOG_FILE from the service) opens it.
func desktopWindowAtLaunch(getenv func(string) string) bool {
	switch getenv(reexecWindowEnv) {
	case "1":
		return true
	case "0":
		return false
	}
	return getenv("CC_LOG_FILE") == ""
}

// openDesktopAtLaunch shows the window once the panel answers, when bothouse was opened by hand
// (double-click, Start menu, Launchpad). A service start (CC_LOG_FILE set by the daemon) shows nothing.
func openDesktopAtLaunch(path string) {
	desktopMu.Lock()
	desktopConfig = path
	desktopMu.Unlock()
	open := desktopWindowAtLaunch(os.Getenv)
	_ = os.Unsetenv(reexecWindowEnv) // agents and later restarts must not inherit it
	if takeOpenWindowRequest(path) {
		open = true // the app was opened by hand and handed this start to the service (main.go, #2539)
	}
	if !open {
		return
	}
	client := http.Client{Timeout: time.Second}
	for deadline := time.Now().Add(90 * time.Second); time.Now().Before(deadline); time.Sleep(500 * time.Millisecond) {
		c, on, err := trayManagement(path)
		if err != nil || !on {
			continue
		}
		res, err := client.Get(c.base + "/")
		if err != nil {
			continue
		}
		res.Body.Close()
		showDesktopWindow(c.desktopURL(""))
		return
	}
	slog.Warn("desktop window: panel did not answer, window not opened")
}

// openWindowRequestFile: an app launch that handed off to the service (daemon.HandOffToService) leaves
// this file so the service, which starts without a window, opens it as the user asked.
func openWindowRequestFile(configPath string) string {
	return filepath.Join(filepath.Dir(configPath), "run", "open-window-at-start")
}

func requestOpenWindowAtStart(configPath string) {
	f := openWindowRequestFile(configPath)
	_ = os.MkdirAll(filepath.Dir(f), 0o755)
	_ = os.WriteFile(f, []byte(time.Now().Format(time.RFC3339)+"\n"), 0o644)
}

// takeOpenWindowRequest reports (and removes) a request left in the last two minutes; an older one is stale.
func takeOpenWindowRequest(configPath string) bool {
	f := openWindowRequestFile(configPath)
	st, err := os.Stat(f)
	if err != nil {
		return false
	}
	_ = os.Remove(f)
	return time.Since(st.ModTime()) < 2*time.Minute
}
