package core

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// #2313 「用一句话调档」: 关 stops a frequent run, 少 lets only 要你定 / 出事 through, 多 ignores the
// min gap; daily reports are never touched; the level survives a restart.
func TestProactiveLevelsGateFrequentMessages(t *testing.T) {
	clk := &outboxClock{t: time.Date(2026, 12, 4, 9, 0, 0, 0, time.Local)}
	o := newTestOutbox(clk)
	o.levelsPath, o.levelsRead = filepath.Join(t.TempDir(), proactiveLevelsFile), false
	o.minGap = true
	chat := "discord:100"
	hourly := &CronJob{ID: "h", SessionKey: chat, CronExpr: "0 * * * *"}
	daily := &CronJob{ID: "d", SessionKey: chat, CronExpr: "0 10 * * 1-5"}

	if _, err := o.setLevel(chat, proactiveLevelOff); err != nil {
		t.Fatal(err)
	}
	if ok, why := o.admit(hourly, chat); ok || !strings.Contains(why, "关") {
		t.Fatalf("关: hourly run went ahead (why=%q)", why)
	}
	if ok, why := o.admit(daily, chat); !ok {
		t.Fatalf("关: daily report held: %s", why)
	}

	o.setLevel(chat, proactiveLevelLow)
	clk.add(time.Hour)
	if ok, _ := o.admit(hourly, chat); !ok {
		t.Fatal("少: the run itself goes ahead")
	}
	end := o.startRun([]string{"h"}, chat)
	for text, pass := range map[string]bool{
		"【盯 PR｜变了】CI 绿了":           false,
		"【盯 PR｜提议】要不要每天看":         false,
		"【盯 PR｜要你定】CI 没过，回「改」我就动手": true,
		"【渲染｜出事】机器挂了":             true,
		"没写抬头的一条":                  false,
	} {
		if why := o.checkSend(chat, chat, text); (why == "") != pass {
			t.Fatalf("少: %q pass=%v, refused with %q", text, pass, why)
		}
	}
	end()

	// 多: an unanswered message does not hold the next one for two hours
	o.setLevel(chat, proactiveLevelMore)
	o.caps[chat] = &tokenBucket{tokens: 1e9, maxTokens: 1e9, lastRefill: clk.t}
	o.delivered([]string{"h"}, chat)
	end = o.startRun([]string{"h"}, chat)
	if why := o.checkSend(chat, chat, "【盯 PR｜变了】又变了"); why != "" {
		t.Fatalf("多: held by the min gap: %s", why)
	}
	end()
	o.setLevel(chat, proactiveLevelNormal)
	end = o.startRun([]string{"h"}, chat)
	if why := o.checkSend(chat, chat, "【盯 PR｜变了】又变了"); why == "" {
		t.Fatal("正常: min gap no longer holds an unanswered chat")
	}
	end()

	// persists: a fresh outbox (a restarted bridge) reads it back
	o.setLevel(chat, proactiveLevelLow)
	o2 := newProactiveOutbox()
	o2.levelsPath = o.levelsPath
	o2.mu.Lock()
	got := o2.levelLocked(chat)
	o2.mu.Unlock()
	if got != proactiveLevelLow {
		t.Fatalf("level after restart = %q, want 少", got)
	}
}

func TestProactiveReasonReadsHeader(t *testing.T) {
	for in, want := range map[string]string{
		"【盯 PR #2565｜要你定】\nCI 没过": "要你定",
		"  【SOXL|出事】跌穿":           "出事",
		"【只有事名】":                   "",
		"正文没有抬头":                   "",
	} {
		if got := proactiveReason(in); got != want {
			t.Fatalf("proactiveReason(%q) = %q, want %q", in, got, want)
		}
	}
}

// The rule rides on frequent jobs only; a daily report runs with its own prompt.
func TestProactiveJudgePromptOnlyForFrequentJobs(t *testing.T) {
	clk := &outboxClock{t: time.Date(2026, 12, 4, 9, 0, 0, 0, time.Local)}
	o := newTestOutbox(clk)
	hourly := &CronJob{ID: "h", SessionKey: "discord:1", CronExpr: "0 * * * *", Prompt: "看 PR", Description: "盯 PR"}
	daily := &CronJob{ID: "d", SessionKey: "discord:1", CronExpr: "0 10 * * *", Prompt: "写日报", Description: "日报"}
	o.admit(hourly, "discord:1")
	o.admit(daily, "discord:1")
	j := o.judgePrompt(hourly, "discord:1")
	for _, want := range []string{"看 PR", "跑完再判", "NO_REPLY", "【盯 PR｜理由】", "当前档位：正常"} {
		if !strings.Contains(j.Prompt, want) {
			t.Fatalf("frequent prompt lacks %q: %q", want, j.Prompt)
		}
	}
	if hourly.Prompt != "看 PR" {
		t.Fatal("judgePrompt changed the stored job")
	}
	if d := o.judgePrompt(daily, "discord:1"); d.Prompt != "写日报" {
		t.Fatalf("daily prompt changed: %q", d.Prompt)
	}
}

