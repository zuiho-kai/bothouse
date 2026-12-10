package main

import (
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestAskKeyMessages(t *testing.T) {
	var reply string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/v1/key-requests" || r.Header.Get("Authorization") != "Bearer tok" {
			http.Error(w, "bad", http.StatusUnauthorized)
			return
		}
		_, _ = w.Write([]byte(reply))
	}))
	defer srv.Close()
	_, port, _ := net.SplitHostPort(strings.TrimPrefix(srv.URL, "http://"))
	cfgPath := filepath.Join(t.TempDir(), "config.toml")
	cfg := fmt.Sprintf("[management]\nenabled = true\nport = %s\ntoken = \"tok\"\n", port)
	if err := os.WriteFile(cfgPath, []byte(cfg), 0o600); err != nil {
		t.Fatal(err)
	}

	for _, c := range []struct {
		reply string
		ok    bool
		want  string
	}{
		{`{"ok":true,"data":{"status":"saved","role":"小橘","provider":"relay"}}`, true, "已保存：角色 小橘（provider relay）"},
		{`{"ok":true,"data":{"status":"saved","role":"鲸鱼","provider":""}}`, true, "已保存：角色 鲸鱼"},
		{`{"ok":true,"data":{"status":"cancelled","role":"小橘","provider":"relay"}}`, false, "用户取消了输入"},
		{`{"ok":true,"data":{"status":"timeout","role":"小橘","provider":"relay"}}`, false, "已超时"},
		{`{"ok":false,"error":"role not found: x"}`, false, "未保存：role not found: x"},
	} {
		reply = c.reply
		msg, ok := askKey(cfgPath, "demo", "", time.Minute)
		if ok != c.ok || !strings.Contains(msg, c.want) {
			t.Fatalf("reply %s: got (%q, %v), want %q", c.reply, msg, ok, c.want)
		}
	}

	off := filepath.Join(t.TempDir(), "off.toml")
	_ = os.WriteFile(off, []byte("[management]\nenabled = false\n"), 0o600)
	if msg, ok := askKey(off, "demo", "", time.Minute); ok || !strings.Contains(msg, "管理接口没开") {
		t.Fatalf("management off: %q %v", msg, ok)
	}
}
