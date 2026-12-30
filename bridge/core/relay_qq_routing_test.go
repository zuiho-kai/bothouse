package core

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestParseSessionKeyPartsRouting(t *testing.T) {
	for _, tc := range []struct{ key, platform, chat string }{
		{"qq:g:12345", "qq", "12345"},
		{"qq:12345:67890", "qq", "12345"},
		{"qq:12345", "qq", "12345"},
		{"dingtalk:g:cid123", "dingtalk", "cid123"},
		{"discord:room:user", "discord", "room"},
		{"feishu:room", "feishu", "room"},
		{"relay:source:qq:g:12345", "relay", "qq:g:12345"},
	} {
		t.Run(tc.key, func(t *testing.T) {
			platform, chat, err := parseSessionKeyParts(tc.key)
			if err != nil || platform != tc.platform || chat != tc.chat {
				t.Fatalf("parse = (%q, %q, %v), want (%q, %q, nil)", platform, chat, err, tc.platform, tc.chat)
			}
		})
	}
	if _, _, err := parseSessionKeyParts("invalid"); err == nil {
		t.Fatal("invalid key accepted")
	}
}

func TestQQRelayWorkspaceRouting(t *testing.T) {
	for _, source := range []string{"qq:g:12345", "qq:12345:67890"} {
		t.Run(source, func(t *testing.T) {
			base := t.TempDir()
			work := normalizeWorkspacePath(filepath.Join(base, "project"))
			if err := os.MkdirAll(work, 0755); err != nil {
				t.Fatal(err)
			}
			e := newTestEngineWithMultiWorkspaceAgent(t, base)
			t.Cleanup(e.cancel)
			e.platforms = []Platform{&mockChannelResolver{name: "qq"}}
			e.workspaceBindings.Bind("project:test", "qq:12345", "project", work)
			_, wantSessions, err := e.getOrCreateWorkspaceAgent(work)
			if err != nil {
				t.Fatal(err)
			}
			_, sessions, key, err := e.relayContextForSourceSessionKey("source", source)
			if err != nil {
				t.Fatalf("relay workspace lookup: %v", err)
			}
			if sessions != wantSessions || key != "relay:source:qq:g:12345" {
				t.Fatalf("relay context = (%p, %q), want (%p, canonical group key)", sessions, key, wantSessions)
			}
		})
	}
}

func TestQQRelayGroupBindingRouting(t *testing.T) {
	for _, source := range []string{"qq:g:12345", "qq:12345:67890"} {
		t.Run(source, func(t *testing.T) {
			p := &stubPlatformEngine{n: "qq"}
			e := NewEngine("source", &stubAgent{}, []Platform{p}, "", LangEnglish)
			peer := NewEngine("target", &stubAgent{}, nil, "", LangEnglish)
			t.Cleanup(e.cancel)
			t.Cleanup(peer.cancel)
			rm := NewRelayManager("")
			rm.RegisterEngine("source", e)
			rm.RegisterEngine("target", peer)
			e.relayManager = rm
			e.cmdBind(p, &Message{SessionKey: source}, []string{"target"})
			binding := rm.GetBinding("12345")
			if binding == nil || binding.Bots["source"] != "source" || binding.Bots["target"] != "target" {
				t.Fatalf("/bind did not populate bare group binding: %+v", binding)
			}
			if err := relaySendOK(t, rm, "source", "target", source); err != nil {
				t.Fatalf("bound relay: %v", err)
			}
		})
	}
}

func TestQQRelayConversationIsolation(t *testing.T) {
	for _, tc := range []struct{ source, want string }{
		{"qq:g:12345", "relay:source:qq:g:12345"},
		{"qq:12345:67890", "relay:source:qq:g:12345"},
		{"qq:12345", "relay:source:qq:12345"},
		{"relay:upstream:qq:g:12345", "relay:source:relay:qq:g:12345"},
	} {
		for _, scope := range []string{"", "job:attempt"} {
			t.Run(tc.source+"/"+scope, func(t *testing.T) {
				e := NewEngine("target", &relayMemoryAgent{}, nil, "", LangEnglish)
				t.Cleanup(e.cancel)
				_, err := e.handleRelay(context.Background(), "source", tc.source, "", "hello", scope, nil, nil, nil)
				if err != nil {
					t.Fatal(err)
				}
				want := tc.want
				if scope != "" {
					want += ":task:" + scope
				}
				if e.sessions.ActiveSessionID(want) == "" {
					t.Fatalf("relay conversation missing: %s", want)
				}
				if tc.source != "qq:12345" && e.sessions.ActiveSessionID("relay:source:qq:12345") != "" {
					t.Fatal("group relay collided with private chat")
				}
			})
		}
	}
}

type customKeyParserPlatform struct {
	stubPlatformEngine
	resolved map[string]string
}

func (p *customKeyParserPlatform) ResolveChannelName(id string) (string, error) {
	if name, ok := p.resolved[id]; ok {
		return name, nil
	}
	return id, nil
}

func (p *customKeyParserPlatform) ParseSessionKey(sessionKey string) (string, bool) {
	parts := strings.Split(sessionKey, ":")
	if len(parts) >= 3 && parts[0] == p.n && parts[1] == "room" {
		return parts[2], true
	}
	return "", false
}

func TestSessionKeyParserCapability(t *testing.T) {
	const sourceKey = "custom:room:98765:user42"
	base := t.TempDir()
	work := normalizeWorkspacePath(filepath.Join(base, "project"))
	if err := os.MkdirAll(work, 0o755); err != nil {
		t.Fatal(err)
	}

	p := &customKeyParserPlatform{
		stubPlatformEngine: stubPlatformEngine{n: "custom"},
		resolved:           map[string]string{"98765": "project"},
	}
	e := newTestEngineWithMultiWorkspaceAgent(t, base)
	t.Cleanup(e.cancel)
	e.platforms = []Platform{p}
	peer := NewEngine("target", &relayMemoryAgent{}, nil, "", LangEnglish)
	t.Cleanup(peer.cancel)

	rm := NewRelayManager("")
	rm.RegisterEngine(e.name, e)
	rm.RegisterEngine("target", peer)
	e.relayManager = rm

	e.cmdBind(p, &Message{SessionKey: sourceKey}, []string{"target"})
	if b := rm.GetBinding("98765"); b == nil || b.Bots[e.name] != e.name || b.Bots["target"] != "target" {
		t.Fatalf("/bind did not use SessionKeyParser chat ID: %+v", b)
	}
	if _, err := rm.Send(context.Background(), RelayRequest{
		From:       e.name,
		To:         "target",
		SessionKey: sourceKey,
		Message:    "go",
	}); err != nil {
		t.Fatalf("relay send via SessionKeyParser failed: %v", err)
	}

	e.workspaceBindings.Bind("project:test", "custom:98765", "project", work)
	_, wantSessions, err := e.getOrCreateWorkspaceAgent(work)
	if err != nil {
		t.Fatal(err)
	}
	_, gotSessions, _, err := e.relayContextForSourceSessionKey("source", sourceKey)
	if err != nil {
		t.Fatalf("relay workspace lookup via SessionKeyParser: %v", err)
	}
	if gotSessions != wantSessions {
		t.Fatalf("relay workspace sessions = %p, want %p", gotSessions, wantSessions)
	}
}
