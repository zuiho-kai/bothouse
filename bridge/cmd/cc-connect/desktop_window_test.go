//go:build darwin || windows

package main

import (
	"net/url"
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
