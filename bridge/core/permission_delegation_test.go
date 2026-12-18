package core

import (
	"fmt"
	"strings"
	"sync"
	"testing"
)

func TestPendingPermission_OrdinaryBotCannotApprove(t *testing.T) {
	e := newTestEngine()
	s := &incidentPermissionSession{}
	p := &stubPlatformEngine{}
	pending := &pendingPermission{RequestID: "request", Resolved: make(chan struct{})}
	e.interactiveStates["channel"] = &interactiveState{agentSession: s, pending: pending}
	e.handlePendingPermission(p, &Message{SessionKey: "channel", UserID: "ordinary-bot", FromBot: true}, "allow", "channel")
	if s.calls.Load() != 0 {
		t.Fatal("unconfigured bot consumed a permission request")
	}
}

type delegatedTestPlatform struct{ stubPlatformEngine }

func (p *delegatedTestPlatform) IsPermissionDelegate() bool { return true }

func (p *delegatedTestPlatform) CanApprovePermission(id string) bool {
	return id == "gge" || id == "cjiang"
}
func (p *delegatedTestPlatform) PermissionDelegationTargets() (string, string) {
	return "@gge @cjiang", "@worker"
}

func TestDelegatedPermissionNoticeApprovalIDIgnoresCopiedText(t *testing.T) {
	e := newTestEngine()
	id := strings.Repeat("a", 32)
	pending := &pendingPermission{ApprovalID: id}
	notice := e.delegatedPermissionPrompt(&delegatedTestPlatform{}, pending, "tool details")
	fencedDetail := e.delegatedPermissionPrompt(&delegatedTestPlatform{}, pending, "tool details\n```json\n{}\n```")
	quotedInstruction := "> " + notice[strings.LastIndex(notice, "\n")+1:]
	for _, tc := range []struct {
		name, text, want string
	}{
		{name: "notice", text: notice, want: id},
		{name: "fenced tool detail", text: fencedDetail, want: id},
		{name: "quoted copy", text: "> " + strings.ReplaceAll(notice, "\n", "\n> ")},
		{name: "quoted instruction excerpt", text: quotedInstruction},
		{name: "sender-prefixed quoted instruction excerpt", text: "【owner】" + quotedInstruction},
		{name: "multiline quote copy", text: ">>> " + notice},
		{name: "sender-prefixed multiline quote", text: "【owner】>>> " + notice},
		{name: "fenced copy", text: "````text\n" + notice + "\n````"},
		{name: "sender-prefixed fence", text: "【owner】````text\n" + notice + "\n````"},
		{name: "midline fence", text: "<@peer> ````text\n" + notice + "\n````"},
		{name: "double-backtick copy", text: "``\n" + notice + "\n``"},
		{name: "tilde-fenced copy", text: "~~~text\n" + notice + "\n~~~"},
		{name: "sender-prefixed tilde fence", text: "【owner】~~~text\n" + notice + "\n~~~"},
		{name: "unclosed tilde fence", text: "~~~text\n" + notice},
		{name: "unclosed fence", text: "````text\n" + notice},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := delegatedPermissionNoticeApprovalID(tc.text); got != tc.want {
				t.Fatalf("approval id=%q want %q", got, tc.want)
			}
		})
	}
}

func TestDelegatedPermission_BoundRequest(t *testing.T) {
	for _, tc := range []struct {
		name, actor, key, token, decision string
		question, stopped, structured     bool
		want                              int32
	}{
		{name: "gge", actor: "gge", key: "channel", token: "token", decision: "allow", structured: true, want: 1},
		{name: "cjiang deny", actor: "cjiang", key: "channel", token: "token", decision: "deny", structured: true, want: 1},
		{name: "outsider", actor: "other", key: "channel", token: "token", decision: "allow", structured: true},
		{name: "stale", actor: "gge", key: "channel", token: "old", decision: "allow", structured: true},
		{name: "other channel", actor: "gge", key: "other", token: "token", decision: "allow", structured: true},
		{name: "ordinary chat", actor: "gge", key: "channel", token: "token", decision: "allow"},
		{name: "bare allow", actor: "gge", key: "channel", decision: "allow", structured: true},
		{name: "all is not one request", actor: "gge", key: "channel", token: "token", decision: "allow all", structured: true},
		{name: "question", actor: "gge", key: "channel", token: "token", decision: "allow", structured: true, question: true},
		{name: "stopped", actor: "gge", key: "channel", token: "token", decision: "allow", structured: true, stopped: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newTestEngine()
			s := &incidentPermissionSession{}
			p := &delegatedTestPlatform{}
			pending := &pendingPermission{ApprovalID: "token", RequestID: "request", Resolved: make(chan struct{})}
			if tc.question {
				pending.Questions = []UserQuestion{{Question: "Choose?"}}
			}
			e.interactiveStates["channel"] = &interactiveState{agentSession: s, pending: pending, stopped: tc.stopped}
			m := &Message{SessionKey: tc.key, UserID: tc.actor, FromBot: true, IsPermissionResponse: tc.structured, PermissionApprovalID: tc.token}
			e.handlePendingPermission(p, m, tc.decision, tc.key)
			if s.calls.Load() != tc.want {
				t.Fatalf("calls=%d want %d", s.calls.Load(), tc.want)
			}
			if tc.want == 1 {
				e.handlePendingPermission(p, m, tc.decision, tc.key)
				if s.calls.Load() != 1 {
					t.Fatal("duplicate consumed")
				}
			}
		})
	}
}

