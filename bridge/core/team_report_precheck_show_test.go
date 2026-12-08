package core

import (
	"context"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/core/team"
)

// stubPRChecks swaps the gh call for the test.
func stubPRChecks(t *testing.T, f func(ctx context.Context, url string) ([]prCheck, error)) {
	t.Helper()
	old := reportPRChecks
	reportPRChecks = f
	t.Cleanup(func() { reportPRChecks = old })
}

// 12-01 「交回那一刻程序先检查…产物在不在。不过的当场退回给干活的人，不叫醒验收的人」: a report naming
// a product that is not on disk is refused by WorkspaceExit, the task stays in work, nothing is held.
func TestReportPrecheckRefusesMissingProduct(t *testing.T) {
	stubPRChecks(t, func(context.Context, string) ([]prCheck, error) { return nil, errors.New("no gh in test") })
	e, _, p := exitFixture(t, mapParent{"ws1": "chat1"})
	e.SetTeam(t.TempDir(), "橘", true)
	e.platformReady = map[Platform]bool{p: true}
	exitBoardItem(t, e, 9, "出封面")
	if err := e.ClaimTeamWorkspaceTask("discord:chat1", "ws1", "工作区1", "", "#9 出封面", 9); err != nil {
		t.Fatal(err)
	}
	missing := filepath.Join(t.TempDir(), "cover-v2.png")
	body := "[report] #9 背景：你让我出封面。\n做了什么：封面出好了\n要你做的：没有。\n给你的：" + missing + "\n我加的：无"
	_, err := e.WorkspaceExit(e.ctx, exitWSKey, team.ExitKindReport, body)
	if !errors.Is(err, ErrWorkspaceExitPrecheck) || !strings.Contains(err.Error(), missing) {
		t.Fatalf("exit err = %v, want the precheck refusal naming %s", err, missing)
	}
	if task, _, _ := e.TeamTask(9); !teamTaskInWork(task.State) {
		t.Fatalf("#9 after a refused handback = %+v, want still in work", task)
	}
	if rec := e.heldReportFor(9); rec != nil {
		t.Fatalf("a refused handback was held for the lead: %+v", rec)
	}
	if got := p.sentTo("discord:chat1"); len(got) != 0 {
		t.Fatalf("a refused handback reached the chat: %q", got)
	}
	t.Logf("refused: %v", err)
}

