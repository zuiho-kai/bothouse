package core

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/chenhg5/cc-connect/core/team"
)

type exitSent struct{ rc, text string }

type exitTestPlatform struct {
	inputTestPlatform
	mu  sync.Mutex
	out []exitSent
}

func (p *exitTestPlatform) Send(_ context.Context, rc any, content string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	s, _ := rc.(string)
	p.out = append(p.out, exitSent{s, content})
	return nil
}
func (p *exitTestPlatform) Reply(ctx context.Context, rc any, content string) error {
	return p.Send(ctx, rc, content)
}
func (p *exitTestPlatform) sentTo(rc string) []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	var out []string
	for _, s := range p.out {
		if s.rc == rc {
			out = append(out, s.text)
		}
	}
	return out
}

type mapParent map[string]string

func (m mapParent) WorkspaceParent(id string) (string, bool) { p, ok := m[id]; return p, ok }

const (
	exitWSKey   = "discord:ws1:u1"
	exitChatKey = "discord:chat1:u1"
)

func exitFixture(t *testing.T, parents WorkspaceParentResolver) (*Engine, *inputTestAgent, *exitTestPlatform) {
	t.Helper()
	resetTeamTurns(t)
	as := &inputTestSession{events: make(chan Event, 32), prompts: make(chan string, 32), id: "t1"}
	ag := &inputTestAgent{session: as, requested: make(chan string, 32)}
	p := &exitTestPlatform{inputTestPlatform: inputTestPlatform{stubPlatformEngine: stubPlatformEngine{n: "discord"}}}
	e := NewEngine("orange", ag, []Platform{p}, "", LangEnglish)
	e.dataDir = t.TempDir()
	if parents != nil {
		e.SetWorkspaceParentResolver(parents)
	}
	t.Cleanup(func() { e.cancel(); _ = e.Stop() })
	return e, ag, p
}

// exitBoardItem puts item id on the team board: a workspace [report]/[ask] names it on its first
// line, `[report] #<id> <sentence>`, or goes back to the workspace (00014526).
func exitBoardItem(t *testing.T, e *Engine, id int, what string) {
	t.Helper()
	if e.team == nil {
		e.SetTeam(t.TempDir(), "橘", false)
	}
	f, err := os.OpenFile(filepath.Join(e.team.dir, team.TaskBoardFile), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	// the task's owner chat (taskOwnerChat, #2010): the chat that owns the fixture's workspace
	chat := ""
	e.teamExit.mu.Lock()
	r := e.teamExit.resolver
	e.teamExit.mu.Unlock()
	if r != nil {
		for _, k := range []string{exitWSKey, teamChatKey(exitWSKey), teamChannelID(exitWSKey)} {
			if parent, ok := r.WorkspaceParent(k); ok && parent != "" {
				chat = teamChatKey(parent)
				if !strings.Contains(parent, ":") {
					chat = "discord:" + parent
				}
				break
			}
		}
	}
	if chat == "" {
		chat = teamChatKey(exitChatKey)
	}
	exitBoardItemChat(t, e, id, what, chat)
}

// exitBoardItemChat adds board item id owned by chat ("<platform>:<id>").
func exitBoardItemChat(t *testing.T, e *Engine, id int, what, chat string) {
	t.Helper()
	if e.team == nil {
		e.SetTeam(t.TempDir(), "橘", false)
	}
	f, err := os.OpenFile(filepath.Join(e.team.dir, team.TaskBoardFile), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := fmt.Fprintf(f, "{\"id\":%d,\"what\":%q,\"status\":\"在做\",\"who\":\"橘\",\"chat\":%q}\n", id, what, chat); err != nil {
		t.Fatal(err)
	}
}

func exitSay(e *Engine, p Platform, key, channel, content string) {
	e.ReceiveMessage(p, &Message{SessionKey: key, Platform: "discord", ChannelID: channel, MessageID: content, UserID: "human", UserName: "瑞凤", Content: content, Mentioned: true, ReplyCtx: key})
}

func TestTeamModeRulesOnTaskTurn(t *testing.T) {
	e, a, p := exitFixture(t, nil)
	addTeamPeer(t, e, "橘", false)
	exitBoardItemChat(t, e, 42, "本频道任务", teamChatKey(exitWSKey))
	exitSay(e, p, exitWSKey, "ws1", "开始 #42")
	prompt := inputPrompt(t, a)
	for _, want := range []string{"[团队模式规矩", "聊天频道要保持畅通", "预计超过 10 分钟", "谁接活谁这一轮写任务文件", "对真人主聊天用自然人话沟通", "跑 `th give --notes <文件> --short 活名 \"<一句话任务>\"`", "不算开子 agent", "叫你派活给队友：最终回复里 @ 她，首行不写【接】", "只做一件活，没空的就新开", "多步骤自己做的活先开公开任务卡", "同团队同平台成员", "在新频道默认可派", "团队外成员才请用户发", "`/bind <队友项目名>`", "机器人自己发的 /bind 不生效", "拿不准的设定", "主角色拿不准也一样", "写的人不验收自己的活", "派活方式：混合", "th ask --id <编号> --file", "th back --id", "参照实现、底分支写在交活的地方", "「无（新建）」", "填 ref、base", "改公共接口的那份先合", "每 10 分钟前推一次半成品分支", "th ask）先到主角色", "th say <编号>", "方向、花钱、需要用户看的成品、权限确认", "在发布包上验", "审稿分大小", "小修自动检查过就合", "非作者一轮扫全，小问题顺手修（追加新提交、禁覆盖）后身份互换原作者核增量放行（禁自审）", "先跑 core 测试", "在用户实际入口走一遍", "整点只做发版、重启和真实入口验证", "真实配置的副本（去掉密钥）", "回到改前配置"} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("team rules missing %q in %q", want, prompt)
		}
	}
	inputDone(a, "ok")
}