func TestDelegatedPermission_CronMatchesExactRequest(t *testing.T) {
	e := newTestEngine()
	p := &delegatedTestPlatform{}
	sessions := map[string]*incidentPermissionSession{}
	for _, key := range []string{"channel", "channel#cron:a", "channel#cron:b", "other#cron:c"} {
		s := &incidentPermissionSession{}
		sessions[key] = s
		e.interactiveStates[key] = &interactiveState{agentSession: s, pending: &pendingPermission{ApprovalID: key, RequestID: "reused-backend-id", Resolved: make(chan struct{})}}
	}
	e.handlePendingPermission(p, &Message{SessionKey: "channel", UserID: "gge", FromBot: true, IsPermissionResponse: true, PermissionApprovalID: "channel#cron:b"}, "allow", "channel")
	for key, s := range sessions {
		want := int32(0)
		if key == "channel#cron:b" {
			want = 1
		}
		if s.calls.Load() != want {
			t.Errorf("%s calls=%d", key, s.calls.Load())
		}
	}
}

func TestDelegatedPermission_TwoApproversOnlyOneWinner(t *testing.T) {
	e := newTestEngine()
	s := &incidentPermissionSession{}
	p := &delegatedTestPlatform{}
	e.interactiveStates["channel"] = &interactiveState{agentSession: s, pending: &pendingPermission{ApprovalID: "token", RequestID: "request", Resolved: make(chan struct{})}}
	var wg sync.WaitGroup
	for _, id := range []string{"gge", "cjiang"} {
		wg.Add(1)
		go func(id string) {
			defer wg.Done()
			e.handlePendingPermission(p, &Message{SessionKey: "channel", UserID: id, FromBot: true, IsPermissionResponse: true, PermissionApprovalID: "token"}, "allow", "channel")
		}(id)
	}
	wg.Wait()
	if s.calls.Load() != 1 {
		t.Fatalf("adapter called %d times", s.calls.Load())
	}
	if len(p.getSent()) != 1 {
		t.Fatalf("expected one audit receipt: %v", p.getSent())
	}
}

type delegatedFailSession struct {
	stubAgentSession
	calls int
}

func (s *delegatedFailSession) RespondPermission(string, PermissionResult) error {
	s.calls++
	return fmt.Errorf("adapter unavailable")
}
func TestDelegatedPermission_FailureKeepsPending(t *testing.T) {
	e := newTestEngine()
	p := &delegatedTestPlatform{}
	s := &delegatedFailSession{}
	pending := &pendingPermission{ApprovalID: "token", RequestID: "request", Resolved: make(chan struct{})}
	state := &interactiveState{agentSession: s, pending: pending}
	e.interactiveStates["channel"] = state
	e.handlePendingPermission(p, &Message{SessionKey: "channel", UserID: "gge", FromBot: true, IsPermissionResponse: true, PermissionApprovalID: "token"}, "allow", "channel")
	if s.calls != 1 || state.pending != pending || pending.handling.Load() {
		t.Fatal("failed decision consumed request")
	}
	select {
	case <-pending.Resolved:
		t.Fatal("failed request marked resolved")
	default:
	}
}

