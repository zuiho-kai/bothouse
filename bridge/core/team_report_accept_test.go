package core

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/core/team"
)

// heldFixture: a lead engine with a timer scheduler, board item 46 handed to ws1.
func heldFixture(t *testing.T) (*Engine, *reportTestPlatform, *TimerStore, *teamTaskBoardItem) {
	t.Helper()
	e, p := reportFixture(t)
	store, item := initHeldFixture(t, e, p)
	return e, p, store, item
}

func initHeldFixture(t *testing.T, e *Engine, p Platform) (*TimerStore, *teamTaskBoardItem) {
	t.Helper()
	// SetTeam starts the writer, which reads the platform list immediately.
	e.platforms = []Platform{p}
	e.platformReady = map[Platform]bool{p: true}
	e.SetTeam(t.TempDir(), "橘", true)
	store, err := NewTimerStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	e.timerScheduler = NewTimerScheduler(store)
	// AddJob schedules due wakes immediately, even without Start. Join the
	// fixture's callbacks before TempDir cleanup releases their timer store.
	t.Cleanup(e.timerScheduler.Stop)
	item := teamTaskBoardItem{ID: 46, What: "验证报告", Chat: "discord:chat1", WS: exitWSKey, Where: "/tmp/notes-46.md"}
	writeReviewBoard(t, e, item)
	return store, &item
}

const acceptBody = "[report] #46 背景：你让我修汇报。\n改好了，已上线\n要你做的：没有。\n给你的：无\n我加的：无\n细节：日志在工作区"

func TestReleaseText3106(t *testing.T) {
	for _, test := range []struct {
		report         pendingReport
		verdict, label string
	}{
		{pendingReport{}, "ok", "验收通过"},
		{pendingReport{Waiting: true}, "ok", "等待外部条件"},
		{pendingReport{Batch: true}, "ok", "分批进展"},
		{pendingReport{Failed: true}, "ok", "任务未完成"},
		{pendingReport{}, "", leadUncheckedMark},
	} {
		for _, text := range []string{"📬「任务」\n\n成果\n\n📌 [任务](https://example.org)", "③做了一半【任务】成果"} {
			got := test.report.releaseText(text, test.verdict)
			if !strings.Contains(got, test.label) || strings.Contains(got, "验收通过") != (test.label == "验收通过") || !strings.Contains(got, "成果") || strings.Contains(text, "📌") && !strings.HasSuffix(got, "📌 [任务](https://example.org)") {
				t.Errorf("release %q = %q", test.label, got)
			}
		}
	}
}

func holdForTest(t *testing.T, e *Engine, p Platform, item *teamTaskBoardItem, doubt string) {
	t.Helper()
	e.holdReportForLead(e.ctx, p, "chat1", "ws1", "橘", acceptBody, exitWSKey, 46, "背景：你让我修汇报。\n改好了，已上线\n要你做的：没有。\n我加的：无", doubt, "", item)
}

func verdictCall(t *testing.T, e *Engine, board int, action, verdict string) *httptest.ResponseRecorder {
	t.Helper()
	s := &APIServer{engines: map[string]*Engine{e.name: e}}
	b, _ := json.Marshal(map[string]any{"board": board, "action": action, "verdict": verdict})
	w := httptest.NewRecorder()
	s.handleTeamReportVerdict(w, httptest.NewRequest(http.MethodPost, "/team/report/verdict", bytes.NewReader(b)))
	return w
}

