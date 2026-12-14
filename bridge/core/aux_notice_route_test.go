package core

import (
	"strings"
	"testing"
	"time"
)

// 12-08 quant channel: the 📬 report card, the ⏳ #N progress line and the 🔁 restart lines go out
// as bridge notices (markSystemNotice), so Discord aux_channels moves them to the log channel;
// the 「需要人看」 stop lines stay unmarked in the chat.

// noticeReportPlatform is reportTestPlatform marking notices as "notice|<ctx>".
type noticeReportPlatform struct{ *reportTestPlatform }

func (p noticeReportPlatform) MarkSystemNotice(rc any) any {
	if s, ok := rc.(string); ok && !strings.HasPrefix(s, "notice|") {
		return "notice|" + s
	}
	return rc
}

func TestHeldReportCardIsMarkedAsSystemNotice(t *testing.T) {
	e, rp, _, item := heldFixture(t)
	p := noticeReportPlatform{rp}
	e.platforms = []Platform{p}
	e.platformReady = map[Platform]bool{p: true}
	holdForTest(t, e, p, item, "")
	if rec := e.heldReportFor(46); rec == nil || !rec.ShownAt.IsZero() || len(rp.sentTo("notice|discord:chat1")) != 0 || len(rp.sentTo("discord:chat1")) != 0 {
		t.Fatalf("report was not held unseen: %+v", rec)
	}
	if w := verdictCall(t, e, 46, "pass", "逐条：修汇报做到了"); w.Code != 200 {
		t.Fatalf("pass = %d %s", w.Code, w.Body)
	}
	if got := rp.sentTo("discord:chat1"); len(got) != 0 {
		t.Fatalf("📬 card went out unmarked: %q", got)
	}
	got := rp.sentTo("notice|discord:chat1")
	if len(got) != 1 || !strings.Contains(got[0], "改好了，已上线") {
		t.Fatalf("marked card = %q", got)
	}
}

func TestWatchProgressLineIsMarkedAsSystemNotice(t *testing.T) {
	e, rp, _, _ := heldFixture(t)
	p := noticeReportPlatform{rp}
	e.SetProactiveProgress(true)
	w := newHandoffWatch(e)
	h := TeamHandoff{Board: 46, Name: "工作区1", At: time.Now().Add(-time.Hour)}
	if err := w.sendProgress(p, h, "⏳ #46 进度（工作区1）"); err != nil {
		t.Fatal(err)
	}
	if err := w.sendProgress(p, h, "🔁 #46 被桥重启打断了一轮（工作区1），已自动接着做"); err != nil {
		t.Fatal(err)
	}
	if got := rp.sentTo("notice|discord:chat1"); len(got) != 0 || len(rp.sentTo("discord:chat1")) != 0 {
		t.Fatalf("routine progress or recovery reached chat: marked = %q; unmarked = %q", got, rp.sentTo("discord:chat1"))
	}
}

func TestTurnResumeNoticeMarked_StopLineStays(t *testing.T) {
	p := &noticeRecordingPlatform{stubPlatformEngine: stubPlatformEngine{n: "discord"}}
	e := NewEngine("test", &stubAgent{}, []Platform{p}, "", LangChinese)
	defer e.cancel()
	en := TurnJournalEntry{SessionKey: "discord:c1", Platform: "discord"}
	if err := e.turnResumeNotify(en, turnResumeNotice); err != nil {
		t.Fatal(err)
	}
	if err := e.turnResumeNotify(en, turnResumeStopNoProgress); err != nil {
		t.Fatal(err)
	}
	if _, ok := p.ctxOf(t, "接着做").(noticeMarked); !ok {
		t.Fatalf("🔁 resume line sent with %#v, want a marked notice", p.ctxOf(t, "接着做"))
	}
	if _, ok := p.ctxOf(t, "需要人看").(noticeMarked); ok {
		t.Fatal("the 「需要人看」 stop line must stay in the chat (unmarked)")
	}
}

// noticeShowPlatform is showTestPlatform marking notices as "notice|<ctx>".
type noticeShowPlatform struct{ *showTestPlatform }

func (p noticeShowPlatform) MarkSystemNotice(rc any) any {
	if s, ok := rc.(string); ok && !strings.HasPrefix(s, "notice|") {
		return "notice|" + s
	}
	return rc
}

// A held report rejected before acceptance has no public post to correct.
func TestUnseenRejectedReportIsNotPosted(t *testing.T) {
	e, rp, _, item := heldFixture(t)
	p := noticeShowPlatform{&showTestPlatform{reportTestPlatform: rp}}
	e.platforms = []Platform{p}
	e.platformReady = map[Platform]bool{p: true}
	e.workspaceChatForTest = func(string) bool { return true }
	e.noteWorkspaceImages(exitWSKey, []ImageAttachment{{FileName: "cover.jpg", MimeType: "image/jpeg", Data: []byte("jpg")}})
	holdForTest(t, e, p, item, "")
	if rec := e.heldReportFor(46); rec == nil || !rec.ShownAt.IsZero() {
		t.Fatalf("report was not held unseen: %+v", rec)
	}
	if got := rp.sentTo("notice|discord:chat1"); len(got) != 0 {
		t.Fatalf("unaccepted report reached notice channel: %q", got)
	}
	if w := verdictCall(t, e, 46, "reject", "打回：用户原话要线上验。补线上截图"); w.Code != 200 {
		t.Fatalf("reject = %d %s", w.Code, w.Body)
	}
	if rec := e.heldReportFor(46); rec != nil {
		t.Fatalf("rejected report remains held: %+v", rec)
	}
	if got := rp.sentTo("notice|discord:chat1"); len(got) != 0 {
		t.Fatalf("unseen rejection reached notice channel: %q", got)
	}
	if got := rp.sentTo("discord:chat1"); len(got) != 0 {
		t.Fatalf("unmarked chat posts = %q", got)
	}
}