func TestWorkspaceReportForwardsOnly(t *testing.T) {
	e, a, p := exitFixture(t, mapParent{"ws1": "chat1"})
	// A text report waits for the chat lead's acceptance before the user sees it.
	e.SetTeam(t.TempDir(), "橘", true)
	e.platformReady = map[Platform]bool{p: true}
	store, err := NewTimerStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	e.timerScheduler = NewTimerScheduler(store)
	exitBoardItem(t, e, 7, "第一阶段")
	exitSay(e, p, exitWSKey, "ws1", "开工")
	inputPrompt(t, a)
	inputDone(a, "[report] #7 背景：你让我做这件事。\n第一阶段做完\n要你做的：没有。\n给你的：无\n我加的：无\n入口自验：在聊天频道发了一条\n```\nsent ok\n```")
	exitByCommand(t, e, exitWSKey, "[report] #7 背景：你让我做这件事。\n第一阶段做完\n要你做的：没有。\n给你的：无\n我加的：无\n入口自验：在聊天频道发了一条\n```\nsent ok\n```")
	inputWait(t, func() bool { return e.heldReportFor(7) != nil })
	if got := p.sentTo("discord:chat1"); len(got) != 0 {
		t.Fatalf("held report reached the chat before the lead passed it: %q", got)
	}
	if err := e.deliverHeldReport(e.heldReportFor(7).Key, "逐条：第一阶段做完，已核", false); err != nil {
		t.Fatal(err)
	}
	inputWait(t, func() bool { return len(p.sentTo("discord:chat1")) == 1 })
	fwd := p.sentTo("discord:chat1")[0]
	if fwd != "③做完【第一阶段】第一阶段做完（验收通过）" || askRef.MatchString(fwd) {
		t.Fatalf("report forward = %q", fwd)
	}
	if n := len(e.teamExit.asks); n != 0 {
		t.Fatalf("report recorded %d asks", n)
	}
}

func TestNoParentNoForward(t *testing.T) {
	e, a, p := exitFixture(t, nil) // default resolver: no recorded workspace, exit off
	exitSay(e, p, exitWSKey, "ws1", "开工")
	inputPrompt(t, a)
	inputDone(a, "[ask]\n问一下")
	inputWait(t, func() bool { return len(p.sentTo(exitWSKey)) == 1 })
	if len(p.out) != 1 {
		t.Fatalf("forwarded without a parent: %+v", p.out)
	}
}

// The default resolver is the engine itself: a workspace recorded by block D
// forwards without any SetWorkspaceParentResolver call (PR #138 review 1).
func TestWorkspaceExitDefaultResolverUsesRecordedWorkspaces(t *testing.T) {
	e, a, p := exitFixture(t, nil)
	teamWorkspaceStore.mu.Lock()
	err := saveTeamWorkspacesLocked(teamWorkspacePath(e.dataDir), &teamWorkspaceState{Parents: map[string][]TeamWorkspace{
		"discord:chat1": {{Name: "工作区1", ID: "ws1"}},
	}, Version: teamWorkspaceStateVersion})
	teamWorkspaceStore.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	exitBoardItem(t, e, 7, "第一阶段")
	exitSay(e, p, exitWSKey, "ws1", "开工")
	inputPrompt(t, a)
	inputDone(a, "[report] #7 背景：你让我做这件事。\n第一阶段做完\n要你做的：没有。\n给你的：无\n我加的：无")
	exitByCommand(t, e, exitWSKey, "[report] #7 背景：你让我做这件事。\n第一阶段做完\n要你做的：没有。\n给你的：无\n我加的：无")
	inputWait(t, func() bool { return e.heldReportFor(7) != nil })
	if got := p.sentTo("discord:chat1"); len(got) != 0 {
		t.Fatalf("unverified report reached the chat: %q", got)
	}
	if err := e.deliverHeldReport(e.heldReportFor(7).Key, "已核实", false); err != nil {
		t.Fatal(err)
	}
	inputWait(t, func() bool { return len(p.sentTo("discord:chat1")) == 1 })
	if fwd := p.sentTo("discord:chat1")[0]; !strings.HasPrefix(fwd, "③做完") || !strings.Contains(fwd, "第一阶段做完") {
		t.Fatalf("forward = %q", fwd)
	}
}