// The report goes to the lead first: nothing in the chat, one lead wake carrying the mark, the
// four parts, the handoff and the intent check.
func TestHeldReportGoesToLeadFirst(t *testing.T) {
	e, p, store, item := heldFixture(t)
	holdForTest(t, e, p, item, "测的是另一个入口")
	if got := p.sentTo("discord:chat1"); len(got) != 0 {
		t.Fatalf("held report posted before acceptance: %q", got)
	}
	rec := e.heldReportFor(46)
	if rec == nil || !rec.Held || rec.JobID == "" {
		t.Fatalf("no held record with a wake: %+v", rec)
	}
	jobs := store.List()
	if len(jobs) != 1 {
		t.Fatalf("lead wakes = %d", len(jobs))
	}
	for _, want := range []string{leadAcceptMark, "改好了，已上线", "/tmp/notes-46.md", "th ok 46", "th no 46", "保留交回", "验收异常"} {
		if !strings.Contains(jobs[0].Prompt, want) {
			t.Fatalf("lead prompt misses %q:\n%s", want, jobs[0].Prompt)
		}
	}
	for _, forbidden := range []string{leadUncheckedMark, "按原文发给用户", "原样发给用户"} {
		if strings.Contains(jobs[0].Prompt, forbidden) {
			t.Fatalf("lead prompt promises unchecked delivery %q:\n%s", forbidden, jobs[0].Prompt)
		}
	}
	if jobs[0].SessionKey != "discord:chat1" || jobs[0].ReplyBoard != 46 {
		t.Fatalf("wake target = %s board %d", jobs[0].SessionKey, jobs[0].ReplyBoard)
	}
	// the lead's turn ending without a verdict does not post it
	e.settleReportRecord(rec.Key, "", nil)
	if got := p.sentTo("discord:chat1"); len(got) != 0 {
		t.Fatalf("lead turn end posted the held report: %q", got)
	}
	// a second copy of the same handback is not held again
	holdForTest(t, e, p, item, "")
	if n := len(store.List()); n != 1 {
		t.Fatalf("second copy woke the lead again: %d jobs", n)
	}
}

// th ok (report pass) posts it as the usual 📬 headline, without the unchecked mark, once.
func TestHeldReportPassPosts(t *testing.T) {
	e, p, _, item := heldFixture(t)
	holdForTest(t, e, p, item, "")
	if w := verdictCall(t, e, 46, "pass", "  "); w.Code != http.StatusBadRequest {
		t.Fatalf("empty verdict accepted: %d %s", w.Code, w.Body)
	}
	if got := p.sentTo("discord:chat1"); len(got) != 0 {
		t.Fatalf("posted on a refused pass: %q", got)
	}
	if w := verdictCall(t, e, 46, "pass", "逐条：修汇报做到了，线上日志有 report posted"); w.Code != http.StatusOK {
		t.Fatalf("pass = %d %s", w.Code, w.Body)
	}
	got := p.sentTo("discord:chat1")
	if len(got) != 1 || !strings.HasPrefix(got[0], "③做完【验证报告】改好了") || strings.Contains(got[0], leadUncheckedMark) || !strings.Contains(got[0], "改好了，已上线") {
		t.Fatalf("passed post = %q", got)
	}
	if w := verdictCall(t, e, 46, "pass", "逐条：修汇报做到了，线上日志有 report posted"); w.Code != http.StatusNotFound {
		t.Fatalf("second pass = %d", w.Code)
	}
	if n := len(p.sentTo("discord:chat1")); n != 1 {
		t.Fatalf("posted %d times", n)
	}
}

// th no (report reject) drops it: nothing posted, not even after the timeout.
func TestHeldReportRejectNotPosted(t *testing.T) {
	e, p, _, item := heldFixture(t)
	holdForTest(t, e, p, item, "")
	key := e.heldReportFor(46).Key
	if w := verdictCall(t, e, 46, "reject", "打回：没在线上验"); w.Code != http.StatusOK {
		t.Fatalf("reject = %d %s", w.Code, w.Body)
	}
	e.teamExit.mu.Lock()
	e.teamExit.reports[key].CreatedAt = time.Now().Add(-2 * leadAcceptTimeout)
	e.teamExit.mu.Unlock()
	e.recoverPendingReports(true)
	if got := p.sentTo("discord:chat1"); len(got) != 0 {
		t.Fatalf("rejected report posted: %q", got)
	}
	if w := verdictCall(t, e, 46, "pass", "逐条：修汇报做到了，线上日志有 report posted"); w.Code != http.StatusNotFound {
		t.Fatalf("pass after reject = %d", w.Code)
	}
}

