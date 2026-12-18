package discord

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/bwmarrin/discordgo"
	"github.com/chenhg5/cc-connect/core"
)

// permissionWirePlatform replaces only the external sender. Gateway parsing, core
// pending state, workspace ownership and reply processing remain real.
type permissionWirePlatform struct {
	wire *Platform
	out  chan string
	lead bool
}

func (p *permissionWirePlatform) Name() string                    { return "discord" }
func (p *permissionWirePlatform) Start(core.MessageHandler) error { return nil }
func (p *permissionWirePlatform) Stop() error                     { return p.wire.Stop() }
func (p *permissionWirePlatform) Send(_ context.Context, _ any, text string) error {
	p.out <- text
	return nil
}
func (p *permissionWirePlatform) Reply(ctx context.Context, rc any, text string) error {
	return p.Send(ctx, rc, text)
}
func (p *permissionWirePlatform) SelfMention() string         { return p.wire.SelfMention() }
func (p *permissionWirePlatform) HasConfiguredTeamLead() bool { return true }
func (p *permissionWirePlatform) IsConfiguredTeamLead() bool  { return p.lead }
func (p *permissionWirePlatform) CanApprovePermission(id string) bool {
	return p.wire.CanApprovePermission(id)
}
func (p *permissionWirePlatform) IsPermissionDelegate() bool { return p.wire.IsPermissionDelegate() }
func (p *permissionWirePlatform) PermissionDelegationTargets() (string, string) {
	return p.wire.PermissionDelegationTargets()
}

type permissionWireAgent struct{ session *permissionWireSession }

func (a *permissionWireAgent) Name() string { return "permission-fixture" }
func (a *permissionWireAgent) Stop() error  { return nil }
func (a *permissionWireAgent) ListSessions(context.Context) ([]core.AgentSessionInfo, error) {
	return nil, nil
}
func (a *permissionWireAgent) StartSession(context.Context, string) (core.AgentSession, error) {
	return a.session, nil
}

type permissionWireSession struct {
	events  chan core.Event
	prompts chan string
	request bool
	calls   atomic.Int32
}

func (s *permissionWireSession) CurrentSessionID() string  { return "synthetic-session" }
func (s *permissionWireSession) Alive() bool               { return true }
func (s *permissionWireSession) Close() error              { return nil }
func (s *permissionWireSession) Events() <-chan core.Event { return s.events }
func (s *permissionWireSession) Send(prompt, _ string, _ []core.ImageAttachment, _ []core.FileAttachment) error {
	s.prompts <- prompt
	if s.request {
		s.events <- core.Event{Type: core.EventPermissionRequest, RequestID: "synthetic-request", ToolName: "ReadFixture", ToolInput: "isolated fixture"}
	} else {
		s.events <- core.Event{Type: core.EventResult, Content: "request reviewed", Done: true}
	}
	return nil
}
func (s *permissionWireSession) RespondPermission(id string, result core.PermissionResult) error {
	if id != "synthetic-request" || result.Behavior != "allow" {
		return fmt.Errorf("decision associated with wrong request")
	}
	if s.calls.Add(1) != 1 {
		return fmt.Errorf("request consumed twice")
	}
	s.events <- core.Event{Type: core.EventResult, Content: "fixture finished", Done: true}
	return nil
}

func receivePermissionWireMessage(p *Platform, id, actor, text string) {
	receivePermissionWireMessageWithReference(p, id, actor, text, nil)
}

func receivePermissionWireMessageWithReference(p *Platform, id, actor, text string, ref *discordgo.Message) {
	event := &discordgo.MessageCreate{Message: &discordgo.Message{ID: id, GuildID: "guild", ChannelID: "900", Author: &discordgo.User{ID: actor, Username: "fixture", Bot: true}, Content: text, Timestamp: time.Now(), ReferencedMessage: ref}}
	p.handleMessageCreate(nil, event)
	key := "900:" + actor
	p.botBurstMu.Lock()
	burst := p.botBursts[key]
	if burst != nil {
		burst.timer.Stop()
	}
	p.botBurstMu.Unlock()
	if burst != nil {
		p.flushBotBurst(nil, event, key, burst, nil)
	}
}

