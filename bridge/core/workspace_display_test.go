package core

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
)

// wsDisplayPlatform is a Discord-like card platform that records every message by where it
// went (the workspace "ws" or the task post "thread:post9"), what is still live, and deletions.
type wsDisplayPlatform struct {
	stubCompactProgressPlatform
	mu       sync.Mutex
	nextID   int
	live     map[string]wsMsg // id -> message still in the channel
	order    []string
	deleted  int
	detailed []any
}

type wsMsg struct {
	where, body string
}

func (p *wsDisplayPlatform) where(rc any) string { return fmt.Sprint(rc) }

func (p *wsDisplayPlatform) add(rc any, body string) string {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.nextID++
	id := fmt.Sprintf("m%d", p.nextID)
	if p.live == nil {
		p.live = map[string]wsMsg{}
	}
	p.live[id] = wsMsg{p.where(rc), body}
	p.order = append(p.order, id)
	return id
}

func (p *wsDisplayPlatform) Send(_ context.Context, rc any, content string) error {
	p.add(rc, content)
	return nil
}
func (p *wsDisplayPlatform) Reply(ctx context.Context, rc any, content string) error {
	return p.Send(ctx, rc, content)
}
func (p *wsDisplayPlatform) SendPreviewStart(_ context.Context, rc any, content string) (any, error) {
	return p.add(rc, content), nil
}
func (p *wsDisplayPlatform) UpdateMessage(_ context.Context, h any, content string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	id := h.(string)
	if m, ok := p.live[id]; ok {
		m.body = content
		p.live[id] = m
	}
	return nil
}
func (p *wsDisplayPlatform) DeletePreviewMessage(_ context.Context, h any) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	delete(p.live, h.(string))
	p.deleted++
	return nil
}
func (p *wsDisplayPlatform) TaskThreadReplyCtx(t *Task) (any, bool) {
	if t == nil || t.ThreadID == "" {
		return nil, false
	}
	return "thread:" + t.ThreadID, true
}

// Like Discord: the card keeps every line of the turn.
func (p *wsDisplayPlatform) ProgressCardEntries() int       { return 1000 }
func (p *wsDisplayPlatform) ProgressCardLineLen() int       { return 80 }
func (p *wsDisplayPlatform) ProgressCardHideThinking() bool { return false }

func (p *wsDisplayPlatform) StartCardsDetailed(rc any) {
	p.mu.Lock()
	p.detailed = append(p.detailed, rc)
	p.mu.Unlock()
}

// messages lists what is still live in where: text messages and progress cards apart.
func (p *wsDisplayPlatform) messages(where string) (texts []string, cards []*ProgressCardPayload) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, id := range p.order {
		m, ok := p.live[id]
		if !ok || m.where != where {
			continue
		}
		if c, ok := ParseProgressCardPayload(m.body); ok {
			cards = append(cards, c)
		} else {
			texts = append(texts, m.body)
		}
	}
	return
}