func TestHeldReportTimeoutKeepsAcceptanceException(t *testing.T) {
	e, p, _, item := heldFixture(t)
	holdForTest(t, e, p, item, "")
	key := e.heldReportFor(46).Key
	e.recoverPendingReports(true)
	if got := p.sentTo("discord:chat1"); len(got) != 0 {
		t.Fatalf("posted before the timeout: %q", got)
	}
	expireHeld(t, e, key)
	for attempt := 0; attempt < 2; attempt++ {
		e.recoverPendingReports(true)
		assertHeldReportException(t, e, 46, "acceptance_timeout")
		if got := p.sentTo("discord:chat1"); len(got) != 0 {
			t.Fatalf("timeout released unaccepted report: %q", got)
		}
	}
}

func TestHeldReportWithoutLeadKeepsAcceptanceException(t *testing.T) {
	e, p := reportFixture(t)
	e.SetTeam(t.TempDir(), "橘", true)
	item := teamTaskBoardItem{ID: 46, What: "验证报告", Chat: "discord:chat1", WS: exitWSKey}
	writeReviewBoard(t, e, item)
	if !e.holdReportForLead(e.ctx, p, "chat1", "ws1", "橘", acceptBody, exitWSKey, 46, "改好了，已上线", "", "", &item) {
		t.Fatal("unavailable acceptance did not retain the report")
	}
	assertHeldReportException(t, e, 46, "acceptance_unavailable")
	if got := p.sentTo("discord:chat1"); len(got) != 0 {
		t.Fatalf("no-lead report released: %q", got)
	}
}

func TestWorkspaceLegacyReportRequiresAcceptance(t *testing.T) {
	for _, available := range []bool{true, false} {
		name := "acceptance-unavailable"
		if available {
			name = "acceptance-queued"
		}
		t.Run(name, func(t *testing.T) {
			e, p, store, _ := heldFixture(t)
			if !available {
				e.timerScheduler = nil
			}
			e.teamExit.bounces = map[string]int{exitWSKey: team.ExitRules.Bounce.WakeLimit}
			body := "#46 背景：旧预算核验。\n做了什么：用量复算完成。"
			judged := team.JudgeExit(team.ExitKindReport, body, false, func(id int) bool { return id == 46 }, team.ExitRules.Bounce.WakeLimit)
			if !judged.Legacy {
				t.Fatalf("fixture did not exercise a legacy report: %+v", judged)
			}
			e.forwardWorkspaceExitKind(e.ctx, p, exitWSKey, team.ExitKindReport, body)
			rec := e.heldReportFor(46)
			if rec == nil || rec.Body != body || rec.delivered() || !rec.ShownAt.IsZero() {
				t.Fatalf("legacy report escaped acceptance: %+v", rec)
			}
			if posts := p.sentTo("discord:chat1"); len(posts) != 0 {
				t.Fatalf("legacy report published before acceptance: %q", posts)
			}
			if available {
				jobs := store.List()
				if len(jobs) != 1 || jobs[0].ReportID != rec.Key || !strings.Contains(jobs[0].Prompt, leadAcceptMark) || !strings.Contains(jobs[0].Prompt, "用户还没看到") {
					t.Fatalf("legacy report did not queue acceptance: %+v", jobs)
				}
			} else {
				assertHeldReportException(t, e, 46, "acceptance_unavailable")
				if jobs := store.List(); len(jobs) != 0 {
					t.Fatalf("unavailable acceptance queued a rewrite: %+v", jobs)
				}
			}
		})
	}
}

func assertHeldReportException(t *testing.T, e *Engine, board int, reason string) *pendingReport {
	t.Helper()
	rec := e.heldReportFor(board)
	if rec == nil || !rec.Held || rec.delivered() || rec.Exception != reason || rec.Verdict != "" || !rec.ShownAt.IsZero() {
		t.Fatalf("held exception = %+v, want undelivered %s", rec, reason)
	}
	return rec
}

