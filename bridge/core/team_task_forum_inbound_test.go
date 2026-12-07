package core

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/core/team"
)

func writeForumReplyItem(t *testing.T, dir, file string, item teamTaskBoardItem) {
	t.Helper()
	raw, err := json.Marshal(item)
	if err != nil {
		t.Fatal(err)
	}
	writeTaskBoard(t, dir, file, string(raw)+"\n")
}

func TestTaskForumReplyLookup(t *testing.T) {
	e, _, dir := forumTestEngine(t)
	state := taskForumState{Forums: map[string]TaskForum{"discord:g": {ID: "forum", GuildID: "g"}}, Posts: map[string]*taskForumPostState{"779": {Platform: "discord", Guild: "g", Thread: "post"}}}
	raw, _ := json.Marshal(state)
	if err := os.WriteFile(filepath.Join(dir, taskForumFile), raw, 0600); err != nil {
		t.Fatal(err)
	}
	writeForumReplyItem(t, dir, team.TaskBoardFile, teamTaskBoardItem{ID: 779, Chat: "discord:source"})
	for _, tc := range []struct {
		name, guild, parent, thread string
		known                       bool
	}{
		{"mapped", "g", "forum", "post", true},
		{"wrong parent", "g", "other", "post", false},
		{"wrong guild", "other", "forum", "post", false},
		{"unmapped title", "g", "forum", "#779 reply", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, known := e.ResolveTaskForumReply("discord", tc.guild, tc.parent, tc.thread)
			if known != tc.known {
				t.Fatalf("known=%v", known)
			}
			if known && (r == nil || r.Board != 779 || r.Chat != "discord:source") {
				t.Fatalf("route=%+v", r)
			}
		})
	}
	e.team.inject = false
	// #2121: a member that is not the lead (橘 dispatching while 鲸鱼娘 is lead) still answers
	// when the post @-s it; the platform's mention check picks the one bot.
	if r, known := e.ResolveTaskForumReply("discord", "g", "forum", "post"); !known || r == nil || r.Chat != "discord:source" {
		t.Fatalf("secondary must get a reply route: %+v %v", r, known)
	}
	writeTaskBoard(t, dir, team.TaskBoardFile, "")
	writeForumReplyItem(t, dir, team.TaskBoardDoneFile, teamTaskBoardItem{ID: 779, Chat: "discord:source", DoneAt: "11-14 23:00"})
	e.team.inject = true
	if r, _ := e.ResolveTaskForumReply("discord", "g", "forum", "post"); r == nil || r.Chat != "discord:source" {
		t.Fatalf("completed route=%+v", r)
	}
}

type forumReplySink struct {
	*inputTestPlatform
	mu      sync.Mutex
	targets []any
	perUser bool
}

func (p *forumReplySink) SessionKeyFor(channel, user string) string {
	key := "discord:" + channel
	if p.perUser {
		key += ":" + user
	}
	return key
}

func (p *forumReplySink) Reply(ctx context.Context, rc any, text string) error {
	return p.Send(ctx, rc, text)
}
func (p *forumReplySink) Send(ctx context.Context, rc any, text string) error {
	p.mu.Lock()
	p.targets = append(p.targets, rc)
	p.mu.Unlock()
	return p.inputTestPlatform.Send(ctx, rc, text)
}

