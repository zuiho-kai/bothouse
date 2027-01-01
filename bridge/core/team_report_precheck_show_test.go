package core

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf16"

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
	// a report waiting outside is progress: its PR is watched while it waits, not refused here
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

func TestHeldReportWaitsForAcceptanceBeforeShowing(t *testing.T) {
	e, p, store := showFixture(t, "")
	rec := e.heldReportFor(46)
	if rec == nil || !rec.ShownAt.IsZero() {
		t.Fatalf("report shown before acceptance: %+v", rec)
	}
	markDir := filepath.Join(e.dataDir, "team", "held-media", "46")
	showHeldReport(e, e.ctx, p, rec.Key, markDir,
		[]ImageAttachment{{FileName: "cover.jpg", MimeType: "image/jpeg", Data: []byte("jpg")}},
		[]FileAttachment{{FileName: "demo.mp4", MimeType: "video/mp4", Data: []byte("mp4")}})
	if posts, images := p.sentTo("discord:chat1"), p.images(); len(posts) != 0 || len(images) != 0 {
		t.Fatalf("unaccepted product sent: posts=%q images=%q", posts, images)
	}
	if rec = e.heldReportFor(46); rec == nil || !rec.ShownAt.IsZero() {
		t.Fatal("compatibility show marked the unaccepted report shown")
	}
	if _, err := os.Stat(filepath.Join(markDir, shownMark)); !os.IsNotExist(err) {
		t.Fatalf("unexpected shown mark: %v", err)
	}
	if jobs := store.List(); len(jobs) != 1 || !strings.Contains(jobs[0].Prompt, "用户还没看到") {
		t.Fatal("lead prompt must describe an unshown report")
	}
	if response := verdictCall(t, e, 46, "pass", "逐条：修汇报做到了，线上日志有 report posted"); response.Code != http.StatusOK {
		t.Fatalf("pass = %d %s", response.Code, response.Body)
	}
	posts := p.sentTo("discord:chat1")
	if len(posts) != 1 || !strings.Contains(posts[0], "改好了，已上线") || len(showPosts(p)) != 0 {
		t.Fatalf("accepted report posts = %q", posts)
	}
	if images := p.images(); len(images) != 1 || images[0] != "cover.jpg" {
		t.Fatalf("accepted images = %q", images)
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

func TestHeldReportLinksOnlyAppearAfterPass(t *testing.T) {
	const pr = "https://github.com/example/repo/pull/1"
	const issue = "https://github.com/example/repo/issues/2"
	body := "[report] #46 背景：优化检索链路。\n已完成异步刷新与按需改写。\n要你做的：请转给审阅者看一眼。\n给你的：" + pr + "\n" + issue + "\n我加的：补充了阶段耗时记录\n细节：无"
	e, p, _ := holdLinkReport(t, body, strings.TrimPrefix(body, "[report] #46 "))
	if posts := p.sentTo("discord:chat1"); len(posts) != 0 {
		t.Fatalf("links shown before acceptance: %q", posts)
	}
	if response := verdictCall(t, e, 46, "pass", "逐条：已提交 PR 与 Issue 并完成验证"); response.Code != http.StatusOK {
		t.Fatalf("pass = %d %s", response.Code, response.Body)
	}
	posts := p.sentTo("discord:chat1")
	if len(posts) != 1 || !strings.Contains(posts[0], "已完成异步刷新与按需改写") {
		t.Fatalf("accepted report posts = %q", posts)
	}
	for _, link := range []string{pr, issue} {
		if count := strings.Count(posts[0], link); count != 1 {
			t.Fatalf("link %s appeared %d times in %q", link, count, posts)
		}
	}
}

func TestHeldReportTimeoutKeepsLinksPrivate(t *testing.T) {
	const pr = "https://github.com/example/repo/pull/3"
	body := "[report] #46 背景：修发布脚本。\n脚本已提交。\n要你做的：请确认合并。\n给你的：" + pr + "\n我加的：无\n细节：无"
	e, p, key := holdLinkReport(t, body, strings.TrimPrefix(body, "[report] #46 "))
	for attempt := 0; attempt < 2; attempt++ {
		if err := e.deliverHeldReport(key, "", true); err != nil {
			t.Fatalf("timeout deliverHeldReport: %v", err)
		}
		rec := assertHeldReportException(t, e, 46, "acceptance_timeout")
		if rec.Body != body {
			t.Fatalf("timeout changed held body: %q", rec.Body)
		}
		if posts := p.sentTo("discord:chat1"); len(posts) != 0 {
			t.Fatalf("timeout published links: %q", posts)
		}
	}
}

func TestHeldReportFirstPassPostsFullReport(t *testing.T) {
	const pr = "https://github.com/example/repo/pull/4"
	e, p, _, item := heldFixture(t)
	e.workspaceChatForTest = func(string) bool { return true }
	body := "[report] #46 背景：修链路。\n已修好。\n要你做的：看链接。\n给你的：" + pr + "\n我加的：无\n细节：无"
	hline := "背景：修链路。\n已修好。\n要你做的：看链接。\n给你的：" + pr + "\n我加的：无"
	e.holdReportForLead(e.ctx, p, "chat1", "ws1", "橘", body, exitWSKey, 46, hline, "", "", item)
	rec := e.heldReportFor(46)
	if rec == nil || !rec.ShownAt.IsZero() {
		t.Fatalf("report must stay unshown until acceptance, got %+v", rec)
	}
	if w := verdictCall(t, e, 46, "pass", "逐条：已修复并验证"); w.Code != http.StatusOK {
		t.Fatalf("pass = %d %s", w.Code, w.Body)
	}
	posts := p.sentTo("discord:chat1")
	if len(posts) != 1 || !strings.HasPrefix(posts[0], "③做完【验证报告】已修好。") || !strings.Contains(posts[0], pr) {
		t.Fatalf("first pass posts = %q, want single full summary with link", posts)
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

func TestHeldReportForumOnlyPublishesAfterPass(t *testing.T) {
	const pr = "https://github.com/example/repo/pull/6"
	p := &heldMediaPlatform{forumRoutingPlatform: &forumRoutingPlatform{stubForumPlatform: newStubForumPlatform()}}
	e := NewEngine("lead", &stubAgent{}, []Platform{p}, "", LangChinese)
	e.dataDir = t.TempDir()
	e.platformReady = map[Platform]bool{p: true}
	dir := t.TempDir()
	e.SetTeam(dir, "lead", true)
	t.Cleanup(func() {
		e.cancel()
		waitTeamBoard(e)
	})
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
	if rec == nil || !rec.ShownAt.IsZero() {
		t.Fatalf("expected unshown held report, got %+v", rec)
	}
	if events := p.sentEvents(); len(events) != 0 {
		t.Fatalf("forum report published before acceptance: %q", events)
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
	if len(chatPosts) != 1 || !strings.Contains(chatPosts[0], "已完成修复并推 PR") || !strings.Contains(chatPosts[0], "📌 [修复汇报链路](") || strings.Contains(chatPosts[0], "验收中") {
		t.Fatalf("accepted forum report = %q", chatPosts)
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

func TestHeldReportRejectedBeforeShowingStaysPrivate(t *testing.T) {
	e, p, _ := showFixture(t, "")
	if response := verdictCall(t, e, 46, "reject", "打回：补线上截图"); response.Code != http.StatusOK {
		t.Fatalf("reject = %d %s", response.Code, response.Body)
	}
	if posts, images := p.sentTo("discord:chat1"), p.images(); len(posts) != 0 || len(images) != 0 {
		t.Fatalf("rejected report published: posts=%q images=%q", posts, images)
	}
	if rec := e.heldReportFor(46); rec != nil {
		t.Fatalf("rejected report still held: %+v", rec)
	}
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

// The images the report names are listed for the lead.
func TestHeldMediaPromptListsReportImages(t *testing.T) {
	dir := t.TempDir()
	img := filepath.Join(dir, "shot.png")
	if err := os.WriteFile(img, []byte("\x89PNG\r\n\x1a\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	body := "[report] #5 背景：x\n做了什么：做了\n要你做的：没有\n给你的：" + img + "\n我加的：无"
	if got := heldMediaPrompt(nil, body); !strings.Contains(got, "- "+img) {
		t.Fatalf("prompt lacks the image:\n%s", got)
	}
}

func TestShowHeldWantedAlwaysFalse(t *testing.T) {
	for _, test := range []struct {
		name    string
		item    *teamTaskBoardItem
		waiting bool
		images  []ImageAttachment
		files   []FileAttachment
	}{
		{name: "text", item: &teamTaskBoardItem{ID: 46, What: "成品报告"}},
		{name: "image", images: []ImageAttachment{{FileName: "cover.jpg", Data: []byte("jpg")}}},
		{name: "video", files: []FileAttachment{{FileName: "demo.mp4", Data: []byte("mp4")}}},
		{name: "document", files: []FileAttachment{{FileName: "report.pdf", Data: []byte("pdf")}}},
		{name: "missing item"},
		{name: "waiting", waiting: true},
		{name: "test", item: &teamTaskBoardItem{ID: 46, What: "测试：报告"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			if showHeldWanted(exitWSKey, "报告 https://github.com/example/repo/pull/1", test.item, test.waiting, test.images, test.files) {
				t.Fatal("unaccepted report requested pre-show")
			}
		})
	}
}

func heldForumTestFixture(t *testing.T, id int, what string) (*Engine, *heldMediaPlatform, *teamTaskBoardItem) {
	t.Helper()
	p := &heldMediaPlatform{forumRoutingPlatform: &forumRoutingPlatform{stubForumPlatform: newStubForumPlatform()}}
	e := NewEngine("lead", &stubAgent{}, []Platform{p}, "", LangChinese)
	e.dataDir = t.TempDir()
	e.platformReady = map[Platform]bool{p: true}
	dir := t.TempDir()
	e.SetTeam(dir, "lead", true)
	t.Cleanup(func() {
		e.cancel()
		waitTeamBoard(e)
	})
	e.workspaceChatForTest = func(string) bool { return true }
	store, err := NewTimerStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	e.timerScheduler = NewTimerScheduler(store)
	t.Cleanup(e.timerScheduler.Stop)
	writeTaskBoard(t, dir, team.TaskBoardFile, fmt.Sprintf(`{"id":%d,"what":%q,"status":"在做","chat":"discord:111","ws":"discord:222"}`+"\n", id, what))
	return e, p, e.boardItemByID(id)
}

func deliveredChatTexts(p *heldMediaPlatform) []string {
	var out []string
	for _, ev := range p.sentEvents() {
		if strings.HasPrefix(ev, "text:discord:111 ") {
			out = append(out, strings.TrimPrefix(ev, "text:discord:111 "))
		}
	}
	return out
}

func TestHeldReportForumSummaryPreservesMultiSentenceConclusion(t *testing.T) {
	const pr = "https://github.com/example/bothouse-demo/pull/42"
	e, p, item := heldForumTestFixture(t, 1150, "cache-refresh-worker")

	conclusion := "已更新导出流水线并提交 PR " + pr + "：第一句说明了配置解析与缓存键生成的边界调整，第二句说明了并发请求合并与重试退避策略的修改细节，第三句说明了分页游标对齐与空结果集处理方式，并附带了完整的单元测试与本地回归记录。"
	body := "[report] #1150 " + conclusion + "\n细节：已通过定向单元测试。"
	if !e.holdReportForLead(e.ctx, p, "111", "222", "worker", body, "discord:222", 1150, conclusion, "", "", item) {
		t.Fatal("report was not held")
	}
	rec := e.heldReportFor(1150)
	if rec == nil {
		t.Fatal("expected held report")
	}
	if err := e.deliverHeldReport(rec.Key, "逐条：已核根因与单测", false); err != nil {
		t.Fatalf("deliverHeldReport: %v", err)
	}

	chatPosts := deliveredChatTexts(p)
	if len(chatPosts) != 1 {
		t.Fatalf("chatPosts count = %d (%q), want 1", len(chatPosts), chatPosts)
	}
	if !strings.Contains(chatPosts[0], conclusion) {
		t.Fatalf("linked chat summary was truncated prematurely:\ngot:  %q\nwant substring: %q", chatPosts[0], conclusion)
	}
	if !strings.Contains(chatPosts[0], "📌 [") || !strings.Contains(chatPosts[0], "](https://") {
		t.Fatalf("forum link missing from chat post: %q", chatPosts[0])
	}
}

func TestTruncateLinkedSummary(t *testing.T) {
	t.Run("under_limit_unchanged", func(t *testing.T) {
		in := "📬「task」\n\n第一句结论。第二句根因。"
		if got := truncateLinkedSummary(in, 100); got != in {
			t.Fatalf("got %q, want unchanged %q", got, in)
		}
	})

	t.Run("prefers_sentence_over_clause", func(t *testing.T) {
		in := "📬「task」\n\n第一句完整结论。第二句还在铺垫，然后后面还有很多未完的解释内容。"
		got := truncateLinkedSummary(in, 32)
		want := "📬「task」\n\n第一句完整结论。…"
		if got != want {
			t.Fatalf("got %q, want %q", got, want)
		}
	})

	t.Run("prefers_newline_break", func(t *testing.T) {
		in := "📬「task」\n\n第一行结论写得很清楚\n第二行很长很长需要被整行舍弃掉才不会截成半截"
		got := truncateLinkedSummary(in, 30)
		want := "📬「task」\n\n第一行结论写得很清楚…"
		if got != want {
			t.Fatalf("got %q, want %q", got, want)
		}
	})

	t.Run("never_breaks_markdown_link", func(t *testing.T) {
		in := "📬「task」\n\n根因已定位，详见 [修复提交说明与回归验证日志](https://github.com/example/repo/pull/123) 后续跟进。"
		got := truncateLinkedSummary(in, 45)
		if utf16Len(got) > 45 {
			t.Fatalf("utf16 len %d > 45: %q", utf16Len(got), got)
		}
		if strings.Contains(got, "[修复") || strings.Contains(got, "https://github.com/example/repo/pull/12") && !strings.Contains(got, "123)") {
			t.Fatalf("markdown link was broken: %q", got)
		}
		if !strings.HasSuffix(got, "…") {
			t.Fatalf("expected ellipsis suffix, got %q", got)
		}
	})

	t.Run("never_breaks_span_at_index_zero", func(t *testing.T) {
		for _, in := range []string{
			"[超长的链接说明文本内容](https://github.com/example/repo/pull/123) 后续内容",
			"https://github.com/example/very/long/repository/pull/123456789 后续内容",
			"`veryLongIdentifierNameForBoundaryTesting` 后续内容",
		} {
			got := truncateLinkedSummary(in, 24)
			if got != "…" {
				t.Fatalf("got %q for %q, want %q", got, in, "…")
			}
		}
	})

	t.Run("never_breaks_bare_url_or_inline_code", func(t *testing.T) {
		in := "📬「task」\n\n第一句完成。函数 `deliverHeldReportWithLongName` 和链接 https://github.com/example/repo/pull/999999 都不能断开。"
		got := truncateLinkedSummary(in, 42)
		if strings.Contains(got, "`deliverHeld") && strings.Count(got, "`")%2 != 0 {
			t.Fatalf("inline code span left unclosed: %q", got)
		}
		gotURL := truncateLinkedSummary("📬「task」\n\n第一句完成。参见 https://github.com/example/very/long/repository/pull/123456789 更多内容", 55)
		if strings.Contains(gotURL, "https://github.com/") && !strings.Contains(gotURL, "123456789") {
			t.Fatalf("bare URL was cut mid-link: %q", gotURL)
		}
	})

	t.Run("preserves_trailing_hyphen_in_bare_url", func(t *testing.T) {
		in := "📬「task」\n\n参考 https://example.com/item-，后面还有很长很长的说明文本超出上限。"
		got := truncateLinkedSummary(in, 40)
		want := "📬「task」\n\n参考 https://example.com/item-…"
		if got != want {
			t.Fatalf("got %q, want %q", got, want)
		}
	})

	t.Run("does_not_split_version_or_file_line", func(t *testing.T) {
		in := "📬「task」\n\n根因是 worker_pool.go:128 处阈值 v1.25 过低导致截断，继续补充详细说明超出长度上限。"
		got := truncateLinkedSummary(in, 46)
		if strings.HasSuffix(got, "worker_pool.go:…") || strings.HasSuffix(got, "v1.…") {
			t.Fatalf("split inside file:line or version number: %q", got)
		}
		// Hard-fallback without spaces or punctuation must not split "1.25" into "1.…"
		noSpace := "📬「task」\n\n当前阈值调整为1.25并继续"
		for limit := 18; limit <= 22; limit++ {
			out := truncateLinkedSummary(noSpace, limit)
			if strings.Contains(out, "1.…") || strings.Contains(out, "1.2…") {
				t.Fatalf("limit=%d split decimal into %q", limit, out)
			}
		}
	})

	t.Run("caps_by_utf16_for_surrogate_pairs", func(t *testing.T) {
		in := "📬「task」\n\n" + strings.Repeat("😀", 100)
		got := truncateLinkedSummary(in, 40)
		if n := len(utf16.Encode([]rune(got))); n > 40 {
			t.Fatalf("utf16 len %d > 40: %q", n, got)
		}
		if !strings.HasSuffix(got, "…") {
			t.Fatalf("expected ellipsis suffix, got %q", got)
		}
	})

	t.Run("giant_url_after_header_keeps_header", func(t *testing.T) {
		in := "📬「task」\n\nhttps://example.com/" + strings.Repeat("a", 80)
		got := truncateLinkedSummary(in, 30)
		if got != "📬「task」…" {
			t.Fatalf("got %q, want header preserved without partial URL", got)
		}
	})
}

func TestHeldReportForumSummaryTruncatesOverLimitGracefully(t *testing.T) {
	e, p, item := heldForumTestFixture(t, 1151, "长总结优雅截断验证")

	sentence := "已完成该模块逻辑更新并补充完整回归测试，修改位置在 `deliverHeldReport`（[查看 PR](https://github.com/example/repo/pull/888)）。"
	conclusion := strings.Repeat(sentence, 22) // >1850 UTF-16 code units
	body := "[report] #1151 " + conclusion + "\n细节：完整内容保留在帖子。"
	if !e.holdReportForLead(e.ctx, p, "111", "222", "worker", body, "discord:222", 1151, conclusion, "", "", item) {
		t.Fatal("report was not held")
	}
	rec := e.heldReportFor(1151)
	if rec == nil {
		t.Fatal("expected held report")
	}
	if err := e.deliverHeldReport(rec.Key, "逐条：已核超长截断边界", false); err != nil {
		t.Fatalf("deliverHeldReport: %v", err)
	}

	chatPosts := deliveredChatTexts(p)
	if len(chatPosts) != 1 {
		t.Fatalf("chatPosts count = %d (%q), want 1", len(chatPosts), chatPosts)
	}
	post := chatPosts[0]
	if !strings.Contains(post, "（验收通过）") || !strings.Contains(post, "📌 [") || !strings.Contains(post, "](https://") {
		t.Fatalf("missing acceptance badge or forum link: %q", post)
	}
	if !strings.Contains(post, "…。\n") && !strings.Contains(post, "。…\n") && !strings.Contains(post, "…\n\n📌") {
		t.Fatalf("expected graceful ellipsis before forum link: %q", post)
	}
	if strings.Count(post, "`")%2 != 0 {
		t.Fatalf("unbalanced inline code in truncated post: %q", post)
	}
	if n := len(utf16.Encode([]rune(post))); n >= 1850 {
		t.Fatalf("truncated post UTF-16 length %d approaches digest ceiling", n)
	}
}

func TestHeldReportForumSummaryEmojiUTF16Budget(t *testing.T) {
	e, p, _ := heldForumTestFixture(t, 1152, "代理对预算截断")
	e.SetMentionAssigner(true)
	writeTaskBoard(t, e.team.dir, team.TaskBoardFile, `{"id":1152,"what":"代理对预算截断","status":"在做","chat":"discord:111","ws":"discord:222","assigner":{"id":"123456789012345678","name":"owner","kind":"human"}}`+"\n")
	item := e.boardItemByID(1152)

	conclusion := strings.Repeat("😀", 1000) // 1000 runes, 2000 UTF-16 units
	body := "[report] #1152 " + conclusion + "\n细节：完整内容保留在帖子。"
	if !e.holdReportForLead(e.ctx, p, "111", "222", "worker", body, "discord:222", 1152, conclusion, "", "", item) {
		t.Fatal("report was not held")
	}
	rec := e.heldReportFor(1152)
	if rec == nil {
		t.Fatal("expected held report")
	}
	if err := e.deliverHeldReport(rec.Key, "逐条：已核 UTF-16 预算", false); err != nil {
		t.Fatalf("deliverHeldReport: %v", err)
	}

	chatPosts := deliveredChatTexts(p)
	if len(chatPosts) != 1 {
		t.Fatalf("chatPosts count = %d (%q), want 1", len(chatPosts), chatPosts)
	}
	post := chatPosts[0]
	if !strings.HasPrefix(post, "<@123456789012345678> ") {
		t.Fatalf("missing assigner mention: %q", post)
	}
	if !strings.Contains(post, "（验收通过）") || !strings.Contains(post, "📌 [") {
		t.Fatalf("missing release label or forum link: %q", post)
	}
	if n := len(utf16.Encode([]rune(post))); n >= 1850 {
		t.Fatalf("post UTF-16 length %d >= 1850 digest ceiling", n)
	}
}
