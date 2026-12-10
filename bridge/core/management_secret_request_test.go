package core

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

const testSecretValue = "app-secret-value-9876543210"

type secretReqHarness struct {
	*keyReqHarness
	dir     string
	engine  *Engine
	envSave []string // "project/VAR=value written to config"
	envFail bool
}

func newSecretReqHarness(t *testing.T) *secretReqHarness {
	t.Helper()
	h := &secretReqHarness{keyReqHarness: &keyReqHarness{agent: &lockedProviderAgent{}}, dir: t.TempDir()}
	h.engine = NewEngine("demo", h.agent, nil, "", LangEnglish)
	mgmt := NewManagementServer(0, "tok", nil)
	mgmt.RegisterEngine("demo", h.engine)
	mgmt.SetKeyRequestOpener(func(path string) {
		h.mu.Lock()
		h.opened = append(h.opened, path)
		h.mu.Unlock()
	})
	mgmt.SetSecretDataDir(h.dir)
	mgmt.SetSaveAgentEnv(func(project, key, value string) error {
		h.mu.Lock()
		defer h.mu.Unlock()
		if h.envFail {
			return errors.New("disk full")
		}
		h.envSave = append(h.envSave, project+"/"+key+"="+value)
		return nil
	})
	h.ts = httptest.NewServer(mgmt.buildHandler(http.NewServeMux()))
	t.Cleanup(h.ts.Close)
	return h
}

func (h *secretReqHarness) store(t *testing.T) map[string]SecretEntry {
	t.Helper()
	s, err := LoadSecretStore(SecretStorePath(h.dir))
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func (h *secretReqHarness) envWrites() []string {
	h.mu.Lock()
	defer h.mu.Unlock()
	return append([]string(nil), h.envSave...)
}

func (h *secretReqHarness) sessionEnv() string {
	return strings.Join(h.engine.roleSessionEnv(""), "\n")
}

func TestSecretRequest_SaveStoresValueAndPointsEnvAtIt(t *testing.T) {
	h := newSecretReqHarness(t)
	id, res := h.start(t, map[string]any{"kind": "secret", "name": "feishu_app_secret", "desc": "飞书 App Secret，给飞书接入用", "project": "demo", "env": "FEISHU_APP_SECRET"})

	_, list := h.do(t, http.MethodGet, "/key-requests", nil)
	for _, want := range []string{`"kind":"secret"`, `"name":"feishu_app_secret"`, `"env":"FEISHU_APP_SECRET"`, "飞书 App Secret"} {
		if !strings.Contains(list, want) {
			t.Fatalf("pending list %s lacks %s", list, want)
		}
	}
	code, out := h.do(t, http.MethodPost, "/key-requests/"+id+"/submit", map[string]string{"api_key": " " + testSecretValue + "\n"})
	if code != http.StatusOK || strings.Contains(out, testSecretValue) {
		t.Fatalf("submit = %d %s", code, out)
	}
	got := waitResult(t, res)
	if !strings.Contains(got, `"status":"saved"`) || !strings.Contains(got, `"name":"feishu_app_secret"`) || strings.Contains(got, testSecretValue) {
		t.Fatalf("ask result = %s", got)
	}
	if e := h.store(t)["feishu_app_secret"]; e.Value != testSecretValue || e.Project != "demo" || e.Desc == "" {
		t.Fatalf("stored = %+v", e)
	}
	if fi, err := os.Stat(SecretStorePath(h.dir)); err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("store file mode = %v %v", fi, err)
	}
	saved := h.envWrites()
	if len(saved) != 1 || saved[0] != "demo/FEISHU_APP_SECRET=${secret:feishu_app_secret}" {
		t.Fatalf("config env writes = %v (must be the reference, not the value)", saved)
	}
	if !strings.Contains(h.sessionEnv(), "FEISHU_APP_SECRET="+testSecretValue) {
		t.Fatal("new sessions do not get the value")
	}
}

func TestSecretRequest_NoEnvOnlyStores(t *testing.T) {
	h := newSecretReqHarness(t)
	id, res := h.start(t, map[string]any{"kind": "secret", "name": "nas_password", "desc": "NAS 登录密码"})
	h.do(t, http.MethodPost, "/key-requests/"+id+"/submit", map[string]string{"api_key": testSecretValue})
	if got := waitResult(t, res); !strings.Contains(got, `"status":"saved"`) {
		t.Fatalf("ask result = %s", got)
	}
	if h.store(t)["nas_password"].Value != testSecretValue || len(h.envWrites()) != 0 {
		t.Fatalf("store %v env writes %v", h.store(t), h.envWrites())
	}
}