func TestDelegatedPermission_PromptAndNonce(t *testing.T) {
	e := newTestEngine()
	p := &delegatedTestPlatform{}
	id := newPermissionApprovalID()
	if len(id) != 32 || id == newPermissionApprovalID() {
		t.Fatal("nonce not fresh")
	}
	pending := &pendingPermission{ApprovalID: id}
	prompt := e.delegatedPermissionPrompt(p, pending, "tool details")
	for _, text := range []string{"@gge @cjiang", "@worker /permit " + id + " allow", "@worker /permit " + id + " deny"} {
		if !strings.Contains(prompt, text) {
			t.Fatal(prompt)
		}
	}
	pending.Questions = []UserQuestion{{Question: "Choose?"}}
	if e.delegatedPermissionPrompt(p, pending, "question") != "question" {
		t.Fatal("human question delegated")
	}
}

// A later approver's /permit for the same request is ignored silently: one adapter call, one receipt.
func TestDelegatedPermission_SecondApproverSequential(t *testing.T) {
	e := newTestEngine()
	s := &incidentPermissionSession{}
	p := &delegatedTestPlatform{}
	e.interactiveStates["channel"] = &interactiveState{agentSession: s, pending: &pendingPermission{ApprovalID: "token", RequestID: "request", Resolved: make(chan struct{})}}
	for _, id := range []string{"gge", "cjiang"} {
		e.handlePendingPermission(p, &Message{SessionKey: "channel", UserID: id, FromBot: true, IsPermissionResponse: true, PermissionApprovalID: "token"}, "allow", "channel")
	}
	if s.calls.Load() != 1 || len(p.getSent()) != 1 {
		t.Fatalf("calls=%d sent=%v", s.calls.Load(), p.getSent())
	}
	if !strings.Contains(p.getSent()[0], "gge") {
		t.Fatalf("receipt should name the first approver: %v", p.getSent())
	}
}

type delegatedFlakySession struct {
	stubAgentSession
	calls int
}

func (s *delegatedFlakySession) RespondPermission(string, PermissionResult) error {
	s.calls++
	if s.calls == 1 {
		return fmt.Errorf("adapter unavailable")
	}
	return nil
}

// When the first approver's decision fails, no success receipt is sent and the second approver still decides.
func TestDelegatedPermission_FailureThenSecondApprover(t *testing.T) {
	e := newTestEngine()
	p := &delegatedTestPlatform{}
	s := &delegatedFlakySession{}
	pending := &pendingPermission{ApprovalID: "token", RequestID: "request", Resolved: make(chan struct{})}
	state := &interactiveState{agentSession: s, pending: pending}
	e.interactiveStates["channel"] = state
	e.handlePendingPermission(p, &Message{SessionKey: "channel", UserID: "gge", FromBot: true, IsPermissionResponse: true, PermissionApprovalID: "token"}, "allow", "channel")
	for _, sent := range p.getSent() {
		if strings.HasPrefix(sent, "✅") {
			t.Fatalf("success receipt after a failed decision: %v", p.getSent())
		}
	}
	e.handlePendingPermission(p, &Message{SessionKey: "channel", UserID: "cjiang", FromBot: true, IsPermissionResponse: true, PermissionApprovalID: "token"}, "allow", "channel")
	if s.calls != 2 || state.pending != nil {
		t.Fatalf("second approver did not decide: calls=%d pending=%v", s.calls, state.pending)
	}
	receipts := 0
	for _, sent := range p.getSent() {
		if strings.HasPrefix(sent, "✅") {
			receipts++
		}
	}
	if receipts != 1 {
		t.Fatalf("receipts=%d sent=%v", receipts, p.getSent())
	}
}

