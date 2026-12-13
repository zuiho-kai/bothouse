package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestVideoReadCommand_HelpAndServerMode(t *testing.T) {
	var out, errOut bytes.Buffer
	if code := videoReadCommand([]string{"--help"}, &out, &errOut); code != 0 {
		t.Fatalf("--help code=%d stderr=%s", code, errOut.String())
	}
	if !strings.Contains(out.String(), "Usage: bothouse video-read") {
		t.Fatalf("unexpected help output: %s", out.String())
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/files":
			_ = json.NewEncoder(w).Encode(map[string]any{"id": "file-cli-1"})
		case "/v1/responses":
			_ = json.NewEncoder(w).Encode(map[string]any{"status": "completed", "output_text": "CLI read ok."})
		case "/v1/files/file-cli-1":
			w.WriteHeader(http.StatusOK)
		}
	}))
	defer srv.Close()

	clip := filepath.Join(t.TempDir(), "clip.mp4")
	if err := os.WriteFile(clip, []byte("mp4"), 0o644); err != nil {
		t.Fatal(err)
	}

	out.Reset()
	errOut.Reset()
	code := videoReadCommand([]string{
		"--execution", "server",
		"--base-url", srv.URL + "/v1",
		"--api-key", "test-key",
		"--prompt", "Describe clip",
		"--json",
		clip,
	}, &out, &errOut)
	if code != 0 {
		t.Fatalf("cli failed code=%d stderr=%s", code, errOut.String())
	}
	if !strings.Contains(out.String(), `"answer": "CLI read ok."`) {
		t.Fatalf("unexpected cli json: %s", out.String())
	}
}
