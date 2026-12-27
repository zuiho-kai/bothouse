package core

import (
	"bytes"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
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
		{name: "status", text: "#2 做到哪了？", wantReply: "#2 验证结果 · 乙 · 进行中 · 已核对第一份"},
		{name: "status past summary limit", text: "#10 进度如何", wantReply: "#10 归档"},
		{name: "English summary", text: "status", wantReply: "Tasks in progress in this channel: 3"},
		{name: "English unavailable", text: "#11 status", wantReply: "Item #11 is not visible"},
		{name: "English supplement", text: supplement, handoff: 2, forward: true, wantReply: "Your update for #2 is queued."},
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
			if strings.HasPrefix(tc.name, "English") {
				e.i18n.SetLang(LangEnglish)
			}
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
			var handoff string
			if tc.handoff != 0 {
				now := time.Now()
				handoff = teamHandoffID(TeamHandoff{At: now.Add(-time.Second)})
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
				script := `#!/usr/bin/env python3
import sys
with open("args", "a", encoding="utf-8", newline="") as f:
    print(*sys.argv[1:], sep="\n", file=f)
`
				if tc.fail {
					script += "sys.exit(1)\n"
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
				if string(got) != "say\n--secretary\ntest:ws\n"+items[1].Bound+"\n"+handoff+"\n2\n"+supplement+"\n" {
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
				if len(replies) != 1 || !strings.Contains(replies[0], tc.wantReply) || strings.Contains(replies[0], "他组私密") || tc.text != "status" && strings.Contains(replies[0], "修复通知") {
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

func TestSecretaryTimerStaysOnOriginalHandoff(t *testing.T) {
	for _, next := range []int{0, 7, 8} {
		e, agent, ts := taskTimerFixture(t)
		bg := ts.store.Get("bg")
		api := &APIServer{timer: ts, engines: map[string]*Engine{e.name: e}}
		add := func() *httptest.ResponseRecorder {
			raw, err := json.Marshal(TimerAddRequest{Project: e.name, SessionKey: bg.SessionKey, Delay: "1h", Prompt: "update", Forward: true, SupplementBoard: 7, TaskHandoff: bg.TaskHandoff})
			if err != nil {
				t.Fatal(err)
			}
			rec := httptest.NewRecorder()
			api.handleTimerAdd(rec, httptest.NewRequest(http.MethodPost, "/timer/add", bytes.NewReader(raw)))
			return rec
		}
		rec := add()
		var added TimerJob
		if rec.Code != http.StatusOK || json.Unmarshal(rec.Body.Bytes(), &added) != nil || added.SupplementBoard != 7 || added.TaskHandoff != bg.TaskHandoff || !added.OwnerOnly || added.SessionMode != "reuse" {
			t.Fatalf("add: %s", rec.Body)
		}
		job := ts.store.Get(added.ID)
		session := e.sessions.GetOrCreateActive(job.SessionKey)
		if !session.TryLock() {
			t.Fatal("expected idle session")
		}
		err := e.ExecuteTimerJob(job)
		session.UnlockWithoutUpdate()
		if !errors.Is(err, errTimerSessionBusy) {
			t.Fatalf("busy supplement must stay on scheduler: %v", err)
		}
		if !ts.deliverToTask(e, job) {
			t.Fatal("original handoff rejected")
		}
		if next == 0 {
			teamWorkspaceStore.mu.Lock()
			_, err := transitionTeamTaskLocked(e.dataDir, teamTaskEvent{ID: 7, To: TeamTaskClosed, By: "test"}, time.Now())
			teamWorkspaceStore.mu.Unlock()
			if err != nil {
				t.Fatal(err)
			}
		} else {
			if _, err := e.ParkTeamWorkspaceWhy(job.SessionKey, "", time.Time{}, "workspace park", false); err != nil {
				t.Fatal(err)
			}
			if err := e.ClaimTeamWorkspaceTask("discord:chatA", "ws1", "工作区1", "", "new", next); err != nil {
				t.Fatal(err)
			}
		}
		if rec := add(); rec.Code != http.StatusConflict {
			t.Fatalf("stale target accepted: %s", rec.Body)
		}
		if err := e.ExecuteTimerJob(job); err == nil || !strings.Contains(err.Error(), "handoff changed") {
			t.Fatalf("turn admitted after reassignment: %v", err)
		}
		if ts.deliverToTask(e, job) || !ts.store.Get(job.ID).Fired || agent.session.normal.Load()+agent.session.strict.Load() != 0 {
			t.Fatalf("supplement survived a new handoff to #%d: %+v", next, job)
		}
	}
}

func TestSecretarySupplementRestartReplay(t *testing.T) {
	for _, tc := range []struct {
		name     string
		next     int
		ordinary bool
		late     bool
		want     string
	}{
		{name: "unchanged", want: "supplement"},
		{name: "reclaimed", next: 7},
		{name: "reclaimed just before delivery", next: 7, late: true},
		{name: "reassigned", next: 8},
		{name: "ordinary message survives reassignment", next: 8, ordinary: true, want: "ordinary"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e, agent, ts := taskTimerFixture(t)
			job := ts.store.Get("bg")
			job.SupplementBoard, job.Forward, job.OwnerOnly, job.SessionMode, job.Prompt = 7, true, true, "reuse", "supplement"
			mark := RestartDrainPath(e.dataDir)
			if err := os.MkdirAll(filepath.Dir(mark), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(mark, []byte(strconv.FormatInt(time.Now().Add(time.Minute).Unix(), 10)), 0600); err != nil {
				t.Fatal(err)
			}
			if tc.ordinary {
				msg := &Message{SessionKey: job.SessionKey, Platform: "discord", Content: "ordinary"}
				if !holdMessageForRestart(e, msg, job.SessionKey, "", nil) {
					t.Fatal("ordinary message not held")
				}
			}
			ts.executeJob(job.ID)
			ClearRestartDrain(e.dataDir)
			j, err := OpenTurnJournal(TurnJournalPath(e.dataDir, e.name))
			if err != nil {
				t.Fatal(err)
			}
			entries := j.Inherited()
			if !ts.store.Get(job.ID).Fired || len(entries) == 0 || !entries[0].Held || len(agent.session.prompts) != 0 {
				t.Fatalf("expected fired timer with held delivery: %+v", entries)
			}
			reassign := func() error {
				if _, err := e.ParkTeamWorkspaceWhy(job.SessionKey, "", time.Time{}, "workspace park", false); err != nil {
					return err
				}
				return e.ClaimTeamWorkspaceTask("discord:chatA", "ws1", "工作区1", "", "new", tc.next)
			}
			if tc.late {
				e.turnResumeHooks.deliver = func(_ TurnJournalEntry, replay *TimerJob) error {
					if err := reassign(); err != nil {
						t.Errorf("reassign: %v", err)
						return err
					}
					return e.ExecuteTimerJob(replay)
				}
			} else if tc.next != 0 {
				if err := reassign(); err != nil {
					t.Fatal(err)
				}
			}
			e.turnResumeHooks.retryFor = time.Millisecond
			var prompts []string
			for _, plan := range planTurnResumes(entries, turnResumeEnv{now: time.Now(), timerWillRerun: e.timerWillRerun}) {
				if plan.action != turnResumeDeliver {
					continue
				}
				done := make(chan struct{})
				go func() {
					e.deliverTurnResume(plan.entry)
					close(done)
				}()
				select {
				case got := <-agent.session.prompts:
					prompts = append(prompts, got)
					inputDone(agent, "ok")
					<-done
				case <-done:
				}
			}
			if left := e.turnJournalStore().List(); len(left) != 0 {
				t.Fatalf("%d replay entries still pending", len(left))
			}
			got := strings.Join(prompts, "\n")
			if tc.want == "" {
				if len(prompts) > 0 {
					t.Fatalf("stale supplement reached agent (%d prompts)", len(prompts))
				}
			} else if len(prompts) != 1 || !strings.Contains(got, tc.want) || tc.ordinary && strings.Contains(got, "supplement") {
				t.Fatalf("want only %q after restart, got %d prompts", tc.want, len(prompts))
			}
		})
	}
}
