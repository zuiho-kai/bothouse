package core

import (
	"context"
	"encoding/json"
	"os"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/core/team"
)

func readForumTestState(t *testing.T, e *Engine) taskForumState {
	t.Helper()
	raw, err := os.ReadFile(e.taskForumPath())
	if err != nil {
		t.Fatal(err)
	}
	var state taskForumState
	if err = json.Unmarshal(raw, &state); err != nil {
		t.Fatal(err)
	}
	return state
}

func categoryTestRows(chats ...string) string {
	rows := ""
	for i, chat := range chats {
		rows += `{"id":` + strconv.Itoa(i+1) + `,"what":"类别任务","status":"在做","chat":"discord:` + chat + `","paused":"11-15 00:00","pause_why":"等待用户：选 A 或 B"}` + "\n"
	}
	return rows
}

func TestTaskForumCategorySharingIsolationAndConcurrentRestart(t *testing.T) {
	e, p, dir := forumRoutingEngine(t)
	p.scopes = map[string]TaskForum{
		"111": {ID: "forumA", GuildID: "g1", CategoryID: "A"},
		"112": {ID: "forumA", GuildID: "g1", CategoryID: "A"},
		"222": {ID: "forumB", GuildID: "g1", CategoryID: "B"},
	}
	writeTaskBoard(t, dir, team.TaskBoardFile, categoryTestRows("111", "112", "222"))
	var runs sync.WaitGroup
	for range []string{"first", "concurrent"} {
		runs.Add(1)
		go func() { defer runs.Done(); e.syncTaskForum() }()
	}
	runs.Wait()
	s := readForumTestState(t, e)
	if p.opens != 3 || p.ensures != 2 || len(s.Forums) != 2 {
		t.Fatalf("opens=%d ensures=%d forums=%+v", p.opens, p.ensures, s.Forums)
	}
	if s.Posts["1"].Forum != "forumA" || s.Posts["2"].Forum != "forumA" || s.Posts["3"].Forum != "forumB" {
		t.Fatalf("wrong placement: %+v", s.Posts)
	}
	for _, tc := range []struct{ chat, count, forum string }{{"111", "2", "forumA"}, {"112", "2", "forumA"}, {"222", "1", "forumB"}} {
		summary := e.taskForumWaitingSummary("discord:"+tc.chat, time.Now())
		if !strings.Contains(summary, "等你拍板 "+tc.count+" 件") || !strings.Contains(summary, "/g1/"+tc.forum) {
			t.Fatal(summary)
		}
	}
	for id, post := range s.Posts {
		r, known := e.ResolveTaskForumReply("discord", "g1", post.Forum, post.Thread)
		if !known || r == nil || strconv.Itoa(r.Board) != id || r.Chat != post.Chat {
			t.Fatalf("reply %s: %+v %v", id, r, known)
		}
		if _, known := e.ResolveTaskForumReply("discord", "g1", "unmanaged", post.Thread); known {
			t.Fatal("wrong parent accepted")
		}
	}
	// Restart the mapping runtime against the same persisted file. No new posts.
	taskForumRuntimes.Delete(dir)
	e.syncTaskForum()
	if p.opens != 3 {
		t.Fatalf("restart duplicated posts: %d", p.opens)
	}
}