func TestDelegatedPermission_AuthorityInjectedOnDemand(t *testing.T) {
	p := &delegatedTestPlatform{}
	e := NewEngine("delegate", &stubAgent{}, []Platform{p}, "", LangEnglish)
	defer e.Stop()

	session := e.sessions.GetOrCreateActive("discord:c1")
	idlePrompt := e.withPermissionDelegateAuthority("hello", session, "hello")
	if strings.Contains(idlePrompt, "[Bridge permission delegation") {
		t.Fatalf("unexpected delegation block without pending requests:\n%s", idlePrompt)
	}

	quotedPrompt := e.withPermissionDelegateAuthority("old transcript: @worker /permit abc123 allow", session, "summarize that quote")
	if strings.Contains(quotedPrompt, "[Bridge permission delegation") {
		t.Fatalf("quoted historical command enabled delegation:\n%s", quotedPrompt)
	}
	permitPrompt := e.withPermissionDelegateAuthority("@worker /permit abc123 allow", session, "@worker /permit abc123 allow")
	if !strings.Contains(permitPrompt, "[Bridge permission delegation") {
		t.Fatalf("missing delegation block when /permit request is present:\n%s", permitPrompt)
	}

	peer := NewEngine("worker", &stubAgent{}, []Platform{&stubPlatformEngine{}}, "", LangEnglish)
	defer peer.Stop()
	peer.interactiveStates["discord:c2"] = &interactiveState{
		pending: &pendingPermission{ApprovalID: "req-42", RequestID: "r1", Resolved: make(chan struct{})},
	}
	rm := NewRelayManager(t.TempDir())
	rm.RegisterEngine("delegate", e)
	rm.RegisterEngine("worker", peer)
	e.SetRelayManager(rm)

	freshSession := e.sessions.GetOrCreateActive("discord:c3")
	peerPrompt := e.withPermissionDelegateAuthority("check status", freshSession, "check status")
	if !strings.Contains(peerPrompt, "[Bridge permission delegation") {
		t.Fatalf("missing delegation block when peer has active pending approval:\n%s", peerPrompt)
	}
	secondTurn := e.withPermissionDelegateAuthority("follow up", freshSession, "follow up")
	if strings.Contains(secondTurn, "[Bridge permission delegation") {
		t.Fatalf("delegation block re-injected on second turn:\n%s", secondTurn)
	}
}

type workspaceDelegationTestPlatform struct {
	*mentionTestPlatform
	delegate bool
}

func (p *workspaceDelegationTestPlatform) IsPermissionDelegate() bool { return p.delegate }
func (p *workspaceDelegationTestPlatform) CanApprovePermission(id string) bool {
	return id == "bot-beta" || id == "bot-gamma"
}
func (p *workspaceDelegationTestPlatform) PermissionDelegationTargets() (string, string) {
	return "<@bot-beta> <@bot-gamma>", "<@bot-alpha>"
}

func installWorkspaceDelegationPlatforms(engines map[string]*Engine, platforms map[string]*mentionTestPlatform, delegates map[string]bool) map[string]*workspaceDelegationTestPlatform {
	out := map[string]*workspaceDelegationTestPlatform{}
	for name, e := range engines {
		p := &workspaceDelegationTestPlatform{mentionTestPlatform: platforms[name], delegate: delegates[name]}
		e.platforms = []Platform{p}
		e.markPlatformReady(p)
		out[name] = p
	}
	return out
}

func workspaceDelegationNotice(t *testing.T, owner *Engine, key string) (*pendingPermission, *interactiveState, *Message) {
	t.Helper()
	pending := &pendingPermission{ApprovalID: strings.Repeat("a", 32), RequestID: "synthetic-request", ToolName: "read fixture", Resolved: make(chan struct{})}
	state := &interactiveState{agentSession: &incidentPermissionSession{}, pending: pending}
	owner.interactiveStates[key] = state
	content := owner.delegatedPermissionPrompt(owner.platforms[0], pending, "Tool permission request: read fixture")
	return pending, state, &Message{
		SessionKey: key,
		ChannelID:  "ws-room",
		Platform:   "discord",
		UserID:     "bot-alpha",
		UserName:   "Alpha",
		MessageID:  "synthetic-notice",
		Content:    content,
		FromBot:    true,
		Mentioned:  true,
		ReplyCtx:   "discord:ws-room",
		burstDone:  true,
	}
}

// A live delegated permission notice is the workspace owner's own request to its configured
// delegates, not an ordinary teammate mention: the mentioned delegate receives it and the
// workspace does not emit a non-owner warning or wake the owner.
func TestWorkspaceDelegatedPermissionNoticeRoutesToDelegate(t *testing.T) {
	for _, gate := range []bool{false, true} {
		name := "gate-off"
		if gate {
			name = "gate-on"
		}
		t.Run(name, func(t *testing.T) {
			engines, agents, platforms, timers, key := workspaceMentionFixture(t, gate)
			wrapped := installWorkspaceDelegationPlatforms(engines, platforms, map[string]bool{"beta": true, "gamma": true})
			pending, _, msg := workspaceDelegationNotice(t, engines["alpha"], key)
			target := engines["beta"]
			if got := target.addresseeOf(wrapped["beta"], msg); got != AddrSelf {
				t.Fatalf("delegated permission notice addressee=%v, want self", got)
			}
			target.ReceiveMessage(wrapped["beta"], msg)
			prompt := inputPrompt(t, agents["beta"])
			if !strings.Contains(prompt, pending.ApprovalID) {
				t.Fatal("delegate did not receive the bound request")
			}
			inputDone(agents["beta"], "request received")
			for _, text := range wrapped["beta"].sentTo("discord:ws-room") {
				if strings.Contains(text, "listen-only") {
					t.Fatalf("permission notice emitted non-owner warning: %s", text)
				}
			}
			if len(timers.store.ListPending()) != 0 {
				t.Fatal("permission notice scheduled a workspace-owner wake")
			}
		})
	}
}