func TestMissingReportProductsSkipsQuotedAndDeleted(t *testing.T) {
	dir := t.TempDir()
	have := filepath.Join(dir, "have.mp4")
	if err := os.WriteFile(have, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	gone := filepath.Join(dir, "gone.png")
	body := "给你的：" + have + " " + gone + "\n旧的 " + filepath.Join(dir, "old.png") + " 已删除\n```\n" + filepath.Join(dir, "log.txt") + "\n```\n服务器上 /opt/site/index.html\nhttps://x.com/a/b.png"
	got := missingReportProducts(body, team.LocalFileExists)
	if len(got) != 1 || got[0] != gone {
		t.Fatalf("missing = %q, want only %s", got, gone)
	}
}

func TestReportPullRequestsReadsBareNumber(t *testing.T) {
	got := reportPullRequests("分支推到 https://github.com/o/r/tree/feat，开了 PR #12")
	if len(got) != 1 || got[0] != "https://github.com/o/r/pull/12" {
		t.Fatalf("PRs = %q", got)
	}
	if got := reportPullRequests("PR #12，没有仓库链接"); len(got) != 0 {
		t.Fatalf("PR without a repository = %q, want none", got)
	}
}

// CI: a failing check refuses with its name, a running one tells the bgrun watch, gh unreadable
// lets it through, a failing check the report names (and explains) lets it through.
func TestReportPrecheckPRChecks(t *testing.T) {
	const pr = "https://github.com/o/r/pull/7"
	cases := []struct {
		name   string
		checks []prCheck
		err    error
		body   string
		want   []string // substrings of the one problem; nil: no problem
	}{
		{"fail", []prCheck{{"test", "fail"}, {"lint", "pass"}}, nil, "PR：" + pr, []string{"有检查失败：test"}},
		{"pending", []prCheck{{"test", "pending"}}, nil, "PR：" + pr, []string{"还在跑（test）", "用 bgrun 挂 gh pr checks " + pr + " --watch，绿了再交"}},
		{"gh error", nil, errors.New("gh: not found"), "PR：" + pr, nil},
		{"named fail", []prCheck{{"dsh-web", "fail"}}, nil, "PR：" + pr + "\ndsh-web 在 develop 上一样红，和这次无关", nil},
		{"green", []prCheck{{"test", "pass"}}, nil, "PR：" + pr, nil},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			stubPRChecks(t, func(_ context.Context, url string) ([]prCheck, error) {
				if url != pr {
					t.Errorf("checked %s", url)
				}
				return c.checks, c.err
			})
			got := reportPrecheckProblems(context.Background(), c.body)
			if c.want == nil {
				if len(got) != 0 {
					t.Fatalf("problems = %q, want none", got)
				}
				return
			}
			if len(got) != 1 {
				t.Fatalf("problems = %q, want one", got)
			}
			for _, w := range c.want {
				if !strings.Contains(got[0], w) {
					t.Fatalf("problem %q lacks %q", got[0], w)
				}
			}
			t.Logf("%s: %s", c.name, got[0])
		})
	}
	// a report waiting outside is progress: its PR is watched by ws-up, not refused here
	stubPRChecks(t, func(context.Context, string) ([]prCheck, error) { return []prCheck{{"test", "pending"}}, nil })
	if got := reportPrecheckProblems(context.Background(), "等外部：CI 跑完\nPR："+pr); len(got) != 0 {
		t.Fatalf("waiting report refused: %q", got)
	}
}

// showTestPlatform records the images it is sent.
type showTestPlatform struct {
	*reportTestPlatform
	imgMu sync.Mutex
	imgs  []string
}

func (p *showTestPlatform) SendImage(_ context.Context, rc any, img ImageAttachment) error {
	p.imgMu.Lock()
	defer p.imgMu.Unlock()
	p.imgs = append(p.imgs, img.FileName)
	return nil
}

func (p *showTestPlatform) images() []string {
	p.imgMu.Lock()
	defer p.imgMu.Unlock()
	return append([]string(nil), p.imgs...)
}

func showFixture(t *testing.T, what string) (*Engine, *showTestPlatform, *TimerStore) {
	t.Helper()
	e, rp, store, item := heldFixture(t)
	p := &showTestPlatform{reportTestPlatform: rp}
	e.platforms = []Platform{p}
	e.platformReady = map[Platform]bool{p: true}
	if what != "" {
		item.What = what
		writeReviewBoard(t, e, *item)
	}
	e.workspaceChatForTest = func(string) bool { return true }
	e.noteWorkspaceImages(exitWSKey, []ImageAttachment{{FileName: "cover.jpg", MimeType: "image/jpeg", Data: []byte("jpg")}})
	holdForTest(t, e, p, item, "")
	return e, p, store
}

func showPosts(p *showTestPlatform) []string {
	var out []string
	for _, s := range p.sentTo("discord:chat1") {
		if strings.Contains(s, "验收中") {
			out = append(out, s)
		}
	}
	return out
}