// This journey proves transport, conversation continuity and visible receipts.
// Command understanding remains the real model's responsibility.
func TestCUJ_TaskForum1_ReplyUsesSourceConversationAndPostReceipt(t *testing.T) {
	_, e, a, base, session := inputFixture(t)
	p := &forumReplySink{inputTestPlatform: base}
	dir := t.TempDir()
	e.team = &teamState{dir: dir, inject: true}
	e.SetGateLocal(true)
	cases := []struct {
		name, text, want string
		item             teamTaskBoardItem
	}{
		{"waiting answer", "选A继续", "等待用户确认：选择方案A还是B", teamTaskBoardItem{Paused: "yes", PauseWhy: "等待用户确认：选择方案A还是B"}},
		{"running supplement", "加上失败回执", "ws-forward --id 779", teamTaskBoardItem{WS: "discord:workspace"}},
		{"pause resume close", "暂停", "board pause 779 / board resume 779 / board done 779", teamTaskBoardItem{WS: "discord:workspace"}},
		{"completed rework", "这里再改一下", "返工", teamTaskBoardItem{DoneAt: "11-14 23:00"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			it := tc.item
			it.ID, it.What, it.Who, it.Chat, it.Status = 779, "任务帖对接", "worker", inputTestKey, "在做"
			file := team.TaskBoardFile
			if it.DoneAt != "" {
				file = team.TaskBoardDoneFile
				writeTaskBoard(t, dir, team.TaskBoardFile, "")
			}
			writeForumReplyItem(t, dir, file, it)
			msg := &Message{SessionKey: "discord:post", ChannelID: "post", Platform: "discord", UserID: "human", Content: tc.text, Mentioned: true, ReplyCtx: "post-delivery", TaskForum: &TaskForumReply{Board: 779, Thread: "post"}}
			e.ReceiveMessage(p, msg)
			prompt := inputPrompt(t, a)
			for _, want := range []string{tc.text, tc.want, "这是任务帖 #779", "命令失败说清原始原因"} {
				if !strings.Contains(prompt, want) {
					t.Fatalf("missing %q in prompt %s", want, prompt)
				}
			}
			if msg.SessionKey != inputTestKey || msg.ChannelKey != "voice-channel" || msg.ReplyCtx != "post-delivery" {
				t.Fatalf("bad route: %+v", msg)
			}
			inputDone(a, "receipt-"+tc.name)
			inputWait(t, func() bool { return !session.Busy() })
		})
	}
	visible := strings.Join(p.getSent(), "\n")
	for _, tc := range cases {
		if !strings.Contains(visible, "receipt-"+tc.name) {
			t.Fatalf("missing receipt %s: %s", tc.name, visible)
		}
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, target := range p.targets {
		if target != "post-delivery" {
			t.Fatalf("receipt escaped post: %v", target)
		}
	}
}

// #2121: user 11-29 「怎么帖子艾特你没有反应」. 橘 dispatched the task while 鲸鱼娘 was the lead;
// the user's @橘 in the post must start 橘's turn in the source conversation, not vanish.
func TestCUJ_TaskForum2_NonLeadMentionedInPostAnswers(t *testing.T) {
	_, e, a, base, session := inputFixture(t)
	p := &forumReplySink{inputTestPlatform: base}
	dir := t.TempDir()
	e.team = &teamState{dir: dir, inject: false}
	e.SetGateLocal(true)
	writeForumReplyItem(t, dir, team.TaskBoardFile, teamTaskBoardItem{ID: 779, What: "任务帖对接", Who: "worker", Chat: inputTestKey, Status: "在做", WS: "discord:workspace", Dispatcher: "maomao"})
	msg := &Message{SessionKey: "discord:post", ChannelID: "post", Platform: "discord", UserID: "human", Content: "怎么回事", Mentioned: true, ReplyCtx: "post-delivery", TaskForum: &TaskForumReply{Board: 779, Thread: "post"}}
	e.ReceiveMessage(p, msg)
	prompt := inputPrompt(t, a)
	if !strings.Contains(prompt, "怎么回事") || !strings.Contains(prompt, "这是任务帖 #779") {
		t.Fatalf("non-lead did not get the post message: %s", prompt)
	}
	if msg.SessionKey != inputTestKey || msg.ReplyCtx != "post-delivery" {
		t.Fatalf("bad route: %+v", msg)
	}
	inputDone(a, "receipt-non-lead")
	inputWait(t, func() bool { return !session.Busy() })
	if visible := strings.Join(p.getSent(), "\n"); !strings.Contains(visible, "receipt-non-lead") {
		t.Fatalf("missing receipt: %s", visible)
	}
}

func TestTaskForumReplyFactsQuestionAndReentry(t *testing.T) {
	e, p, dir := forumTestEngine(t)
	writeForumReplyItem(t, dir, team.TaskBoardFile, teamTaskBoardItem{ID: 779, Chat: "discord:source", Paused: "yes", PauseWhy: "等待用户：choose"})
	e.teamExit.asks = map[string]*teamAsk{"ask": {Board: 779, At: time.Now(), Forwarded: []string{"原始完整问题", "两个选项"}}}
	e.teamExit.loaded = true
	msg := &Message{TaskForum: &TaskForumReply{Board: 779, Thread: "post"}, ReplyCtx: "post", Mentioned: true}
	if !e.prepareTaskForumReply(p, msg) {
		t.Fatal("not prepared")
	}
	before := msg.ExtraContent
	if !strings.Contains(before, "原始完整问题\n两个选项") {
		t.Fatal(before)
	}
	if !e.prepareTaskForumReply(p, msg) || before != msg.ExtraContent {
		t.Fatal("queue reentry duplicated task facts")
	}
	msg.FromBot = true
	if e.prepareTaskForumReply(p, msg) {
		t.Fatal("bot accepted")
	}
	// #1714: a person talking to another person or in someone else's post starts no turn and is not rewritten.
	aside := &Message{TaskForum: &TaskForumReply{Board: 779, Thread: "post"}, SessionKey: "discord:post", UserID: "human", Content: "他不是有名字吗", ReplyCtx: "post"}
	if e.prepareTaskForumReply(p, aside) || aside.Mentioned || aside.SessionKey != "discord:post" || aside.ExtraContent != "" {
		t.Fatalf("unaddressed non-owner post message accepted: %+v", aside)
	}
	addressedOther := &Message{TaskForum: &TaskForumReply{Board: 779, Thread: "post", Owned: true}, SessionKey: "discord:post", UserID: "human", Content: "<@other> 看一下", AddressedOther: true, ReplyCtx: "post"}
	if e.prepareTaskForumReply(p, addressedOther) || addressedOther.Mentioned || addressedOther.SessionKey != "discord:post" || addressedOther.ExtraContent != "" {
		t.Fatalf("message addressing someone else accepted by owner: %+v", addressedOther)
	}
	ownedPlain := &Message{TaskForum: &TaskForumReply{Board: 779, Thread: "post", Owned: true}, SessionKey: "discord:post", UserID: "human", Content: "这里再改一下", ReplyCtx: "post"}
	if !e.prepareTaskForumReply(p, ownedPlain) || !ownedPlain.Mentioned || ownedPlain.SessionKey != "discord:source" {
		t.Fatalf("unaddressed owner post message rejected: %+v", ownedPlain)
	}
	writeForumReplyItem(t, dir, team.TaskBoardFile, teamTaskBoardItem{ID: 779, Chat: "source"})
	running := &Message{TaskForum: &TaskForumReply{Board: 779}, UserID: "human", Mentioned: true}
	if !e.prepareTaskForumReply(p, running) || running.SessionKey != "discord:source" || strings.Contains(running.ExtraContent, "原始完整问题") {
		t.Fatalf("historical chat or stale question: %+v", running)
	}
}

func TestTaskForumReplyOwnershipResolution(t *testing.T) {
	lead, _, dir := forumTestEngine(t)
	worker := NewEngine("worker", &stubAgent{}, []Platform{newStubForumPlatform()}, "", LangChinese)
	t.Cleanup(worker.cancel)
	worker.team = &teamState{dir: dir, inject: false}
	rm := NewRelayManager("")
	lead.SetRelayManager(rm)
	worker.SetRelayManager(rm)
	rm.RegisterEngine(lead.name, lead)
	rm.RegisterEngine(worker.name, worker)

	state := taskForumState{
		Forums: map[string]TaskForum{"discord:g": {ID: "forum", GuildID: "g"}},
		Posts: map[string]*taskForumPostState{
			"101": {Owner: "lead", Platform: "discord", Guild: "g", Thread: "post-worker"},
			"102": {Owner: "worker", Platform: "discord", Guild: "g", Thread: "post-human-disp"},
			"103": {Platform: "discord", Guild: "g", Thread: "post-legacy"},
		},
	}
	raw, _ := json.Marshal(state)
	if err := os.WriteFile(filepath.Join(dir, taskForumFile), raw, 0600); err != nil {
		t.Fatal(err)
	}
	writeTaskBoard(t, dir, team.TaskBoardFile, "")
	for _, item := range []teamTaskBoardItem{
		// Post opened by lead while lead was syncing, but dispatched/owned by worker.
		{ID: 101, Chat: "discord:source", Dispatcher: "worker"},
		// Human user ID dispatcher falls back to post opener (worker).
		{ID: 102, Chat: "discord:source", Dispatcher: "1498889779377602672"},
		// Neither dispatcher nor post owner set: falls back to current lead.
		{ID: 103, Chat: "discord:source"},
	} {
		b, err := json.Marshal(item)
		if err != nil {
			t.Fatal(err)
		}
		f, err := os.OpenFile(filepath.Join(dir, team.TaskBoardFile), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0600)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = f.Write(append(b, '\n'))
		_ = f.Close()
	}

	for _, tc := range []struct {
		thread          string
		wantLeadOwned   bool
		wantWorkerOwned bool
	}{
		{"post-worker", false, true},
		{"post-human-disp", false, true},
		{"post-legacy", true, false},
	} {
		rLead, okLead := lead.ResolveTaskForumReply("discord", "g", "forum", tc.thread)
		rWorker, okWorker := worker.ResolveTaskForumReply("discord", "g", "forum", tc.thread)
		if !okLead || !okWorker || rLead == nil || rWorker == nil {
			t.Fatalf("%s: lookup failed lead=(%+v,%v) worker=(%+v,%v)", tc.thread, rLead, okLead, rWorker, okWorker)
		}
		if rLead.Owned != tc.wantLeadOwned || rWorker.Owned != tc.wantWorkerOwned {
			t.Fatalf("%s: got owned=(%v,%v), want (%v,%v)", tc.thread, rLead.Owned, rWorker.Owned, tc.wantLeadOwned, tc.wantWorkerOwned)
		}
	}
}

func TestCUJ_TaskForum3_UnmentionedCommentWakesOnlyPostOwner(t *testing.T) {
	_, lead, leadAgent, leadBase, leadSession := inputFixture(t)
	_, worker, workerAgent, workerBase, workerSession := inputFixture(t)
	lead.name = "lead"
	worker.name = "worker"
	dir := t.TempDir()
	lead.team = &teamState{dir: dir, inject: true}
	worker.team = &teamState{dir: dir, inject: false}
	lead.SetGateLocal(true)
	worker.SetGateLocal(true)
	rm := NewRelayManager("")
	lead.SetRelayManager(rm)
	worker.SetRelayManager(rm)
	rm.RegisterEngine(lead.name, lead)
	rm.RegisterEngine(worker.name, worker)

	state := taskForumState{
		Forums: map[string]TaskForum{"discord:g": {ID: "forum", GuildID: "g"}},
		Posts: map[string]*taskForumPostState{
			"779": {Owner: "lead", Platform: "discord", Guild: "g", Thread: "post", Chat: inputTestKey},
		},
	}
	raw, _ := json.Marshal(state)
	if err := os.WriteFile(filepath.Join(dir, taskForumFile), raw, 0600); err != nil {
		t.Fatal(err)
	}
	writeForumReplyItem(t, dir, team.TaskBoardFile, teamTaskBoardItem{
		ID: 779, What: "任务帖归属接话", Who: "工作区worker", Chat: inputTestKey, Status: "在做", WS: "discord:workspace", Dispatcher: "worker",
	})

	pLead := &forumReplySink{inputTestPlatform: leadBase}
	pWorker := &forumReplySink{inputTestPlatform: workerBase}

	rLead, _ := lead.ResolveTaskForumReply("discord", "g", "forum", "post")
	rWorker, _ := worker.ResolveTaskForumReply("discord", "g", "forum", "post")
	if rLead.Owned || !rWorker.Owned {
		t.Fatalf("unexpected ownership: lead=%+v worker=%+v", rLead, rWorker)
	}

	// Unmentioned comment reaches both engines in core: only worker (the owner) starts a turn.
	lead.ReceiveMessage(pLead, &Message{SessionKey: "discord:post", ChannelID: "post", Platform: "discord", UserID: "human", Content: "补充说明一下", ReplyCtx: "post-delivery", TaskForum: rLead})
	worker.ReceiveMessage(pWorker, &Message{SessionKey: "discord:post", ChannelID: "post", Platform: "discord", UserID: "human", Content: "补充说明一下", ReplyCtx: "post-delivery", TaskForum: rWorker})

	prompt := inputPrompt(t, workerAgent)
	if !strings.Contains(prompt, "补充说明一下") || !strings.Contains(prompt, "这是任务帖 #779") {
		t.Fatalf("owner did not receive unmentioned comment: %s", prompt)
	}
	if leadSession.Busy() {
		t.Fatal("non-owner lead unexpectedly started a turn on unmentioned comment")
	}
	inputDone(workerAgent, "receipt-owner-auto")
	inputWait(t, func() bool { return !workerSession.Busy() })
	if visible := strings.Join(pWorker.getSent(), "\n"); !strings.Contains(visible, "receipt-owner-auto") {
		t.Fatalf("missing owner receipt: %s", visible)
	}
	if len(pLead.getSent()) != 0 {
		t.Fatalf("non-owner lead sent unexpected reply: %v", pLead.getSent())
	}

	// Explicit @lead in worker's post wakes lead and not worker.
	lead.ReceiveMessage(pLead, &Message{SessionKey: "discord:post", ChannelID: "post", Platform: "discord", UserID: "human", Content: "主角色看一下", Mentioned: true, ReplyCtx: "post-delivery", TaskForum: rLead})
	worker.ReceiveMessage(pWorker, &Message{SessionKey: "discord:post", ChannelID: "post", Platform: "discord", UserID: "human", Content: "主角色看一下", AddressedOther: true, ReplyCtx: "post-delivery", TaskForum: rWorker})
	leadPrompt := inputPrompt(t, leadAgent)
	if !strings.Contains(leadPrompt, "主角色看一下") {
		t.Fatalf("explicitly mentioned lead did not get prompt: %s", leadPrompt)
	}
	if workerSession.Busy() {
		t.Fatal("owner unexpectedly started a turn when another role was addressed")
	}
	inputDone(leadAgent, "receipt-lead-mentioned")
	inputWait(t, func() bool { return !leadSession.Busy() })
	if visible := strings.Join(pLead.getSent(), "\n"); !strings.Contains(visible, "receipt-lead-mentioned") {
		t.Fatalf("missing lead receipt: %s", visible)
	}
}

func TestTaskForumReplyPreservesUserSession(t *testing.T) {
	_, e, _, base, _ := inputFixture(t)
	dir := t.TempDir()
	e.team = &teamState{dir: dir, inject: true}
	writeForumReplyItem(t, dir, team.TaskBoardFile, teamTaskBoardItem{ID: 779, Chat: "source"})
	p := &forumReplySink{inputTestPlatform: base, perUser: true}
	msg := &Message{SessionKey: "discord:post:human", UserID: "human", Mentioned: true, TaskForum: &TaskForumReply{Board: 779}, ReplyCtx: "post"}
	if !e.prepareTaskForumReply(p, msg) || msg.SessionKey != "discord:source:human" || msg.ChannelID != "source" || msg.ReplyCtx != "post" {
		t.Fatalf("user isolation or delivery changed: %+v", msg)
	}
}

func TestTaskForumReplyQueueKeepsPostReceiptsSeparate(t *testing.T) {
	for _, group := range []bool{false, true} {
		p := &groupQueueStub{}
		queue := func(post, text string) queuedMessage {
			q := queuedMessage{userID: "human", msgSessionKey: "discord:source", channelKey: "source", content: text, replyCtx: post}
			if group {
				q.platform = p
			}
			if post != "" {
				q.taskForum = &TaskForumReply{Board: 779, Thread: post, prepared: true}
			}
			return q
		}
		st := &interactiveState{pendingMessages: []queuedMessage{queue("post-a", "A"), queue("post-b", "B"), queue("", "chat")}}
		for _, want := range []string{"A", "B", "chat"} {
			got := takeQueuedBatchLocked(st)
			if got.content != want {
				t.Fatalf("group=%v: merged different destinations: %s", group, got.content)
			}
			if want != "chat" {
				retry := queuedToMessage(got)
				if retry.TaskForum != got.taskForum || retry.ReplyCtx != got.replyCtx {
					t.Fatalf("redelivery lost post: %+v", retry)
				}
			}
		}
	}
}

// A sync pass holds the task-post lock while it waits on Discord; a message in a post must still
// be routed (agentm 11-24: every message stalled behind a pass waiting on a closed bucket).
func TestTaskForumReplyLookupDoesNotWaitOnSync(t *testing.T) {
	e, _, dir := forumTestEngine(t)
	state := taskForumState{Forums: map[string]TaskForum{"discord:g:C:priv": {ID: "priv", GuildID: "g", CategoryID: "C", Channel: "priv"}}, Posts: map[string]*taskForumPostState{"5": {Platform: "discord", Guild: "g", Forum: "priv", Thread: "post", Chat: "discord:priv"}}}
	raw, _ := json.Marshal(state)
	if err := os.WriteFile(filepath.Join(dir, taskForumFile), raw, 0600); err != nil {
		t.Fatal(err)
	}
	writeForumReplyItem(t, dir, team.TaskBoardFile, teamTaskBoardItem{ID: 5, Chat: "discord:priv"})
	rt := e.taskForumRT()
	rt.mu.Lock()
	defer rt.mu.Unlock()
	done := make(chan bool, 1)
	go func() { _, known := e.ResolveTaskForumReply("discord", "g", "priv", "post"); done <- known }()
	select {
	case known := <-done:
		if !known {
			t.Fatal("a thread in a private channel must route to its task")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("reply lookup waited on the sync lock")
	}
}

// One chat that cannot open posts waits 1, 2, 4 … 60 minutes; another chat is not held up.
func TestTaskForumOpenBackoffPerChat(t *testing.T) {
	rt := &taskForumRuntime{}
	now := time.Now()
	rt.openFailed("discord:a", now)
	if !rt.openBackoff("discord:a", now.Add(30*time.Second)) || rt.openBackoff("discord:a", now.Add(61*time.Second)) {
		t.Fatal("first failure waits one minute")
	}
	if rt.openBackoff("discord:b", now) {
		t.Fatal("another chat must not wait")
	}
	for i := 0; i < 10; i++ {
		rt.openFailed("discord:a", now)
	}
	if !rt.openBackoff("discord:a", now.Add(59*time.Minute)) || rt.openBackoff("discord:a", now.Add(61*time.Minute)) {
		t.Fatal("wait is capped at an hour")
	}
	rt.openOK("discord:a")
	if rt.openBackoff("discord:a", now) {
		t.Fatal("a success clears the wait")
	}
}

func TestTaskForumReplyUnsavedPostInForum(t *testing.T) {
	e, _, dir := forumTestEngine(t)
	state := taskForumState{
		Forums: map[string]TaskForum{
			"discord:g:catA":       {ID: "forumA", GuildID: "g", CategoryID: "catA"},
			"discord:g":            {ID: "forumLegacy", GuildID: "g"},
			"discord:g:catB:extra": {ID: "forumB", GuildID: "g", CategoryID: "catB"},
			"discord:g:catP:priv":  {ID: "priv", GuildID: "g", CategoryID: "catP", Channel: "priv"},
		},
	}
	raw, _ := json.Marshal(state)
	if err := os.WriteFile(filepath.Join(dir, taskForumFile), raw, 0600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, platform, guild, channel string
		want                           bool
	}{
		{"category forum", "discord", "g", "forumA", true},
		{"legacy key forum", "discord", "g", "forumLegacy", true},
		{"extra suffix forum", "discord", "g", "forumB", true},
		{"private channel excluded", "discord", "g", "priv", false},
		{"other guild", "discord", "g2", "forumA", false},
		{"other platform", "feishu", "g", "forumA", false},
		{"unknown channel", "discord", "g", "ordinary", false},
		{"unknown parent", "discord", "g", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, known := e.ResolveTaskForumReply(tc.platform, tc.guild, tc.channel, "new-thread")
			if known || (r != nil) != tc.want {
				t.Fatalf("ResolveTaskForumReply = %+v, %v; want in forum %v, known false", r, known, tc.want)
			}
		})
	}
}