// Routing requires a live request, but mention classification does not: an owner-generated
// permission notice is never a teammate mistake, including when a shared mention reaches a
// non-delegate or Discord re-delivers it after the request has stopped. Ordinary mentions,
// quoted copies, and wrong senders keep the workspace non-owner rule.
func TestWorkspaceDelegatedPermissionNoticeBoundaries(t *testing.T) {
	for _, gate := range []bool{false, true} {
		for _, scenario := range []string{"ordinary-mention", "quoted-notice", "ambiguous-notice", "forged-token", "wrong-sender", "stopped-request", "resolved-request", "wrong-channel", "human-question", "not-a-delegate", "referenced-notice"} {
			name := "gate-off/" + scenario
			if gate {
				name = "gate-on/" + scenario
			}
			t.Run(name, func(t *testing.T) {
				engines, agents, platforms, timers, key := workspaceMentionFixture(t, gate)
				wrapped := installWorkspaceDelegationPlatforms(engines, platforms, map[string]bool{"beta": true, "gamma": true})
				pending, state, msg := workspaceDelegationNotice(t, engines["alpha"], key)
				switch scenario {
				case "ordinary-mention":
					msg.Content = "<@bot-beta> please read a status update"
				case "quoted-notice":
					msg.Content = "> " + strings.ReplaceAll(msg.Content, "\n", "\n> ")
				case "ambiguous-notice":
					other := strings.Repeat("b", 32)
					msg.Content += "\n<@bot-alpha> /permit " + other + " allow\n<@bot-alpha> /permit " + other + " deny"
				case "forged-token":
					msg.Content = strings.ReplaceAll(msg.Content, pending.ApprovalID, strings.Repeat("b", 32))
				case "wrong-sender":
					msg.UserID, msg.UserName = "bot-gamma", "Gamma"
				case "stopped-request":
					state.stopped = true
				case "resolved-request":
					state.pending = nil
				case "wrong-channel":
					delete(engines["alpha"].interactiveStates, key)
					engines["alpha"].interactiveStates["discord:elsewhere:bot-alpha"] = state
				case "human-question":
					pending.Questions = []UserQuestion{{Question: "Choose?"}}
				case "not-a-delegate":
					wrapped["beta"].delegate = false
				case "referenced-notice":
					quoted := msg.Content
					full := "[replying to Alpha: " + quoted + "]\n"
					msg.Reference = &MessageReference{Full: full, Text: quoted, Author: "Alpha"}
					msg.Content = full + "<@bot-beta> please review this"
				}

				receiver := engines["beta"]
				if got := receiver.addresseeOf(wrapped["beta"], msg); got != AddrOther {
					t.Fatalf("%s gained permission routing: %v", scenario, got)
				}
				s := receiver.sessions.GetOrCreateActive(key)
				if !receiver.applyGate(wrapped["beta"], msg, s, key) {
					t.Fatalf("%s unexpectedly woke the receiver", scenario)
				}
				hint := false
				for _, text := range wrapped["beta"].sentTo("discord:ws-room") {
					hint = hint || strings.Contains(text, "listen-only")
				}
				expectHint := scenario == "ordinary-mention" || scenario == "quoted-notice" || scenario == "ambiguous-notice" || scenario == "wrong-sender" || scenario == "referenced-notice"
				if hint != expectHint {
					t.Fatalf("%s non-owner warning=%v want %v", scenario, hint, expectHint)
				}
				if len(agents["beta"].session.prompts) != 0 {
					t.Fatal("boundary case woke the untargeted receiver")
				}
				if !expectHint && len(timers.store.ListPending()) != 0 {
					t.Fatal("owner permission notice scheduled a workspace-owner wake")
				}
			})
		}
	}
}