func TestSecretRequest_CancelAndTimeoutChangeNothing(t *testing.T) {
	h := newSecretReqHarness(t)
	id, res := h.start(t, map[string]any{"kind": "secret", "name": "tok", "desc": "d", "project": "demo", "env": "TOK"})
	h.do(t, http.MethodPost, "/key-requests/"+id+"/cancel", nil)
	if got := waitResult(t, res); !strings.Contains(got, `"status":"cancelled"`) {
		t.Fatalf("cancel result = %s", got)
	}
	_, out := h.do(t, http.MethodPost, "/key-requests", map[string]any{"kind": "secret", "name": "tok", "desc": "d", "timeout_sec": 1})
	if !strings.Contains(out, `"status":"timeout"`) {
		t.Fatalf("timeout result = %s", out)
	}
	if _, err := os.Stat(SecretStorePath(h.dir)); !os.IsNotExist(err) {
		t.Fatalf("store written after cancel/timeout: %v", err)
	}
	if len(h.envWrites()) != 0 || strings.Contains(h.sessionEnv(), "TOK=") {
		t.Fatal("env changed after cancel/timeout")
	}
}

func TestSecretRequest_EnvWriteFailureRollsBackStore(t *testing.T) {
	h := newSecretReqHarness(t)
	if _, err := PutSecret(SecretStorePath(h.dir), "tok", SecretEntry{Value: "old"}); err != nil {
		t.Fatal(err)
	}
	h.mu.Lock()
	h.envFail = true
	h.mu.Unlock()
	id, res := h.start(t, map[string]any{"kind": "secret", "name": "tok", "desc": "d", "project": "demo", "env": "TOK"})
	code, out := h.do(t, http.MethodPost, "/key-requests/"+id+"/submit", map[string]string{"api_key": testSecretValue})
	if code != http.StatusInternalServerError || strings.Contains(out, testSecretValue) {
		t.Fatalf("submit = %d %s", code, out)
	}
	if v := h.store(t)["tok"].Value; v != "old" {
		t.Fatalf("store not rolled back: %q", v)
	}
	if strings.Contains(h.sessionEnv(), "TOK=") {
		t.Fatal("session env set although the config write failed")
	}
	h.do(t, http.MethodPost, "/key-requests/"+id+"/cancel", nil)
	waitResult(t, res)
}

func TestSecretRequest_Refusals(t *testing.T) {
	h := newSecretReqHarness(t)
	for _, c := range []struct {
		body map[string]any
		code int
		want string
	}{
		{map[string]any{"kind": "secret", "name": "bad name", "desc": "d"}, http.StatusBadRequest, "secret name"},
		{map[string]any{"kind": "secret", "name": "admin-token", "desc": "d"}, http.StatusBadRequest, "taken"},
		{map[string]any{"kind": "secret", "name": "ssh-vps", "desc": "d"}, http.StatusBadRequest, "ssh-"},
		{map[string]any{"kind": "secret", "name": "ok"}, http.StatusBadRequest, "desc is required"},
		{map[string]any{"kind": "secret", "name": "ok", "desc": strings.Repeat("长", 501)}, http.StatusBadRequest, "longer"},
		{map[string]any{"kind": "secret", "name": "ok", "desc": "d", "project": "nope"}, http.StatusNotFound, "role not found"},
		{map[string]any{"kind": "secret", "name": "ok", "desc": "d", "env": "TOK"}, http.StatusBadRequest, "--env needs"},
		{map[string]any{"kind": "secret", "name": "ok", "desc": "d", "project": "demo", "env": "1-BAD"}, http.StatusBadRequest, "not a variable name"},
	} {
		code, out := h.do(t, http.MethodPost, "/key-requests", c.body)
		if code != c.code || !strings.Contains(out, c.want) {
			t.Fatalf("%v: %d %s", c.body, code, out)
		}
	}
	if _, opened := h.snapshot(); len(opened) != 0 {
		t.Fatalf("refused requests opened a window: %v", opened)
	}
}