// The lead's pass is the acceptance: the board item closes with it (agentm #35 11-10: left
// 「已交回待验收」, the review nudge four hours later had the lead reopen work the user already had).
func TestHeldReportPassClosesBoardItem(t *testing.T) {
	e, p, _, item := heldFixture(t)
	if e.dataDir == "" {
		e.dataDir = t.TempDir()
	}
	log := filepath.Join(t.TempDir(), "board-args")
	bin := filepath.Join(e.dataDir, "collaboration", "runtime", "lead", "board")
	if err := os.MkdirAll(filepath.Dir(bin), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(bin, []byte("#!/bin/sh\necho \"$@\" >> "+log+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	holdForTest(t, e, p, item, "")
	if w := verdictCall(t, e, 46, "pass", "逐条：修汇报做到了，线上日志有 report posted"); w.Code != http.StatusOK {
		t.Fatalf("pass = %d %s", w.Code, w.Body)
	}
	got, _ := os.ReadFile(log)
	if !strings.Contains(string(got), "accepted 46") {
		t.Fatalf("pass did not close the board item; board calls:\n%s", got)
	}
}

// #1402: th ok with attachments passes the held text with the same verdict; the timeout after it
// posts nothing more (11-10 #1395/#1398 went out 「主角色未验收」 after the attachments were passed).
// Passing the text first and the attachments after: the second pass finds nothing, no repeat post.
func TestHeldReportPassedNotPostedAgainAtTimeout(t *testing.T) {
	e, p, _, item := heldFixture(t)
	holdForTest(t, e, p, item, "")
	key := e.heldReportFor(46).Key
	if w := verdictCall(t, e, 46, "pass", "逐条：样片做到了，附件已看过并放行"); w.Code != http.StatusOK {
		t.Fatalf("pass = %d %s", w.Code, w.Body)
	}
	e.teamExit.mu.Lock()
	e.teamExit.reports[key].CreatedAt = time.Now().Add(-2 * leadAcceptTimeout)
	e.teamExit.mu.Unlock()
	e.recoverPendingReports(true)
	if w := verdictCall(t, e, 46, "pass", "逐条：样片做到了，附件已看过并放行"); w.Code != http.StatusNotFound {
		t.Fatalf("pass after pass = %d", w.Code)
	}
	got := p.sentTo("discord:chat1")
	if len(got) != 1 || strings.Contains(got[0], leadUncheckedMark) {
		t.Fatalf("posts after pass and timeout = %q", got)
	}
}

// #1491: a held report the lead sent back (th no) was counted as posted, so the reworked
// report of the same handoff was dropped as 「already posted」 and never reached the lead. Only a
// post counts: the rework is held again, and once it is passed a further copy is not.
func TestHeldReportRejectedThenReworkIsHeldAgain(t *testing.T) {
	e, p, store, item := heldFixture(t)
	item.Bound = time.Now().Add(-time.Hour).UTC().Format(time.RFC3339Nano)
	writeReviewBoard(t, e, *item)
	holdForTest(t, e, p, item, "")
	if w := verdictCall(t, e, 46, "reject", "打回：没在线上验"); w.Code != http.StatusOK {
		t.Fatalf("reject = %d %s", w.Code, w.Body)
	}
	if e.exitReportedSinceBound(46, item.Bound) {
		t.Fatal("a rejected report counts as posted for this handoff")
	}
	rework := "[report] #46 背景：你让我修汇报。\n补了线上验证\n要你做的：没有。\n给你的：无\n我加的：无\n细节：入口自验见工作区"
	e.holdReportForLead(e.ctx, p, "chat1", "ws1", "橘", rework, exitWSKey, 46, "背景：你让我修汇报。\n补了线上验证\n要你做的：没有。\n我加的：无", "", "", item)
	rec := e.heldReportFor(46)
	if rec == nil || !strings.Contains(rec.Body, "补了线上验证") {
		t.Fatalf("reworked report not held for the lead: %+v", rec)
	}
	if n := len(store.List()); n != 2 {
		t.Fatalf("lead wakes = %d, want 2 (first report and rework)", n)
	}
	if w := verdictCall(t, e, 46, "pass", "逐条：补了线上验证，日志有 report posted"); w.Code != http.StatusOK {
		t.Fatalf("pass = %d %s", w.Code, w.Body)
	}
	if got := p.sentTo("discord:chat1"); len(got) != 1 || !strings.Contains(got[0], "补了线上验证") {
		t.Fatalf("passed rework post = %q", got)
	}
	if !e.exitReportedSinceBound(46, item.Bound) {
		t.Fatal("a posted report is not recorded as reported")
	}
	holdForTest(t, e, p, item, "")
	if n := len(store.List()); n != 2 {
		t.Fatalf("copy after the post woke the lead again: %d jobs", n)
	}
}

// #1097: 「要你做的」 asks the user to review something the report neither carries nor links. The
// lead's text-only pass is refused (409) and nothing is posted; a pass that carries files itself
// (th ok <files> sends "carried") goes through.
func TestVerdictPassRefusesReviewWithoutDeliverable(t *testing.T) {
	e, p, _, item := heldFixture(t)
	body := "[report] #46 背景：你让我改两份英文稿。\n两份都改完了\n要你做的：审两份定稿。\n给你的：无\n我加的：无\n细节：在工作区"
	e.holdReportForLead(e.ctx, p, "chat1", "ws1", "橘", body, exitWSKey, 46, "背景：你让我改两份英文稿。", "", "", item)
	if e.heldReportFor(46) == nil {
		t.Fatal("report not held")
	}
	w := verdictCall(t, e, 46, "pass", "逐条：已核")
	if w.Code != http.StatusConflict || !strings.Contains(w.Body.String(), "要你做的") {
		t.Fatalf("text-only pass = %d %q, want 409 naming 要你做的", w.Code, w.Body.String())
	}
	if got := p.sentTo("discord:chat1"); len(got) != 0 || e.heldReportFor(46) == nil {
		t.Fatalf("refused pass posted %q or dropped the held report", got)
	}
	s := &APIServer{engines: map[string]*Engine{e.name: e}}
	b, _ := json.Marshal(map[string]any{"board": 46, "action": "pass", "verdict": "逐条：已核", "carried": true})
	w = httptest.NewRecorder()
	s.handleTeamReportVerdict(w, httptest.NewRequest(http.MethodPost, "/team/report/verdict", bytes.NewReader(b)))
	if w.Code != http.StatusOK {
		t.Fatalf("carried pass = %d %q", w.Code, w.Body.String())
	}
}

// #2455: while the pass call's own post is still running, the recovery sweep must not treat the
// report as settled (it logged 「settled」 every minute and closed the item before the post).
func TestSettleFromVerdictWhilePostInFlight(t *testing.T) {
	e, p, _, item := heldFixture(t)
	holdForTest(t, e, p, item, "")
	key := e.heldReportFor(46).Key
	recordTaskVerdict(e.dataDir, 46, "pass", "逐条：已核", time.Now())
	e.teamExit.mu.Lock()
	e.teamExit.reports[key].sending = true
	e.teamExit.mu.Unlock()
	if err := e.deliverHeldReport(key, "逐条：已核", false); !errors.Is(err, errHeldReportSending) {
		t.Fatalf("deliver while sending = %v, want errHeldReportSending", err)
	}
	if !e.settleFromTaskVerdict(key) {
		t.Fatal("sweep should leave an in-flight post to its owner and report true")
	}
	if got := p.sentTo("discord:chat1"); len(got) != 0 {
		t.Fatalf("sweep posted while another call was posting: %q", got)
	}
	if e.heldReportFor(46) == nil {
		t.Fatal("held record ended before its post finished")
	}
}