func TestTaskForumUncategorizedNoticeAndRecovery(t *testing.T) {
	e, p, dir := forumRoutingEngine(t)
	p.scopes = map[string]TaskForum{"111": {GuildID: "g1"}}
	rows := categoryTestRows("111", "111")
	writeTaskBoard(t, dir, team.TaskBoardFile, rows)
	e.syncTaskForum()
	e.syncTaskForum()
	if p.opens != 0 || p.ensures != 0 || len(p.getSent()) != 1 {
		t.Fatalf("uncategorized: opens=%d ensures=%d notices=%v", p.opens, p.ensures, p.getSent())
	}
	if !strings.Contains(p.getSent()[0], "先") && !strings.Contains(p.getSent()[0], "频道设置") {
		t.Fatal(p.getSent())
	}
	raw, _ := os.ReadFile(dir + "/" + team.TaskBoardFile)
	if string(raw) != rows {
		t.Fatal("uncategorized task board changed")
	}
	taskForumRuntimes.Delete(dir)
	e.syncTaskForum()
	if len(p.getSent()) != 1 {
		t.Fatal("restart repeated category notice")
	}
	p.scopes["111"] = TaskForum{ID: "forumA", GuildID: "g1", CategoryID: "A"}
	e.taskForumRT().failedOpen = nil // the failed chat's wait is over
	e.syncTaskForum()
	if p.opens != 2 || readForumTestState(t, e).CategoryNotices["discord:111"] {
		t.Fatal("classification did not resume pending posts")
	}
}

func TestTaskForumMovedChatPreservesOldPostAndSource(t *testing.T) {
	e, p, dir := forumRoutingEngine(t)
	p.scopes = map[string]TaskForum{"111": {ID: "forumA", GuildID: "g1", CategoryID: "A"}, "112": {ID: "forumA", GuildID: "g1", CategoryID: "A"}}
	writeTaskBoard(t, dir, team.TaskBoardFile, categoryTestRows("111"))
	e.syncTaskForum()
	old := *readForumTestState(t, e).Posts["1"]
	p.scopes["111"] = TaskForum{ID: "forumB", GuildID: "g1", CategoryID: "B"}
	writeTaskBoard(t, dir, team.TaskBoardFile, categoryTestRows("111", "111"))
	e.syncTaskForum()
	s := readForumTestState(t, e)
	if s.Posts["1"].Thread != old.Thread || s.Posts["1"].Forum != "forumA" || s.Posts["2"].Forum != "forumB" || p.opens != 2 {
		t.Fatal("chat move relocated old task")
	}
	for _, chat := range []string{"111", "112"} {
		if summary := e.taskForumWaitingSummary("discord:"+chat, time.Now()); !strings.Contains(summary, "等你拍板 1 件") {
			t.Fatal(summary)
		}
	}
	// Released/relocated board placement must not replace the saved source chat.
	writeTaskBoard(t, dir, team.TaskBoardFile, categoryTestRows("changed", "111"))
	r, known := e.ResolveTaskForumReply("discord", "g1", "forumA", old.Thread)
	if !known || r == nil || r.Chat != "discord:111" {
		t.Fatalf("source drift: %+v", r)
	}
	msg := &Message{TaskForum: r, ReplyCtx: "forumA-receipt", Mentioned: true}
	if !e.prepareTaskForumReply(p, msg) || msg.SessionKey != "discord:111" || msg.ReplyCtx != "forumA-receipt" {
		t.Fatalf("prepared route: %+v", msg)
	}
	// The stable saved source also survives a board row with no current placement.
	writeTaskBoard(t, dir, team.TaskBoardFile, `{"id":1,"what":"类别任务","status":"在做"}`+"\n")
	r, _ = e.ResolveTaskForumReply("discord", "g1", "forumA", old.Thread)
	msg = &Message{TaskForum: r, ReplyCtx: "forumA-receipt", Mentioned: true}
	if r == nil || !e.prepareTaskForumReply(p, msg) || msg.SessionKey != "discord:111" {
		t.Fatalf("saved source rejected after placement cleared: %+v", msg)
	}
	writeTaskBoard(t, dir, team.TaskBoardFile, categoryTestRows("changed", "111"))
	// Removing the source category does not make the old post unusable.
	p.scopes["111"] = TaskForum{GuildID: "g1"}
	e.syncTaskForum()
	if p.opens != 2 || readForumTestState(t, e).Posts["1"].Forum != "forumA" {
		t.Fatal("old post lost after unclassification")
	}
}

