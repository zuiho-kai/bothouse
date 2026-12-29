package core

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestNextProposalCannotChangeScope(t *testing.T) {
	e := NewEngine("qa", &stubAgent{}, nil, "", LangEnglish)
	defer e.Stop()
	in := &nextIntake{names: []string{"a", "b"}}
	in.order.msg.SessionKey = "here"
	in.order.msg.Platform = "discord"
	e.relaySessions.orders.intakes = map[string]*nextIntake{"live": in}
	try := func(key, params string) bool {
		_, err := proposeNextWork(context.Background(), TapCall{Engine: e, Caller: TapResult{SessionKey: key}, Args: json.RawMessage(params)})
		return err == nil
	}
	proposal := `{"ticket":"live","environment":"offline","lead":"b","reviewer":"a","artifact":"tool.py","criteria":"verify output","repair":true}`
	if try("other", proposal) || try("here", `{"ticket":"live","environment":"offline","lead":"a","reviewer":"unknown","artifact":"x","criteria":"x"}`) ||
		try("here", `{"ticket":"live","environment":"offline","lead":"a","artifact":"../file","criteria":"x"}`) ||
		try("here", `{"ticket":"live","environment":"offline","lead":"a","text":"different brief","criteria":"x"}`) ||
		try("here", `{"ticket":"live","environment":"offline","lead":"a","artifact":"x","criteria":"x","channelFile":true}`) ||
		!try("here", proposal) || !in.plan.ChannelFile || try("here", proposal) || in.plan.Lead != "b" || in.plan.Reviewer != "a" || in.plan.Limit != 0 {
		t.Fatal("invalid proposal accepted or distinct roles lost")
	}
	endNextIntake(e, "live")
	if try("here", proposal) {
		t.Fatal("replayed ticket")
	}
}

func TestNextRepairRounds(t *testing.T) {
	e := NewEngine("qa", &stubAgent{}, nil, "", LangEnglish)
	defer e.Stop()
	for _, tc := range []struct {
		fields string
		limit  int
	}{
		{`"repair":false`, 2},
		{`"repair":true`, 0},
		{`"repair":true,"repairRounds":0`, 2},
		{`"repairRounds":2`, 6},
		{`"repairRounds":-1`, -1},
		{`"repairRounds":4611686018427387903`, -1},
	} {
		in := &nextIntake{names: []string{"a", "b"}}
		in.order.msg.SessionKey = "here"
		e.relaySessions.orders.intakes = map[string]*nextIntake{"live": in}
		args := `{"ticket":"live","environment":"offline","lead":"a","reviewer":"b","artifact":"tool.py","criteria":"check output",` + tc.fields + `}`
		_, err := proposeNextWork(context.Background(), TapCall{Engine: e, Caller: TapResult{SessionKey: "here"}, Args: json.RawMessage(args)})
		if (err != nil) != (tc.limit < 0) || err == nil && in.plan.Limit != tc.limit {
			t.Errorf("%s: got plan %+v, err %v, want limit %d", tc.fields, in.plan, err, tc.limit)
		}
	}
}

