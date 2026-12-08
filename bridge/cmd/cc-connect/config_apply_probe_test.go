package main

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/core"
)

// Callers grep `config check` by line, so a role's multi-line error is printed on its probe line.
func TestCheckCandidateConfigPrintsOneLinePerRole(t *testing.T) {
	core.RegisterAgent("multilinefail", func(map[string]any) (core.Agent, error) {
		return nil, errors.New("notice\n\n  the real error\n")
	})
	path := filepath.Join(t.TempDir(), "config.toml")
	cfg := `
[[projects]]
name = "r"
[projects.agent]
type = "multilinefail"
[[projects.platforms]]
type = "discord"
[projects.platforms.options]
token = "t"
`
	if err := os.WriteFile(path, []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	stdout := os.Stdout
	os.Stdout = w
	checkErr := checkCandidateConfig(path, path, true, time.Second)
	os.Stdout = stdout
	w.Close()
	out, _ := io.ReadAll(r)
	const want = "FAIL: create agent: notice the real error\n"
	if checkErr == nil || !strings.HasSuffix(string(out), want) || strings.Count(string(out), "\n") != 1 {
		t.Fatalf("output %q (err %v), want one line ending in %q", out, checkErr, want)
	}
}