func TestWorkspaceDelegatedPermissionWireChain(t *testing.T) {
	for _, gate := range []bool{false, true} {
		for _, roleMention := range []bool{false, true} {
			t.Run(fmt.Sprintf("gate=%v/role=%v", gate, roleMention), func(t *testing.T) {
				dir := t.TempDir()
				rm := core.NewRelayManager(dir)
				gateServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
					_, _ = w.Write([]byte(`{"action":"reply","reason":"fixture"}`))
				}))
				defer gateServer.Close()
				engines := map[string]*core.Engine{}
				platforms := map[string]*permissionWirePlatform{}
				sessions := map[string]*permissionWireSession{}
				for _, name := range []string{"101", "102", "103", "104"} {
					wire := &Platform{botID: name, botName: name, permissionApprovers: []string{"102", "103"}, allowBots: "*", shareSessionInChannel: true}
					wire.botRoleIDs.Store("guild", "role-"+name)
					wire.channelNameCache.Store("900", "工作区1")
					p := &permissionWirePlatform{wire: wire, out: make(chan string, 64), lead: name == "101"}
					wire.self = p
					s := &permissionWireSession{events: make(chan core.Event, 16), prompts: make(chan string, 16), request: name == "101"}
					e := core.NewEngine(name, &permissionWireAgent{session: s}, []core.Platform{p}, "", core.LangEnglish)
					e.SetDataDir(dir)
					e.SetTeam(dir, name, name == "101")
					e.SetRelayManager(rm)
					rm.RegisterEngine(name, e)
					wire.handler = e.ReceiveMessage
					if gate {
						e.SetGate(gateServer.URL, 2000, "context")
					}
					e.OnPlatformReady(p)
					engines[name], platforms[name], sessions[name] = e, p, s
					t.Cleanup(func() { _ = e.Stop() })
				}
				rm.Bind("discord", "800", map[string]string{"101": "101", "102": "102", "103": "103", "104": "104"})
				owner := engines["101"]
				if err := owner.ClaimTeamWorkspaceTask("discord:800", "900", "工作区1", "101", "synthetic task", 42); err != nil {
					t.Fatal(err)
				}
				owner.ReceiveMessage(platforms["101"], &core.Message{SessionKey: "discord:900", ChannelID: "900", Platform: "discord", UserID: "person", Content: "start synthetic fixture", Mentioned: true, MessageID: "start", ReplyCtx: "discord:900"})

				deadline := time.After(5 * time.Second)
				var notice string
				for notice == "" {
					select {
					case text := <-platforms["101"].out:
						if strings.Contains(text, " /permit ") {
							notice = text
						}
					case <-deadline:
						t.Fatal("owner did not emit permission request")
					}
				}
				match := regexp.MustCompile(`/permit ([0-9a-f]{32}) allow`).FindStringSubmatch(notice)
				if len(match) != 2 {
					t.Fatal("notification missing bound request")
				}
				if roleMention {
					notice = strings.ReplaceAll(notice, "<@102>", "<@&role-102>")
					notice = strings.ReplaceAll(notice, "<@103>", "<@&role-103> <@&role-104>")
				}
				// In this in-process fixture a mistaken wake reaches the fake session in well under
				// 150ms; the wait is not modelling a Discord or network timing guarantee.
				const quietWait = 150 * time.Millisecond
				mentionPrefix := "<@102> <@103>"
				if roleMention {
					mentionPrefix = "<@&role-102> <@&role-103>"
				}
				fencedNotices := map[string]string{
					"102": mentionPrefix + " ````text\n" + notice + "\n````",
					"103": mentionPrefix + " ~~~text\n" + notice + "\n~~~",
				}
				for _, delegate := range []string{"102", "103"} {
					receivePermissionWireMessage(platforms[delegate].wire, "fenced-notice-"+delegate, "101", fencedNotices[delegate])
					hint := false
					deadline := time.After(2 * time.Second)
					for !hint {
						select {
						case prompt := <-sessions[delegate].prompts:
							t.Fatalf("fenced permission copy woke %s: %s", delegate, prompt)
						case text := <-platforms[delegate].out:
							hint = strings.Contains(text, "listen-only")
						case <-deadline:
							t.Fatal("fenced permission copy erased the ordinary non-owner hint")
						}
					}
				}
				for _, delegate := range []string{"102", "103"} {
					receivePermissionWireMessage(platforms[delegate].wire, "notice-"+delegate, "101", notice)
					arrived := false
					deadline := time.After(5 * time.Second)
					for !arrived {
						select {
						case prompt := <-sessions[delegate].prompts:
							if !strings.Contains(prompt, match[1]) {
								t.Fatal("delegate prompt lost request ID")
							}
							arrived = true
						case text := <-platforms[delegate].out:
							if strings.Contains(text, "listen-only") {
								t.Fatalf("permission notification emitted workspace hint: %s", text)
							}
						case <-deadline:
							t.Fatal("delegate was not woken")
						}
					}
				}
				drainTarget := func(target string) {
					deadline := time.After(quietWait)
					for {
						select {
						case <-platforms[target].out:
							deadline = time.After(quietWait)
						case <-deadline:
							return
						}
					}
				}
				for _, delegate := range []string{"102", "103"} {
					drainTarget(delegate)
				}
				assertNoWakeAllowingHint := func(target, stage string) {
					t.Helper()
					deadline := time.After(quietWait)
					for {
						select {
						case prompt := <-sessions[target].prompts:
							t.Fatalf("%s woke %s: %s", stage, target, prompt)
						case text := <-platforms[target].out:
							if !strings.Contains(text, "listen-only") {
								t.Fatalf("%s made %s speak: %s", stage, target, text)
							}
						case <-deadline:
							return
						}
					}
				}
				for _, delegate := range []string{"102", "103"} {
					receivePermissionWireMessage(platforms[delegate].wire, "multiline-quote-"+delegate, "101", ">>> "+notice)
					assertNoWakeAllowingHint(delegate, "multiline-quoted permission copy")
				}
				quotedInstruction := "> " + notice[strings.LastIndex(notice, "\n")+1:]
				for _, delegate := range []string{"102", "103"} {
					receivePermissionWireMessage(platforms[delegate].wire, "singleline-quote-"+delegate, "101", quotedInstruction)
					assertNoWakeAllowingHint(delegate, "quoted permission instruction excerpt")
				}
				referencedNotice := &discordgo.Message{ID: "notice-source", ChannelID: "900", Author: &discordgo.User{ID: "101", Username: "fixture", Bot: true}, Content: notice, Timestamp: time.Now()}
				for _, delegate := range []string{"102", "103"} {
					receivePermissionWireMessageWithReference(platforms[delegate].wire, "reply-reference-"+delegate, "101", "<@"+delegate+"> please review", referencedNotice)
					assertNoWakeAllowingHint(delegate, "replied permission notice reference")
				}
				assertQuiet := func(target, stage string) {
					t.Helper()
					select {
					case prompt := <-sessions[target].prompts:
						t.Fatalf("%s woke %s: %s", stage, target, prompt)
					case text := <-platforms[target].out:
						t.Fatalf("%s made %s speak: %s", stage, target, text)
					case <-time.After(quietWait):
					}
				}
				if roleMention {
					receivePermissionWireMessage(platforms["104"].wire, "notice-104", "101", notice)
					assertQuiet("104", "permission notice")
				}
				receivePermissionWireMessage(platforms["101"].wire, "reply-allow-all", "102", "<@101> /permit "+match[1]+" allow all")
				select {
				case text := <-platforms["101"].out:
					t.Fatalf("delegated allow-all produced a decision or receipt: %s", text)
				default:
				}
				for _, delegate := range []string{"102", "103"} {
					receivePermissionWireMessage(platforms["101"].wire, "reply-"+delegate, delegate, "<@101> /permit "+match[1]+" allow")
				}
				if got := sessions["101"].calls.Load(); got != 1 {
					t.Fatalf("adapter decisions=%d", got)
				}
				receipts := 0
			drain:
				for {
					select {
					case text := <-platforms["101"].out:
						if strings.Contains(text, match[1]) {
							receipts++
						}
					default:
						break drain
					}
				}
				if receipts != 1 {
					t.Fatalf("decision receipts=%d", receipts)
				}
				staleNotice := notice + "\n\n> allow all"
				for _, target := range []string{"102", "104"} {
					if target == "104" && !roleMention {
						continue
					}
					drainTarget(target)
					receivePermissionWireMessage(platforms[target].wire, "stale-notice-"+target, "101", staleNotice)
					assertQuiet(target, "stale permission notice")
				}
				task, found, err := owner.TeamTask(42)
				if err != nil || !found || task.WS != "discord:900" || task.Chat != "discord:800" || (task.SessionEngine != "" && task.SessionEngine != "101") {
					t.Fatalf("workspace task changed: %+v, %v", task, err)
				}
			})
		}
	}
}