func TestNextReviewRejectsBareHashAndWrongFile(t *testing.T) {
	step := nextStep{Role: "review", digest: "abc", file: "tool.py"}
	good, code := true, 0
	event := Event{ToolName: "Bash", ToolSuccess: &good, ToolExitCode: &code, ToolInput: "shasum tool.py", ToolResult: "abc  tool.py"}
	step.checked(event)
	event.ToolResult = `{"sha256":"def","observed":"42"}`
	step.checked(event)
	event.ToolResult = `{"sha256":"abc","observed":"42"}`
	event.ToolInput = "run other.py"
	step.inspected = false
	step.checked(event)
	if step.inspected {
		t.Fatal("unrelated command counted as inspection")
	}
	event.ToolInput = "run tool.py"
	code = 1
	step.checked(event)
	if !step.inspected || step.Checks != 0 {
		t.Fatal("failing inspection may inform repair but cannot pass review")
	}
	code = 0
	step.reference = "/src/contract"
	step.checked(event)
	if step.Checks != 0 {
		t.Fatal("missing source in review")
	}
	event.ToolInput = "run tool.py /src/contract"
	step.checked(event)
	if step.Checks != 1 || step.observed != "42" {
		t.Fatal("missing tool receipt")
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "other.py"), []byte("private"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("other.py", filepath.Join(dir, "tool.py")); err != nil {
		t.Skip(err)
	}
	if _, _, err := nextFile(dir, "tool.py"); err == nil {
		t.Fatal("symlink attachment")
	}
}

type receiptPlatform struct{ stubPlatformEngine }

func (*receiptPlatform) NextWorkOwner(*Message) bool { return true }
func (*receiptPlatform) NextReplyAllowed(m *Message) bool {
	return m.Content == "[replying to bot: receipt]\nGo ahead"
}
func (p *receiptPlatform) NextFollowupSource(m *Message) (string, string, int, bool) {
	return "Go ahead", m.Reference.ID, 0, p.NextReplyAllowed(m)
}

type receiptWorker struct{ stubAgent }

func (*receiptWorker) NextWorkerNames() []string                           { return []string{"stub"} }
func (a *receiptWorker) NewNextWorker(string, string, bool) (Agent, error) { return a, nil }

func TestNextReplyUsesOriginalBeforeGroupContext(t *testing.T) {
	p := &receiptPlatform{stubPlatformEngine{n: "discord"}}
	a := &receiptWorker{}
	e := NewEngine("test", a, []Platform{p}, "", LangEnglish)
	defer e.Stop()
	e.next = nativeTestQueue(t)
	req := NextRequest{Project: e.name, Platform: p.Name(), Session: "discord:room", User: "person", Agent: a.Name(), Event: "1",
		Op: "propose", Text: "build a tool", Plan: &nextPlan{Lead: a.Name(), Criteria: "run it", Limit: 1}}
	r, err := e.next.Call(req)
	if err != nil || r.ID == "" {
		t.Fatalf("proposal: %+v %v", r, err)
	}
	req.Op, req.ID = "presented", r.ID
	if _, err = e.next.Call(req); err != nil {
		t.Fatal(err)
	}
	m := Message{nativeOrigin: true, Platform: req.Platform, Mentioned: true, SessionKey: req.Session, UserID: req.User, MessageID: "2",
		Reference: &MessageReference{ID: r.ID}, Content: "[replying to bot: receipt]\nGo ahead"}
	keepUserText(&m)
	m.Content = "[Message IDs: current=2]\n" + m.Content
	in, ticket := beginNextIntake(e, p, &m, a, e.sessions, req.Session)
	defer endNextIntake(e, ticket)
	if in == nil || !in.quoted || !in.order.allowed() || in.text != "Go ahead" || len(in.targets) != 1 || in.targets[0].ID != r.ID {
		t.Fatal("group context blocked a verified reply or entered the instruction")
	}
	if prompt := in.instruction(ticket); !strings.Contains(prompt, "slot 1") || strings.Contains(prompt, "build a tool") {
		t.Fatalf("receipt should name its slot without repeating its title: %q", prompt)
	}
	args := json.RawMessage(`{"ticket":"` + ticket + `","action":"confirm","slot":1,"environment":"offline"}`)
	if _, err := followNextWork(e.ctx, TapCall{Engine: e, Caller: TapResult{SessionKey: req.Session}, Args: args}); err != nil || in.target.ID != r.ID {
		t.Fatalf("verified receipt should work without lookup: %v", err)
	}
	m.userText += " changed"
	if bad, _ := beginNextIntake(e, p, &m, a, e.sessions, req.Session); bad != nil {
		t.Fatal("altered original accepted")
	}
}

type directPlatform struct{ nextRelayPlatform }

func (*directPlatform) NextWorkOwner(*Message) bool { return true }

type directWorker struct {
	receiptWorker
	dir          string
	chat, worker AgentSession
}

func (a *directWorker) GetWorkDir() string { return a.dir }
func (a *directWorker) StartSession(context.Context, string) (AgentSession, error) {
	return a.chat, nil
}
func (a *directWorker) NewNextWorker(string, string, bool) (Agent, error) {
	return &resultAgent{session: a.worker}, nil
}

// Hold the foreground model at its tool call. Both the original turn and the
// worker result go through the engine's normal event loop and private queue.
func TestNextDirectIntake(t *testing.T) {
	for _, tc := range []struct {
		name, request, fields string
	}{
		{"repo", "看看最新的pr跟issue，能合入就合入，重点看42", ""},
		{"background", "在后台算一下 36 + 24 + 80，直接告诉我结果", `, "backgroundRequest":"在后台"`},
		{"blocked", "在后台统计文件总额", `, "backgroundRequest":"在后台"`},
		{"channel", "写一个单文件计算器", `, "artifact":"calc.py"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := &directPlatform{nextRelayPlatform{stubPlatformEngine{n: "discord"}}}
			chat := newCapModeSession("hold:current session")
			worker := newTeamRelaySession()
			a := &directWorker{dir: t.TempDir(), chat: chat, worker: worker}
			e := NewEngine("test", a, []Platform{p}, "", LangEnglish)
			defer e.Stop()
			e.next = nativeTestQueue(t)
			m := Message{Platform: "discord", Mentioned: true, UserID: "me", SessionKey: "discord:room", ChannelID: "room", MessageID: "1", Content: tc.request, ReplyCtx: "ctx"}
			e.sendFreshNotice(p, nil, m.SessionKey, "缓存已过期")
			e.handlePlatformMessage(p, &m)
			waitFor(t, "intake prompt", func() bool { return chat.sends() == 1 })
			prompt := chat.sentPrompts()[0]
			_, rest, ok := strings.Cut(prompt, "[Next ")
			ticket, _, _ := strings.Cut(rest, "]")
			if !ok || !strings.Contains(prompt, tc.request) {
				t.Errorf("missing intake or original request: %q", prompt)
			}
			propose := func(fields string) error {
				args := json.RawMessage(`{"ticket":"` + ticket + `","environment":"offline","lead":"stub","criteria":"verify output"` + fields + `}`)
				_, err := proposeNextWork(e.ctx, TapCall{Engine: e, Caller: TapResult{SessionKey: m.SessionKey}, Args: args})
				return err
			}
			err := propose(tc.fields)
			if tc.name == "repo" {
				if err == nil || !strings.Contains(err.Error(), "current session") {
					t.Error("repository work captured by offline worker")
				}
				if propose(`, "backgroundRequest":"在后台"`) == nil {
					t.Error("invented background request")
				}
			} else if err != nil {
				t.Error(err)
			}
			response := "【接】\n合计 140 元"
			if tc.name == "blocked" {
				response = "【接】\r\nBLOCKED: 缺少输入文件。"
			}
			worker.events <- Event{Type: EventResult, Content: response}
			close(chat.release)
			waitFor(t, "chat answered", func() bool { return !e.sessions.GetOrCreateActive(m.SessionKey).Busy() })
			DrainNextOrders([]*Engine{e}, 3*time.Second)
			got := p.getSent()
			switch tc.name {
			case "repo":
				if len(got) != 1 || !strings.Contains(got[0], "reply:current session") {
					t.Fatalf("foreground reply replaced: %q", got)
				}
			case "background":
				if len(got) != 2 || strings.ContainsAny(got[0], "#确认") || got[1] != "合计 140 元" {
					t.Fatalf("expected acknowledgement and answer: %q", got)
				}
			case "blocked":
				list, err := e.next.Call(NextRequest{Op: "list", Project: e.name})
				if err != nil || !strings.Contains(string(list.Rows), `"status":"failed"`) || len(got) != 2 || got[1] != "未完成。缺少输入文件。" {
					t.Fatalf("blocked task counted as delivered: %v %q %s", err, got, list.Rows)
				}
			case "channel":
				if len(got) != 1 || !strings.Contains(got[0], "calc.py") || !strings.Contains(got[0], "频道成员") || strings.Contains(got[0], "verify output") {
					t.Fatalf("expected visibility question: %q", got)
				}
			}
			t.Logf("delivered %q", got)
		})
	}
}

func TestNextRepositoryCannotBeRepackagedAsOfflineWork(t *testing.T) {
	e := NewEngine("qa", &stubAgent{}, nil, "", LangEnglish)
	defer e.Stop()
	for _, text := range []string{"把远端已经审过的那条变更并到主干", "查最新的pr跟issue，处理待合入的", "查看 issue #10", "在后台检查 PR #26 并合入", "Review https://github.com/example/demo/pull/17"} {
		for _, field := range []string{`"artifact":"report.md"`, `"backgroundRequest":"` + text + `"`} {
			in := &nextIntake{text: text, names: []string{"stub"}}
			in.order.msg.SessionKey = "here"
			e.relaySessions.orders.intakes = map[string]*nextIntake{"live": in}
			args := json.RawMessage(`{"ticket":"live","environment":"session","lead":"stub","criteria":"review",` + field + `}`)
			_, err := proposeNextWork(e.ctx, TapCall{Engine: e, Caller: TapResult{SessionKey: "here"}, Args: args})
			if err == nil || in.plan != nil {
				t.Errorf("offline admission for %q with %s", text, field)
			}
		}
	}
}

func TestNextRepositoryFollowupStaysInSession(t *testing.T) {
	e := NewEngine("qa", &stubAgent{}, nil, "", LangEnglish)
	defer e.Stop()
	in := &nextIntake{text: "再试一次", targets: []nextTarget{{Title: "检查 PR #42", Status: "done"}}}
	in.order.msg.SessionKey = "here"
	e.relaySessions.orders.intakes = map[string]*nextIntake{"live": in}
	follow := func(action, env string) error {
		args := json.RawMessage(`{"ticket":"live","slot":1,"environment":"` + env + `","action":"` + action + `"}`)
		_, err := followNextWork(e.ctx, TapCall{Engine: e, Caller: TapResult{SessionKey: "here"}, Args: args})
		return err
	}
	if err := follow("lookup", ""); err != nil {
		t.Fatal(err)
	}
	if err := follow("revise", ""); err == nil || !strings.Contains(err.Error(), "Retry the same tool") || in.action != "" {
		t.Fatalf("missing environment must not divert a follow-up: %v", err)
	}
	if follow("revise", "session") == nil || in.action != "" || follow("result", "") != nil {
		t.Fatal("old repository receipts should be readable without relaunching offline work")
	}
	in.action = ""
	in.targets[0].Title = "离线汇总 PR 清单"
	if follow("revise", "offline") != nil || in.action != "revise" {
		t.Fatal("a title mentioning a PR must not block an offline revision")
	}
}

func TestNextOfflineReportWithRepositoryTerms(t *testing.T) {
	e := NewEngine("qa", &stubAgent{}, nil, "", LangEnglish)
	defer e.Stop()
	in := &nextIntake{text: "把附件里的 PR 清单做成能离线运行的报表工具，别合入代码。", names: []string{"stub"}}
	in.order.msg.SessionKey = "here"
	e.relaySessions.orders.intakes = map[string]*nextIntake{"live": in}
	args := json.RawMessage(`{"ticket":"live","environment":"offline","lead":"stub","criteria":"group by author","artifact":"report.py"}`)
	_, err := proposeNextWork(e.ctx, TapCall{Engine: e, Caller: TapResult{SessionKey: "here"}, Args: args})
	if err != nil || in.plan == nil {
		t.Fatalf("offline report rejected: %v", err)
	}
}
