package core

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"
)

func TestContextEnvelopeBaseline(t *testing.T) { measureContextEnvelope(t, false) }
func TestContextEnvelopeContract(t *testing.T) { measureContextEnvelope(t, true) }

func measureContextEnvelope(t *testing.T, enforce bool) {
	t.Run("usage", func(t *testing.T) { measureContextUsage(t, enforce) })
	process := &inputTestSession{id: "fresh", events: make(chan Event, 32), prompts: make(chan string, 32)}
	receiver := &inputTestAgent{session: process, requested: make(chan string, 32)}
	platform := &exitTestPlatform{inputTestPlatform: inputTestPlatform{stubPlatformEngine: stubPlatformEngine{n: "discord"}}}
	engine := NewEngine("fixture", compactingTestAgent{receiver}, []Platform{platform}, "", LangEnglish)
	engine.SetDataDir(t.TempDir())
	t.Cleanup(func() { engine.cancel(); _ = engine.Stop() })
	addTeamPeer(t, engine, "fixture", true)
	const key = "discord:200"
	var rows []map[string]any
	for id := 100; id < 132; id++ {
		rows = append(rows, map[string]any{"id": id, "chat": key, "paused": "old", "what": "unrelated"})
	}
	writeReleaseBoard(t, engine, rows...)
	index := filepath.Join(engine.dataDir, "MEMORY.md")
	if err := os.WriteFile(index, []byte("- fixed-directory\n"+strings.Repeat("- 目录项目\n", 140)), 0600); err != nil {
		t.Fatal(err)
	}
	engine.SetMemoryIndex(index)
	session := engine.sessions.GetOrCreateActive(key)
	session.AddHistory("user", "定案：用蓝色，不用红色。")
	session.AddHistory("assistant", "long-tail-unique"+strings.Repeat("旧的执行细节", 1400))
	session.AddHistory("user", "纠正：保留原始编号。")
	session.SetHandoffFrom("old", "renewal")
	for step, who := range []string{"alice", "alice", "bobby"} {
		text := fmt.Sprintf("接着做 %d", step)
		engine.ReceiveMessage(platform, &Message{SessionKey: key, Platform: "discord", ChannelID: "200", MessageID: fmt.Sprint(900 + step), UserID: who, UserName: who, Content: text, Mentioned: true, ReplyCtx: key})
		prompt := inputPrompt(t, receiver)
		background := strings.Replace(prompt, text, "", 1)
		cost := sealTokens(background)
		t.Logf("envelope step=%d chars=%d tokens=%d", step, utf8.RuneCountInString(background), cost)
		if enforce {
			limit := 500
			if step == 0 {
				limit = 5000
				for _, required := range []string{rulesHead, "定案：用蓝色，不用红色。", "纠正：保留原始编号。", "workspace check"} {
					if !strings.Contains(prompt, required) {
						t.Errorf("cold start lost %q", required)
					}
				}
			} else if strings.Contains(prompt, "fixed-directory") || strings.Contains(prompt, rulesHead) {
				t.Errorf("step %d replayed shared context", step)
			}
			if cost > limit || strings.Contains(prompt, `"board":119`) || !strings.Contains(prompt, text) {
				t.Errorf("step %d: budget %d/%d, unrelated state or missing current message", step, cost, limit)
			}
		}
		inputDone(receiver, "ok")
		inputWait(t, func() bool { return !session.Busy() })
	}
}

func measureContextUsage(t *testing.T, enforce bool) {
	const key = "discord:200"
	logCost := func(name, text string) {
		t.Logf("usage case=%s chars=%d tokens=%d", name, utf8.RuneCountInString(text), sealTokens(text))
	}
	board := workspaceCheckFixture2986(t, teamWorkspaceState{Tasks: map[int]TeamTask{
		12: {ID: 12, State: TeamTaskClosed, Chat: key},
		13: {ID: 13, State: TeamTaskWorking, Chat: key},
	}}, []map[string]any{
		{"id": 12, "chat": key, "review_result": "needs_regression", "remaining": []string{"follow_up"}},
		{"id": 13, "chat": key, "backlog": "later"},
	}, nil)
	snapshot := (workspaceStateChecker{board}).currentTaskStateBlock(key)
	logCost("tasks", snapshot)
	if enforce && (!strings.Contains(snapshot, "needs_regression") || !strings.Contains(snapshot, "follow_up") || strings.Contains(snapshot, `"board":13`)) {
		t.Errorf("wrong task selection: %s", snapshot)
	}
	history := &historyPlatform{}
	for index := 101; index <= 108; index++ {
		history.history = append(history.history, ChannelHistoryMessage{ID: fmt.Sprint(index), Time: time.Now(), Author: "user", Content: fmt.Sprintf("%d %s", index, strings.Repeat("x", 1000))})
	}
	delegate := &delegatedTestPlatform{}
	engine := NewEngine("fixture", &stubAgent{}, []Platform{delegate}, "", LangEnglish)
	engine.SetDataDir(t.TempDir())
	defer engine.Stop()
	session := engine.sessions.GetOrCreateActive(key)
	session.SetLastSeenMsgID("100")
	back, _, ok := engine.channelBackfill(history, &Message{ChannelID: "200", MessageID: "200"}, session)
	logCost("history", back)
	if !ok || !strings.Contains(back, "108 ") || enforce && utf8.RuneCountInString(back) > 4000 {
		t.Error("history unavailable, missing latest message or oversized")
	}
	prompt := engine.withAgentInstructions("hello", "user", false, session, &stubAgent{})
	_, tail, found := strings.Cut(prompt, "[Bridge permission delegation")
	policy := ""
	if found {
		body, _, _ := strings.Cut(tail, "[Request and reference material]")
		policy = "[Bridge permission delegation" + body + "[Request and reference material]"
	}
	logCost("idle_policy", policy)
	if enforce && found {
		t.Error("delegation sent without current request")
	}
	rig := newFollowRig(t, t.TempDir(), t.TempDir(), followFlowBase(), "jingyu", "jingyu", "caihongmao")
	goal, step, other := followIncidentItems()
	rig.board(goal, step, other)
	rig.pass(0)
	goal.GoalOwner, goal.GoalVersion = "jingyu", 2
	rig.board(goal, step, other)
	end := beginTeamTurn(teamTurnFact{Chat: step.WS})
	defer end()
	rig.pass(30)
	jobs := rig.reviews()
	var wake strings.Builder
	for _, job := range jobs {
		wake.WriteString(job.Prompt)
	}
	t.Logf("busy review count=%d", len(jobs))
	logCost("busy_review", wake.String())
	if enforce && len(jobs) != 0 {
		t.Error("review queued while workspace was active")
	}
}
