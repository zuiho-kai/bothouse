package dsh

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/core"
)

type permissionEnginePlatform struct{ replies chan string }

func (*permissionEnginePlatform) Name() string                    { return "test" }
func (*permissionEnginePlatform) Start(core.MessageHandler) error { return nil }
func (p *permissionEnginePlatform) Reply(_ context.Context, _ any, text string) error {
	p.replies <- text
	return nil
}
func (p *permissionEnginePlatform) Send(ctx context.Context, reply any, text string) error {
	return p.Reply(ctx, reply, text)
}
func (*permissionEnginePlatform) Stop() error { return nil }

func TestDSHPermissionFallbackEngineIngress(t *testing.T) {
	for _, tc := range []struct {
		name, mode, log string
		failLoad        bool
	}{
		{name: "reduce permissions", mode: "default", log: pinnedFullAccessLog},
		{name: "increase permissions", mode: "danger-full-access", log: strings.ReplaceAll(strings.ReplaceAll(pinnedFullAccessLog, "danger-full-access", "read-only"), "never", "ask")},
		{name: "genuine resume failure", mode: "danger-full-access", log: pinnedFullAccessLog, failLoad: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := map[string]any{}
			if tc.failLoad {
				env["DSH_PERM_TEST_FAIL_LOAD"] = "1"
			}
			a, record := newPermTestAgent(t, tc.mode, env)
			const id = "aaaaaaaa-0000-0000-0000-000000000003"
			writeDSHLog(t, a.home, id, tc.log)
			store := filepath.Join(t.TempDir(), "sessions.json")
			sessions := core.NewSessionManager(store)
			session := sessions.GetOrCreateActive("test:permissions")
			session.SetAgentSessionID(id, a.Name())
			session.AddHistory("user", "earlier permission task")
			sessions.Save()
			p := &permissionEnginePlatform{replies: make(chan string, 32)}
			e := core.NewEngine("test", a, []core.Platform{p}, store, core.LangChinese)
			t.Cleanup(func() { e.Stop() })
			e.ReceiveMessage(p, &core.Message{SessionKey: "test:permissions", Platform: p.Name(), MessageID: "change", UserID: "human", Content: "continue permission task", Mentioned: true, ReplyCtx: "local"})
			wantNotice := "权限设置已更改"
			if tc.failLoad {
				wantNotice = "旧会话恢复失败"
			}
			var output string
			timeout := time.After(20 * time.Second)
			for !strings.Contains(output, wantNotice) || !strings.Contains(output, "permission-session-answer") {
				select {
				case reply := <-p.replies:
					output += reply + "\n"
				case <-timeout:
					t.Fatalf("missing answer or notice: %s", output)
				}
			}
			if !tc.failLoad && (strings.Contains(output, "恢复失败") || strings.Contains(output, "⚠️")) {
				t.Fatalf("expected change reported as a failure: %s", output)
			}
			envs, requests := recorded(t, record)
			if strings.Count(requests, "session/new\n") != 1 || strings.Contains(requests, "session/set_mode") {
				t.Fatalf("unexpected ACP requests: %s", requests)
			}
			if !tc.failLoad && (len(envs) != 1 || envs[0] != dshPermissionMode(tc.mode) || strings.Contains(requests, "session/load")) {
				t.Fatalf("changed preset resumed or started incorrectly: %s", requests)
			}
			if tc.failLoad && !strings.Contains(requests, "session/load") {
				t.Fatalf("genuine load failure was not exercised: %s", requests)
			}
			if !strings.Contains(requests, "earlier permission task") || !strings.Contains(requests, "continue permission task") {
				t.Fatalf("handoff or new request lost: %s", requests)
			}
		})
	}
}

// Existing DSH members whose stored mode was auto-written "yolo" and who have an existing
// workspace-write + ask session must keep running in workspace-write and resume that session.
func TestDSHUpgradeLegacyYoloResumesWorkspaceWriteSession(t *testing.T) {
	a, record := newPermTestAgent(t, "yolo", nil)
	const id = "aaaaaaaa-0000-0000-0000-000000000004"
	legacyLog := strings.ReplaceAll(strings.ReplaceAll(pinnedFullAccessLog, "danger-full-access", "workspace-write"), "never", "ask")
	writeDSHLog(t, a.home, id, legacyLog)
	store := filepath.Join(t.TempDir(), "sessions.json")
	sessions := core.NewSessionManager(store)
	session := sessions.GetOrCreateActive("test:legacy")
	session.SetAgentSessionID(id, a.Name())
	sessions.Save()
	p := &permissionEnginePlatform{replies: make(chan string, 16)}
	e := core.NewEngine("test", a, []core.Platform{p}, store, core.LangChinese)
	t.Cleanup(func() { e.Stop() })
	e.ReceiveMessage(p, &core.Message{SessionKey: "test:legacy", Platform: p.Name(), MessageID: "resume", UserID: "human", Content: "keep going", Mentioned: true, ReplyCtx: "local"})
	var output string
	timeout := time.After(20 * time.Second)
	for !strings.Contains(output, "permission-session-answer") {
		select {
		case reply := <-p.replies:
			output += reply + "\n"
		case <-timeout:
			t.Fatalf("missing answer: %s", output)
		}
	}
	envs, requests := recorded(t, record)
	if len(envs) != 1 || envs[0] != dshWorkspaceWrite {
		t.Fatalf("DSH_PERMISSION_MODE = %v, want [%s]", envs, dshWorkspaceWrite)
	}
	if !strings.Contains(requests, "session/load\n") || strings.Contains(requests, "session/new\n") {
		t.Fatalf("expected existing session resumed without fresh session fallback: %s", requests)
	}
}
