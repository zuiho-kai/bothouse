package core

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/core/team"
)

// #1549 用户 2026-11-13「如果你指定的那个角色没额度了，可以换别人，而不用你在这傻等」。
func quotaReassignFixture(t *testing.T) (map[string]*Engine, map[string]*inputTestAgent, map[string]*exitTestPlatform, *RelayManager) {
	t.Helper()
	dir := t.TempDir()
	engines := map[string]*Engine{}
	agents := map[string]*inputTestAgent{}
	platforms := map[string]*exitTestPlatform{}
	rm := NewRelayManager(dir)
	store, err := NewTimerStore(dir)
	if err != nil {
		t.Fatal(err)
	}
	ts := NewTimerScheduler(store)
	shown := map[string]string{"orange": "橘", "caihongmao": "彩虹猫", "longniang": "龙娘", "jingyu": "鲸鱼娘"}
	for _, name := range []string{"orange", "caihongmao", "longniang", "jingyu"} {
		as := &inputTestSession{events: make(chan Event, 32), prompts: make(chan string, 32), id: name}
		a := &inputTestAgent{session: as, requested: make(chan string, 32)}
		p := &exitTestPlatform{inputTestPlatform: inputTestPlatform{stubPlatformEngine: stubPlatformEngine{n: "discord"}}}
		e := NewEngine(name, &quotaTakeoverAgent{inputTestAgent: a, account: name}, []Platform{p}, "", LangChinese)
		e.dataDir = dir
		// Fixture teammates have a prior successful provider reply.
		e.recoverQuotaFor(e.quotaScopeFor(e.agent, modelOf(e.agent)))
		display := shown[name]
		e.displayName.Store(&display)
		e.team = &teamState{dir: filepath.Join(dir, "team"), name: name, inject: name == "orange", seen: map[string]*teamSession{}}
		os.MkdirAll(e.team.dir, 0700)
		e.SetRelayManager(rm)
		rm.RegisterEngine(name, e)
		e.SetTimerScheduler(ts)
		ts.RegisterEngine(name, e)
		e.markPlatformReady(p)
		engines[name], agents[name], platforms[name] = e, a, p
		t.Cleanup(func() { e.cancel(); e.Stop() })
	}
	t.Cleanup(ts.Stop)
	rm.Bind("discord", "chat", map[string]string{"orange": "橘", "caihongmao": "彩虹猫", "longniang": "龙娘", "jingyu": "鲸鱼娘"})
	if err := writeLeadSelectionFile(dir, "orange", "orange", time.Now()); err != nil {
		t.Fatal(err)
	}
	return engines, agents, platforms, rm
}

func quotaReassignCool(e *Engine, until time.Time) {
	e.observeQuotaEvent(Event{Type: EventError, Metadata: WithQuotaExhausted(nil, until.Format(time.RFC3339)), Error: errors.New("quota exhausted")}, "discord:chat", nil)
}

func quotaReassignMention(t *testing.T, e *Engine, p *exitTestPlatform, content string) string {
	t.Helper()
	s := e.sessions.GetOrCreateActive("discord:chat")
	if !s.TryLock() {
		t.Fatal("lock")
	}
	msg := &Message{SessionKey: "discord:chat", Platform: "discord", UserID: "lead-bot", UserName: "橘",
		Content: content, ReplyCtx: "rc", FromBot: true, Mentioned: true, MessageID: "m-1549"}
	e.processInteractiveMessageWith(p, msg, s, e.agent, e.sessions, "k", "", "")
	return strings.Join(p.sentTo("rc"), "\n")
}

// #2868 用户 2026-12-11 20:24「死了应该脚本直接艾特回你就行了，谁艾特他，脚本艾特回谁」。
func TestQuotaDeadMentionAtsCallerBackWithOptions(t *testing.T) {
	engines, agents, platforms, _ := quotaReassignFixture(t)
	until := time.Now().Add(47 * time.Hour).Truncate(time.Second)
	quotaReassignCool(engines["caihongmao"], until)

	sent := quotaReassignMention(t, engines["caihongmao"], platforms["caihongmao"], "帮看一下 CowAgent 这个项目")
	t.Logf("频道里彩虹猫这一条：%s", sent)
	for _, want := range []string{"<@lead-bot> 彩虹猫 没额度", quotaCoolingWhen(until), "这句没送到她", "额度可用的：", "鲸鱼娘", "龙娘", "请重新派"} {
		if !strings.Contains(sent, want) {
			t.Fatalf("channel line lacks %q: %q", want, sent)
		}
	}
	if strings.Contains(sent, "本角色额度冷却至") || strings.Contains(sent, "改给") {
		t.Fatalf("channel line = %q", sent)
	}
	for _, name := range []string{"caihongmao", "longniang", "jingyu", "orange"} {
		select {
		case <-agents[name].requested:
			t.Fatalf("%s was started: the caller dispatches again, the bridge hands nothing on", name)
		default:
		}
	}
}

