package core

import (
	"strings"
	"testing"
	"time"
)

// Fake credentials: right shape, obviously not real.
const (
	leakDiscord = "MFAKEFAKEFAKEFAKEFAKEFAK.AbCdEf.FAKEFAKEFAKEFAKEFAKEFAKEFAKE"
	leakSK      = "sk-FAKEFAKEFAKEFAKEFAKEFAKE"
	leakGHP     = "ghp_FAKEFAKEFAKEFAKEFAKEFAKEFAKE"
	leakPAT     = "github_pat_FAKEFAKEFAKEFAKEFAKE_FAKE"
	leakBearer  = "FAKEFAKEFAKEFAKEFAKE.fake"
)

func TestRedactSecretsShapes(t *testing.T) {
	cases := []string{
		"token is " + leakDiscord + " ok",
		"key " + leakSK,
		"gh " + leakGHP,
		"pat " + leakPAT,
		"Authorization: Bearer " + leakBearer,
		"export API_KEY=FAKEFAKEFAKEFAKE",
		"DISCORD_TOKEN=\"FAKEFAKEFAKEFAKE\"",
		"curl http://x/y?access_token=FAKEFAKEFAKEFAKE&a=1",
	}
	for _, in := range cases {
		got := redactSecrets(in)
		if !strings.Contains(got, redactedMark) || strings.Contains(got, "FAKEFAKE") {
			t.Errorf("not redacted: %q -> %q", in, got)
		}
	}
	plain := "把 token 换掉，key=short，Bearer 认证，sk-1 不动"
	if got := redactSecrets(plain); got != plain {
		t.Errorf("prose changed: %q", got)
	}
}

func TestSanitizeDigestRedactsSecrets(t *testing.T) {
	got := sanitizeDigest("目标：\n- 用 " + leakDiscord + " 登录\n- " + leakSK + "\n")
	if strings.Contains(got, "FAKEFAKE") || !strings.Contains(got, redactedMark) {
		t.Fatalf("digest leaks: %q", got)
	}
}

func TestHandoffIndexRedactsSecrets(t *testing.T) {
	now := time.Now()
	h := &SessionHandoff{Tail: []HistoryEntry{
		{Role: "user", Content: "bot token 是 " + leakDiscord, Timestamp: now},
		{Role: "assistant", Content: "收到 " + leakSK + " 已记下", Timestamp: now},
	}}
	got := redactSecrets(formatHandoffIndex("old", "test", h, "", "", "cid1"))
	full := redactSecrets(formatHandoff("old", "test", h, ""))
	for _, s := range []string{got, full} {
		if strings.Contains(s, "FAKEFAKE") || !strings.Contains(s, redactedMark) {
			t.Fatalf("handoff leaks: %q", s)
		}
	}
}

func TestSealDigestInputRedactsSecrets(t *testing.T) {
	in := sealDigestInput("rules", nil, []HistoryEntry{{Role: "user", Content: "use " + leakGHP, Timestamp: time.Now()}})
	if strings.Contains(in, "FAKEFAKE") || !strings.Contains(in, redactedMark) {
		t.Fatalf("model input leaks: %q", in)
	}
}
