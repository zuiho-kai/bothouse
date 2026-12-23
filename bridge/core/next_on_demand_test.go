package core

import (
	"encoding/json"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"
)

func TestNextOrdinaryTurnsSkipPreviousJobs(t *testing.T) {
	p := &directPlatform{nextRelayPlatform{stubPlatformEngine{n: "discord"}}}
	chat := newCapModeSession("first", "second")
	a := &directWorker{dir: t.TempDir(), chat: chat}
	e := NewEngine("test", a, []Platform{p}, "", LangEnglish)
	defer e.Stop()
	e.next = nativeTestQueue(t)
	req := NextRequest{Project: e.name, Platform: p.Name(), Session: "discord:room", User: "me", Agent: a.Name()}
	for i := range 3 {
		job := req
		job.Op, job.Event, job.Text = "command", "prev"+strconv.Itoa(i), "/后台 old-report-"+strconv.Itoa(i)
		result, err := e.next.Call(job)
		if err != nil || !result.Run {
			t.Fatalf("previous order: %+v %v", result, err)
		}
		job.Op, job.ID, job.Revision = "claim", result.ID, result.Revision
		if claimed, err := e.next.Call(job); err != nil || !claimed.Run {
			t.Fatalf("claim: %+v %v", claimed, err)
		}
		job.Op, job.Status, job.Result = "finish", "done", "old result"
		if _, err := e.next.Call(job); err != nil {
			t.Fatal(err)
		}
	}
	req.Op = "context"
	if old, err := e.next.Call(req); err != nil || len(old.Targets) != 3 {
		t.Fatalf("missing context: %+v %v", old, err)
	}
	for i, text := range []string{"帮我打开之前的几个浏览器窗口", "找到以后一起打开"} {
		m := Message{Platform: req.Platform, Mentioned: true, UserID: req.User, SessionKey: req.Session, ChannelID: "room", MessageID: strconv.Itoa(i + 1), Content: text, ReplyCtx: "ctx"}
		e.handlePlatformMessage(p, &m)
		waitFor(t, "foreground reply", func() bool { return chat.sends() == i+1 && !e.sessions.GetOrCreateActive(req.Session).Busy() })
		prompt := chat.sentPrompts()[i]
		t.Logf("turn %d prompt characters=%d", i+1, utf8.RuneCountInString(prompt))
		if !strings.Contains(prompt, text) {
			t.Errorf("turn %d lost original request", i+1)
		}
		for _, unwanted := range []string{"old-report-", "Use only this ticket", "Choose the environment by the access"} {
			if strings.Contains(prompt, unwanted) {
				t.Errorf("turn %d unexpectedly included %q", i+1, unwanted)
			}
		}
	}
	if got := p.getSent(); len(got) != 2 || !strings.Contains(got[0], "reply:first") || !strings.Contains(got[1], "reply:second") {
		t.Fatalf("unexpected replies %q", got)
	}
}

func TestNextFollowupLookup(t *testing.T) {
	e := NewEngine("test", &stubAgent{}, nil, "", LangEnglish)
	defer e.Stop()
	in := &nextIntake{targets: []nextTarget{
		{ID: "a", Title: "new report", Status: "done", Revision: 1},
		{ID: "b", Title: "sales totals", Status: "done", Revision: 2},
	}}
	in.order.msg.SessionKey = "here"
	e.relaySessions.orders.intakes = map[string]*nextIntake{"live": in}
	call := func(session, action string, slot int) (string, error) {
		args := json.RawMessage(`{"ticket":"live","action":"` + action + `","slot":` + strconv.Itoa(slot) + `}`)
		return followNextWork(e.ctx, TapCall{Engine: e, Caller: TapResult{SessionKey: session}, Args: args})
	}
	if _, err := call("elsewhere", "lookup", 0); err == nil {
		t.Fatal("another conversation read these titles")
	}
	if _, err := call("here", "result", 1); err == nil {
		t.Fatal("accepted a guessed slot")
	}
	list, err := call("here", "lookup", 0)
	if err != nil || !strings.Contains(list, `slot 2 done v2 "sales totals"`) || in.action != "" {
		t.Fatalf("expected read-only lookup, got %q %v", list, err)
	}
	if _, err := call("here", "result", 2); err != nil || in.action != "result" || in.target.ID != "b" {
		t.Fatalf("could not choose the second job after lookup: %v", err)
	}
	if _, err := call("here", "lookup", 0); err == nil {
		t.Fatal("consumed ticket still readable")
	}
}