func TestQuotaReassignAllCoolingSaysEarliest(t *testing.T) {
	engines, agents, platforms, _ := quotaReassignFixture(t)
	until := time.Now().Add(47 * time.Hour).Truncate(time.Second)
	early := time.Now().Add(2 * time.Hour).Truncate(time.Second)
	quotaReassignCool(engines["caihongmao"], until)
	quotaReassignCool(engines["longniang"], early)
	quotaReassignCool(engines["jingyu"], until)

	sent := quotaReassignMention(t, engines["caihongmao"], platforms["caihongmao"], "帮看一下 CowAgent 这个项目")
	t.Logf("频道里彩虹猫这一条：%s", sent)
	if !strings.Contains(sent, "已知冷却最早到") || !strings.Contains(sent, quotaCoolingWhen(early)) {
		t.Fatalf("channel line = %q", sent)
	}
	for _, name := range []string{"caihongmao", "longniang", "jingyu", "orange"} {
		select {
		case <-agents[name].requested:
			t.Fatalf("%s was woken", name)
		default:
		}
	}
}

func TestQuotaReassignTaskRelayMovesTarget(t *testing.T) {
	engines, agents, platforms, rm := quotaReassignFixture(t)
	until := time.Now().Add(47 * time.Hour).Truncate(time.Second)
	quotaReassignCool(engines["caihongmao"], until)

	done := make(chan error, 1)
	var resp *RelayResponse
	go func() {
		var err error
		resp, err = rm.Send(context.Background(), RelayRequest{From: "orange", To: "caihongmao", SessionKey: "discord:chat", Message: "查一下 CowAgent"})
		done <- err
	}()
	prompt := inputPrompt(t, agents["jingyu"])
	if !strings.Contains(prompt, "CowAgent") {
		t.Fatalf("teammate prompt = %q", prompt)
	}
	inputDone(agents["jingyu"], "查好了")
	if err := <-done; err != nil {
		t.Fatalf("relay err=%v", err)
	}
	notice := strings.Join(platforms["orange"].sentTo("discord:chat"), "\n")
	t.Logf("频道里改派说明：%s；回复：%+v", notice, resp)
	if !strings.Contains(notice, "彩虹猫 没额度（额度冷却到") || !strings.Contains(notice, "这件改给 鲸鱼娘") {
		t.Fatalf("notice = %q", notice)
	}
	select {
	case <-agents["caihongmao"].requested:
		t.Fatal("cooling role was woken")
	default:
	}
}

// #1592 2026-11-13 22:39：彩虹猫冷却，鲸鱼娘空着，桥却回「能换的队友都在冷却」——鲸鱼娘名下挂着
// 11-08 的主频道待办 #1243，挑人时被当成忙。用户「他冷却你要感知到，然后他换的，你这换个屁」。
func TestQuotaReassignStaleBoardTodoDoesNotBlock(t *testing.T) {
	engines, _, platforms, _ := quotaReassignFixture(t)
	until := time.Now().Add(34 * time.Hour).Truncate(time.Second)
	quotaReassignCool(engines["caihongmao"], until)
	quotaReassignCool(engines["longniang"], until)
	board := `{"id": 1243, "what": "纽约篇构思", "status": "待办：#1240 交完后开构思", "who": "鲸鱼娘", "ch": "chat", "sk": "discord:chat"}` + "\n"
	if err := os.WriteFile(filepath.Join(engines["jingyu"].team.dir, team.TaskBoardFile), []byte(board), 0o644); err != nil {
		t.Fatal(err)
	}

	sent := quotaReassignMention(t, engines["caihongmao"], platforms["caihongmao"], "帮查 B 站 AI 视频 UP 主的做片流程")
	t.Logf("频道里彩虹猫这一条：%s", sent)
	if !strings.Contains(sent, "额度可用的：鲸鱼娘") {
		t.Fatalf("channel line = %q", sent)
	}
}

