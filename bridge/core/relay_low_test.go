package core

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// relayRefusalText is a synthetic proxy 403 pre-deduction balance refusal.
const relayRefusalText = "unexpected status 403 Forbidden: local proxy failed while handling endpoint /responses. Provider: fallback-relay; model: example-model; upstream_status: HTTP 403; cause: 预扣费额度失败, 用户剩余额度: ＄0.143804, 需要预扣费额度: ＄0.354048, url: http://127.0.0.1:15721/v1/responses"

// fakeRelay answers /v1/responses with the relay's 403 for the first refusals requests, then 200.
type fakeRelay struct {
	refusals int32
	hits     atomic.Int32
	maxOut   atomic.Int32
}

func (f *fakeRelay) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	if strings.Contains(string(body), `"max_output_tokens":32000`) {
		f.maxOut.Store(32000)
	}
	if f.hits.Add(1) <= f.refusals {
		w.WriteHeader(http.StatusForbidden)
		_, _ = io.WriteString(w, `{"error":{"message":"预扣费额度失败, 用户剩余额度: ＄0.003334, 需要预扣费额度: ＄0.421772","type":"new_api_error","code":"insufficient_user_quota"}}`)
		return
	}
	_, _ = io.WriteString(w, `{"id":"resp_1","status":"completed"}`)
}

type relayPingAgent struct {
	resultAgent
	url string
}

func (a *relayPingAgent) PingUpstream(ctx context.Context, _ string, maxOutput int) (int, string, error) {
	req, _ := http.NewRequestWithContext(ctx, http.MethodPost, a.url+"/v1/responses", strings.NewReader(`{"input":"hi","max_output_tokens":`+strconv.Itoa(maxOutput)+`}`))
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return 0, "", err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	return resp.StatusCode, string(raw), nil
}

func shortRelayTiming(t *testing.T) {
	t.Helper()
	oldProbe, oldReport, oldBackoff := relayProbeInterval, relayReportAfter, rateLimitBackoffBase
	relayProbeInterval, relayReportAfter, rateLimitBackoffBase = 40*time.Millisecond, time.Hour, time.Millisecond
	t.Cleanup(func() { relayProbeInterval, relayReportAfter, rateLimitBackoffBase = oldProbe, oldReport, oldBackoff })
}

// A proxy balance refusal is a transient wait, never a spent quota.
func TestRelayBalance_RefusalIsNotQuota(t *testing.T) {
	if !isRelayBalanceError(relayRefusalText) {
		t.Fatal("relay refusal not recognised")
	}
	if quotaErrorText(relayRefusalText) {
		t.Fatal("relay refusal read as a spent quota")
	}
	if got := classifyError("", 403, relayRefusalText); got != errClassTransient {
		t.Fatalf("classifyError(403 relay refusal) = %v, want transient", got)
	}
	// A provider's own account still counts as quota.
	if !quotaErrorText("402 Insufficient Balance") {
		t.Fatal("provider insufficient balance no longer read as quota")
	}
	for _, c := range []struct {
		status int
		body   string
		err    error
		want   bool
	}{
		{200, "{}", nil, true},
		{403, "预扣费额度失败, 用户剩余额度: ＄0.003", nil, false},
		{503, "所有供应商已熔断，无可用渠道", nil, false},
		{429, "Too Many Requests", nil, false},
		{0, "", io.ErrUnexpectedEOF, false},
		{400, "max_output_tokens too large", nil, true},
	} {
		if got := relayProbeAnswered(c.status, c.body, c.err); got != c.want {
			t.Errorf("relayProbeAnswered(%d, %q, %v) = %v, want %v", c.status, c.body, c.err, got, c.want)
		}
	}
}

// Fake upstream: three turns refused (403 预扣费), the probe refused twice, then 200. Without anyone
// stepping in, the held message is re-sent once the probe gets its 200 and answered; the channel
// hears 「上游渠道余额不足，正在自动重试」, never a quota or a cooldown time.
func TestRelayBalance_ProbeReleasesHeldMessage(t *testing.T) {
	shortRelayTiming(t)
	relay := &fakeRelay{refusals: 2}
	srv := httptest.NewServer(relay)
	t.Cleanup(srv.Close)
	sess := &capacityScriptSession{events: make(chan Event, 8), script: []string{"relay", "relay", "relay", "back"}}
	p := &stubPlatformEngine{n: "test"}
	e := NewEngine("role", &relayPingAgent{resultAgent: resultAgent{session: sess}, url: srv.URL}, []Platform{p}, "", LangEnglish)
	t.Cleanup(func() { e.cancel(); stopRelayProbe(e) })

	sendRetryTestMessage(e, p, "m1", "original")
	waitFor(t, "relay notice", func() bool { return strings.Contains(joined(p), "上游渠道余额不足，正在自动重试") })
	if !relayLowActive(e) {
		t.Fatal("refusal streak not recorded")
	}
	waitFor(t, "re-sent answer", func() bool { return strings.Contains(joined(p), "reply:back") })
	if relay.hits.Load() < 3 {
		t.Fatalf("probe requests = %d, want the two refusals and the answer", relay.hits.Load())
	}
	if relay.maxOut.Load() != 32000 {
		t.Fatal("probe did not ask for a real turn's pre-deduction")
	}
	if relayLowActive(e) || e.capacityWait() != 0 {
		t.Fatalf("still holding after the probe answered: low=%v wait=%s", relayLowActive(e), e.capacityWait())
	}
	out := joined(p)
	for _, bad := range []string{"额度用完", "冷却", "模型满载"} {
		if strings.Contains(out, bad) {
			t.Fatalf("channel told %q:\n%s", bad, out)
		}
	}
	e.quotaMu.Lock()
	status := e.quotaState.ProbeStatus
	e.quotaMu.Unlock()
	if status == "exhausted" {
		t.Fatal("relay refusal recorded as an exhausted quota")
	}
	if got := sess.sentPrompts(); len(got) != 4 || !strings.Contains(got[3], "original") {
		t.Fatalf("sends = %q, want three refused and one re-sent original", got)
	}
}

