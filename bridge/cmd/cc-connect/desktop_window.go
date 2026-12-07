//go:build darwin || windows

package main

import (
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"sync"
	"time"
)

// #2453: on macOS and Windows, opening bothouse shows its own window instead of a browser tab. The
// window loads the panel's /desktop page (web/src/pages/Desktop/DesktopShell.tsx), whose sidebar
// switches between the channels, the panel, device pairing and settings — the same pages a phone or
// another computer opens in a browser, so there is one UI. The windows themselves are thin:
// desktop_window_darwin.m (WKWebView) and contrib/webview2-window (WebView2, BothouseWindow.exe).

var (
	desktopMu     sync.Mutex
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
	}
}

// openDesktopAtLaunch shows the window once the panel answers, when bothouse was opened by hand
// (double-click, Start menu, Launchpad). A service start (CC_LOG_FILE set by the daemon) shows nothing.
func openDesktopAtLaunch(path string) {
	desktopMu.Lock()
	desktopConfig = path
	desktopMu.Unlock()
	if os.Getenv("CC_LOG_FILE") != "" {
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