// Only 彩虹猫 cools and the others are busy: the line says they are busy, not 「都在冷却」 with
// 彩虹猫's own deadline as everyone's earliest recovery.
func TestQuotaReassignOthersBusyIsNotAllCooling(t *testing.T) {
	engines, _, platforms, _ := quotaReassignFixture(t)
	until := time.Now().Add(34 * time.Hour).Truncate(time.Second)
	quotaReassignCool(engines["caihongmao"], until)
	for _, name := range []string{"longniang", "jingyu"} {
		s := engines[name].sessions.GetOrCreateActive("discord:chat")
		if !s.TryLock() {
			t.Fatal("lock")
		}
		t.Cleanup(s.Unlock)
	}

	sent := quotaReassignMention(t, engines["caihongmao"], platforms["caihongmao"], "帮查 B 站 AI 视频 UP 主的做片流程")
	t.Logf("频道里彩虹猫这一条：%s", sent)
	if strings.Contains(sent, "都在冷却") || !strings.Contains(sent, "暂无已确认可接手的队友") {
		t.Fatalf("channel line = %q", sent)
	}
}

// #2868 (2026-12-11): Grok's 402 gives no reset time, so the record is "exhausted" with no
// deadline. The deadline-only checks let a teammate's @ start the role (it died on the same 402)
// and let the task relay and a workspace claim through.
func quotaReassignExhaust(e *Engine) {
	e.recordQuotaProbeFor(e.admissionQuotaScope(e.agent, "discord:chat"), "exhausted")
	e.quotaUpdates.Wait()
}

func TestQuotaExhaustedNoDeadlineMentionAtsCallerBack(t *testing.T) {
	engines, agents, platforms, _ := quotaReassignFixture(t)
	quotaReassignExhaust(engines["caihongmao"])
	if !engines["caihongmao"].quotaCoolingFor(engines["caihongmao"].admissionQuotaScope(engines["caihongmao"].agent, "discord:chat")).IsZero() {
		t.Fatal("setup: the record must have no deadline")
	}

	sent := quotaReassignMention(t, engines["caihongmao"], platforms["caihongmao"], "帮看一下 CowAgent 这个项目")
	t.Logf("频道里彩虹猫这一条：%s", sent)
	for _, want := range []string{"<@lead-bot> 彩虹猫 没额度", "恢复时间拿不到", "这句没送到她", "额度可用的：", "鲸鱼娘", "龙娘", "请重新派"} {
		if !strings.Contains(sent, want) {
			t.Fatalf("channel line lacks %q: %q", want, sent)
		}
	}
	for _, name := range []string{"caihongmao", "longniang", "jingyu", "orange"} {
		select {
		case <-agents[name].requested:
			t.Fatalf("%s was started by a call to a role with no quota", name)
		default:
		}
	}
}

// The call that finds out: the role is not known to be out of quota (the first refusal, or a
// record a failed usage query turned to "unknown"), so a teammate's @ starts it and the turn dies
// on the provider's refusal. The role's own notice then carries the same @ back to the caller.
func TestQuotaDiedOnBotCallAtsCallerBack(t *testing.T) {
	engines, agents, platforms, _ := quotaReassignFixture(t)
	go func() {
		<-agents["caihongmao"].session.prompts
		agents["caihongmao"].session.events <- Event{Type: EventError, Metadata: WithQuotaExhausted(nil, ""), Error: errors.New("quota exhausted")}
	}()
	sent := quotaReassignMention(t, engines["caihongmao"], platforms["caihongmao"], "帮看一下 CowAgent 这个项目")
	t.Logf("频道里彩虹猫这一条：%s", sent)
	for _, want := range []string{"额度已用完", "<@lead-bot> 彩虹猫 没额度", "这句没送到她", "额度可用的：", "鲸鱼娘", "请重新派"} {
		if !strings.Contains(sent, want) {
			t.Fatalf("channel line lacks %q: %q", want, sent)
		}
	}
}

func TestQuotaExhaustedNoDeadlineNobodyFreeSaysSo(t *testing.T) {
	engines, agents, platforms, _ := quotaReassignFixture(t)
	for _, name := range []string{"caihongmao", "longniang", "jingyu"} {
		quotaReassignExhaust(engines[name])
	}
	sent := quotaReassignMention(t, engines["caihongmao"], platforms["caihongmao"], "帮看一下")
	if !strings.Contains(sent, "<@lead-bot> ") || !strings.Contains(sent, "这句没送到她") || !strings.Contains(sent, "没换成人") || !strings.Contains(sent, "请重新派") {
		t.Fatalf("channel line = %q", sent)
	}
	select {
	case <-agents["caihongmao"].requested:
		t.Fatal("exhausted role was started")
	default:
	}
}

