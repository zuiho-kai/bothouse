package acp

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/chenhg5/cc-connect/core"
)

const (
	hookAllowFirstAnswer   = "PUBLIC_ALLOW_FIRST_ANSWER"
	hookAllowToolAnswer    = "PUBLIC_ALLOW_TOOL_ANSWER"
	hookBlockedDraft       = "REJECTED_STOP_DRAFT"
	hookRewriteAnswer      = "PUBLIC_REWRITE_AFTER_STOP_BLOCK"
	hookPrivateAnswer      = "PUBLIC_AFTER_PRIVATE_ACP_OUTPUT"
	hookToolNarration      = "PRIVATE_NARRATION_BEFORE_REAL_TOOL"
	hookToolPrivateCommand = "PRIVATE_HOOK_TOOL_COMMAND"
	hookToolPrivateOutput  = "PRIVATE_HOOK_TOOL_OUTPUT"
	hookPrivateThought     = "PRIVATE_ACP_HOOK_THOUGHT"
)

func TestHookLifecycleACPProcess(t *testing.T) {
	if os.Getenv("ACP_HOOK_LIFECYCLE_HELPER") == "" {
		t.Skip("helper process")
	}
	scenario := os.Getenv("ACP_HOOK_LIFECYCLE_SCENARIO")
	record := os.Getenv("ACP_HOOK_LIFECYCLE_RECORD")
	dec, enc := json.NewDecoder(os.Stdin), json.NewEncoder(os.Stdout)
	for {
		var req inputRPCRequest
		if dec.Decode(&req) != nil {
			return
		}
		if len(req.ID) == 0 {
			continue
		}
		var result any = map[string]any{}
		switch req.Method {
		case "initialize":
			result = map[string]any{"protocolVersion": 1, "agentCapabilities": map[string]any{"sessionCapabilities": map[string]any{"close": map[string]any{}}}}
		case "session/new":
			result = map[string]any{"sessionId": "hook-native"}
		case "session/prompt":
			if !emitHookLifecycleScenario(enc, req.Params.SessionID, scenario) {
				return
			}
			result = map[string]any{"stopReason": "end_turn"}
			if err := enc.Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result}); err != nil {
				return
			}
			if record != "" {
				_ = os.WriteFile(record, []byte(scenario+"\n"), 0o600)
			}
			continue
		}
		if err := enc.Encode(map[string]any{"jsonrpc": "2.0", "id": req.ID, "result": result}); err != nil {
			return
		}
	}
}

