package core

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/core/team"
)

type fakeForumPost struct {
	title, card, tag string
	forum            TaskForum
	archived         bool
	nodes            []string
}

type stubForumPlatform struct {
	stubPlatformEngine
	mu           sync.Mutex
	ensures      int
	opens        int
	updates      int
	ownsCalls    int
	posts        map[string]*fakeForumPost
	ensureErr    error
	openErr      error
	updateErr    error
	ownsErr      error
	postForumErr error
	sendCtx      []string // permission notices posted (Send)
	prefix       string   // thread id prefix: posts of different bots never share an id
	limit        int
	scopes       map[string]TaskForum
	scopeErrs    map[string]error
	hold         map[string]chan struct{} // UpdateTaskPost of this thread waits for the channel to close
	held         chan string              // told each time an UpdateTaskPost starts waiting on hold
}

func newStubForumPlatform() *stubForumPlatform {
	return &stubForumPlatform{stubPlatformEngine: stubPlatformEngine{n: "discord"}, posts: map[string]*fakeForumPost{}}
}

func (p *stubForumPlatform) TaskForumScope(_ context.Context, chat string) (TaskForum, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if err := p.scopeErrs[chat]; err != nil {
		return TaskForum{}, err
	}
	if scope, ok := p.scopes[chat]; ok {
		if scope.CategoryID == "" {
			return TaskForum{}, ErrTaskForumCategoryRequired
		}
		return scope, nil
	}
	return TaskForum{ID: "forum1", GuildID: "g1", CategoryID: "cat1"}, nil
}
func (p *stubForumPlatform) TaskForumForPost(_ context.Context, thread string, _ []string) (TaskForum, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.postForumErr != nil {
		return TaskForum{}, p.postForumErr
	}
	if post := p.posts[thread]; post != nil {
		if post.forum.ID != "" {
			return post.forum, nil
		}
		return TaskForum{ID: "forum1", GuildID: "g1", CategoryID: "cat1"}, nil
	}
	return TaskForum{}, errForumGone
}
func (p *stubForumPlatform) EnsureTaskForum(ctx context.Context, chat, remembered string, tags []string) (TaskForum, error) {
	scope, err := p.TaskForumScope(ctx, chat)
	if err != nil {
		return TaskForum{}, err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.ensures++
	if p.ensureErr != nil {
		return TaskForum{}, p.ensureErr
	}
	ids := map[string]string{}
	for i, t := range tags {
		ids[t] = fmt.Sprintf("tag%d", i)
	}
	scope.Tags = ids
	return scope, nil
}

func (p *stubForumPlatform) OpenTaskPost(_ context.Context, f TaskForum, post TaskForumPost) (string, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.opens++
	if p.openErr != nil {
		return "", p.openErr
	}
	id := fmt.Sprintf("%sth%d", p.prefix, p.opens)
	p.edited(id, post)
	p.posts[id] = &fakeForumPost{title: post.Title, card: post.Card, tag: post.Tag, forum: f}
	return id, nil
}

func (p *stubForumPlatform) UpdateTaskPost(_ context.Context, f TaskForum, id string, post TaskForumPost) error {
	p.mu.Lock()
	if gate := p.hold[id]; gate != nil {
		p.mu.Unlock()
		p.held <- id
		<-gate
		p.mu.Lock()
	}
	defer p.mu.Unlock()
	p.updates++
	if p.updateErr != nil {
		return p.updateErr
	}
	fp := p.posts[id]
	if fp == nil {
		return errForumGone
	}
	p.edited(id, post)
	fp.title, fp.card, fp.tag, fp.archived = post.Title, post.Card, post.Tag, post.Archived
	return nil
}

func (p *stubForumPlatform) PostTaskNode(_ context.Context, id, text string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if fp := p.posts[id]; fp != nil {
		fp.nodes = append(fp.nodes, text)
	}
	return nil
}

var errForumGone = fmt.Errorf("gone")

func (p *stubForumPlatform) TaskPostGone(err error) bool { return err == errForumGone }

func (p *stubForumPlatform) ReconstructReplyCtx(sessionKey string) (any, error) {
	return sessionKey, nil
}

func (p *stubForumPlatform) OwnsTaskPost(_ context.Context, id string) (bool, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.ownsCalls++
	if p.ownsErr != nil {
		return false, p.ownsErr
	}
	return p.posts[id] != nil, nil
}

func (p *stubForumPlatform) TaskPostLimit() int {
	if p.limit > 0 {
		return p.limit
	}
	return 1900 // 沿用 discord maxDiscordLen
}

func (p *stubForumPlatform) edited(id string, post TaskForumPost) {
	if r := []rune(post.Card); len(r) > p.TaskPostLimit() {
		panic(fmt.Sprintf("card of %d runes over the limit %d", len(r), p.TaskPostLimit()))
	}
}

func (p *stubForumPlatform) post(id string) fakeForumPost {
	p.mu.Lock()
	defer p.mu.Unlock()
	if fp := p.posts[id]; fp != nil {
		return *fp
	}
	return fakeForumPost{}
}

func forumTestEngine(t *testing.T) (*Engine, *stubForumPlatform, string) {
	t.Helper()
	p := newStubForumPlatform()
	e := NewEngine("lead", &stubAgent{}, []Platform{p}, "", LangEnglish)
	dir := t.TempDir()
	e.team = &teamState{dir: dir, board: true, inject: true}
	return e, p, dir
}

func TestTaskForumFollowsBoard(t *testing.T) {
	e, p, dir := forumTestEngine(t)
	notes := dir + "/h.handoff.md"
	writeTaskBoard(t, dir, "h.handoff.md", "# x\n\n## 用户原话\n- 「帖子功能，派了老忘」\n\n## 总目标\n派出去的活不再被忘\n\n## 范围\n- 改：a\n")
	item := func(extra string) string {
		return `{"id":768,"what":"Discord 任务帖子区：一件活一个帖子","short":"任务帖子区","where":"` + notes + `","status":"在做","who":"C酱","at":"11-14 15:19","sk":"discord:111","chat":"discord:111"` + extra + "}\n"
	}
	writeTaskBoard(t, dir, team.TaskBoardFile, item(""))
	e.syncTaskForum()
	if p.opens != 1 {
		t.Fatalf("opens = %d, want 1", p.opens)
	}
	fp := p.post("th1")
	if fp.title != "#768 任务帖子区" || fp.tag != TaskForumTagRunning {
		t.Fatalf("post = %+v", fp)
	}
	for _, want := range []string{"**⚙️ 在做**", "派出去的活不再被忘", "> - 「帖子功能，派了老忘」", "来源 <#111>", "任务板 #768", "更新于"} {
		if !strings.Contains(fp.card, want) {
			t.Fatalf("card lacks %q:\n%s", want, fp.card)
		}
	}
	if len(fp.nodes) != 0 {
		t.Fatalf("opening posted nodes: %v", fp.nodes)
	}

	// Nothing changed: no edit (the card keeps its update time), no second post.
	before := fp.card
	e.syncTaskForum()
	if p.opens != 1 || p.post("th1").card != before {
		t.Fatalf("unchanged board edited/opened again: opens=%d", p.opens)
	}

	// [ask] pauses it waiting on the user: whole question and one key state node.
	// (the [ask] text itself is posted where it is delivered).
	writeTaskBoard(t, dir, team.TaskBoardFile, item(`,"paused":"11-14 16:00","pause_why":"等待用户答复：帖子区放在哪个分类，A 工作区 B 新建"`))
	e.syncTaskForum()
	fp = p.post("th1")
	if fp.tag != TaskForumTagWaiting || !strings.Contains(fp.card, "**要你做的**：帖子区放在哪个分类，A 工作区 B 新建") || len(fp.nodes) != 1 {
		t.Fatalf("waiting post = %+v", fp)
	}

	// Resumed in a workspace: tag back to 在做 and the card's footer names the workspace; no floor
	// for it (#1732: the post keeps questions and results, not every state move).
	writeTaskBoard(t, dir, team.TaskBoardFile, item(`,"ws":"discord:222"`))
	e.syncTaskForum()
	fp = p.post("th1")
	if fp.tag != TaskForumTagRunning || len(fp.nodes) != 1 || !strings.Contains(fp.card, "负责 <#222>") {
		t.Fatalf("resumed post = %+v", fp)
	}

	// Returned: 待验收, no extra node.
	writeTaskBoard(t, dir, team.TaskBoardFile, item(`,"status":"已交回待验收","returned_at":"2026-11-14T08:00:00Z","reviewer":"cjiang"`))
	e.syncTaskForum()
	fp = p.post("th1")
	if fp.tag != TaskForumTagReview || len(fp.nodes) != 1 {
		t.Fatalf("returned post = %+v", fp)
	}

	// Rejected: paused with the reason, one 退回 node.
	writeTaskBoard(t, dir, team.TaskBoardFile, item(`,"paused":"11-14 17:00","pause_why":"验收退回：截图缺换标签","review_rejected":"截图缺换标签"`))
	e.syncTaskForum()
	fp = p.post("th1")
	if fp.tag != TaskForumTagPaused || len(fp.nodes) != 2 || !strings.Contains(fp.nodes[1], "验收退回返工：截图缺换标签") {
		t.Fatalf("rejected post = %+v", fp)
	}

	// Done: off the board into board-done.jsonl → 完成 on the tag and card, archived in the same pass.
	writeTaskBoard(t, dir, team.TaskBoardFile, "")
	writeTaskBoard(t, dir, team.TaskBoardDoneFile, item(`,"done_at":"11-14 18:00"`))
	e.syncTaskForum()
	fp = p.post("th1")
	if fp.tag != TaskForumTagDone || !fp.archived || len(fp.nodes) != 2 {
		t.Fatalf("done post = %+v", fp)
	}

	// Reopened for rework (board resume puts it back): unarchived, tag back to 在做.
	writeTaskBoard(t, dir, team.TaskBoardFile, item(`,"ws":"discord:222"`))
	e.syncTaskForum()
	if fp = p.post("th1"); fp.archived || fp.tag != TaskForumTagRunning {
		t.Fatalf("reopened post = %+v", fp)
	}
	// Done again: archived again.
	writeTaskBoard(t, dir, team.TaskBoardFile, "")
	e.syncTaskForum()
	if fp = p.post("th1"); !fp.archived || fp.tag != TaskForumTagDone {
		t.Fatalf("done again post = %+v", fp)
	}

	// A new engine reads the state back: no second post for the same item.
	e2 := NewEngine("lead", &stubAgent{}, []Platform{p}, "", LangEnglish)
	e2.team = &teamState{dir: dir, board: true, inject: true}
	e2.syncTaskForum()
	if p.opens != 1 {
		t.Fatalf("restart opened again: opens=%d", p.opens)
	}
}

func TestTaskForumReportNodeAndSkips(t *testing.T) {
	e, p, dir := forumTestEngine(t)
	writeTaskBoard(t, dir, team.TaskBoardFile,
		`{"id":5,"what":"修登录","status":"在做","who":"G哥","at":"11-14 10:00","sk":"discord:111","chat":"discord:111"}`+"\n"+
			`{"id":6,"what":"验收探针","status":"在做","who":"G哥","at":"11-14 10:00","sk":"discord:111","chat":"discord:111","probe":true}`+"\n"+
			`{"id":7,"what":"飞书的活","status":"在做","who":"G哥","at":"11-14 10:00","sk":"feishu:abc","chat":"feishu:abc"}`+"\n")
	// A [report] delivered before the board pass opened the post opens it first, then posts.
	e.taskPoster().postBoard(5, "📬 修登录：已修好")
	if p.opens != 1 || len(p.post("th1").nodes) != 1 || p.post("th1").nodes[0] != "📬 修登录：已修好" {
		t.Fatalf("report node: opens=%d post=%+v", p.opens, p.post("th1"))
	}
	e.syncTaskForum()
	if p.opens != 1 {
		t.Fatalf("test work or a non-Discord item got a post: opens=%d", p.opens)
	}
}

func TestTaskForumMissingPermissionDoesNotBlock(t *testing.T) {
	e, p, dir := forumTestEngine(t)
	p.ensureErr = &MissingPermissionError{Perm: PermManageChannels, Hint: "缺管理频道", Err: fmt.Errorf("50013")}
	writeTaskBoard(t, dir, team.TaskBoardFile, `{"id":5,"what":"修登录","status":"在做","who":"G哥","at":"11-14 10:00","sk":"discord:111","chat":"discord:111"}`+"\n")
	e.syncTaskForum()
	e.syncTaskForum()
	if p.opens != 0 || len(readForumState(t, e).Posts) != 0 {
		t.Fatalf("posted without permission: opens=%d", p.opens)
	}
	// once permission is there, the next pass after the failed chat's wait opens the post
	p.ensureErr = nil
	e.syncTaskForum()
	if p.opens != 0 {
		t.Fatalf("a failed chat must wait before trying again: opens=%d", p.opens)
	}
	e.taskForumRT().failedOpen = nil
	e.syncTaskForum()
	if p.opens != 1 {
		t.Fatalf("permission granted, opens=%d", p.opens)
	}
}

func TestTaskForumTagOf(t *testing.T) {
	now := time.Now()
	cases := []struct {
		it   teamTaskBoardItem
		want string
	}{
		{teamTaskBoardItem{Status: "在做"}, TaskForumTagRunning},
		{teamTaskBoardItem{Status: "在做", Paused: "x", PauseWhy: "等待用户答复：选哪个"}, TaskForumTagWaiting},
		{teamTaskBoardItem{Status: "在做", Paused: "x", PauseWhy: "腾工作区"}, TaskForumTagPaused},
		{teamTaskBoardItem{Status: "已交回待验收", ReturnedAt: now}, TaskForumTagReview},
		{teamTaskBoardItem{Status: "等发布：#1771"}, TaskForumTagRelease},
		{teamTaskBoardItem{Status: "在做", Backlog: "x"}, TaskForumTagPaused},
		{teamTaskBoardItem{Status: "已完成"}, TaskForumTagDone},
	}
	for _, c := range cases {
		if got, _ := taskForumTagOf(c.it, now); got != c.want {
			t.Errorf("%+v: tag %q, want %q", c.it, got, c.want)
		}
	}
}

func readForumState(t *testing.T, e *Engine) taskForumState {
	t.Helper()
	rt := e.taskForumRT()
	rt.mu.Lock()
	defer rt.mu.Unlock()
	return *e.taskForumLoadLocked()
}

// A long 用户原话/目标 still fits one Discord message, and the cut is in them: the state line,
// 要你做的 and the source line stay whole.
func TestTaskForumLongCardFitsDiscord(t *testing.T) {
	e, p, dir := forumTestEngine(t)
	notes := dir + "/h.handoff.md"
	words := strings.Repeat("- 「很多任务我派了老忘，额外开帖子标注下任务，和工作区啥的也都打通联动」\n", 80)
	writeTaskBoard(t, dir, "h.handoff.md", "# x\n\n## 用户原话\n"+words+"\n## 总目标\n"+"派出去的活不再被忘，用户打开帖子就能知道当前进度和下一步。"+"\n")
	writeTaskBoard(t, dir, team.TaskBoardFile, `{"id":9,"what":"帖子区","where":"`+notes+`","status":"在做","who":"C酱","at":"11-14 15:19","sk":"discord:111","chat":"discord:111","paused":"11-14 16:00","pause_why":"等待用户答复：`+strings.Repeat("帖子区放在哪个分类？", 300)+`"}`+"\n")
	e.syncTaskForum() // stub panics on an over-limit card
	fp := p.post("th1")
	if n := len([]rune(fp.card)); n > 1900 {
		t.Fatalf("card %d runes", n)
	}
	for _, want := range []string{"**🔴 " + TaskForumTagWaiting + "**", "**要你做的**：帖子区放在哪个分类", "\n-# 来源 <#111> · 负责 ", "任务板 #9", "更新于"} {
		if !strings.Contains(fp.card, want) {
			t.Fatalf("long card lacks %q:\n%s", want, fp.card)
		}
	}
	// a long original alone (short question): the goal and the state stay, the words are cut
	writeTaskBoard(t, dir, team.TaskBoardFile, `{"id":9,"what":"帖子区","where":"`+notes+`","status":"在做","who":"C酱","at":"11-14 15:19","sk":"discord:111","chat":"discord:111"}`+"\n")
	e.syncTaskForum()
	fp = p.post("th1")
	for _, want := range []string{"**⚙️ 在做**", "…\n**目标**：派出去的活", "\n-# 来源 <#111>", "任务板 #9"} {
		if !strings.Contains(fp.card, want) {
			t.Fatalf("long card lacks %q:\n%s", want, fp.card)
		}
	}
}

// Two engines of one team (the lead moves from a to b; b delivers an [ask]): one post per item,
// kept by the bot that opened it.
func TestTaskForumOnePostAcrossEngines(t *testing.T) {
	dir := t.TempDir()
	rm := NewRelayManager("")
	pa, pb := newStubForumPlatform(), newStubForumPlatform()
	pa.prefix, pb.prefix = "a", "b"
	a := NewEngine("gge", &stubAgent{}, []Platform{pa}, "", LangEnglish)
	b := NewEngine("cjiang", &stubAgent{}, []Platform{pb}, "", LangEnglish)
	for _, e := range []*Engine{a, b} {
		e.team = &teamState{dir: dir, board: true, inject: true}
		e.SetRelayManager(rm)
		rm.RegisterEngine(e.name, e)
	}
	item := func(extra string) string {
		return `{"id":5,"what":"修登录","status":"在做","who":"G哥","at":"11-14 10:00","sk":"discord:111","chat":"discord:111"` + extra + "}\n"
	}
	writeTaskBoard(t, dir, team.TaskBoardFile, item(""))
	a.syncTaskForum()
	if pa.opens != 1 {
		t.Fatalf("lead a opens=%d", pa.opens)
	}
	// b, not the lead, delivers an [ask]: posted in a's post, no post of its own
	b.taskPoster().postBoard(5, "❓ 修登录：选 A 还是 B")
	if pb.opens != 0 || len(pa.post("ath1").nodes) != 1 {
		t.Fatalf("non-lead ask: b opens=%d a post=%+v", pb.opens, pa.post("ath1"))
	}
	// the lead moves to b: b's pass edits a's post through a, opens nothing
	writeTaskBoard(t, dir, team.TaskBoardFile, item(`,"paused":"11-14 11:00","pause_why":"等待用户答复：选 A 还是 B"`))
	b.syncTaskForum()
	if pb.opens != 0 || pa.opens != 1 || pa.post("ath1").tag != TaskForumTagWaiting {
		t.Fatalf("lead b: b opens=%d a opens=%d a post=%+v", pb.opens, pa.opens, pa.post("ath1"))
	}
	if st := readForumState(t, b); st.Posts["5"].Owner != "gge" {
		t.Fatalf("owner = %q", st.Posts["5"].Owner)
	}
	// the state file is lost: the link on the board item finds the post and its owner again
	if err := os.Remove(filepath.Join(dir, taskForumFile)); err != nil {
		t.Fatal(err)
	}
	writeTaskBoard(t, dir, team.TaskBoardFile, item(`,"post":"https://discord.com/channels/g1/ath1/ath1"`))
	b.syncTaskForum()
	if pb.opens != 0 || pa.opens != 1 || pa.post("ath1").tag != TaskForumTagRunning {
		t.Fatalf("lost state: b opens=%d a opens=%d a post=%+v", pb.opens, pa.opens, pa.post("ath1"))
	}
}

// Nodes come from board facts: a release hold is not a merge; a merge or a deploy that leaves the
// card as it was is still posted, once.
func TestTaskForumNodeFacts(t *testing.T) {
	now := time.Now()
	prev := &taskForumPostState{Tag: TaskForumTagRunning}
	hold := teamTaskBoardItem{Status: "在做", ReleaseHold: &teamReleaseHold{}}
	tag, sentence := taskForumTagOf(hold, now)
	if tag != TaskForumTagRelease {
		t.Fatalf("hold tag %q", tag)
	}
	if got := taskForumNode(prev, hold, tag, sentence); strings.Contains(got, "已合并") || !strings.Contains(got, "为发布暂停") {
		t.Fatalf("release hold node %q", got)
	}
	await := teamTaskBoardItem{Status: "在做", AwaitDeploy: map[string]string{"pr": "1785"}}
	tag, sentence = taskForumTagOf(await, now)
	if got := taskForumNode(prev, await, tag, sentence); got != "🔀 已合并，等上线" {
		t.Fatalf("await deploy node %q", got)
	}

	e, p, dir := forumTestEngine(t)
	item := func(extra string) string {
		return `{"id":5,"what":"修登录","status":"在做","who":"G哥","at":"11-14 10:00","sk":"discord:111","chat":"discord:111"` + extra + "}\n"
	}
	writeTaskBoard(t, dir, team.TaskBoardFile, item(""))
	e.syncTaskForum()
	card := p.post("th1").card
	writeTaskBoard(t, dir, team.TaskBoardFile, item(`,"pr_merge":{"pr":"1785"}`))
	e.syncTaskForum()
	writeTaskBoard(t, dir, team.TaskBoardFile, item(`,"pr_merge":{"pr":"1785"},"deployed":{"build":"x"}`))
	e.syncTaskForum()
	e.syncTaskForum()
	fp := p.post("th1")
	if len(fp.nodes) != 2 || fp.nodes[0] != "🔀 PR 已合并" || fp.nodes[1] != "🚀 已上线，等上线验收" {
		t.Fatalf("fact nodes = %q (card was %q, now %q)", fp.nodes, card, fp.card)
	}
}

func TestTaskForumExistingPostUnrecoverableStopsRetrying(t *testing.T) {
	e, p, dir := forumTestEngine(t)
	item := func(extra string) string {
		return `{"id":5,"what":"fix login","status":"在做","who":"dev","at":"11-14 10:00","sk":"discord:111","chat":"discord:111"` + extra + "}\n"
	}
	writeTaskBoard(t, dir, team.TaskBoardFile, item(""))
	e.syncTaskForum()
	if p.opens != 1 || p.updates != 1 {
		t.Fatalf("initial sync: opens=%d updates=%d", p.opens, p.updates)
	}

	// Access is revoked: one failed update gives up and does not retry on every sync or restart.
	p.updateErr = fmt.Errorf("%w: HTTP 403 Forbidden, {\"message\": \"Missing Access\", \"code\": 50001}", ErrDeliveryUnrecoverable)
	writeTaskBoard(t, dir, team.TaskBoardFile, item(`,"status":"已交回待验收","returned_at":"2026-11-14T08:00:00Z"`))
	logs, restore := captureSlog(t)
	e.syncTaskForum()
	e.syncTaskForum()
	e.syncTaskForum()
	restore()
	if p.updates != 2 {
		t.Fatalf("unrecoverable post retried on subsequent ticks: updates=%d, want 2", p.updates)
	}
	if n := strings.Count(logs.String(), "giving up until new activity"); n != 1 {
		t.Fatalf("give-up warning count = %d, want 1:\n%s", n, logs)
	}
	if strings.Contains(logs.String(), "task forum: sync failed") {
		t.Fatalf("unrecoverable refusal logged as sync failed:\n%s", logs)
	}

	// Restart (fresh runtime) still skips the given-up post until newer owner activity.
	taskForumRuntimes.Delete(dir)
	e2 := NewEngine("lead", &stubAgent{}, []Platform{p}, "", LangEnglish)
	e2.team = &teamState{dir: dir, board: true, inject: true}
	e2.syncTaskForum()
	if p.updates != 2 {
		t.Fatalf("restart retried given-up post without new activity: updates=%d, want 2", p.updates)
	}

	// Newer activity in the chat for the owner triggers one recovery attempt.
	p.updateErr = nil
	sess := e2.sessions.GetOrCreateActive("discord:111")
	sess.mu.Lock()
	sess.LastUserActivity = time.Now().Add(time.Second)
	sess.mu.Unlock()
	e2.syncTaskForum()
	if p.updates != 3 || p.post("th1").tag != TaskForumTagReview {
		t.Fatalf("post did not heal after owner activity: updates=%d post=%+v", p.updates, p.post("th1"))
	}
}

func TestTaskForumArchiveUnrecoverableStopsRetrying(t *testing.T) {
	e, p, dir := forumTestEngine(t)
	item := `{"id":5,"what":"fix login","status":"在做","who":"dev","at":"11-14 10:00","sk":"discord:111","chat":"discord:111"}` + "\n"
	writeTaskBoard(t, dir, team.TaskBoardFile, item)
	e.syncTaskForum()

	// Item finishes and moves to done, while access is revoked before tag/archive updates.
	p.updateErr = fmt.Errorf("%w: HTTP 403 Forbidden, {\"message\": \"Missing Access\", \"code\": 50001}", ErrDeliveryUnrecoverable)
	writeTaskBoard(t, dir, team.TaskBoardFile, "")
	writeTaskBoard(t, dir, team.TaskBoardDoneFile, item)
	e.syncTaskForum()
	e.syncTaskForum()
	e.syncTaskForum()
	if p.updates != 2 {
		t.Fatalf("done item retried on every tick: updates=%d, want 2", p.updates)
	}

	// Also verify when tag was already Done and only archive failed permanently.
	taskForumRuntimes.Delete(dir)
	e2, p2, dir2 := forumTestEngine(t)
	writeTaskBoard(t, dir2, team.TaskBoardFile, item)
	e2.syncTaskForum()
	rt := e2.taskForumRT()
	rt.mu.Lock()
	s := e2.taskForumLoadLocked()
	s.Posts["5"].Tag = TaskForumTagDone
	e2.taskForumSaveLocked()
	rt.mu.Unlock()
	p2.updateErr = fmt.Errorf("%w: HTTP 403 Forbidden, {\"message\": \"Missing Access\", \"code\": 50001}", ErrDeliveryUnrecoverable)
	writeTaskBoard(t, dir2, team.TaskBoardFile, "")
	writeTaskBoard(t, dir2, team.TaskBoardDoneFile, item)
	e2.syncTaskForum()
	e2.syncTaskForum()
	if p2.updates != 2 {
		t.Fatalf("archive retried on every tick: updates=%d, want 2", p2.updates)
	}
}

func TestTaskForumExistingPostTransientBacksOff(t *testing.T) {
	e, p, dir := forumTestEngine(t)
	item := func(extra string) string {
		return `{"id":5,"what":"fix login","status":"在做","who":"dev","at":"11-14 10:00","sk":"discord:111","chat":"discord:111"` + extra + "}\n"
	}
	writeTaskBoard(t, dir, team.TaskBoardFile, item(""))
	e.syncTaskForum()

	p.updateErr = fmt.Errorf("HTTP 502 Bad Gateway")
	writeTaskBoard(t, dir, team.TaskBoardFile, item(`,"status":"已交回待验收","returned_at":"2026-11-14T08:00:00Z"`))
	e.syncTaskForum()
	e.syncTaskForum()
	if p.updates != 2 {
		t.Fatalf("transient update failure retried immediately: updates=%d, want 2", p.updates)
	}

	// Once backoff expires, transient failure retries and succeeds.
	p.updateErr = nil
	e.taskForumRT().failedSync = nil
	e.syncTaskForum()
	if p.updates != 3 || p.post("th1").tag != TaskForumTagReview {
		t.Fatalf("post did not recover after transient backoff: updates=%d post=%+v", p.updates, p.post("th1"))
	}
}

func TestTaskForumAdoptUnrecoverableStopsRetrying(t *testing.T) {
	e, p, dir := forumTestEngine(t)
	p.ownsErr = fmt.Errorf("%w: HTTP 403 Forbidden, {\"message\": \"Missing Access\", \"code\": 50001}", ErrDeliveryUnrecoverable)
	writeTaskBoard(t, dir, team.TaskBoardFile, `{"id":5,"what":"fix login","status":"在做","who":"dev","at":"11-14 10:00","sk":"discord:111","chat":"discord:111","post":"https://discord.com/channels/g1/th1/th1"}`+"\n")
	e.syncTaskForum()
	e.syncTaskForum()
	e.syncTaskForum()
	if p.ownsCalls != 1 {
		t.Fatalf("adopt with permanent error retried every tick: ownsCalls=%d, want 1", p.ownsCalls)
	}
}

func TestTaskForumOpenPostUnrecoverableStopsUntilActivity(t *testing.T) {
	e, p, dir := forumTestEngine(t)
	p.ensureErr = fmt.Errorf("%w: HTTP 403 Forbidden, {\"message\": \"Missing Access\", \"code\": 50001}", ErrDeliveryUnrecoverable)
	writeTaskBoard(t, dir, team.TaskBoardFile, `{"id":5,"what":"fix login","status":"在做","who":"dev","at":"11-14 10:00","sk":"discord:111","chat":"discord:111"}`+"\n")
	e.syncTaskForum()
	if p.ensures != 1 {
		t.Fatalf("initial ensures = %d, want 1", p.ensures)
	}

	// Simulate two hours passing with no new chat activity: permanent failure must not retry.
	rt := e.taskForumRT()
	rt.mu.Lock()
	if f, ok := rt.failedOpen["discord:111"]; ok {
		f.at = f.at.Add(-2 * time.Hour)
		rt.failedOpen["discord:111"] = f
	}
	rt.mu.Unlock()
	e.syncTaskForum()
	if p.ensures != 1 {
		t.Fatalf("permanent open failure retried after 2h without activity: ensures=%d, want 1", p.ensures)
	}

	// Newer activity in the chat triggers a retry and opens the post once access returns.
	p.ensureErr = nil
	sess := e.sessions.GetOrCreateActive("discord:111")
	sess.mu.Lock()
	sess.LastUserActivity = time.Now().Add(time.Second)
	sess.mu.Unlock()
	e.syncTaskForum()
	if p.ensures != 2 || p.opens != 1 {
		t.Fatalf("open did not recover after owner activity: ensures=%d opens=%d", p.ensures, p.opens)
	}
}

func TestTaskForumRunTeamBoardUnrecoverableStops(t *testing.T) {
	oldInterval := teamBoardInterval
	oldFileCheck := teamBoardFileCheck
	teamBoardInterval = 5 * time.Millisecond
	teamBoardFileCheck = 5 * time.Millisecond
	defer func() {
		teamBoardInterval = oldInterval
		teamBoardFileCheck = oldFileCheck
	}()

	e, p, dir := forumTestEngine(t)
	item := func(extra string) string {
		return `{"id":5,"what":"fix login","status":"在做","who":"dev","at":"11-14 10:00","sk":"discord:111","chat":"discord:111"` + extra + "}\n"
	}
	writeTaskBoard(t, dir, team.TaskBoardFile, item(""))
	e.syncTaskForum()
	if p.updates != 1 {
		t.Fatalf("initial updates = %d, want 1", p.updates)
	}

	p.updateErr = fmt.Errorf("%w: HTTP 403 Forbidden, {\"message\": \"Missing Access\", \"code\": 50001}", ErrDeliveryUnrecoverable)
	writeTaskBoard(t, dir, team.TaskBoardFile, item(`,"status":"已交回待验收","returned_at":"2026-11-14T08:00:00Z"`))

	done := make(chan struct{})
	go func() {
		e.runTeamBoard(0)
		close(done)
	}()
	time.Sleep(80 * time.Millisecond)
	e.cancel()
	<-done

	p.mu.Lock()
	updates := p.updates
	p.mu.Unlock()
	if updates != 2 {
		t.Fatalf("runTeamBoard retried unrecoverable post across ticks: updates=%d, want 2", updates)
	}
}

func TestTaskForumReopenedDoneUnrecoverableStopsRetrying(t *testing.T) {
	e, p, dir := forumTestEngine(t)
	item := `{"id":5,"what":"fix login","status":"在做","who":"dev","at":"11-14 10:00","sk":"discord:111","chat":"discord:111"}` + "\n"
	writeTaskBoard(t, dir, team.TaskBoardFile, item)
	e.syncTaskForum()

	// Finish and archive while access is intact.
	writeTaskBoard(t, dir, team.TaskBoardFile, "")
	writeTaskBoard(t, dir, team.TaskBoardDoneFile, item)
	e.syncTaskForum()
	if fp := p.post("th1"); fp.tag != TaskForumTagDone || !fp.archived {
		t.Fatalf("done post = %+v", fp)
	}
	updatesBefore := p.updates

	// Reopen the item after access is revoked: only one probe attempt is allowed.
	p.updateErr = fmt.Errorf("%w: HTTP 403 Forbidden, {\"message\": \"Missing Access\", \"code\": 50001}", ErrDeliveryUnrecoverable)
	writeTaskBoard(t, dir, team.TaskBoardFile, item)
	logs, restore := captureSlog(t)
	for i := 0; i < 6; i++ {
		e.syncTaskForum()
	}
	restore()

	if got := p.updates - updatesBefore; got != 1 {
		t.Fatalf("reopened done post retried across ticks: updates=%d, want 1", got)
	}
	if n := strings.Count(logs.String(), "giving up until new activity"); n != 1 {
		t.Fatalf("give-up warning count = %d, want 1:\n%s", n, logs)
	}
}

func TestTaskForumTagMoveProbesCappedAndHealsWithoutActivity(t *testing.T) {
	// Part 1: permission recovers before tag moves to Done — heals without user activity.
	e, p, dir := forumTestEngine(t)
	item := func(extra string) string {
		return `{"id":5,"what":"fix login","status":"在做","who":"dev","at":"11-14 10:00","sk":"discord:111","chat":"discord:111"` + extra + "}\n"
	}
	writeTaskBoard(t, dir, team.TaskBoardFile, item(""))
	e.syncTaskForum()

	p.updateErr = fmt.Errorf("%w: HTTP 403 Forbidden, {\"message\": \"Missing Access\", \"code\": 50001}", ErrDeliveryUnrecoverable)
	writeTaskBoard(t, dir, team.TaskBoardFile, item(`,"status":"已交回待验收","returned_at":"2026-11-14T08:00:00Z"`))
	e.syncTaskForum()
	e.syncTaskForum()
	if p.updates != 2 {
		t.Fatalf("initial give-up updates = %d, want 2", p.updates)
	}

	// Restore access with no new user activity; transitioning to Done probes once and archives.
	p.updateErr = nil
	writeTaskBoard(t, dir, team.TaskBoardFile, "")
	writeTaskBoard(t, dir, team.TaskBoardDoneFile, item(""))
	e.syncTaskForum()
	if fp := p.post("th1"); fp.tag != TaskForumTagDone || !fp.archived || p.updates != 4 {
		t.Fatalf("post did not heal and archive on tag move: updates=%d post=%+v", p.updates, fp)
	}

	// Part 2: while refusal persists, tag-change probes stop after taskForumMaxGaveUpTries.
	e2, p2, dir2 := forumTestEngine(t)
	writeTaskBoard(t, dir2, team.TaskBoardFile, item(""))
	e2.syncTaskForum()
	p2.updateErr = fmt.Errorf("%w: HTTP 403 Forbidden, {\"message\": \"Missing Access\", \"code\": 50001}", ErrDeliveryUnrecoverable)

	moves := []string{
		item(`,"status":"已交回待验收","returned_at":"2026-11-14T08:00:00Z"`),
		item(`,"paused":"11-14 11:00","pause_why":"wait"`),
		item(`,"paused":"11-14 11:00","pause_why":"等待用户答复：choose"`),
		item(`,"status":"等发布：#1"`),
		item(`,"status":"在做"`),
	}
	for _, m := range moves {
		writeTaskBoard(t, dir2, team.TaskBoardFile, m)
		e2.syncTaskForum()
		e2.syncTaskForum()
	}
	wantUpdates := 1 + 1 + taskForumMaxGaveUpTries
	if p2.updates != wantUpdates {
		t.Fatalf("probe count exceeded cap: updates=%d, want %d", p2.updates, wantUpdates)
	}
}

func TestTaskForumWorkspaceFallbackBackoffKeyConsistent(t *testing.T) {
	e, p, dir := forumTestEngine(t)
	e.dataDir = dir
	writeTaskBoard(t, dir, setupStateFile, `{"platform":"discord","channel_id":"555"}`)
	p.scopeErrs = map[string]error{"222": ErrTaskForumWorkspaceCategory}
	p.ensureErr = fmt.Errorf("%w: HTTP 403 Forbidden, {\"message\": \"Missing Access\", \"code\": 50001}", ErrDeliveryUnrecoverable)

	writeTaskBoard(t, dir, team.TaskBoardFile, `{"id":5,"what":"fix login","status":"在做","who":"dev","at":"11-14 10:00","sk":"discord:222","chat":"discord:222"}`+"\n")
	e.syncTaskForum()
	e.syncTaskForum()
	e.syncTaskForum()
	if p.ensures != 1 {
		t.Fatalf("workspace fallback retried main forum open: ensures=%d, want 1", p.ensures)
	}

	p.ensureErr = nil
	sess := e.sessions.GetOrCreateActive("discord:555")
	sess.mu.Lock()
	sess.LastUserActivity = time.Now().Add(time.Second)
	sess.mu.Unlock()
	e.syncTaskForum()
	if p.ensures != 2 || p.opens != 1 {
		t.Fatalf("workspace fallback did not heal after main chat activity: ensures=%d opens=%d", p.ensures, p.opens)
	}
}

func TestTaskForumActivityLookupOnlyWhenGivenUp(t *testing.T) {
	oldFn := taskForumActivityFn
	calls := 0
	taskForumActivityFn = func(e *Engine, owner, chat string) time.Time {
		calls++
		return oldFn(e, owner, chat)
	}
	defer func() { taskForumActivityFn = oldFn }()

	e, p, dir := forumTestEngine(t)
	item := func(extra string) string {
		return `{"id":5,"what":"fix login","status":"在做","who":"dev","at":"11-14 10:00","sk":"discord:111","chat":"discord:111"` + extra + "}\n"
	}
	writeTaskBoard(t, dir, team.TaskBoardFile, item(""))
	e.syncTaskForum()
	e.syncTaskForum()
	writeTaskBoard(t, dir, team.TaskBoardFile, item(`,"status":"已交回待验收","returned_at":"2026-11-14T08:00:00Z"`))
	e.syncTaskForum()
	if calls != 0 {
		t.Fatalf("normal sync queried user activity %d times, want 0", calls)
	}

	// Transient error must not query user activity either.
	p.updateErr = fmt.Errorf("HTTP 502 Bad Gateway")
	writeTaskBoard(t, dir, team.TaskBoardFile, item(`,"status":"在做"`))
	e.syncTaskForum()
	e.syncTaskForum()
	if calls != 0 {
		t.Fatalf("transient failure queried user activity %d times, want 0", calls)
	}

	// Only permanent refusal triggers activity lookup.
	e.taskForumRT().failedSync = nil
	p.updateErr = fmt.Errorf("%w: HTTP 403 Forbidden, {\"message\": \"Missing Access\", \"code\": 50001}", ErrDeliveryUnrecoverable)
	e.syncTaskForum()
	if calls == 0 {
		t.Fatal("permanent refusal did not query user activity")
	}
}

// #2474: a held report's release (taskForumDestination) took the lock the board pass held across
// every item's Discord calls, so the lead's pass waited for the whole pass (57-150 s on 12-07).
// A pass stuck on one item's edit must not hold up another item's release.
func TestTaskForumReleaseNotBlockedBySlowPass(t *testing.T) {
	e, p, dir := forumTestEngine(t)
	item := func(id int, extra string) string {
		return fmt.Sprintf(`{"id":%d,"what":"活%d","status":"在做","who":"G哥","at":"11-14 10:00","sk":"discord:111","chat":"discord:111"%s}`, id, id, extra) + "\n"
	}
	writeTaskBoard(t, dir, team.TaskBoardFile, item(5, "")+item(6, ""))
	e.syncTaskForum()
	if p.opens != 2 {
		t.Fatalf("opens = %d, want 2", p.opens)
	}
	gate := make(chan struct{})
	p.mu.Lock()
	p.hold, p.held = map[string]chan struct{}{"th1": gate}, make(chan string, 4)
	p.mu.Unlock()
	writeTaskBoard(t, dir, team.TaskBoardFile, item(5, `,"ws":"discord:222"`)+item(6, `,"ws":"discord:333"`))
	passDone := make(chan struct{})
	go func() { e.syncTaskForum(); close(passDone) }()
	select {
	case <-p.held:
	case <-time.After(5 * time.Second):
		t.Fatal("the pass never reached item 5's edit")
	}
	got := make(chan *taskForumPostState, 1)
	go func() { got <- e.taskForumDestination(context.Background(), *e.boardItemByID(6)) }()
	select {
	case ps := <-got:
		if ps == nil || ps.Thread != "th2" {
			t.Fatalf("release destination = %+v, want th2", ps)
		}
	case <-time.After(2 * time.Second):
		close(gate)
		t.Fatal("item 6's release waited for the pass stuck on item 5")
	}
	// The whole release text, as deliverHeldReport asks for it: the result goes into the post and
	// the chat text comes back while the pass is still stuck (dump 12-07 16:06: it sat in
	// taskForumRememberResult on the same lock).
	text := make(chan string, 1)
	go func() {
		out, _ := e.taskForumExitText(context.Background(), p, "discord:333", 6, "📬 活6：做完了", "细节", false)
		text <- out
	}()
	select {
	case out := <-text:
		if !strings.Contains(out, "📬 活6：做完了") || !strings.Contains(out, "📌") {
			t.Fatalf("release text = %q", out)
		}
		if nodes := p.post("th2").nodes; len(nodes) == 0 || !strings.Contains(nodes[len(nodes)-1], "细节") {
			t.Fatalf("report not in item 6's post: %v", nodes)
		}
	case <-time.After(2 * time.Second):
		close(gate)
		t.Fatal("item 6's release text waited for the pass stuck on item 5")
	}
	close(gate)
	<-passDone
	deadline := time.Now().Add(2 * time.Second)
	for readForumState(t, e).Posts["6"].Result != "📬 活6：做完了" {
		if time.Now().After(deadline) {
			t.Fatal("the result never reached item 6's post state")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if fp := p.post("th1"); !strings.Contains(fp.card, "<#222>") {
		t.Fatalf("item 5 not updated after the stuck edit: %+v", fp)
	}
}

func TestTaskForumArchivedRowDistinguishedFromCompleted(t *testing.T) {
	e, p, dir := forumTestEngine(t)
	writeTaskBoard(t, dir, team.TaskBoardFile, `{"id":12,"what":"legacy task","status":"在做","who":"dev","at":"11-14 10:00","sk":"discord:111","chat":"discord:111"}`+"\n")
	e.syncTaskForum()
	writeTaskBoard(t, dir, team.TaskBoardFile, "")
	writeTaskBoard(t, dir, team.TaskBoardDoneFile, `{"id":12,"what":"legacy task","status":"已归档","who":"dev","at":"11-14 10:00","sk":"discord:111","chat":"discord:111","archived":true,"archive_why":"superseded"}`+"\n")
	e.syncTaskForum()
	fp := p.post("th1")
	if !fp.archived || fp.tag != TaskForumTagDone {
		t.Fatalf("archived item post = %+v, want archived with done tag", fp)
	}
	if !strings.Contains(fp.card, "**📦 已归档**") || !strings.Contains(fp.card, "归档：superseded") || strings.Contains(fp.card, "**✅ 完成**") {
		t.Fatalf("archived item card should distinguish archived from completed: %q", fp.card)
	}
}

func TestTaskForumRefreshesArchiveDetailsOnAlreadyDonePost(t *testing.T) {
	e, p, dir := forumTestEngine(t)
	writeTaskBoard(t, dir, team.TaskBoardFile, `{"id":12,"what":"legacy task","status":"在做","who":"dev","at":"11-14 10:00","sk":"discord:111","chat":"discord:111"}`+"\n")
	e.syncTaskForum()

	// Complete and archive the post first.
	writeTaskBoard(t, dir, team.TaskBoardFile, "")
	writeTaskBoard(t, dir, team.TaskBoardDoneFile, `{"id":12,"what":"legacy task","status":"已完成","who":"dev","at":"11-14 10:00","sk":"discord:111","chat":"discord:111","done_at":"11-14 10:05"}`+"\n")
	e.syncTaskForum()
	fp := p.post("th1")
	if !fp.archived || fp.tag != TaskForumTagDone || !strings.Contains(fp.card, "**✅ 完成**") {
		t.Fatalf("initial completed post = %+v", fp)
	}
	updatesAfterDone := p.updates
	// Unchanged done post must be skipped with no extra edits.
	e.syncTaskForum()
	if p.updates != updatesAfterDone {
		t.Fatalf("unchanged completed post edited again: updates %d -> %d", updatesAfterDone, p.updates)
	}

	// Reopened and archived before the next forum sync: already-Done/Archived post must refresh to archived card.
	writeTaskBoard(t, dir, team.TaskBoardDoneFile, `{"id":12,"what":"legacy task","status":"已归档","who":"dev","at":"11-14 10:00","sk":"discord:111","chat":"discord:111","done_at":"11-14 10:10","archived":true,"archive_why":"superseded by new work"}`+"\n")
	e.syncTaskForum()
	fp = p.post("th1")
	if !fp.archived || fp.tag != TaskForumTagDone {
		t.Fatalf("refreshed archived post = %+v, want archived with done tag", fp)
	}
	if !strings.Contains(fp.card, "**📦 已归档**") || !strings.Contains(fp.card, "归档：superseded by new work") || strings.Contains(fp.card, "**✅ 完成**") {
		t.Fatalf("refreshed archived card = %q, want archived label and reason", fp.card)
	}
	updatesAfterArchive := p.updates
	e.syncTaskForum()
	if p.updates != updatesAfterArchive {
		t.Fatalf("unchanged archived post edited again: updates %d -> %d", updatesAfterArchive, p.updates)
	}

	// Re-archived with a shorter prefix reason must still refresh the card.
	writeTaskBoard(t, dir, team.TaskBoardDoneFile, `{"id":12,"what":"legacy task","status":"已归档","who":"dev","at":"11-14 10:00","sk":"discord:111","chat":"discord:111","done_at":"11-14 10:15","archived":true,"archive_why":"superseded"}`+"\n")
	e.syncTaskForum()
	fp = p.post("th1")
	if !fp.archived || !strings.Contains(fp.card, "归档：superseded\n") || strings.Contains(fp.card, "superseded by new work") {
		t.Fatalf("updated archive reason card = %q, want shortened reason", fp.card)
	}

	// When previous thread archive failed (tag=Done, archived=false persisted on disk) and reason changed before retry,
	// the retry must refresh the card instead of reusing the stale card.
	e.taskForumRT().mu.Lock()
	s := e.taskForumLoadLocked()
	s.Posts["12"].Archived = false
	e.taskForumSaveLocked()
	e.taskForumRT().mu.Unlock()
	p.mu.Lock()
	p.posts["th1"].archived = false
	p.mu.Unlock()

	e.taskForumRT().mu.Lock()
	reloaded := e.taskForumLoadLocked()
	reloadedArchived := reloaded.Posts["12"].Archived
	e.taskForumRT().mu.Unlock()
	if reloadedArchived {
		t.Fatal("failed-archive test setup did not persist Archived=false")
	}

	writeTaskBoard(t, dir, team.TaskBoardDoneFile, `{"id":12,"what":"legacy task","status":"已归档","who":"dev","at":"11-14 10:00","sk":"discord:111","chat":"discord:111","done_at":"11-14 10:20","archived":true,"archive_why":"dropped"}`+"\n")
	e.syncTaskForum()
	fp = p.post("th1")
	if !fp.archived || !strings.Contains(fp.card, "归档：dropped") || strings.Contains(fp.card, "归档：superseded") {
		t.Fatalf("archive retry card = %q, want updated reason dropped", fp.card)
	}
}

func TestTaskForumLegacyArchivedWithoutReasonSkipsRedundantEdit(t *testing.T) {
	e, p, dir := forumTestEngine(t)
	writeTaskBoard(t, dir, team.TaskBoardFile, `{"id":13,"what":"reasonless archive","status":"在做","who":"dev","at":"11-14 10:00","sk":"discord:111","chat":"discord:111"}`+"\n")
	e.syncTaskForum()

	// Archive without a reason; simulate pre-upgrade persisted post state where ps.ArchiveWhy is empty.
	writeTaskBoard(t, dir, team.TaskBoardFile, "")
	writeTaskBoard(t, dir, team.TaskBoardDoneFile, `{"id":13,"what":"reasonless archive","status":"已归档","who":"dev","at":"11-14 10:00","sk":"discord:111","chat":"discord:111","done_at":"11-14 10:05","archived":true}`+"\n")
	e.syncTaskForum()

	e.taskForumRT().mu.Lock()
	ps := e.taskForumRT().state.Posts["13"]
	if ps == nil {
		e.taskForumRT().mu.Unlock()
		t.Fatalf("missing forum post state for item 13")
	}
	if ps.ArchiveWhy != "" {
		got := ps.ArchiveWhy
		e.taskForumRT().mu.Unlock()
		t.Fatalf("ps.ArchiveWhy = %q, want empty string for reasonless archive", got)
	}
	ps.ArchiveWhy = ""
	e.taskForumRT().mu.Unlock()

	updatesBefore := p.updates
	e.syncTaskForum()
	if p.updates != updatesBefore {
		t.Fatalf("reasonless archived post edited redundantly: updates %d -> %d", updatesBefore, p.updates)
	}

	// Adding a reason and later clearing it back to empty should update once each and then settle.
	writeTaskBoard(t, dir, team.TaskBoardDoneFile, `{"id":13,"what":"reasonless archive","status":"已归档","who":"dev","at":"11-14 10:00","sk":"discord:111","chat":"discord:111","done_at":"11-14 10:06","archived":true,"archive_why":"obsolete"}`+"\n")
	e.syncTaskForum()
	if fp := p.post("th1"); !strings.Contains(fp.card, "归档：obsolete") {
		t.Fatalf("card = %q, want archive reason obsolete", fp.card)
	}
	writeTaskBoard(t, dir, team.TaskBoardDoneFile, `{"id":13,"what":"reasonless archive","status":"已归档","who":"dev","at":"11-14 10:00","sk":"discord:111","chat":"discord:111","done_at":"11-14 10:07","archived":true,"archive_why":""}`+"\n")
	e.syncTaskForum()
	if fp := p.post("th1"); strings.Contains(fp.card, "归档：") {
		t.Fatalf("card = %q, expected cleared archive reason", fp.card)
	}
	updatesSettled := p.updates
	e.syncTaskForum()
	if p.updates != updatesSettled {
		t.Fatalf("settled empty-reason archived post edited again: updates %d -> %d", updatesSettled, p.updates)
	}
}