// 12-01 「所有成品一出来就先贴给你，标『验收中』」: the product goes to the chat channel at hold, once;
// the lead's pass then opens with 「#46 验收通过」 and does not post the picture again.
func TestHeldReportShownWhileJudgedThenPassed(t *testing.T) {
	e, p, store := showFixture(t, "")
	waitFor(t, "the 验收中 post", func() bool { return len(showPosts(p)) == 1 && len(p.images()) == 1 })
	got := showPosts(p)[0]
	if !strings.HasPrefix(got, "🔍 验收中 #46「验证报告」") || !strings.Contains(got, "做了什么：改好了，已上线") {
		t.Fatalf("验收中 post = %q", got)
	}
	t.Logf("shown: %s", strings.SplitN(got, "\n", 2)[0])
	rec := e.heldReportFor(46)
	if rec == nil || rec.ShownAt.IsZero() {
		t.Fatalf("held record not marked shown: %+v", rec)
	}
	if _, err := os.Stat(filepath.Join(e.dataDir, "team", "held-media", "46", shownMark)); err != nil {
		t.Fatalf("no %s mark for _show.py: %v", shownMark, err)
	}
	if jobs := store.List(); len(jobs) != 1 || !strings.Contains(jobs[0].Prompt, "成品已标「验收中」贴给用户看了") {
		t.Fatalf("lead prompt does not say the product was shown")
	}
	// a restart's recovery or a duplicate call does not post it again
	showHeldReport(e, e.ctx, p, rec.Key, "", nil, nil)
	if n := len(showPosts(p)); n != 1 {
		t.Fatalf("验收中 posted %d times", n)
	}
	if w := verdictCall(t, e, 46, "pass", "逐条：修汇报做到了，线上日志有 report posted"); w.Code != http.StatusOK {
		t.Fatalf("pass = %d %s", w.Code, w.Body)
	}
	all := p.sentTo("discord:chat1")
	last := all[len(all)-1]
	if !strings.HasPrefix(last, "#46 验收通过「验证报告」") {
		t.Fatalf("pass post = %q, want it to open with the verdict on #46", last)
	}
	for _, dup := range []string{"做了什么", "改好了，已上线", "③做完"} {
		if strings.Contains(last, dup) {
			t.Fatalf("pass post repeated %q already shown in 验收中: %q", dup, last)
		}
	}
	t.Logf("passed: %s", strings.SplitN(last, "\n", 2)[0])
	if imgs := p.images(); len(imgs) != 1 {
		t.Fatalf("images = %q, want the picture once", imgs)
	}
}

func holdLinkReport(t *testing.T, body, hline string) (*Engine, *reportTestPlatform, string) {
	t.Helper()
	e, p, _, item := heldFixture(t)
	e.workspaceChatForTest = func(string) bool { return true }
	e.holdReportForLead(e.ctx, p, "chat1", "ws1", "橘", body, exitWSKey, 46, hline, "", "", item)
	rec := e.heldReportFor(46)
	if rec == nil {
		t.Fatal("expected held report")
	}
	return e, p, rec.Key
}

func TestHeldReportShownWithLinksDoesNotRepeatLinksOnPass(t *testing.T) {
	const pr = "https://github.com/example/repo/pull/1"
	const issue = "https://github.com/example/repo/issues/2"
	body := "[report] #46 背景：优化检索链路。\n已完成异步刷新与按需改写。\n要你做的：请转给审阅者看一眼。\n给你的：" + pr + "\n" + issue + "\n我加的：补充了阶段耗时记录\n细节：无"
	hline := "背景：优化检索链路。\n已完成异步刷新与按需改写。\n要你做的：请转给审阅者看一眼。\n给你的：" + pr + "\n" + issue + "\n我加的：补充了阶段耗时记录"
	e, p, _ := holdLinkReport(t, body, hline)
	waitFor(t, "the 验收中 post", func() bool { return len(p.sentTo("discord:chat1")) == 1 })
	shown := p.sentTo("discord:chat1")[0]
	for _, want := range []string{"🔍 验收中 #46「验证报告」", "做了什么：已完成异步刷新与按需改写。", "要你做的：请转给审阅者看一眼。", pr, issue, "我加的：补充了阶段耗时记录"} {
		if !strings.Contains(shown, want) {
			t.Fatalf("验收中 post lacks %q:\n%s", want, shown)
		}
	}
	if w := verdictCall(t, e, 46, "pass", "逐条：已提交 PR 与 Issue 并完成验证"); w.Code != http.StatusOK {
		t.Fatalf("pass = %d %s", w.Code, w.Body)
	}
	posts := p.sentTo("discord:chat1")
	if len(posts) != 2 {
		t.Fatalf("chat posts = %d, want 2: %q", len(posts), posts)
	}
	passed := posts[1]
	if passed != "#46 验收通过「验证报告」" {
		t.Fatalf("pass post = %q, want %q", passed, "#46 验收通过「验证报告」")
	}
	joined := strings.Join(posts, "\n")
	for _, link := range []string{pr, issue} {
		if n := strings.Count(joined, link); n != 1 {
			t.Fatalf("link %s appeared %d times, want 1; posts=%q", link, n, posts)
		}
	}
}

