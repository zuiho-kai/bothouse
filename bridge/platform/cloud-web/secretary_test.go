package cloudweb

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/chenhg5/cc-connect/core"
	"github.com/chenhg5/cc-connect/core/team"
)

type secretaryTestAgent struct {
	startupFailingAgent
	starts atomic.Int32
}

func (a *secretaryTestAgent) StartSession(context.Context, string) (core.AgentSession, error) {
	a.starts.Add(1)
	return nil, errors.New("unexpected agent start during progress query")
}

func TestSecretaryHubIngress(t *testing.T) {
	p := mustNew(t, map[string]any{
		"token": "test", "transport": "websocket", "ws_url": "ws://127.0.0.1:1/ws?bot=lead",
		"group_reply_all": true, "share_session_in_channel": true,
	})
	out := &recordingTransport{ackingTransport: ackingTransport{caps: capabilitySet([]string{"text"})}}
	p.tp = out
	a := &secretaryTestAgent{}
	e := core.NewEngine("lead", a, []core.Platform{p}, "", core.LangChinese)
	dir := t.TempDir()
	e.SetTeam(dir, "主角色", true)
	core.SetSecretary(e, nil)
	const board = `{"id":1,"chat":"cloud_web:room-1","what":"汇总需求","who":"甲"}
{"id":2,"chat":"cloud_web:room-1","what":"检查队列","who":"乙"}
{"id":3,"chat":"cloud_web:room-1","what":"验证功能","who":"丙"}
{"id":4,"chat":"cloud_web:room-2","what":"整理笔记","who":"甲"}
{"id":5,"chat":"cloud_web:room-2","what":"核对计划","who":"乙"}
{"id":6,"chat":"cloud_web:room-2","what":"查看文档","who":"丙"}
`
	if err := os.WriteFile(filepath.Join(dir, team.TaskBoardFile), []byte(board), 0600); err != nil {
		t.Fatal(err)
	}

	// DSH sends raw text and the room roster. Nobody types an @ or sets mentioned.
	for _, tc := range []struct {
		id, room, kind, defaultReply string
		wantMentioned, wantElsewhere bool
	}{
		{"hub-1", "room-1", "group", "lead", true, false},
		{"hub-2", "room-1", "group", "other", false, true},
		{"hub-3", "room-2", "direct", "", true, false},
	} {
		members := []hubMember{{ID: "lead", Name: "主角色"}, {ID: "owner", Name: "用户"}}
		if tc.kind == "group" {
			members = append(members, hubMember{ID: "other", Name: "另一成员"})
		}
		raw, err := json.Marshal(wireInboundMessage{Type: "message", MsgID: tc.id, ChatID: tc.room, ChatType: tc.kind,
			UserID: "owner", UserName: "用户", Content: "进度如何", ReplyCtx: tc.room, Members: members, DefaultReply: tc.defaultReply})
		if err != nil {
			t.Fatal(err)
		}
		received := false
		p.handler = func(platform core.Platform, msg *core.Message) {
			received = true
			if msg.Mentioned != tc.wantMentioned || msg.AddressedOther != tc.wantElsewhere || msg.AddressedElsewhere != tc.wantElsewhere || msg.Direct != (tc.kind == "direct") {
				t.Errorf("%s: mentioned=%t other=%t elsewhere=%t direct=%t", tc.id, msg.Mentioned, msg.AddressedOther, msg.AddressedElsewhere, msg.Direct)
			}
			e.ReceiveMessage(platform, msg)
		}
		p.handleWire(raw)
		if !received {
			t.Errorf("%s did not reach the engine", tc.id)
		}
	}
	if err := e.Stop(); err != nil {
		t.Fatal(err)
	}
	if n := a.starts.Load(); n != 0 {
		t.Errorf("agent started %d times", n)
	}
	var replies []map[string]any
	for _, f := range out.frames {
		if f["type"] == "reply" {
			replies = append(replies, f)
		}
	}
	if len(replies) != 2 {
		t.Fatalf("want one group reply and one direct reply, got %#v", replies)
	}
	for i, room := range []string{"room-1", "room-2"} {
		f := replies[i]
		text, _ := f["content"].(string)
		if f["reply_ctx"] != room || f["session_key"] != "cloud_web:"+room || strings.Count(text, "#") != 3 ||
			strings.Contains(text, "汇总需求") != (i == 0) || strings.Contains(text, "整理笔记") != (i == 1) {
			t.Errorf("unexpected reply for %s: %#v", room, f)
		}
	}
}
