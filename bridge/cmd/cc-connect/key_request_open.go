package main

import (
	"fmt"
	"log/slog"
	"net/url"
	"os"

	"github.com/chenhg5/cc-connect/core"
)

// keyRequestOpener is what the bridge runs when "bothouse provider ask-key" asks the user for a key
// (core/management_key_request.go): it shows the small key page in the desktop window, or a browser
// when there is no window. The panel and a paired phone show the same request as a dialog, so a
// headless bridge (service, SSH) opens nothing here.
func keyRequestOpener(host string, port int, token string) func(path string) {
	if host == "" || host == "0.0.0.0" {
		host = "127.0.0.1"
	}
	base := fmt.Sprintf("http://%s:%d", host, port)
	return func(path string) {
		u := base + "/login?token=" + url.QueryEscape(token) + "&next=" + url.QueryEscape(path+"&desktop=1")
		if core.DesktopTray() && showKeyRequestWindow(u) {
			return
		}
		if os.Getenv("CC_LOG_FILE") != "" || overSSH() {
			return
		}
		if err := openBrowser(u); err != nil {
			slog.Warn("key request: open browser failed", "error", err)
		}
	}
}
