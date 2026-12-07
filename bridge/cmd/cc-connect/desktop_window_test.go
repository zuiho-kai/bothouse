//go:build darwin || windows

package main

import (
	"net/url"
	"os"
	"testing"
)

func TestDesktopURLOpensPanelPageInsideTheWindow(t *testing.T) {
	c := trayClient{base: "http://127.0.0.1:9820", token: "t k"}
	got, err := url.Parse(c.desktopURL(desktopQuery("", "/setup?add=1")))
	if err != nil {
		t.Fatal(err)
	}
	if got.Path != "/login" || got.Query().Get("token") != "t k" {
		t.Fatalf("login link = %s", got)
	}
	next, err := url.Parse(got.Query().Get("next"))
	if err != nil {
		t.Fatal(err)
	}
	if next.Path != "/desktop" || next.Query().Get("panel") != "/setup?add=1" {
		t.Fatalf("next = %s", next)
	}
	if desktopQuery("", "") != "" {
		t.Fatal("default page needs no query")
	}
}

// #2463: after a self-restart the window comes back iff it was open, service start or not.
func TestDesktopWindowAtLaunchAfterRestart(t *testing.T) {
	env := func(kv map[string]string) func(string) string { return func(k string) string { return kv[k] } }
	cases := []struct {
		name string
		kv   map[string]string
		want bool
	}{
		{"by hand", map[string]string{}, true},
		{"service start", map[string]string{"CC_LOG_FILE": "/x.log"}, false},
		{"restart, window was open, service", map[string]string{"CC_LOG_FILE": "/x.log", reexecWindowEnv: "1"}, true},
		{"restart, window was closed, by hand", map[string]string{reexecWindowEnv: "0"}, false},
	}
	for _, c := range cases {
		if got := desktopWindowAtLaunch(env(c.kv)); got != c.want {
			t.Errorf("%s: got %v, want %v", c.name, got, c.want)
		}
	}
}

func TestRememberDesktopWindowForRestart(t *testing.T) {
	t.Setenv(reexecWindowEnv, "")
	markDesktopWindowClosed()
	rememberDesktopWindowForRestart()
	if v := os.Getenv(reexecWindowEnv); v != "0" {
		t.Fatalf("closed window: env=%q, want 0", v)
	}
	desktopMu.Lock()
	desktopShown = true
	desktopMu.Unlock()
	defer markDesktopWindowClosed()
	rememberDesktopWindowForRestart()
	if v := os.Getenv(reexecWindowEnv); v != "1" {
		t.Fatalf("open window: env=%q, want 1", v)
	}
}