func TestTaskForumDeletedPostParentAfterRestart(t *testing.T) {
	e, p, dir := forumRoutingEngine(t)
	writeTaskBoard(t, dir, team.TaskBoardFile, categoryTestRows("111"))
	e.syncTaskForum()
	old := readForumTestState(t, e).Posts["1"].Thread
	p.mu.Lock()
	delete(p.posts, old)
	p.mu.Unlock()
	taskForumRuntimes.Delete(dir)
	e.syncTaskForum()
	if readForumTestState(t, e).Posts["1"] != nil {
		t.Fatal("confirmed deletion left stale post identity after parent lookup")
	}
	e.syncTaskForum()
	if post := readForumTestState(t, e).Posts["1"]; post == nil || post.Thread == old || p.opens != 2 {
		t.Fatal("explicit-deletion recovery did not recreate on the next sync")
	}
}

func TestTaskForumLegacyMapKeepsOriginalForumAndArchive(t *testing.T) {
	e, p, dir := forumRoutingEngine(t)
	writeTaskBoard(t, dir, team.TaskBoardFile, categoryTestRows("111"))
	e.syncTaskForum()
	s := readForumTestState(t, e)
	post := s.Posts["1"]
	// Serialize the exact old format: server key, post without forum/source fields.
	f := s.Forums["discord:g1:cat1"]
	f.CategoryID = ""
	s.Forums = map[string]TaskForum{"discord:g1": f}
	s.Chats["discord:111"] = "discord:g1"
	post.Forum, post.Chat = "", ""
	raw, _ := json.Marshal(s)
	if err := os.WriteFile(e.taskForumPath(), raw, 0o600); err != nil {
		t.Fatal(err)
	}
	taskForumRuntimes.Delete(dir)
	// Source now belongs elsewhere, but the old post stays in forum1.
	p.scopes = map[string]TaskForum{"111": {ID: "forumB", GuildID: "g1", CategoryID: "B"}}
	e.syncTaskForum()
	got := readForumTestState(t, e)
	if p.opens != 1 || got.Posts["1"].Forum != "forum1" || got.Posts["1"].Chat != "discord:111" || got.Forums["discord:g1"].ID != "forum1" {
		t.Fatalf("legacy mapping replaced: %+v", got)
	}
	r, known := e.ResolveTaskForumReply("discord", "g1", "forum1", post.Thread)
	if !known || r == nil || r.Chat != "discord:111" {
		t.Fatal("legacy post no longer replies")
	}
	rt := e.taskForumRT()
	rt.mu.Lock()
	state := e.taskForumLoadLocked()
	archived := e.taskForumArchiveLocked(state, teamTaskBoardItem{ID: 1}, state.Posts["1"], time.Now())
	rt.mu.Unlock()
	if !archived || !p.post(post.Thread).archived {
		t.Fatal("legacy post did not archive")
	}
}

type missingSourceForumPlatform struct {
	*forumRoutingPlatform
}

func (p *missingSourceForumPlatform) TaskForumScope(ctx context.Context, chat string) (TaskForum, error) {
	if chat == "111" {
		return TaskForum{}, errForumGone
	}
	return p.forumRoutingPlatform.TaskForumScope(ctx, chat)
}

