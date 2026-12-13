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

	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_CONFIG_HOME", home)
	t.Setenv("OPENAI_API_KEY", "test-key")

	clip := filepath.Join(t.TempDir(), "clip.mp4")
	if err := os.WriteFile(clip, []byte("mp4"), 0o644); err != nil {
		t.Fatal(err)
	}

	out.Reset()
	errOut.Reset()
	code := videoReadCommand([]string{
		"--execution", "server",
		"--base-url", srv.URL + "/v1",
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

func TestVideoReadCommand_DisabledConfigBlocksEnvKey(t *testing.T) {
	tmp := t.TempDir()
	cfgPath := filepath.Join(tmp, "config.toml")
	cfgText := "[video_read]\nenabled = false\n\n[[projects]]\nname = \"demo\"\n[projects.agent]\ntype = \"acp\"\n[[projects.platforms]]\ntype = \"cloud_web\"\n"
	if err := os.WriteFile(cfgPath, []byte(cfgText), 0o600); err != nil {
		t.Fatal(err)
	}
	clip := filepath.Join(tmp, "clip.mp4")
	if err := os.WriteFile(clip, []byte("mp4"), 0o644); err != nil {
		t.Fatal(err)
	}
	t.Setenv("OPENAI_API_KEY", "test-key")

	var out, errOut bytes.Buffer
	code := videoReadCommand([]string{
		"--config", cfgPath,
		clip,
	}, &out, &errOut)
	if code == 0 {
		t.Fatalf("expected disabled config to reject OPENAI_API_KEY, stdout=%s", out.String())
	}
	if !strings.Contains(errOut.String(), "not configured") {
		t.Fatalf("expected disabled error, got %s", errOut.String())
	}
}