func emitHookLifecycleScenario(enc *json.Encoder, sessionID, scenario string) bool {
	hookSeq := 0
	update := func(u map[string]any) bool {
		return enc.Encode(map[string]any{
			"jsonrpc": "2.0",
			"method":  "session/update",
			"params":  map[string]any{"sessionId": sessionID, "update": u},
		}) == nil
	}
	text := func(s string) bool {
		return update(map[string]any{
			"sessionUpdate": "agent_message_chunk",
			"content":       map[string]any{"type": "text", "text": s},
		})
	}
	hook := func(title, decision string) bool {
		hookSeq++
		meta := map[string]any{
			"cognition.ai/eventType":  "hook_execution",
			"cognition.ai/phase":      "stop",
			"cognition.ai/showOutput": true,
		}
		if decision != "" {
			meta["cognition.ai/decision"] = decision
		}
		return update(map[string]any{
			"sessionUpdate": "tool_call",
			"toolCallId":    fmt.Sprintf("stop-hook-%d", hookSeq),
			"title":         title,
			"status":        "completed",
			"_meta":         meta,
		})
	}
	image := func() bool {
		return update(map[string]any{
			"sessionUpdate": "agent_message_chunk",
			"content": map[string]any{
				"type":     "image",
				"mimeType": "image/png",
				"data":     base64.StdEncoding.EncodeToString([]byte("synthetic image")),
			},
		})
	}
	realTool := func() bool {
		if !update(map[string]any{
			"sessionUpdate": "tool_call",
			"toolCallId":    "real-tool-1",
			"title":         "bash",
			"kind":          "bash",
			"status":        "in_progress",
			"rawInput":      map[string]any{"command": hookToolPrivateCommand},
		}) {
			return false
		}
		return update(map[string]any{
			"sessionUpdate": "tool_call_update",
			"toolCallId":    "real-tool-1",
			"status":        "completed",
			"content": []any{map[string]any{
				"type":    "content",
				"content": map[string]any{"type": "text", "text": hookToolPrivateOutput},
			}},
		})
	}

	switch scenario {
	case "allow-first":
		return text(hookAllowFirstAnswer) && hook("Ran hook: fixture (stop)", "")
	case "allow-after-tool":
		return text(hookToolNarration) && realTool() && text(hookAllowToolAnswer) && hook("Ran hook: fixture (stop)", "")
	case "block-rewrite":
		return text(hookBlockedDraft) && hook("Hook block: fixture (stop)", "block") && text(hookRewriteAnswer) && hook("Ran hook: fixture (stop)", "")
	case "block-tool-rewrite":
		return text(hookBlockedDraft) && hook("Hook block: fixture (stop)", "block") && text("POSTBLOCK_PROGRESS_NARRATION") && realTool() && text(hookRewriteAnswer) && hook("Ran hook: fixture (stop)", "")
	case "block-image-rewrite":
		return text(hookBlockedDraft) && hook("Hook block: fixture (stop)", "block") && image() && hook("Ran hook: fixture (stop)", "")
	case "block-no-rewrite":
		return text(hookBlockedDraft) && hook("Hook block: fixture (stop)", "block")
	case "silent":
		return text("NO_REPLY") && hook("Ran hook: fixture (stop)", "")
	case "private-output":
		return text("<thinking>"+hookPrivateThought+"</thinking>"+hookPrivateAnswer) && hook("Ran hook: fixture (stop)", "")
	default:
		return text("unknown scenario")
	}
}

type hookLifecyclePlatform struct {
	mu            sync.Mutex
	sent          []string
	images        []core.ImageAttachment
	previewStarts []string
	previewEdits  []string
	nextPreview   int
}

func (*hookLifecyclePlatform) Name() string                    { return "discord" }
func (*hookLifecyclePlatform) Start(core.MessageHandler) error { return nil }
func (*hookLifecyclePlatform) Stop() error                     { return nil }
func (*hookLifecyclePlatform) ProgressStyle() string           { return "card" }
func (*hookLifecyclePlatform) SupportsProgressCardPayload() bool {
	return true
}

func (p *hookLifecyclePlatform) Reply(_ context.Context, _ any, s string) error {
	p.mu.Lock()
	p.sent = append(p.sent, s)
	p.mu.Unlock()
	return nil
}

func (p *hookLifecyclePlatform) Send(ctx context.Context, r any, s string) error {
	return p.Reply(ctx, r, s)
}

func (p *hookLifecyclePlatform) SendImage(_ context.Context, _ any, img core.ImageAttachment) error {
	p.mu.Lock()
	p.images = append(p.images, img)
	p.mu.Unlock()
	return nil
}

func (p *hookLifecyclePlatform) SendPreviewStart(_ context.Context, _ any, content string) (any, error) {
	p.mu.Lock()
	p.nextPreview++
	p.previewStarts = append(p.previewStarts, content)
	handle := fmt.Sprintf("preview-%d", p.nextPreview)
	p.mu.Unlock()
	return handle, nil
}

func (p *hookLifecyclePlatform) UpdateMessage(_ context.Context, _ any, content string) error {
	p.mu.Lock()
	p.previewEdits = append(p.previewEdits, content)
	p.mu.Unlock()
	return nil
}

func (p *hookLifecyclePlatform) DeletePreviewMessage(context.Context, any) error { return nil }

