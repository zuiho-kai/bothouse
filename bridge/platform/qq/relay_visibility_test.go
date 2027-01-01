package qq

import (
	"context"
	"sync"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/core"
)

// Keep the real reply-context parser; capture sends without contacting OneBot.
type relayGroupCapturePlatform struct {
	Platform
	mu     sync.Mutex
	groups []int64
	keys   []string
}

func (*relayGroupCapturePlatform) Start(core.MessageHandler) error { return nil }
func (*relayGroupCapturePlatform) Stop() error                     { return nil }
func (p *relayGroupCapturePlatform) Reply(ctx context.Context, rc any, text string) error {
	return p.Send(ctx, rc, text)
}
func (p *relayGroupCapturePlatform) Send(_ context.Context, rc any, _ string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	reply := rc.(*replyContext)
	p.groups = append(p.groups, reply.groupID)
	p.keys = append(p.keys, reply.sessionKey)
	return nil
}

func TestReconstructReplyCtxRelayGroupVisibility(t *testing.T) {
	for _, sourceKey := range []string{"qq:g:12345", "qq:12345:67890"} {
		t.Run(sourceKey, func(t *testing.T) {
			p := &relayGroupCapturePlatform{}
			session := &outboundCaptureSession{prompts: make(chan string, 1), events: make(chan core.Event, 1)}
			source := core.NewEngine("source", &outboundCaptureAgent{session}, []core.Platform{p}, "", core.LangEnglish)
			target := core.NewEngine("target", &outboundCaptureAgent{session}, []core.Platform{p}, "", core.LangEnglish)
			t.Cleanup(func() { _ = source.Stop(); _ = target.Stop() })
			rm := core.NewRelayManager("")
			rm.RegisterEngine("source", source)
			rm.RegisterEngine("target", target)
			// Allow both lookup forms so a binding regression cannot hide a bad echo.
			for _, chat := range []string{"12345", "g:12345"} {
				rm.Bind("qq", chat, map[string]string{"source": "source", "target": "target"})
			}
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			if _, err := rm.Send(ctx, core.RelayRequest{From: "source", To: "target", SessionKey: sourceKey, Message: "hello"}); err != nil {
				t.Fatal(err)
			}
			p.mu.Lock()
			defer p.mu.Unlock()
			if len(p.groups) != 2 {
				t.Fatalf("visibility echoes = %d, want request and response", len(p.groups))
			}
			for i, group := range p.groups {
				if group != 12345 || p.keys[i] != "qq:12345:relay" {
					t.Errorf("echo parsed as groupID=%d from %q, want groupID=12345", group, p.keys[i])
				}
			}
		})
	}
}

func TestPlatformQQParseSessionKey(t *testing.T) {
	var parser core.SessionKeyParser = &Platform{}
	for _, tc := range []struct {
		key  string
		want string
		ok   bool
	}{
		{"qq:g:12345", "12345", true},
		{"qq:g:12345:extra", "12345", true},
		{"qq:12345:67890", "12345", true},
		{"qq:12345", "12345", true},
		{"qq:g:", "", false},
		{"discord:12345", "", false},
		{"invalid", "", false},
	} {
		got, ok := parser.ParseSessionKey(tc.key)
		if got != tc.want || ok != tc.ok {
			t.Errorf("ParseSessionKey(%q) = (%q, %v), want (%q, %v)", tc.key, got, ok, tc.want, tc.ok)
		}
	}
}