// End to end in the engine: with the door on, an hourly job runs (its prompt carries the rule)
// even while the chat waits for an answer; its reply is held after the run and not counted as
// delivered. Two jobs due at once each run their own turn (一条一件事).
func TestProactiveCronRunsThenReplyIsJudged(t *testing.T) {
	p := &cronHistoryPlatform{historyPlatform{stubPlatformEngine: stubPlatformEngine{n: "discord"}}}
	e, as, _ := newImgEngine(t, p)
	clk := &outboxClock{t: time.Now()}
	o := newTestOutbox(clk)
	e.proactive = o
	e.SetProactiveOutbox(true, true)
	chat := proactiveChat("discord:c1")
	o.waiting[chat] = clk.t // an earlier proactive message is still unanswered

	for _, id := range []string{"a", "b"} {
		as.sendOnce = sync.Once{}
		if err := e.ExecuteCronJob(&CronJob{ID: id, SessionKey: "discord:c1", CronExpr: "0 * * * *", Prompt: "盯 " + id, Description: "盯 " + id}); err != nil {
			t.Fatalf("ExecuteCronJob(%s): %v", id, err)
		}
	}
	_, prompts := as.sent()
	if len(prompts) != 2 {
		t.Fatalf("want each job to run its own turn, got %d", len(prompts))
	}
	for _, pr := range prompts {
		if !strings.Contains(pr, "跑完再判") {
			t.Fatalf("run prompt lacks the rule: %q", pr)
		}
	}
	for _, m := range p.getSent() {
		if strings.Contains(m, "ok") {
			t.Fatalf("reply went out inside the min gap: %q", p.getSent())
		}
	}
	if o.jobs["a"].sentAt != (time.Time{}) || len(o.held) != 0 {
		t.Fatalf("a held reply counted as delivered: sentAt=%v held=%v", o.jobs["a"].sentAt, o.held)
	}

	// after an answer the next run's reply goes out
	o.answered(chat)
	clk.add(time.Hour)
	as.sendOnce = sync.Once{}
	before := len(p.getSent())
	if err := e.ExecuteCronJob(&CronJob{ID: "a", SessionKey: "discord:c1", CronExpr: "0 * * * *", Prompt: "盯 a", Description: "盯 a"}); err != nil {
		t.Fatal(err)
	}
	if len(p.getSent()) == before {
		t.Fatal("after an answer the reply was still held")
	}
	if o.jobs["a"].sentAt.IsZero() {
		t.Fatal("a delivered reply was not counted")
	}
}

// `bothouse proactive level 少` through the API: saved and explained; a bad level is refused.
func TestHandleProactiveLevel(t *testing.T) {
	o := newTestOutbox(&outboxClock{t: time.Now()})
	o.levelsPath, o.levelsRead = filepath.Join(t.TempDir(), proactiveLevelsFile), false
	api, _ := newSendGateServer(t, o, true, true)
	post := func(level string) *httptest.ResponseRecorder {
		body, _ := json.Marshal(map[string]string{"project": "test", "session_key": "discord:c1:u9", "level": level})
		rec := httptest.NewRecorder()
		api.handleProactiveLevel(rec, httptest.NewRequest(http.MethodPost, "/proactive/level", bytes.NewReader(body)))
		return rec
	}
	rec := post("low")
	var res ProactiveLevelResult
	_ = json.Unmarshal(rec.Body.Bytes(), &res)
	if rec.Code != http.StatusOK || res.Level != "少" || res.Before != "正常" || res.Chat != "discord:c1" || res.Means == "" {
		t.Fatalf("set 少: %d %s", rec.Code, rec.Body.String())
	}
	if rec := post("大概少一点"); rec.Code != http.StatusBadRequest {
		t.Fatalf("unknown level accepted: %d", rec.Code)
	}
	get := httptest.NewRecorder()
	api.handleProactiveLevel(get, httptest.NewRequest(http.MethodGet, "/proactive/level?project=test&session_key=discord:c1", nil))
	if !strings.Contains(get.Body.String(), `"level":"少"`) {
		t.Fatalf("get: %s", get.Body.String())
	}
}