func TestHeldReportShownThenUncheckedTimeoutDoesNotRepeatLinks(t *testing.T) {
	const pr = "https://github.com/example/repo/pull/3"
	body := "[report] #46 背景：修发布脚本。\n脚本已提交。\n要你做的：请确认合并。\n给你的：" + pr + "\n我加的：无\n细节：无"
	hline := "背景：修发布脚本。\n脚本已提交。\n要你做的：请确认合并。\n给你的：" + pr + "\n我加的：无"
	e, p, key := holdLinkReport(t, body, hline)
	waitFor(t, "the 验收中 post", func() bool { return len(p.sentTo("discord:chat1")) == 1 })
	if err := e.deliverHeldReport(key, "", true); err != nil {
		t.Fatalf("unchecked deliverHeldReport: %v", err)
	}
	posts := p.sentTo("discord:chat1")
	if len(posts) != 2 {
		t.Fatalf("chat posts = %d, want 2: %q", len(posts), posts)
	}
	if posts[1] != "#46 "+leadUncheckedMark+"「验证报告」" {
		t.Fatalf("unchecked release post = %q, want %q", posts[1], "#46 "+leadUncheckedMark+"「验证报告」")
	}
	if n := strings.Count(strings.Join(posts, "\n"), pr); n != 1 {
		t.Fatalf("link %s appeared %d times, want 1; posts=%q", pr, n, posts)
	}
}

func TestHeldReportPreShowFailureFallsBackToFullPassPost(t *testing.T) {
	const pr = "https://github.com/example/repo/pull/4"
	e, p, _, item := heldFixture(t)
	p.failSends = 1
	e.workspaceChatForTest = func(string) bool { return true }
	body := "[report] #46 背景：修链路。\n已修好。\n要你做的：看链接。\n给你的：" + pr + "\n我加的：无\n细节：无"
	hline := "背景：修链路。\n已修好。\n要你做的：看链接。\n给你的：" + pr + "\n我加的：无"
	e.holdReportForLead(e.ctx, p, "chat1", "ws1", "橘", body, exitWSKey, 46, hline, "", "", item)
	rec := e.heldReportFor(46)
	if rec == nil || !rec.ShownAt.IsZero() {
		t.Fatalf("ShownAt should be cleared when pre-show fails, got %+v", rec)
	}
	if w := verdictCall(t, e, 46, "pass", "逐条：已修复并验证"); w.Code != http.StatusOK {
		t.Fatalf("pass = %d %s", w.Code, w.Body)
	}
	posts := p.sentTo("discord:chat1")
	if len(posts) != 1 || !strings.HasPrefix(posts[0], "③做完【验证报告】已修好。") || !strings.Contains(posts[0], pr) {
		t.Fatalf("fallback pass posts = %q, want single full summary with link", posts)
	}
}