func TestTaskForumLegacyWaitingSummaryUsesSavedSourceCategory(t *testing.T) {
	for _, savedForum := range []string{"", "legacy"} {
		t.Run("savedForum="+savedForum, func(t *testing.T) {
			e, p, dir := forumRoutingEngine(t)
			p.scopes = map[string]TaskForum{
				"111": {ID: "forumA", GuildID: "g1", CategoryID: "A"},
				"112": {ID: "forumA", GuildID: "g1", CategoryID: "A"},
				"222": {ID: "forumB", GuildID: "g1", CategoryID: "B"},
			}
			// The board's current placement differs from the legacy post's saved source.
			writeTaskBoard(t, dir, team.TaskBoardFile, categoryTestRows("222", "112", "222"))
			legacy := &taskForumPostState{Platform: "discord", Guild: "g1", Forum: savedForum, Chat: "discord:111", Thread: "old-post"}
			state := taskForumState{
				Chats: map[string]string{"discord:111": "discord:g1:A"},
				Forums: map[string]TaskForum{
					"discord:g1":   {ID: "legacy", GuildID: "g1"},
					"discord:g1:A": p.scopes["111"],
					"discord:g1:B": p.scopes["222"],
				},
				Posts: map[string]*taskForumPostState{
					"1": legacy,
					"2": {Platform: "discord", Guild: "g1", Forum: "forumA", Chat: "discord:112", Thread: "new-A"},
					"3": {Platform: "discord", Guild: "g1", Forum: "forumB", Chat: "discord:222", Thread: "new-B"},
				},
			}
			raw, err := json.Marshal(state)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(e.taskForumPath(), raw, 0o600); err != nil {
				t.Fatal(err)
			}
			oldURL := taskForumURL(legacy)
			for _, chat := range []string{"111", "112"} {
				summary := e.taskForumWaitingSummary("discord:"+chat, time.Now())
				if !strings.Contains(summary, "等你拍板 2 件") || strings.Count(summary, oldURL) != 1 || !strings.Contains(summary, "/g1/forumA") {
					t.Fatalf("legacy task missing or duplicated in source category: %s", summary)
				}
			}
			summary := e.taskForumWaitingSummary("discord:222", time.Now())
			if !strings.Contains(summary, "等你拍板 1 件") || strings.Contains(summary, oldURL) {
				t.Fatalf("legacy task leaked to another category: %s", summary)
			}
			// Exercise the existing hourly-roundup entry, including its unrelated review item.
			now := time.Now()
			returned := now.Add(-time.Hour).UTC().Format(time.RFC3339Nano)
			writeTaskBoard(t, dir, team.TaskBoardFile, categoryTestRows("222", "112", "222")+`{"id":4,"what":"保留原收口事项","status":"已交回待验收","chat":"discord:112","reviewer":"lead","returned_at":"`+returned+`"}`+"\n")
			at, _ := time.Parse(time.RFC3339Nano, returned)
			job := &TimerJob{SessionKey: "discord:112", TaskReview: &taskReviewRef{Stage: "roundup", Hour: now, Items: []taskReviewRef{{Board: 4, ReturnedAt: at}}}}
			prepared, err := e.prepareTaskReview(job, now)
			if err != nil || prepared == nil {
				t.Fatalf("prepare existing roundup: %v %v", prepared, err)
			}
			if !strings.Contains(prepared.Prompt, "保留原收口事项") || !strings.Contains(prepared.Prompt, "等你拍板 2 件") || strings.Count(prepared.Prompt, oldURL) != 1 {
				t.Fatal(prepared.Prompt)
			}
			t.Logf("roundup source category: 2 waiting tasks, legacy original post linked exactly once; other category: 1 task, no legacy link")
			// Gateway discovery, not the persisted scope cache, determines the legacy category.
			p.scopes["111"] = p.scopes["222"]
			summary = e.taskForumWaitingSummary("discord:112", time.Now())
			if !strings.Contains(summary, "等你拍板 1 件") || strings.Contains(summary, oldURL) {
				t.Fatalf("moved legacy source stayed in old category: %s", summary)
			}
			summary = e.taskForumWaitingSummary("discord:222", time.Now())
			if !strings.Contains(summary, "等你拍板 2 件") || strings.Count(summary, oldURL) != 1 {
				t.Fatalf("moved legacy source not counted once: %s", summary)
			}
			p.scopes["111"] = p.scopes["112"]
			// An existing legacy post needs no newly created category forum to be counted.
			delete(state.Forums, "discord:g1:A")
			delete(state.Posts, "2")
			writeTaskBoard(t, dir, team.TaskBoardFile, categoryTestRows("222"))
			raw, _ = json.Marshal(state)
			if err := os.WriteFile(e.taskForumPath(), raw, 0o600); err != nil {
				t.Fatal(err)
			}
			summary = e.taskForumWaitingSummary("discord:112", time.Now())
			if !strings.Contains(summary, "等你拍板 1 件") || strings.Count(summary, oldURL) != 1 {
				t.Fatalf("legacy-only summary missing: %s", summary)
			}
			// Current category discovery wins over a stale saved scope. No fallback category.
			p.scopes["111"] = TaskForum{GuildID: "g1"}
			if summary := e.taskForumWaitingSummary("discord:112", time.Now()); summary != "" {
				t.Fatalf("uncategorized source counted: %s", summary)
			}
			e.platforms = []Platform{&missingSourceForumPlatform{p}}
			if summary := e.taskForumWaitingSummary("discord:112", time.Now()); summary != "" {
				t.Fatalf("deleted source counted: %s", summary)
			}
			after, err := os.ReadFile(e.taskForumPath())
			if err != nil || string(after) != string(raw) || legacy.Chat != "discord:111" || taskForumURL(legacy) != oldURL || p.opens != 0 || p.ensures != 0 {
				t.Fatal("summary changed legacy identity or created a forum/post")
			}
		})
	}
}

