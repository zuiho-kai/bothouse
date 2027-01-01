package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/chenhg5/cc-connect/config"
)

func TestTimerRoutesRequireExistingManagementAccess(t *testing.T) {
	old := rootConfigPath
	t.Cleanup(func() { rootConfigPath = old })
	rootConfigPath = filepath.Join(t.TempDir(), "config.toml")
	for _, settings := range []string{"enabled = false\ntoken = \"private\"", "enabled = true\ntoken = \"\""} {
		if err := os.WriteFile(rootConfigPath, []byte("[management]\n"+settings+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
		for _, method := range []string{"get", "put"} {
			var out bytes.Buffer
			err := runTimerRoutes([]string{method}, strings.NewReader(`{"routes":[]}`), &out)
			if err == nil || !strings.Contains(err.Error(), "require access") || strings.Contains(err.Error(), "private") || out.Len() != 0 {
				t.Fatal("missing management access did not fail privately")
			}
		}
	}
}

func TestTimerRoutesURL(t *testing.T) {
	for _, tc := range []struct {
		host    string
		port    int
		address string
	}{
		{"", 0, "127.0.0.1:9820"},
		{"0.0.0.0", 9800, "127.0.0.1:9800"},
		{"::", 9801, "[::1]:9801"},
		{"::1", 9802, "[::1]:9802"},
		{"192.0.2.1", 9803, "192.0.2.1:9803"},
		{"2001:db8::42", 9804, "[2001:db8::42]:9804"},
	} {
		got := timerRoutesURL(config.ManagementConfig{Host: tc.host, Port: tc.port})
		if want := "http://" + tc.address + "/api/v1/timer/routes"; got != want {
			t.Errorf("got %q, want %q", got, want)
		}
	}
}
