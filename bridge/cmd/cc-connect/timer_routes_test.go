package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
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