// Each private channel's posts live in that channel (user 11-24), so two private channels of one
// category must not share the forum the state remembers for a scope.
func TestTaskForumPrivateChannelsHaveOwnScope(t *testing.T) {
	a := taskForumScopeKey(TaskForum{GuildID: "g", CategoryID: "C", Channel: "a"}, "discord")
	b := taskForumScopeKey(TaskForum{GuildID: "g", CategoryID: "C", Channel: "b"}, "discord")
	cat := taskForumScopeKey(TaskForum{GuildID: "g", CategoryID: "C"}, "discord")
	if a == b || a == cat || cat != "discord:g:C" {
		t.Fatalf("scopes a=%s b=%s category=%s", a, b, cat)
	}
}

func TestTaskForumPrivateChatTransitionPreservesOldThreadAndRoutesNewToForum(t *testing.T) {
	e, p, dir := forumRoutingEngine(t)
	// Initially the private chat falls back to channel-thread scope (Channel != "").
	p.scopes = map[string]TaskForum{
		"priv": {ID: "priv", GuildID: "g1", CategoryID: "C", Channel: "priv"},
	}
	writeTaskBoard(t, dir, team.TaskBoardFile, categoryTestRows("priv"))
	e.syncTaskForum()
	before := readForumTestState(t, e)
	oldPost := before.Posts["1"]
	if oldPost == nil || oldPost.Forum != "priv" || before.Chats["discord:priv"] != "discord:g1:C:priv" {
		t.Fatalf("unexpected initial channel-thread state: post=%+v chats=%+v", oldPost, before.Chats)
	}

	// Once a matching private category forum exists, scope switches to the private category forum.
	p.scopes["priv"] = TaskForum{ID: "priv-forum", GuildID: "g1", CategoryID: "C", Private: true}
	writeTaskBoard(t, dir, team.TaskBoardFile, categoryTestRows("priv", "priv"))
	e.syncTaskForum()
	after := readForumTestState(t, e)
	if after.Posts["1"].Thread != oldPost.Thread || after.Posts["1"].Forum != "priv" {
		t.Fatalf("existing channel thread must stay untouched: before=%+v after=%+v", oldPost, after.Posts["1"])
	}
	if after.Posts["2"] == nil || after.Posts["2"].Forum != "priv-forum" {
		t.Fatalf("new task must open in private category forum: %+v", after.Posts["2"])
	}
	if after.Chats["discord:priv"] != "discord:g1:C:private:priv-forum" {
		t.Fatalf("chat scope cache not updated: %+v", after.Chats)
	}
	// Inbound replies work for both the old channel thread and the new private forum post.
	if r, ok := e.ResolveTaskForumReply("discord", "g1", "priv", after.Posts["1"].Thread); !ok || r == nil || r.Board != 1 || r.Chat != "discord:priv" {
		t.Fatalf("old thread reply failed: %+v ok=%v", r, ok)
	}
	if r, ok := e.ResolveTaskForumReply("discord", "g1", "priv-forum", after.Posts["2"].Thread); !ok || r == nil || r.Board != 2 || r.Chat != "discord:priv" {
		t.Fatalf("new forum post reply failed: %+v ok=%v", r, ok)
	}
}