func TestHeldReportUnshownWaitingStillPostsFullSummaryAndLink(t *testing.T) {
	const pr = "https://github.com/example/repo/pull/5"
	body := "[report] #46 背景：等待外部检查。\n初版已推。\n要你做的：先看链接。\n给你的：" + pr + "\n我加的：无\n细节：\n等外部：等待另一项完成"
	hline := "背景：等待外部检查。\n初版已推。\n要你做的：先看链接。\n给你的：" + pr + "\n我加的：无"
	e, p, key := holdLinkReport(t, body, hline)
	time.Sleep(50 * time.Millisecond)
	if got := p.sentTo("discord:chat1"); len(got) != 0 {
		t.Fatalf("waiting report should not be pre-shown, got %q", got)
	}
	if rec := e.heldReportFor(46); rec == nil || !rec.ShownAt.IsZero() {
		t.Fatalf("ShownAt = %v, want zero", rec)
	}
	if err := e.deliverHeldReport(key, "逐条：进展属实", false); err != nil {
		t.Fatalf("deliverHeldReport: %v", err)
	}
	posts := p.sentTo("discord:chat1")
	if len(posts) != 1 || !strings.HasPrefix(posts[0], "③做了一半【验证报告】初版已推。") || !strings.Contains(posts[0], pr) {
		t.Fatalf("unshown waiting pass posts = %q, want single full summary with link", posts)
	}
}

func TestHeldReportShownWithForumKeepsForumLinkWithoutRepeatingBody(t *testing.T) {
	const pr = "https://github.com/example/repo/pull/6"
	p := &heldMediaPlatform{forumRoutingPlatform: &forumRoutingPlatform{stubForumPlatform: newStubForumPlatform()}}
	e := NewEngine("lead", &stubAgent{}, []Platform{p}, "", LangChinese)
	t.Cleanup(e.cancel)
	e.dataDir = t.TempDir()
	e.platformReady = map[Platform]bool{p: true}
	dir := t.TempDir()
	e.SetTeam(dir, "lead", true)
	e.workspaceChatForTest = func(string) bool { return true }
	store, err := NewTimerStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	e.timerScheduler = NewTimerScheduler(store)
	t.Cleanup(e.timerScheduler.Stop)
	writeTaskBoard(t, dir, team.TaskBoardFile, `{"id":1149,"what":"修复汇报链路","status":"在做","chat":"discord:111","ws":"discord:222"}`+"\n")
	item := e.boardItemByID(1149)

	body := "[report] #1149 背景：修复汇报链路。\n已完成修复并推 PR。\n要你做的：请审阅 PR。\n给你的：" + pr + "\n我加的：无\n细节：补充回归验证。"
	hline := "背景：修复汇报链路。\n已完成修复并推 PR。\n要你做的：请审阅 PR。\n给你的：" + pr + "\n我加的：无"
	if !e.holdReportForLead(e.ctx, p, "111", "222", "橘", body, "discord:222", 1149, hline, "", "", item) {
		t.Fatal("report was not held")
	}
	rec := e.heldReportFor(1149)
	if rec == nil || rec.ShownAt.IsZero() {
		t.Fatalf("expected shown report, got %+v", rec)
	}
	if err := e.deliverHeldReport(rec.Key, "逐条：已核 PR 与测试", false); err != nil {
		t.Fatalf("deliverHeldReport: %v", err)
	}

	var chatPosts []string
	for _, ev := range p.sentEvents() {
		if strings.HasPrefix(ev, "text:discord:111 ") {
			chatPosts = append(chatPosts, strings.TrimPrefix(ev, "text:discord:111 "))
		}
	}
	if len(chatPosts) != 2 {
		t.Fatalf("chat posts = %d, want 2: %q", len(chatPosts), chatPosts)
	}
	if !strings.HasPrefix(chatPosts[0], "🔍 验收中 #1149「修复汇报链路」") || !strings.Contains(chatPosts[0], pr) {
		t.Fatalf("first chat post = %q, want 验收中 carrying link", chatPosts[0])
	}
	if !strings.HasPrefix(chatPosts[1], "#1149 验收通过「修复汇报链路」\n\n📌 [修复汇报链路](") {
		t.Fatalf("pass chat post = %q, want verdict line + forum link", chatPosts[1])
	}
	if strings.Contains(chatPosts[1], pr) || strings.Contains(chatPosts[1], "已完成修复并推 PR") {
		t.Fatalf("pass chat post repeated link or summary: %q", chatPosts[1])
	}
	p.stubForumPlatform.mu.Lock()
	var nodes []string
	if fp := p.posts["th1"]; fp != nil {
		nodes = append([]string(nil), fp.nodes...)
	}
	p.stubForumPlatform.mu.Unlock()
	forumJoined := strings.Join(nodes, "\n")
	if !strings.Contains(forumJoined, pr) || !strings.Contains(forumJoined, "补充回归验证") {
		t.Fatalf("forum thread missing full report/detail: %q", forumJoined)
	}
}