func TestAskSurvivesRestart(t *testing.T) {
	e, _, p := exitFixture(t, mapParent{"ws1": "chat1"})
	exitBoardItem(t, e, 7, "选型")
	id := e.forwardWorkspaceExit(p, exitWSKey, "[ask] #7 背景：你让我做这件事。\n选哪个\n要你做的：没有。\n我加的：无\n自验：go test ./core 通过\n类别：验收")
	if id == "" {
		t.Fatal("no ask")
	}
	e2 := NewEngine("orange", e.agent, []Platform{p}, "", LangEnglish)
	e2.dataDir = e.dataDir
	t.Cleanup(func() { e2.cancel(); _ = e2.Stop() })
	if a := e2.takeAsk(id, "discord", "chat1"); a == nil || a.SessionKey != exitWSKey {
		t.Fatalf("ask lost on restart: %+v", a)
	}
	if e2.takeAsk(id, "discord", "chat1") != nil {
		t.Fatal("answered ask still open")
	}
}

// A whole turn's text: the marker after the agent's narration still counts.
func TestParseExitKindTurn(t *testing.T) {
	for in, want := range map[string]string{"[ask]\nx": "ask", "x\n[ask]\ny": "ask", "进度：已写完。[report] #3 y": "report",
		"照「[ask]」写\nx": "", "用 `[report]` 交回": "", "x\n[ask]": "", "先说\n[ask] #1 a\n细节\n[report] #1 b": "report"} {
		k, _, _ := parseExitKindTurn(in)
		if k != want {
			t.Errorf("parseExitKindTurn(%q) = %q, want %q", in, k, want)
		}
	}
}

func TestParseExitKind(t *testing.T) {
	for in, want := range map[string]string{"[ask]\nx": "ask", "  [REPORT] y": "report", "[ask]": "", "ask x": "", "x\n[ask]\ny": ""} {
		k, _, _ := team.ParseExitKind(in)
		if k != want {
			t.Errorf("parseExitKind(%q) = %q, want %q", in, k, want)
		}
	}
}

// Only the configured mode's section is injected (PR #138 review 4).
func TestTeamModeRulesOnlyCurrentMode(t *testing.T) {
	e, a, p := exitFixture(t, nil)
	e.SetDispatchMode(DispatchSolo)
	exitBoardItemChat(t, e, 42, "本频道任务", teamChatKey(exitWSKey))
	exitSay(e, p, exitWSKey, "ws1", "开始 #42")
	prompt := inputPrompt(t, a)
	inputDone(a, "ok")
	if !strings.Contains(prompt, "单模型多进程") || strings.Contains(prompt, "先当面派给成员") || strings.Contains(strings.Split(prompt, bridgeInstructionsHead)[0], "## ") { // the shared bridge instructions have their own headings (#1994)
		t.Fatalf("solo prompt: %q", prompt)
	}
	for mode, want := range map[string]string{DispatchTeam: "派活方式：完全团队", DispatchMixed: "派活方式：混合", "bogus": "派活方式：混合"} {
		r := teamModeRulesFor(mode)
		if !strings.Contains(r, want) || !strings.Contains(r, "成员空着且额度已确认可用时先当面派给成员") || !strings.Contains(r, "额度未知、耗尽或冷却先别派") || !strings.Contains(r, "reason 字段") || !strings.Contains(r, "同时带 ref（参照实现：文件:行") || !strings.Contains(r, "带 base（底分支名）") {
			t.Fatalf("%s rules: %q", mode, r)
		}
	}
	if teamModeRulesFor(DispatchTeam) == teamModeRulesFor(DispatchMixed) {
		t.Fatal("team and mixed share one section")
	}
}

// The three collaboration conventions must reach every bot in every dispatch mode: a
// teammate has to know the four stances, how to call another member, and that task
// dispatch already reminds the owner. Sources: task stances dsh/collab/tasks.mjs
// (STANCE_LINE), mention forms bridge/platform/cloud-web/mentions.go (CALL_PUNCT), auto reminder
// tasks.mjs CHECK_AFTER_S in assign().
func TestTeamModeRulesCarryCollaborationConventions(t *testing.T) {
	for _, mode := range []string{DispatchSolo, DispatchTeam, DispatchMixed} {
		r := teamModeRulesFor(mode)
		for _, want := range []string{
			"【接】", "【问】", "【退】", "【升】", // the four stances
			"@名字", "行首", // how to call a teammate
			"自动催", "不用自己再挂计时", // dispatch already reminds; only task dispatch does
		} {
			if !strings.Contains(r, want) {
				t.Fatalf("%s rules missing %q:\n%s", mode, want, r)
			}
		}
		if strings.Contains(r, "每个平台") || strings.Contains(r, "所有平台") {
			t.Fatalf("%s rules claim every platform reminds: %q", mode, r)
		}
	}
}