// Probes failing past relayReportAfter are told to the chat once, not every probe.
func TestRelayBalance_ReportsOnceAfterLongRefusal(t *testing.T) {
	shortRelayTiming(t)
	relayReportAfter = 100 * time.Millisecond
	srv := httptest.NewServer(&fakeRelay{refusals: 1 << 30})
	t.Cleanup(srv.Close)
	ip := &inputTestPlatform{stubPlatformEngine: stubPlatformEngine{n: "test"}}
	p := &ip.stubPlatformEngine
	e := NewEngine("role", &relayPingAgent{url: srv.URL}, []Platform{ip}, "", LangEnglish)
	t.Cleanup(func() { e.cancel(); stopRelayProbe(e) })
	noteRelayLow(e, "test:c1", relayRefusalText)
	waitFor(t, "report", func() bool { return strings.Contains(joined(p), "自动重试了") })
	time.Sleep(300 * time.Millisecond)
	if n := strings.Count(joined(p), "自动重试了"); n != 1 {
		t.Fatalf("reports = %d, want 1:\n%s", n, joined(p))
	}
	if !strings.Contains(joined(p), "用户剩余额度: ＄0.003334") {
		t.Fatalf("report lacks the balance the relay gave:\n%s", joined(p))
	}
	if !relayLowActive(e) || e.capacityWait() == 0 {
		t.Fatal("still refused but no longer holding")
	}
}

// The team block names the refusal, not a quota and a cooldown end, and drops it once back.
func TestRelayBalance_TeamNote(t *testing.T) {
	now := time.Now()
	f := teamFile{CoolingUntil: now.Add(time.Minute), QuotaStatus: "exhausted", CoolingWhy: teamCoolingRelayBalance}
	if got := f.quotaDispatchNote(now); got != "上游渠道余额不足，正在自动重试" {
		t.Fatalf("note = %q", got)
	}
	f = teamFile{CoolingUntil: now.Add(time.Minute), QuotaStatus: "exhausted"}
	if got := f.quotaDispatchNote(now); !strings.Contains(got, "额度冷却到") {
		t.Fatalf("a real quota cooldown lost its wording: %q", got)
	}
	if got := relayStandInText(false, "workerA", "workerB", "停摆唤醒 #101"); strings.Contains(got, "额度") || strings.Contains(got, "冷却到") {
		t.Fatalf("stand-in notice = %q", got)
	}
}

type relayMentionPlatform struct{ *exitTestPlatform }

func (relayMentionPlatform) SelfMention() string { return "<@1000000000000000101>" }

// The handoff's owner can be the role's platform id; a held wake of a task still in work
// must not be dropped when comparing owner identity.
func TestRelayBalance_HeldWakeOfIDOwnedTaskIsRedelivered(t *testing.T) {
	resetTeamTurns(t)
	as := &inputTestSession{events: make(chan Event, 32), prompts: make(chan string, 32), id: "t1"}
	ag := &inputTestAgent{session: as, requested: make(chan string, 32)}
	p := relayMentionPlatform{&exitTestPlatform{inputTestPlatform: inputTestPlatform{stubPlatformEngine: stubPlatformEngine{n: "discord"}}}}
	e := NewEngine("worker-a", ag, []Platform{p}, "", LangEnglish)
	e.dataDir = t.TempDir()
	t.Cleanup(func() { e.cancel(); _ = e.Stop() })
	e.SetTeam(t.TempDir(), "workerA", true)
	if err := e.ClaimTeamWorkspaceTask("discord:chatA", "ws1", "工作区1", "<@1000000000000000101>", "#102", 102); err != nil {
		t.Fatal(err)
	}
	if h := handoffsOf(e, "discord:ws1"); len(h) != 1 || watchOwnerID(h[0].Owner) != "1000000000000000101" {
		t.Fatalf("handoff owner = %+v, want the platform id as live", h)
	}
	ref := e.capHandoffAt("discord:ws1")
	if !e.stillOwnsHandoff(ref) {
		t.Fatal("held wake of the role's own task in work is dropped")
	}
}
