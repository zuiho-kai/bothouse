package core

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Record attachments at the agent boundary after the first turn ends.
type secretaryMediaSession struct {
	secretaryBusySession
	media chan string
}

func (s *secretaryMediaSession) Send(prompt, id string, images []ImageAttachment, files []FileAttachment) error {
	if len(images) == 1 && len(files) == 1 {
		s.media <- string(images[0].Data) + "|" + string(files[0].Data)
	}
	return s.abortTurnSession.Send(prompt, id, images, files)
}

func TestSecretaryItemIngress(t *testing.T) {
	const key = "test:main:user"
	const supplement = "补充一下 #2 的要求，保留原件"
	for _, tc := range []struct {
		name, text                              string
		handoff                                 int
		attachment, queue, forward, steer, fail bool
		wantReply                               string
	}{
		{name: "status", text: "#2 做到哪了？", wantReply: "#2 验证结果 · 乙 · 在做 · 已核对第一份"},
		{name: "status past summary limit", text: "#10 进度如何", wantReply: "#10 归档"},
		{name: "other channel", text: "#11 做到哪了", wantReply: "本频道"},
		{name: "supplement", text: supplement, handoff: 2, forward: true, wantReply: "给 #2 的补充已排队"},
		{name: "other channel supplement", text: "补充一下 #11 的要求", handoff: 11, wantReply: "原消息未转交"},
		{name: "workspace taken by another item", text: supplement, handoff: 1, queue: true},
		{name: "send fails", text: supplement, handoff: 2, fail: true, queue: true},
		{name: "no workspace", text: supplement, queue: true},
		{name: "attachment assignment", text: "再处理一份新材料", attachment: true, queue: true},
		{name: "attachment only", attachment: true, queue: true},
		{name: "attachment with number", text: supplement, handoff: 2, attachment: true, queue: true},
		{name: "redirect current", text: "补充一下当前任务的要求，保留原件", steer: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			main := &secretaryMediaSession{media: make(chan string, 2)}
			main.events = make(chan Event, 8)
			p := &replyCtxRecordingPlatform{stubPlatformEngine: stubPlatformEngine{n: "test"}}
			e := NewEngine("lead", &queueTurnAgent{s: main, mid: true}, []Platform{p}, "", LangChinese)
			defer e.Stop()
			e.dataDir = t.TempDir()
			e.SetTeam(t.TempDir(), "lead", true)
			e.SetGateLocal(true)
			items := []teamTaskBoardItem{
				{ID: 1, Chat: "test:main", What: "修复通知", Who: "甲"},
				{ID: 2, Chat: "test:main", What: "验证结果", Who: "乙", Status: "已核对第一份"},
				{ID: 11, Chat: "test:else", What: "他组私密项目", Who: "丁", WS: "test:other", Where: "other.md"},
			}
			last := 3
			if tc.name == "status past summary limit" {
				last = 10
			}
			for i := 3; i <= last; i++ {
				items = append(items, teamTaskBoardItem{ID: i, Chat: "test:main", What: "归档"})
			}
			args := filepath.Join(e.dataDir, "args")
			if tc.handoff != 0 {
				now := time.Now()
				items[1].WS = "test:ws"
				items[1].Where = "work.md"
				items[1].Bound = now.Format(time.RFC3339Nano)
				st := map[string]any{"version": teamWorkspaceStateVersion, "handoffs": map[string][]TeamHandoff{
					"test:ws":    {{Chat: "test:main", Board: tc.handoff, At: now.Add(-time.Second)}},
					"test:other": {{Chat: "test:else", Board: 11, At: now.Add(-time.Second)}},
				}}
				b, err := json.Marshal(st)
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(teamWorkspacePath(e.dataDir), b, 0600); err != nil {
					t.Fatal(err)
				}
				lead := filepath.Join(e.dataDir, "collaboration", "runtime", "lead")
				if err := os.MkdirAll(lead, 0700); err != nil {
					t.Fatal(err)
				}
				script := "#!/bin/sh\nprintf '%s\\n' \"$@\" >>args\n"
				if tc.fail {
					script += "exit 1\n"
				}
				if err := os.WriteFile(filepath.Join(lead, "th"), []byte(script), 0700); err != nil {
					t.Fatal(err)
				}
			}
			writeReviewBoard(t, e, items...)
			send := func(id, text string, media bool) {
				msg := &Message{SessionKey: key, Platform: "test", UserID: "user", UserName: "用户", MessageID: id, ReplyCtx: id, Content: text, Mentioned: true}
				if media {
					msg.Images = []ImageAttachment{{MimeType: "image/png", FileName: "p.png", Data: []byte("pic")}}
					msg.Files = []FileAttachment{{MimeType: "text/plain", FileName: "a.txt", Data: []byte("doc")}}
				}
				e.ReceiveMessage(p, msg)
			}
			session := e.sessions.GetOrCreateActive(key)
			send("start", "处理事项 A", false)
			waitFor(t, "first turn", func() bool { main.mu.Lock(); defer main.mu.Unlock(); return len(main.prompts) == 1 })
			send("item", tc.text, tc.attachment)
			if tc.forward {
				send("item", tc.text, false)
			}
			main.mu.Lock()
			if main.cancels != 0 || len(main.inserts) > 1 || (len(main.inserts) == 1) != tc.steer {
				t.Errorf("cancels=%d inserts=%q", main.cancels, main.inserts)
			}
			main.mu.Unlock()
			if !session.Busy() {
				t.Error("first turn ended")
			}
			got, _ := os.ReadFile(args)
			if tc.forward || tc.fail {
				if string(got) != "say\n--secretary\n2\n"+supplement+"\n" {
					t.Errorf("wrong th args: %q", got)
				}
			} else if len(got) != 0 {
				t.Errorf("misdirected th args: %q", got)
			}
			if tc.wantReply != "" || tc.queue {
				var replies []string
				for _, ev := range p.recordedEvents() {
					if ev.replyCtx == "item" && ev.op == "reply" {
						replies = append(replies, ev.content)
					}
				}
				if len(replies) != 1 || !strings.Contains(replies[0], tc.wantReply) || strings.Contains(replies[0], "他组私密") || strings.Contains(replies[0], "修复通知") {
					t.Errorf("got replies %q", replies)
				}
			}
			main.events <- Event{Type: EventResult, Content: "完成", Done: true}
			waitFor(t, "queue drained", func() bool { return !session.Busy() })
			main.mu.Lock()
			defer main.mu.Unlock()
			if tc.queue && (len(main.prompts) != 2 || !strings.Contains(main.prompts[1], tc.text)) || !tc.queue && len(main.prompts) != 1 {
				t.Errorf("got %d turns, queue=%v", len(main.prompts), tc.queue)
			}
			if tc.attachment {
				select {
				case media := <-main.media:
					if media != "pic|doc" {
						t.Errorf("media=%q", media)
					}
				default:
					t.Error("missing attachment at agent")
				}
			}
		})
	}
}
