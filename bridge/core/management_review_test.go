package core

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

func newReviewTestServer(t *testing.T) (*ManagementServer, *http.ServeMux, string, *[]ReviewDispatchPacket) {
	t.Helper()
	repo := initTestGitRepo(t)
	// Modify tracked file so there is a real git diff against HEAD.
	if err := os.WriteFile(filepath.Join(repo, "main.go"), []byte("package main\n\nfunc main() {\n\tprintln(\"v2\")\n\tprintln(\"extra\")\n}\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	dataDir := t.TempDir()
	eng := &Engine{
		name:        "demo",
		dataDir:     dataDir,
		baseWorkDir: repo,
	}
	mgmt := &ManagementServer{
		engines: map[string]*Engine{"demo": eng},
	}
	var dispatched []ReviewDispatchPacket
	mgmt.reviewDispatch = func(pkt ReviewDispatchPacket) error {
		dispatched = append(dispatched, pkt)
		return nil
	}

	mux := http.NewServeMux()
	mgmt.registerReviewRoutes(mux, "/api/v1")
	return mgmt, mux, repo, &dispatched
}

func doReviewJSON(t *testing.T, mux *http.ServeMux, method, path string, body any) (int, map[string]any) {
	t.Helper()
	var buf bytes.Buffer
	if body != nil {
		if err := json.NewEncoder(&buf).Encode(body); err != nil {
			t.Fatal(err)
		}
	}
	req := httptest.NewRequest(method, path, &buf)
	req.Header.Set("Content-Type", "application/json")
	rec := httptest.NewRecorder()
	mux.ServeHTTP(rec, req)
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("%s %s invalid JSON (%d): %s", method, path, rec.Code, rec.Body.String())
	}
	return rec.Code, out
}

func TestReviewDiffNotesBatchSendAndChecksGate(t *testing.T) {
	_, mux, repo, dispatched := newReviewTestServer(t)

	// 1. Fetch diff for the repo
	code, res := doReviewJSON(t, mux, http.MethodGet, "/api/v1/review/diff?project=demo", nil)
	if code != http.StatusOK || res["ok"] != true {
		t.Fatalf("GET /review/diff failed: %d %+v", code, res)
	}
	data := res["data"].(map[string]any)
	files := data["files"].([]any)
	if len(files) != 1 {
		t.Fatalf("expected 1 modified file in diff, got %d", len(files))
	}
	firstFile := files[0].(map[string]any)
	if firstFile["path"] != "main.go" {
		t.Fatalf("expected main.go, got %v", firstFile["path"])
	}

	// 2. Add two inline line notes (pinned by default)
	code, n1Res := doReviewJSON(t, mux, http.MethodPost, "/api/v1/review/notes", map[string]any{
		"project": "demo",
		"file":    "main.go",
		"line":    4,
		"side":    "add",
		"body":    "Use structured logging instead of println.",
		"author":  "reviewer-b",
	})
	if code != http.StatusOK {
		t.Fatalf("POST note 1 failed: %d %+v", code, n1Res)
	}
	n1 := n1Res["data"].(map[string]any)
	note1ID := n1["id"].(string)
	if n1["status"] != "pinned" {
		t.Fatalf("expected pinned status, got %v", n1["status"])
	}

	code, n2Res := doReviewJSON(t, mux, http.MethodPost, "/api/v1/review/notes", map[string]any{
		"project": "demo",
		"file":    "main.go",
		"line":    5,
		"side":    "add",
		"body":    "Remove debug extra print.",
		"author":  "reviewer-b",
	})
	if code != http.StatusOK {
		t.Fatalf("POST note 2 failed: %d %+v", code, n2Res)
	}
	note2ID := n2Res["data"].(map[string]any)["id"].(string)

	// Edit note 1 body
	code, editRes := doReviewJSON(t, mux, http.MethodPatch, "/api/v1/review/notes", map[string]any{
		"project": "demo",
		"id":      note1ID,
		"body":    "Use slog.Info instead of println.",
	})
	if code != http.StatusOK || editRes["data"].(map[string]any)["body"] != "Use slog.Info instead of println." {
		t.Fatalf("PATCH note 1 failed: %d %+v", code, editRes)
	}

	// 3. Batch Send N notes in one packet
	code, sendRes := doReviewJSON(t, mux, http.MethodPost, "/api/v1/review/notes/send", map[string]any{
		"project":      "demo",
		"target_model": "author-model",
		"target_role":  "author",
	})
	if code != http.StatusOK {
		t.Fatalf("POST notes/send failed: %d %+v", code, sendRes)
	}
	if len(*dispatched) != 1 {
		t.Fatalf("expected 1 batched dispatch, got %d", len(*dispatched))
	}
	if len((*dispatched)[0].Notes) != 2 {
		t.Fatalf("expected 2 notes in batch packet, got %d", len((*dispatched)[0].Notes))
	}
	if !strings.Contains((*dispatched)[0].Prompt, "main.go:4") || !strings.Contains((*dispatched)[0].Prompt, "main.go:5") {
		t.Fatalf("expected formatted batch prompt with file:line, got:\n%s", (*dispatched)[0].Prompt)
	}

	// 4. Checks gate should be blocked: unresolved notes = 2, review pending, tests pending
	code, chkRes := doReviewJSON(t, mux, http.MethodGet, "/api/v1/review/checks?project=demo", nil)
	if code != http.StatusOK {
		t.Fatalf("GET checks failed: %d %+v", code, chkRes)
	}
	chkData := chkRes["data"].(map[string]any)
	if chkData["ready_to_merge"] != false {
		t.Fatalf("expected ready_to_merge=false, got %+v", chkData)
	}

	// Record same-model review: must still be a Blocker!
	code, sameModelRes := doReviewJSON(t, mux, http.MethodPost, "/api/v1/review/checks", map[string]any{
		"project":        "demo",
		"author_model":   "model-a",
		"reviewer_model": "model-a",
		"review_verdict": "approved",
		"test_status":    "passed",
		"test_command":   "go test ./...",
	})
	if code != http.StatusOK {
		t.Fatalf("POST checks failed: %d %+v", code, sameModelRes)
	}
	if sameModelRes["data"].(map[string]any)["ready_to_merge"] != false {
		t.Fatalf("same-model review must not pass cross-model gate: %+v", sameModelRes)
	}

	// Resolve both notes and supply genuine cross-model approval -> ready_to_merge=true
	for _, id := range []string{note1ID, note2ID} {
		code, r := doReviewJSON(t, mux, http.MethodPatch, "/api/v1/review/notes", map[string]any{
			"project": "demo",
			"id":      id,
			"status":  "resolved",
		})
		if code != http.StatusOK || r["data"].(map[string]any)["status"] != "resolved" {
			t.Fatalf("resolve note %s failed: %d %+v", id, code, r)
		}
	}
	code, passRes := doReviewJSON(t, mux, http.MethodPost, "/api/v1/review/checks", map[string]any{
		"project":        "demo",
		"author_model":   "model-a",
		"reviewer_model": "model-b",
		"review_verdict": "approved",
		"test_status":    "passed",
		"test_command":   "go test ./...",
	})
	if code != http.StatusOK {
		t.Fatalf("POST checks pass failed: %d %+v", code, passRes)
	}
	passData := passRes["data"].(map[string]any)
	if passData["ready_to_merge"] != true {
		t.Fatalf("expected ready_to_merge=true once all 4 gates green, got %+v", passData)
	}

	// 5. Escape hatch (external IDE + terminal drill-down)
	code, escRes := doReviewJSON(t, mux, http.MethodPost, "/api/v1/review/escape", map[string]any{
		"project": "demo",
		"editor":  "vscode",
		"file":    "main.go",
		"line":    4,
	})
	if code != http.StatusOK {
		t.Fatalf("POST escape failed: %d %+v", code, escRes)
	}
	escData := escRes["data"].(map[string]any)
	wantURI := "vscode://file/" + strings.TrimPrefix(filepath.ToSlash(filepath.Join(repo, "main.go")), "/") + ":4"
	if escData["ide_uri"] != wantURI {
		t.Fatalf("expected ide_uri=%q, got %q", wantURI, escData["ide_uri"])
	}
	if escData["terminal_route"] == "" {
		t.Fatalf("expected terminal_route in escape response, got %+v", escData)
	}

	// Path traversal in escape must be rejected
	code, _ = doReviewJSON(t, mux, http.MethodPost, "/api/v1/review/escape", map[string]any{
		"project": "demo",
		"editor":  "vscode",
		"file":    "../../etc/passwd",
	})
	if code != http.StatusBadRequest {
		t.Fatalf("expected 400 on path traversal, got %d", code)
	}
}

func TestReviewNotesSendRequiresDispatch(t *testing.T) {
	repo := initTestGitRepo(t)
	if err := os.WriteFile(filepath.Join(repo, "main.go"), []byte("package main\n\nfunc main() {\n\tprintln(\"v2\")\n}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	dataDir := t.TempDir()
	mgmt := NewManagementServer(0, "", nil)
	mgmt.RegisterEngine("demo", &Engine{name: "demo", dataDir: dataDir, baseWorkDir: repo})
	mux := http.NewServeMux()
	mgmt.registerReviewRoutes(mux, "/api/v1")

	code, nRes := doReviewJSON(t, mux, http.MethodPost, "/api/v1/review/notes", map[string]any{
		"project": "demo",
		"file":    "main.go",
		"line":    4,
		"body":    "Need a real delivery path.",
	})
	if code != http.StatusOK {
		t.Fatalf("POST note failed: %d %+v", code, nRes)
	}

	mgmt.reviewDispatch = nil
	code, sendRes := doReviewJSON(t, mux, http.MethodPost, "/api/v1/review/notes/send", map[string]any{
		"project":     "demo",
		"target_role": "author",
	})
	if code == http.StatusOK {
		t.Fatalf("send must not succeed without delivering notes to an engine: %+v", sendRes)
	}
}

func TestReviewDiffRejectsOptionLikeBaseRef(t *testing.T) {
	_, mux, _, _ := newReviewTestServer(t)
	code, res := doReviewJSON(t, mux, http.MethodGet, "/api/v1/review/diff?project=demo&base=-O/tmp/pwn", nil)
	if code != http.StatusBadRequest {
		t.Fatalf("expected 400 for option-like base ref, got %d %+v", code, res)
	}
}

func TestReviewNotesSendDefaultDispatchRequiresEngineAgent(t *testing.T) {
	repo := initTestGitRepo(t)
	if err := os.WriteFile(filepath.Join(repo, "main.go"), []byte("package main\n\nfunc main() {\n\tprintln(\"v2\")\n}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	dataDir := t.TempDir()
	mgmt := NewManagementServer(0, "", nil)
	mgmt.RegisterEngine("demo", &Engine{name: "demo", dataDir: dataDir, baseWorkDir: repo})
	mux := http.NewServeMux()
	mgmt.registerReviewRoutes(mux, "/api/v1")

	code, nRes := doReviewJSON(t, mux, http.MethodPost, "/api/v1/review/notes", map[string]any{
		"project": "demo",
		"file":    "main.go",
		"line":    4,
		"body":    "Need a real delivery path.",
	})
	if code != http.StatusOK {
		t.Fatalf("POST note failed: %d %+v", code, nRes)
	}

	code, sendRes := doReviewJSON(t, mux, http.MethodPost, "/api/v1/review/notes/send", map[string]any{
		"project":     "demo",
		"target_role": "author",
	})
	if code == http.StatusOK {
		t.Fatalf("send must fail when the engine has no agent to receive notes: %+v", sendRes)
	}
}
