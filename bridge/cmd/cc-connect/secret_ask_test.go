package main

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/core"
)

func TestAskSecretMessagesAndRequestBody(t *testing.T) {
	var reply string
	var body map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/key-requests" || r.Header.Get("Authorization") != "Bearer tok" {
			http.Error(w, "bad", http.StatusUnauthorized)
			return
		}
		body = nil
		_ = json.NewDecoder(r.Body).Decode(&body)
		_, _ = w.Write([]byte(reply))
	}))
	defer srv.Close()
	_, port, _ := net.SplitHostPort(strings.TrimPrefix(srv.URL, "http://"))
	cfgPath := filepath.Join(t.TempDir(), "config.toml")
	if err := os.WriteFile(cfgPath, []byte(fmt.Sprintf("[management]\nenabled = true\nport = %s\ntoken = \"tok\"\n", port)), 0o600); err != nil {
		t.Fatal(err)
	}

	for _, c := range []struct {
		reply, env string
		ok         bool
		want       []string
	}{
		{`{"ok":true,"data":{"status":"saved","role":"小橘","name":"feishu"}}`, "", true, []string{"已保存：密钥 feishu", "${secret:feishu}", "secret run feishu"}},
		{`{"ok":true,"data":{"status":"saved","role":"小橘","name":"feishu","env":"FEISHU"}}`, "FEISHU", true, []string{"角色 小橘 的环境变量 FEISHU 已指向它"}},
		{`{"ok":true,"data":{"status":"cancelled"}}`, "", false, []string{"用户取消了输入", "什么都没改"}},
		{`{"ok":true,"data":{"status":"timeout"}}`, "", false, []string{"已超时", "什么都没改"}},
		{`{"ok":false,"error":"desc is required"}`, "", false, []string{"未保存：desc is required"}},
	} {
		reply = c.reply
		msg, ok := askSecret(cfgPath, "feishu", "飞书 App Secret", c.env, "demo", time.Minute)
		if ok != c.ok {
			t.Fatalf("reply %s: ok=%v msg=%q", c.reply, ok, msg)
		}
		for _, w := range c.want {
			if !strings.Contains(msg, w) {
				t.Fatalf("reply %s: %q lacks %q", c.reply, msg, w)
			}
		}
	}
	if body["kind"] != core.KeyRequestKindSecret || body["name"] != "feishu" || body["desc"] != "飞书 App Secret" || body["project"] != "demo" {
		t.Fatalf("request body = %v", body)
	}
}

func TestLoadSecretsIncludesAskedValues(t *testing.T) {
	src := writeSecretFixtures(t)
	src.StorePath = filepath.Join(t.TempDir(), core.SecretStoreFile)
	if _, err := core.PutSecret(src.StorePath, "feishu", core.SecretEntry{Value: "typed-123", Desc: "飞书 App Secret"}); err != nil {
		t.Fatal(err)
	}
	items := loadSecrets(src)
	it, ok := findSecret(items, "feishu", func(string) string { return "" })
	if !ok || it.Value != "typed-123" || it.Kind != "value" || !strings.Contains(it.From, "飞书 App Secret") {
		t.Fatalf("asked value: ok=%v %+v", ok, it)
	}
	if len(items) != 4 {
		t.Fatalf("want store + 3 old sources, got %d", len(items))
	}
}