// User 11-30: a workspace turn shows its normal output as messages, the steps on a card that
// stays, in the workspace and the task post, for every CLI — also when the turn ends NO_REPLY
// (「我任务卡也没了」「只是那些修改细节什么的进到那个压缩卡里面，它正常它输出……直接输出出去」).
// Runs the whole chain: agent events → workspace messages, card, post copy, NO_REPLY end.
func TestWorkspaceTurnDisplay(t *testing.T) {
	for _, tc := range []struct {
		name    string
		preview bool
		final   string
	}{
		{"claudecode_noreply_end", false, "NO_REPLY"},
		{"codex_reply_end", false, "【接】都改好了，测试过了。"},
		{"streaming_preview_noreply_end", true, "NO_REPLY"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := &wsDisplayPlatform{stubCompactProgressPlatform: stubCompactProgressPlatform{
				stubPlatformEngine: stubPlatformEngine{n: "discord"},
				style:              "card",
				supportPayload:     true,
			}}
			e := NewEngine("test", &stubAgent{}, []Platform{p}, "", LangChinese)
			t.Cleanup(e.cancel)
			e.SetDisplayConfig(DisplayCfg{Mode: "full", ThinkingMessages: true, ThinkingMaxLen: 300, ToolMaxLen: 500})
			e.streamPreview.Enabled = tc.preview
			key := "discord:ws9"
			e.workspaceChatForTest = func(s string) bool { return s == key }
			session := e.sessions.GetOrCreateActive(key)
			post := "post-" + tc.name
			task := &Task{ID: "t9", SessionKey: key, ThreadID: post, ForumPost: true, CreatedAt: time.Now()}
			e.publicProgress = &PublicProgress{records: map[string]*publicRun{"t9": {record: progressRecord{Task: task}}}}
			as := newControllableSession("ws-display-" + tc.name)
			state := &interactiveState{agentSession: as, platform: p, replyCtx: "ws"}
			e.interactiveStates[key] = state

			go func() {
				as.events <- Event{Type: EventText, Content: "先看一下进度卡的代码。"}
				as.events <- Event{Type: EventToolUse, ToolName: "Bash", ToolInput: "grep -n moveToMirror"}
				as.events <- Event{Type: EventToolResult, ToolName: "Bash", Content: "progress_compact.go:779"}
				as.events <- Event{Type: EventText, Content: "找到了，卡被挪走删掉，现在改。"}
				as.events <- Event{Type: EventThinking, Content: "DETAIL_THOUGHT"}
				as.events <- Event{Type: EventToolUse, ToolName: "Edit", ToolInput: "progress_compact.go"}
				as.events <- Event{Type: EventToolResult, ToolName: "Edit", Content: "ok"}
				as.events <- Event{Type: EventText, Content: tc.final}
				as.events <- Event{Type: EventResult, Done: true}
			}()
			e.processInteractiveEvents(state, session, e.sessions, key, "m1", time.Now(), nil, nil, state.replyCtx)

			texts, cards := p.messages("ws")
			joined := strings.Join(texts, "\n")
			for _, want := range []string{"先看一下进度卡的代码。", "找到了，卡被挪走删掉，现在改。"} {
				if !strings.Contains(joined, want) {
					t.Errorf("normal output %q not sent to the workspace: %q", want, texts)
				}
			}
			for _, leak := range []string{"grep -n", "DETAIL_THOUGHT", "progress_compact.go:779", "NO_REPLY"} {
				if strings.Contains(joined, leak) {
					t.Errorf("detail %q sent as a workspace message, want it on the card only: %q", leak, texts)
				}
			}
			if tc.final != "NO_REPLY" && !strings.Contains(joined, tc.final) {
				t.Errorf("final reply missing from the workspace: %q", texts)
			}
			if len(cards) != 1 {
				t.Fatalf("workspace cards = %d, want its card kept (deleted=%d)", len(cards), p.deleted)
			}
			card := cards[0]
			if card.Steps != 2 {
				t.Errorf("workspace card steps = %d, want 2", card.Steps)
			}
			var tools []string
			for _, it := range card.Items {
				if it.Kind == ProgressEntryToolUse {
					tools = append(tools, it.Tool)
				}
				if it.Kind == ProgressEntryInfo && strings.Contains(it.Text, "先看一下") {
					t.Errorf("normal output also put on the card: %q", it.Text)
				}
			}
			if strings.Join(tools, ",") != "Bash,Edit" {
				t.Errorf("card steps = %v, want every step from the first (Bash,Edit)", tools)
			}
			if p.deleted != 0 {
				t.Errorf("deleted %d messages, want none in a workspace turn", p.deleted)
			}
			if len(p.detailed) == 0 {
				t.Error("the workspace card was not started on its detailed view")
			}

			ptexts, pcards := p.messages("thread:" + post)
			if len(pcards) != 1 {
				t.Fatalf("post cards = %d, want a copy of the card in the task post", len(pcards))
			}
			pj := strings.Join(ptexts, "\n")
			for _, want := range []string{"先看一下进度卡的代码。", "找到了，卡被挪走删掉，现在改。"} {
				if strings.Count(pj, want) != 1 {
					t.Errorf("post has %q %d times, want once: %q", want, strings.Count(pj, want), ptexts)
				}
			}
		})
	}
}