func (p *hookLifecyclePlatform) publicText() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return strings.Join(p.sent, "\n")
}

func (p *hookLifecyclePlatform) progressText() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return strings.Join(append(append([]string(nil), p.previewStarts...), p.previewEdits...), "\n")
}

func (p *hookLifecyclePlatform) imageCount() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.images)
}

func runHookLifecycleScenario(t *testing.T, scenario string) (*hookLifecyclePlatform, string) {
	t.Helper()
	record := filepath.Join(t.TempDir(), "prompt-done")
	agent := &Agent{
		cmd:     os.Args[0],
		args:    []string{"-test.run=^TestHookLifecycleACPProcess$"},
		workDir: t.TempDir(),
		extraEnv: []string{
			"ACP_HOOK_LIFECYCLE_HELPER=1",
			"ACP_HOOK_LIFECYCLE_SCENARIO=" + scenario,
			"ACP_HOOK_LIFECYCLE_RECORD=" + record,
		},
	}
	p := &hookLifecyclePlatform{}
	e := core.NewEngine("hook-lifecycle", agent, []core.Platform{p}, filepath.Join(t.TempDir(), "sessions.json"), core.LangEnglish)
	e.SetDisplayConfig(core.DisplayCfg{ToolMessages: false, ThinkingMessages: false, Mode: "full"})
	e.SetStreamPreviewCfg(core.StreamPreviewCfg{Enabled: false})
	t.Cleanup(func() { _ = e.Stop() })
	e.ReceiveMessage(p, &core.Message{Platform: p.Name(), SessionKey: "discord:hook-lifecycle", MessageID: "m1", UserID: "u1", Content: "run", ReplyCtx: "ctx", Mentioned: true})
	return p, record
}

func waitHookPublicText(t *testing.T, p *hookLifecyclePlatform, want string) string {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		got := p.publicText()
		if strings.Contains(got, want) {
			return got
		}
		time.Sleep(5 * time.Millisecond)
	}
	return p.publicText()
}

func waitHookPromptDone(t *testing.T, record string) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if b, err := os.ReadFile(record); err == nil && len(b) > 0 {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	t.Fatal("prompt did not finish")
}

