package main

import (
	"bytes"
	"encoding/json"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReportVerdictNoVideoFlag(t *testing.T) {
	// macOS limits Unix domain socket paths to 104 bytes; t.TempDir() includes the test name and exceeds it.
	dir, err := os.MkdirTemp("", "rv-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	if err := os.MkdirAll(filepath.Join(dir, "run"), 0o700); err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("unix", resolveSocketPath(dir))
	if err != nil {
		t.Fatal(err)
	}
	type captured struct {
		path string
		body map[string]any
	}
	requests := make(chan captured, 4)
	statusCode := http.StatusOK
	replyBody := "{}"
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		requests <- captured{path: r.URL.Path, body: body}
		w.WriteHeader(statusCode)
		_, _ = w.Write([]byte(replyBody))
	})}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })

	var out, errOut bytes.Buffer
	code := reportVerdictCommand("pass", []string{"--data-dir", dir, "--id", "42", "--verdict", "逐条：已核"}, &out, &errOut)
	if code != 0 {
		t.Fatalf("pass without --no-video = %d (%s)", code, errOut.String())
	}
	got := <-requests
	if got.path != "/team/report/verdict" || got.body["no_video"] != false || got.body["carried"] != false {
		t.Fatalf("unexpected default pass payload: %+v", got)
	}

	out.Reset()
	errOut.Reset()
	code = reportVerdictCommand("pass", []string{"--data-dir", dir, "--id", "42", "--no-video", "--verdict", "逐条：无视频"}, &out, &errOut)
	if code != 0 {
		t.Fatalf("pass with --no-video = %d (%s)", code, errOut.String())
	}
	got = <-requests
	if got.body["no_video"] != true || got.body["action"] != "pass" {
		t.Fatalf("unexpected --no-video payload: %+v", got)
	}

	out.Reset()
	errOut.Reset()
	code = reportVerdictCommand("reject", []string{"--data-dir", dir, "--id", "42", "--no-video", "--reason", "缺少文件"}, &out, &errOut)
	if code != 0 {
		t.Fatalf("reject = %d (%s)", code, errOut.String())
	}
	got = <-requests
	if got.body["no_video"] != false || got.body["action"] != "reject" {
		t.Fatalf("reject should not set no_video: %+v", got)
	}

	statusCode = http.StatusConflict
	replyBody = "blocked by review check"
	out.Reset()
	errOut.Reset()
	code = reportVerdictCommand("pass", []string{"--data-dir", dir, "--id", "42", "--no-video", "--verdict", "逐条：已核"}, &out, &errOut)
	if code != 1 || !strings.Contains(errOut.String(), "blocked by review check") {
		t.Fatalf("conflict = %d stdout=%q stderr=%q", code, out.String(), errOut.String())
	}
	<-requests
}

func TestReportVerdictScopeFlags(t *testing.T) {
	dir, err := os.MkdirTemp("", "rv-scope-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	if err := os.MkdirAll(filepath.Join(dir, "run"), 0o700); err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("unix", resolveSocketPath(dir))
	if err != nil {
		t.Fatal(err)
	}
	requests := make(chan map[string]any, 4)
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		requests <- body
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("{}"))
	})}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })

	var out, errOut bytes.Buffer
	code := reportVerdictCommand("pass", []string{"--data-dir", dir, "--id", "42", "--verdict", "逐条：已核"}, &out, &errOut)
	if code != 0 {
		t.Fatalf("default pass = %d (%s)", code, errOut.String())
	}
	got := <-requests
	if got["scope_checked"] != false || got["unverified"] != "" {
		t.Fatalf("unexpected default scope fields: %+v", got)
	}

	out.Reset()
	errOut.Reset()
	code = reportVerdictCommand("pass", []string{"--data-dir", dir, "--id", "42", "--scope-checked", "--unverified", "生产环境未测", "--verdict", "逐条：单测已核"}, &out, &errOut)
	if code != 0 {
		t.Fatalf("pass with scope flags = %d (%s)", code, errOut.String())
	}
	got = <-requests
	if got["scope_checked"] != true || got["unverified"] != "生产环境未测" {
		t.Fatalf("unexpected scope flags payload: %+v", got)
	}

	out.Reset()
	errOut.Reset()
	code = reportVerdictCommand("reject", []string{"--data-dir", dir, "--id", "42", "--scope-checked", "--unverified", "忽略", "--reason", "缺少测试"}, &out, &errOut)
	if code != 0 {
		t.Fatalf("reject = %d (%s)", code, errOut.String())
	}
	got = <-requests
	if got["scope_checked"] != false || got["unverified"] != "" {
		t.Fatalf("reject should not set scope fields: %+v", got)
	}
}

func TestReportVerdictFixCommitFlag(t *testing.T) {
	dir, err := os.MkdirTemp("", "rv-commit-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	if err := os.MkdirAll(filepath.Join(dir, "run"), 0o700); err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("unix", resolveSocketPath(dir))
	if err != nil {
		t.Fatal(err)
	}
	requests := make(chan map[string]any, 4)
	srv := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body map[string]any
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			t.Error(err)
		}
		requests <- body
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("{}"))
	})}
	go func() { _ = srv.Serve(ln) }()
	t.Cleanup(func() { _ = srv.Close() })

	var out, errOut bytes.Buffer
	code := reportVerdictCommand("pass", []string{"--data-dir", dir, "--id", "42", "--fix-commit", "7ce377ffa", "--verdict", "增量已核"}, &out, &errOut)
	if code != 0 {
		t.Fatalf("pass with --fix-commit = %d (%s)", code, errOut.String())
	}
	got := <-requests
	if got["fix_commit"] != "7ce377ffa" {
		t.Fatalf("expected fix_commit in payload, got: %+v", got)
	}
}
