package core

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// #2330: a model the table has no row for yet is charged at the newest earlier version of its
// family, not at the table's highest rate. The record is the 12-04 timer turn on
// claude-mythos-5-2 that the highest rate put at 6.46 USD, over the 5 USD timer cap.
func TestTurnSpendMeterChargesNewVersionAtPreviousVersion(t *testing.T) {
	prices := UsagePricesWithDefaults(nil)
	if _, ok := prices["claude-mythos-5-2"]; ok {
		t.Skip("claude-mythos-5-2 has a row now; the family rule is covered by the cases below")
	}
	m := newTurnSpendMeter(&turnSpendSetup{prices: prices}, time.Now().Add(-time.Minute))
	m.add(UsageRecord{Time: time.Now(), Model: "claude-mythos-5-2", Input: 14, Output: 6239, CacheRead: 450038, CacheWrite: 104809})
	if math.Abs(m.total-1.734712) > 1e-6 { // mythos-5-1: 10 / 50 / 0.25 / 12.5 per million
		t.Fatalf("12-04 mythos-5-2 turn charged %v, want 1.734712 (mythos-5-1's rate)", m.total)
	}
}

func TestFamilyPrice(t *testing.T) {
	prices := map[string]TokenPrice{
		"claude-mythos-5":          {Output: 1},
		"claude-mythos-5-1":        {Output: 2},
		"claude-opus-4-5-20251101": {Output: 3},
		"claude-opus-5-5":          {Output: 4},
		"qwen27b":                  {},
		"gemini-4-argon":           {Output: 9},
	}
	for _, c := range []struct {
		model, from string
	}{
		{"claude-mythos-5-2", "claude-mythos-5-1"},
		{"claude-mythos-6", "claude-mythos-5-1"},
		{"claude-opus-6", "claude-opus-5-5"},
		{"claude-opus-5", "claude-opus-4-5-20251101"},
		{"claude-mythos-4", ""}, // nothing earlier: stays unpriced
		{"gemini-4-xenon", ""},  // not <name>-<n>: stays unpriced
		{"brand-new-model", ""},
	} {
		_, from, ok := familyPrice(prices, c.model)
		if from != c.from || ok != (c.from != "") {
			t.Errorf("familyPrice(%q) = %q, %v; want %q", c.model, from, ok, c.from)
		}
	}
}

// #2330: every concrete model id the Claude backend offered on 12-04 (bothouse model list) is
// priced, by its own row or its family's previous version. A new id the backend starts to
// offer goes here; the test fails until the table or the family rule covers it.
func TestSelectableClaudeModelsArePriced(t *testing.T) {
	prices := UsagePricesWithDefaults(nil)
	for _, id := range []string{"claude-mythos-5-2", "claude-fable-5-2", "claude-haiku-5-5", "claude-sonnet-5-5",
		"claude-opus-5-5", "claude-mythos-5-1", "claude-fable-5-1", "claude-opus-5", "claude-sonnet-5", "claude-fable-5",
		"claude-opus-4-8", "claude-opus-4-7", "claude-sonnet-4-6", "claude-opus-4-6", "claude-opus-4-5-20251101",
		"claude-haiku-4-5-20251001"} {
		if _, ok := lookupPrice(prices, id); ok {
			continue
		}
		if _, _, ok := familyPrice(prices, id); !ok {
			t.Errorf("%s has no price: the spend cap would charge it at the table's highest rate", id)
		}
	}
}

// spendStopFixture is one scheduled turn of kind trigger on job "job-9", run directly (its
// scheduler waits on it), its chat behind a mutePlatform as a muted job's is.
func spendStopFixture(t *testing.T, trigger string) (*Engine, *stubPlatformEngine, *stopAllFixture, *turnSpendWatch, func(int)) {
	t.Helper()
	logs := t.TempDir()
	log := filepath.Join(logs, "proj", "abort-1.jsonl")
	line := func(id string, out int) string {
		return fmt.Sprintf(`{"type":"assistant","timestamp":%q,"message":{"id":%q,"model":"claude-fable-5","usage":{"output_tokens":%d}}}`,
			time.Now().Add(time.Second).UTC().Format(time.RFC3339Nano), id, out)
	}
	writeLines(t, log, line("old", 1))
	SetTurnSpendCap([]UsageLogSource{ClaudeCodeUsageSource{Dir: logs}}, UsagePricesWithDefaults(nil), TurnSpendCaps{Cron: 1, Timer: 5, Workspace: 20})
	t.Cleanup(func() { turnSpendCfg.Store(nil) })

	p := &stubPlatformEngine{n: "discord"}
	e := NewEngine("p", &stubAgent{}, []Platform{p}, "", LangEnglish)
	f := &stopAllFixture{sess: map[string]*abortTurnSession{}, pending: map[string]*pendingPermission{}}
	const key = "discord:c1"
	addBusyState(e, f, key)
	state := e.interactiveStates[key]
	state.platform, state.replyCtx = &mutePlatform{p}, "ctx"
	state.turnDesc = "⏰ E 盯盘触发"
	timerID, cronID := "", ""
	if trigger == TurnTriggerTimer {
		timerID = "job-9"
	} else {
		cronID = "job-9"
	}
	e.noteScheduledTurn("job-9", key)
	w := e.newTurnSpendWatch(state, nil, key, trigger, timerID, cronID, key)
	if w == nil {
		t.Fatal("scheduled turn got no spend cap")
	}
	w.meter.read(w.sessionIDs(), true)
	n := 0
	return e, p, f, w, func(out int) { n++; writeLines(t, log, line(fmt.Sprintf("m%d", n), out)) }
}