func TestACPHookExecutionLifecycleWire(t *testing.T) {
	t.Run("allow_without_prior_tool_card", func(t *testing.T) {
		p, _ := runHookLifecycleScenario(t, "allow-first")
		public := waitHookPublicText(t, p, hookAllowFirstAnswer)
		if !strings.Contains(public, hookAllowFirstAnswer) {
			t.Fatalf("final answer missing from public sends: %q; progress=%q", public, p.progressText())
		}
		if n := strings.Count(public, hookAllowFirstAnswer); n != 1 {
			t.Fatalf("final answer delivered %d times, want once: %q", n, public)
		}
		if strings.Contains(p.progressText(), "Ran hook:") {
			t.Fatalf("hook lifecycle telemetry became a tool step: %q", p.progressText())
		}
	})

	t.Run("allow_with_prior_real_tool_card", func(t *testing.T) {
		p, _ := runHookLifecycleScenario(t, "allow-after-tool")
		public := waitHookPublicText(t, p, hookAllowToolAnswer)
		if !strings.Contains(public, hookAllowToolAnswer) {
			t.Fatalf("final answer missing from public sends: %q; progress=%q", public, p.progressText())
		}
		if n := strings.Count(public, hookAllowToolAnswer); n != 1 {
			t.Fatalf("final answer delivered %d times, want once: %q", n, public)
		}
		for _, private := range []string{hookToolNarration, hookToolPrivateCommand, hookToolPrivateOutput} {
			if strings.Contains(public, private) {
				t.Errorf("tool narration/detail escaped into public chat: %q in %q", private, public)
			}
		}
		if strings.Contains(p.progressText(), "Ran hook:") {
			t.Fatalf("hook lifecycle telemetry became a tool step: %q", p.progressText())
		}
	})

	t.Run("stop_block_sends_only_rewrite", func(t *testing.T) {
		p, _ := runHookLifecycleScenario(t, "block-rewrite")
		public := waitHookPublicText(t, p, hookRewriteAnswer)
		if !strings.Contains(public, hookRewriteAnswer) {
			t.Fatalf("rewrite missing from public sends: %q; progress=%q", public, p.progressText())
		}
		if strings.Contains(public, hookBlockedDraft) {
			t.Fatalf("blocked draft reached public chat: %q", public)
		}
		if n := strings.Count(public, hookRewriteAnswer); n != 1 {
			t.Fatalf("rewrite delivered %d times, want once: %q", n, public)
		}
	})

	t.Run("stop_block_stays_out_of_later_progress_card", func(t *testing.T) {
		p, _ := runHookLifecycleScenario(t, "block-tool-rewrite")
		public := waitHookPublicText(t, p, hookRewriteAnswer)
		if !strings.Contains(public, hookRewriteAnswer) {
			t.Fatalf("rewrite missing from public sends: %q; progress=%q", public, p.progressText())
		}
		if strings.Contains(public, hookBlockedDraft) || strings.Contains(p.progressText(), hookBlockedDraft) {
			t.Fatalf("blocked draft reached user-visible output: public=%q progress=%q", public, p.progressText())
		}
	})

	t.Run("stop_block_allows_image_only_rewrite", func(t *testing.T) {
		p, record := runHookLifecycleScenario(t, "block-image-rewrite")
		waitHookPromptDone(t, record)
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) && p.imageCount() == 0 {
			time.Sleep(5 * time.Millisecond)
		}
		if p.imageCount() != 1 {
			t.Fatalf("image-only rewrite delivered %d images, want 1; public=%q progress=%q", p.imageCount(), p.publicText(), p.progressText())
		}
		if strings.Contains(p.publicText(), hookBlockedDraft) || strings.Contains(p.progressText(), hookBlockedDraft) {
			t.Fatalf("blocked draft reached user-visible output: public=%q progress=%q", p.publicText(), p.progressText())
		}
	})

	t.Run("stop_block_without_rewrite_fails_without_draft", func(t *testing.T) {
		p, record := runHookLifecycleScenario(t, "block-no-rewrite")
		waitHookPromptDone(t, record)
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) && !strings.Contains(p.publicText(), "no public answer") {
			time.Sleep(5 * time.Millisecond)
		}
		public := p.publicText()
		if !strings.Contains(public, "no public answer") {
			t.Fatalf("blocked turn without replacement did not fail as no public answer: %q", public)
		}
		if strings.Contains(public, hookBlockedDraft) || strings.Contains(p.progressText(), hookBlockedDraft) {
			t.Fatalf("blocked draft reached user-visible output: public=%q progress=%q", public, p.progressText())
		}
	})

	t.Run("silent_reply_stays_silent", func(t *testing.T) {
		p, record := runHookLifecycleScenario(t, "silent")
		waitHookPromptDone(t, record)
		deadline := time.Now().Add(300 * time.Millisecond)
		for time.Now().Before(deadline) {
			if got := p.publicText(); got != "" {
				t.Fatalf("NO_REPLY turn produced public output: %q", got)
			}
			time.Sleep(5 * time.Millisecond)
		}
	})

	t.Run("private_acp_output_stays_private", func(t *testing.T) {
		p, _ := runHookLifecycleScenario(t, "private-output")
		public := waitHookPublicText(t, p, hookPrivateAnswer)
		if !strings.Contains(public, hookPrivateAnswer) {
			t.Fatalf("public answer missing after private output: %q", public)
		}
		if strings.Contains(public, hookPrivateThought) || strings.Contains(public, "<thinking>") {
			t.Fatalf("private ACP output leaked into public chat: %q", public)
		}
	})
}