func TestQuotaExhaustedNoDeadlineTaskRelayMovesTarget(t *testing.T) {
	engines, _, _, rm := quotaReassignFixture(t)
	for _, name := range []string{"caihongmao", "longniang", "jingyu"} {
		quotaReassignExhaust(engines[name])
	}
	_, err := rm.Send(context.Background(), RelayRequest{From: "orange", To: "caihongmao", SessionKey: "discord:chat", Message: "查一下"})
	if err == nil || !strings.Contains(err.Error(), "has no quota") || !strings.Contains(err.Error(), "恢复时间拿不到") {
		t.Fatalf("Send() error = %v, want the no-quota refusal", err)
	}
}

func TestTeamQuotaBlockEveryRoleAndAgainOnChange(t *testing.T) {
	engines, _, _, _ := quotaReassignFixture(t)
	dir := engines["longniang"].team.dir
	now := time.Now()
	writeTeamFile(t, dir, teamFile{Project: "caihongmao", Name: "彩虹猫", Updated: now, QuotaStatus: "exhausted"})
	writeTeamFile(t, dir, teamFile{Project: "jingyu", Name: "鲸鱼娘", Updated: now, QuotaStatus: "available"})

	e := engines["longniang"]                       // not the primary role
	s := e.sessions.GetOrCreateActive("discord:ws") // any chat, a workspace too
	first := e.injectBlock(s, teamQuotaBlockName, teamQuotaBlock(e, s))
	if !strings.Contains(first, "彩虹猫：额度耗尽，恢复时间拿不到") || strings.Contains(first, "鲸鱼娘") {
		t.Fatalf("block = %q", first)
	}
	if again := e.injectBlock(s, teamQuotaBlockName, teamQuotaBlock(e, s)); again != "" {
		t.Fatalf("unchanged list was resent: %q", again)
	}
	until := now.Add(3 * time.Hour)
	writeTeamFile(t, dir, teamFile{Project: "jingyu", Name: "鲸鱼娘", Updated: now, CoolingUntil: until, QuotaStatus: "exhausted"})
	changed := e.injectBlock(s, teamQuotaBlockName, teamQuotaBlock(e, s))
	if !strings.Contains(changed, "鲸鱼娘：额度冷却到 "+until.Local().Format("01-02 15:04")) {
		t.Fatalf("changed list = %q", changed)
	}
	writeTeamFile(t, dir, teamFile{Project: "caihongmao", Name: "彩虹猫", Updated: now, QuotaStatus: "available"})
	writeTeamFile(t, dir, teamFile{Project: "jingyu", Name: "鲸鱼娘", Updated: now, QuotaStatus: "available"})
	if back := e.injectBlock(s, teamQuotaBlockName, teamQuotaBlock(e, s)); !strings.Contains(back, "可以照常派活") {
		t.Fatalf("recovery line = %q", back)
	}
	fresh := e.sessions.GetOrCreateActive("discord:other")
	if got := teamQuotaBlock(e, fresh); got != "" {
		t.Fatalf("a context that never saw the list got %q", got)
	}
}

// #2868: the two jobs handed to grok at 10:08 and 10:09 on 12-11 stayed with it all day, because
// quotaTick returned before the transfer when the exhaustion had no reset time.
func TestQuotaExhaustedNoDeadlineHeldWorkGoesToTeammate(t *testing.T) {
	engines, _, _, _ := quotaReassignFixture(t)
	src := engines["caihongmao"]
	at := time.Now().Add(-time.Hour)
	teamWorkspaceStore.mu.Lock()
	st := testLoadTeamWorkspacesLocked(teamWorkspacePath(src.dataDir))
	st.Handoffs = map[string][]TeamHandoff{"discord:chat": {{Chat: "discord:chat", At: at, Owner: "caihongmao", Title: "查一件事"}}}
	err := saveTeamWorkspacesLocked(teamWorkspacePath(src.dataDir), st)
	teamWorkspaceStore.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	if len(src.quotaWorkItems()) == 0 {
		t.Fatal("setup: the role holds no work")
	}
	quotaReassignExhaust(src)
	src.quotaTick(time.Now())
	src.quotaMu.Lock()
	var to []string
	for _, tr := range src.quotaState.Transfers {
		to = append(to, tr.To)
	}
	src.quotaMu.Unlock()
	if len(to) != 1 || (to[0] != "jingyu" && to[0] != "longniang") {
		t.Fatalf("held work was not handed to a free teammate: transfers to %v", to)
	}
}