// #2330: a muted timer stopped by its spend cap still tells its chat, and its run ends as a
// failure (12-04: the notice went into the mutePlatform and the job was logged "completed").
func TestTurnSpendCapMutedTimerNotifiesAndFails(t *testing.T) {
	e, p, f, w, spend := spendStopFixture(t, TurnTriggerTimer)
	spend(200_000) // claude-fable-5 output 50 USD per million: 10 USD, over the 5 USD timer cap
	if e.checkTurnSpend(w) {
		t.Fatal("watch still running after the turn went over its cap")
	}
	if !f.stopped(t, "p|discord:c1") {
		t.Fatal("turn over its cap kept running")
	}
	sent := p.getSent()
	if len(sent) != 1 || !strings.Contains(sent[0], "job-9") || !strings.Contains(sent[0], "$5.00") {
		t.Fatalf("muted timer's chat got %v, want one spend-cap notice", sent)
	}
	err := takeTurnSpendStop(e, "discord:c1")
	if err == nil || !strings.Contains(err.Error(), "$5.00") {
		t.Fatalf("stopped timer run left error %v, want the spend-cap failure", err)
	}
	if takeTurnSpendStop(e, "discord:c1") != nil {
		t.Fatal("the failure is taken twice")
	}
}

// A cron run stopped by its cap fails too; its chat hears it once, from the scheduler's
// failure notice (notifyFailure), not twice.
func TestTurnSpendCapCronStopFailsWithoutSecondNotice(t *testing.T) {
	e, p, _, w, spend := spendStopFixture(t, TurnTriggerCron)
	spend(40_000) // 2 USD, over the 1 USD cron cap
	if e.checkTurnSpend(w) {
		t.Fatal("watch still running after the turn went over its cap")
	}
	if sent := p.getSent(); len(sent) != 0 {
		t.Fatalf("cron cap stop posted %v itself; the scheduler's failure notice says it", sent)
	}
	if err := takeTurnSpendStop(e, "discord:c1"); err == nil {
		t.Fatal("stopped cron run left no error")
	}
}

// #2330: timer add takes the job's own model for a new-per-run job and refuses it for a job
// that shares the chat's session (that one stays on the chat's model).
func TestHandleTimerAddModel(t *testing.T) {
	store, err := NewTimerStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	api := &APIServer{timer: NewTimerScheduler(store)}
	post := func(mode string) *httptest.ResponseRecorder {
		body, _ := json.Marshal(TimerAddRequest{Project: "p", SessionKey: "discord:c1", Delay: "1m",
			Prompt: "【E 判断·事件】盯盘触发", SessionMode: mode, Model: "claude-opus-5-5"})
		rec := httptest.NewRecorder()
		api.handleTimerAdd(rec, httptest.NewRequest(http.MethodPost, "/timer/add", bytes.NewReader(body)))
		return rec
	}
	if rec := post(""); rec.Code != http.StatusBadRequest {
		t.Fatalf("model on a shared-session timer: got %d, want 400", rec.Code)
	}
	rec := post("new-per-run")
	if rec.Code != http.StatusOK {
		t.Fatalf("model on a new-per-run timer: got %d: %s", rec.Code, rec.Body.String())
	}
	var got struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(rec.Body.Bytes(), &got)
	if j := store.Get(got.ID); j == nil || j.Model != "claude-opus-5-5" {
		t.Fatalf("stored job %+v lacks the model", j)
	}
}

// #2786: without [turn_spend_cap] no turn has a spend cap.
func TestTurnSpendCapOffByDefault(t *testing.T) {
	SetTurnSpendCap(nil, UsagePricesWithDefaults(nil), TurnSpendCaps{})
	t.Cleanup(func() { turnSpendCfg.Store(nil) })
	e := NewEngine("p", &stubAgent{}, []Platform{&stubPlatformEngine{n: "discord"}}, "", LangEnglish)
	for _, trigger := range []string{TurnTriggerCron, TurnTriggerTimer, TurnTriggerWorkspace} {
		if w := e.newTurnSpendWatch(&interactiveState{}, nil, "discord:c1", trigger, "", "", "discord:c1"); w != nil {
			t.Errorf("%s turn got a spend cap with none configured", trigger)
		}
	}
}