type splitCategoryForumPlatform struct {
	*forumRoutingPlatform
	remembered []string
}

func (p *splitCategoryForumPlatform) TaskForumScope(ctx context.Context, chat string) (TaskForum, error) {
	if chat == "pub" {
		// Mirror real Discord TaskForumScope: public scope carries no forum ID.
		return TaskForum{GuildID: "g1", CategoryID: "C"}, nil
	}
	if chat == "priv" {
		return TaskForum{ID: "priv-forum", GuildID: "g1", CategoryID: "C", Private: true}, nil
	}
	return p.forumRoutingPlatform.TaskForumScope(ctx, chat)
}

func (p *splitCategoryForumPlatform) EnsureTaskForum(ctx context.Context, chat, remembered string, tags []string) (TaskForum, error) {
	p.mu.Lock()
	p.remembered = append(p.remembered, chat+":"+remembered)
	p.ensures++
	p.mu.Unlock()
	ids := map[string]string{}
	for _, t := range tags {
		ids[t] = "tag-" + t
	}
	if chat == "pub" {
		return TaskForum{ID: "pub-forum", GuildID: "g1", CategoryID: "C", Tags: ids}, nil
	}
	return TaskForum{ID: "priv-forum", GuildID: "g1", CategoryID: "C", Private: true, Tags: ids}, nil
}

func TestTaskForumPrivateAndPublicChannelsInSameCategoryDoNotShareCache(t *testing.T) {
	for _, order := range []struct {
		name   string
		first  string
		second string
	}{
		{name: "public_first_then_private", first: "pub", second: "priv"},
		{name: "private_first_then_public", first: "priv", second: "pub"},
	} {
		t.Run(order.name, func(t *testing.T) {
			e, base, dir := forumRoutingEngine(t)
			sp := &splitCategoryForumPlatform{forumRoutingPlatform: base}
			e.platforms = []Platform{sp}

			writeTaskBoard(t, dir, team.TaskBoardFile, categoryTestRows(order.first))
			e.syncTaskForum()
			writeTaskBoard(t, dir, team.TaskBoardFile, categoryTestRows(order.first, order.second))
			e.syncTaskForum()

			s := readForumTestState(t, e)
			wantFirst, wantSecond := "pub-forum", "priv-forum"
			if order.first == "priv" {
				wantFirst, wantSecond = "priv-forum", "pub-forum"
			}
			if s.Posts["1"].Forum != wantFirst || s.Posts["2"].Forum != wantSecond {
				t.Fatalf("cross-forum cache leak (%s): post1=%+v post2=%+v forums=%+v", order.name, s.Posts["1"], s.Posts["2"], s.Forums)
			}
			if s.Forums["discord:g1:C"].ID != "pub-forum" || s.Forums["discord:g1:C:private:priv-forum"].ID != "priv-forum" {
				t.Fatalf("scope keys collided: %+v", s.Forums)
			}
			// Restart and exercise TaskForumForPost on both posts, then open a third task in each channel.
			taskForumRuntimes.Delete(dir)
			writeTaskBoard(t, dir, team.TaskBoardFile, categoryTestRows(order.first, order.second, "priv", "pub"))
			e.syncTaskForum()
			after := readForumTestState(t, e)
			if after.Posts["3"].Forum != "priv-forum" || after.Posts["4"].Forum != "pub-forum" {
				t.Fatalf("post-restart routing leaked: post3=%+v post4=%+v", after.Posts["3"], after.Posts["4"])
			}
			// Verify private EnsureTaskForum received scope-pinned forum ID, never pub-forum.
			for _, rec := range sp.remembered {
				if strings.HasPrefix(rec, "priv:") && rec != "priv:priv-forum" {
					t.Fatalf("private EnsureTaskForum got wrong remembered ID: %v", sp.remembered)
				}
			}
		})
	}
}
