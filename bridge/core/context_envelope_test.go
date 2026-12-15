package core

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestContextEnvelopeBaseline(t *testing.T) { measureContextEnvelope(t, false) }
func TestContextEnvelopeContract(t *testing.T) { measureContextEnvelope(t, true) }

func measureContextEnvelope(t *testing.T, enforce bool) {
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
