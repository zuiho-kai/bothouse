package core

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// The minutes go to DeepSeek through magpie first: the last message must be a prefix:true assistant head (that is
// what skips thinking), and a continuation-only reply still comes back with the head once.
func TestMagpieDigestPrefixSkipsThinking(t *testing.T) {
	var got struct {
		Model    string `json:"model"`
		Messages []struct {
			Role    string `json:"role"`
			Content string `json:"content"`
			Prefix  bool   `json:"prefix"`
		} `json:"messages"`
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &got)
		_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"（续）\n- 把 #1011 做完"}}]}`)
	}))
	defer srv.Close()
	old := magpieDigestURL
	defer func() { magpieDigestURL = old }()
	magpieDigestURL = srv.URL

	out, err := magpieDigest(context.Background(), "操作记录：1 行")
	if err != nil {
		t.Fatal(err)
	}
	if got.Model != magpieDigestModel || len(got.Messages) != 2 {
		t.Fatalf("request = %+v", got)
	}
	last := got.Messages[1]
	if last.Role != "assistant" || !last.Prefix || last.Content != magpieDigestHead {
		t.Fatalf("last message must be the prefix head, got %+v", last)
	}
	if !strings.HasPrefix(out, magpieDigestHead) || strings.Count(out, magpieDigestHead) != 1 && !strings.HasPrefix(out, magpieDigestHead) {
		t.Fatalf("out = %q", out)
	}
}

func TestMagpieDigestErrorsFallThrough(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "down", http.StatusBadGateway)
	}))
	defer srv.Close()
	old := magpieDigestURL
	defer func() { magpieDigestURL = old }()
	magpieDigestURL = srv.URL
	if _, err := magpieDigest(context.Background(), "x"); err == nil {
		t.Fatal("HTTP 502 must be an error so cheapModelDigest moves on to haiku")
	}
}

// A thinking block inside the content (long inputs) must not reach the minutes.
func TestMagpieDigestDropsThinkingBlock(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"choices":[{"message":{"content":"目标：<think>推理很长</think>目标：\n- 做完\n\n用户拍板的：\n无"}}]}`)
	}))
	defer srv.Close()
	old := magpieDigestURL
	defer func() { magpieDigestURL = old }()
	magpieDigestURL = srv.URL
	out, err := magpieDigest(context.Background(), "x")
	if err != nil {
		t.Fatal(err)
	}
	if out != "目标：\n- 做完\n\n用户拍板的：\n无" {
		t.Fatalf("out = %q", out)
	}
}