// ws-forward after the product was shown: one line 「#46 已打回：原因」 in the same channel.
func TestHeldReportShownThenRejectedSaysSo(t *testing.T) {
	e, p, _ := showFixture(t, "")
	waitFor(t, "the 验收中 post", func() bool { return len(showPosts(p)) == 1 })
	if w := verdictCall(t, e, 46, "reject", "打回：用户原话要线上验，汇报只在本机跑了。补线上截图"); w.Code != http.StatusOK {
		t.Fatalf("reject = %d %s", w.Code, w.Body)
	}
	want := "#46 已打回：用户原话要线上验，汇报只在本机跑了"
	waitFor(t, "the rejection line", func() bool {
		for _, s := range p.sentTo("discord:chat1") {
			if s == want {
				return true
			}
		}
		return false
	})
	t.Logf("rejected: %s", want)
}

// Test and probe tasks post nothing (_show.py's rule); the lead is told the user has not seen it.
func TestHeldReportTestTaskNotShown(t *testing.T) {
	e, p, store := showFixture(t, "测试：汇报贴图")
	time.Sleep(100 * time.Millisecond)
	if got := p.sentTo("discord:chat1"); len(got) != 0 {
		t.Fatalf("test task shown: %q", got)
	}
	if rec := e.heldReportFor(46); rec == nil || !rec.ShownAt.IsZero() {
		t.Fatalf("held record = %+v", rec)
	}
	if jobs := store.List(); len(jobs) != 1 || !strings.Contains(jobs[0].Prompt, "用户还没看到") {
		t.Fatal("lead prompt for an unshown report changed")
	}
}

// 12-01 「验收的人只看一件事：成品合不合你的原话」: the prompt says what the program checked, rejects
// must quote the user's words, and the images the report names are listed for the lead.
func TestLeadAcceptPromptJudgesOnlyAgainstTheWords(t *testing.T) {
	dir := t.TempDir()
	img := filepath.Join(dir, "shot.png")
	if err := os.WriteFile(img, []byte("\x89PNG\r\n\x1a\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	body := "[report] #5 背景：x\n做了什么：做了\n要你做的：没有\n给你的：" + img + "\n我加的：无"
	got := leadAcceptPrompt(dir, "<#1>", "橘", body, 5, "", "", "", "", 0, false, nil) + heldMediaPrompt(nil, body)
	for _, want := range []string{"格式、截图、CI、成品文件在不在，交回时程序已经查过", "你只判一件事：成品合不合用户原话", "交回是方案或改法清单", "③这些问题上面有没有同一个更上游的原因", "引不出原话或验收标准的，不能打回", "- " + img, "ws-pass --id 5", "ws-forward --id 5"} {
		if !strings.Contains(got, want) {
			t.Fatalf("prompt lacks %q:\n%s", want, got)
		}
	}
	for _, gone := range []string{"用户未见", "--scope-checked", "放行会报错"} {
		if strings.Contains(got, gone) {
			t.Fatalf("prompt still has %q", gone)
		}
	}
}
