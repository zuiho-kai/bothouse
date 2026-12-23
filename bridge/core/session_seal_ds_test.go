package core

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestAuxHTTPDigestUnconfiguredSkipsDial(t *testing.T) {
	SetAuxDigestEndpoint("", "", "")
	t.Setenv("BOTHOUSE_DIGEST_URL", "")
	t.Setenv("BOTHOUSE_AUX_BASE_URL", "")
	t.Setenv("BOTHOUSE_DIGEST_MODEL", "")
	t.Setenv("BOTHOUSE_AUX_MODEL", "")
	_, err := auxHTTPDigest(context.Background(), "操作记录：1 行")
	if !errors.Is(err, errAuxDigestUnconfigured) {
		t.Fatalf("err = %v, want errAuxDigestUnconfigured", err)
	}
}

func TestAuxHTTPDigestPrefixAndAuth(t *testing.T) {
	var got struct {
		Model    string `json:"model"`
		Messages []struct {
			Role    string `json:"role"`
			Content string `json:"content"`
			Prefix  bool   `json:"prefix"`
		} `json:"messages"`
	}
	var gotAuth, gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		gotPath = r.URL.Path
		b, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(b, &got)
		_, _ = io.WriteString(w, `{"choices":[{"message":{"role":"assistant","content":"（续）\n- 完成任务"}}]}`)
	}))
	defer srv.Close()
	SetAuxDigestEndpoint(srv.URL+"/v1", "test-fast-model", "secret-token")
	t.Cleanup(func() { SetAuxDigestEndpoint("", "", "") })

	out, err := auxHTTPDigest(context.Background(), "操作记录：1 行")
	if err != nil {
		t.Fatal(err)
	}
	if gotPath != "/v1/chat/completions" || gotAuth != "Bearer secret-token" {
		t.Fatalf("path=%q auth=%q", gotPath, gotAuth)
	}
	if got.Model != "test-fast-model" || len(got.Messages) != 2 {
		t.Fatalf("request = %+v", got)
	}
	last := got.Messages[1]
	if last.Role != "assistant" || !last.Prefix || last.Content != sealDigestHead {
		t.Fatalf("last message must be the prefix head, got %+v", last)
	}
	if !strings.HasPrefix(out, sealDigestHead) || strings.Count(out, sealDigestHead) != 1 {
		t.Fatalf("out = %q", out)
	}
}

func TestAuxHTTPDigestErrorsFallThrough(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Error(w, "down", http.StatusBadGateway)
	}))
	defer srv.Close()
	SetAuxDigestEndpoint(srv.URL+"/v1/chat/completions", "test-fast-model", "")
	t.Cleanup(func() { SetAuxDigestEndpoint("", "", "") })
	if _, err := auxHTTPDigest(context.Background(), "x"); err == nil {
		t.Fatal("HTTP 502 must be an error so cheapModelDigest moves on to local CLIs")
	}
}

// A thinking block inside the content must not reach the minutes.
func TestAuxHTTPDigestDropsThinkingBlock(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = io.WriteString(w, `{"choices":[{"message":{"content":"目标：<think>推理很长</think>目标：\n- 做完\n\n用户拍板的：\n无"}}]}`)
	}))
	defer srv.Close()
	SetAuxDigestEndpoint(srv.URL+"/v1", "test-fast-model", "")
	t.Cleanup(func() { SetAuxDigestEndpoint("", "", "") })
	out, err := auxHTTPDigest(context.Background(), "x")
	if err != nil {
		t.Fatal(err)
	}
	if out != "目标：\n- 做完\n\n用户拍板的：\n无" {
		t.Fatalf("out = %q", out)
	}
}
