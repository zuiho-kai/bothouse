package core

import (
	"strings"
	"testing"
)

func TestWorkspaceDecisionWizardRoster(t *testing.T) {
	team := []SetupTeamEntry{{Name: "Lead", Project: "lead"}, {Name: "Worker", Project: "worker"}}
	for _, platform := range []string{"discord", "cloud-web"} {
		for _, lang := range []string{"zh", "ja", "en"} {
			line := wizardTeamLine(lang, platform, team, "lead", "worker")
			for _, persona := range []string{"", "before\n" + teamMarker + "\nold team: board pause\nafter\n"} {
				got := WithTeam(persona, line)
				if !strings.Contains(got, "Lead") || strings.Contains(got, "board pause") {
					t.Errorf("%s/%s: roster must leave blocked-work policy to the session rules: %s", platform, lang, got)
				}
				if persona != "" && (!strings.HasPrefix(got, "before\n") || !strings.HasSuffix(got, "\nafter\n")) {
					t.Errorf("edited text outside managed line: %s", got)
				}
			}
		}
	}
}

func TestWorkspaceDecisionDuties(t *testing.T) {
	ws := WorkspaceRulesFor(DispatchMixed)
	if !strings.Contains(ws, "先做完不受影响的部分") || !strings.Contains(ws, "提问成功就结束本轮，让出工作区") || strings.Contains(ws, "等答复时") {
		t.Errorf("workspace should finish independent steps before asking, then yield: %s", ws)
	}
	chat := TeamModeRulesFor(DispatchMixed)
	if !strings.Contains(chat, "原授权内自己定") || !strings.Contains(chat, "只问一次") || strings.Contains(chat, "在聊天频道直接问用户") {
		t.Errorf("lead should resolve authorized work before escalating: %s", chat)
	}
}

// Same options as a workspace question. Even a backend that accepts mid-turn
// input must finish the lead's current turn before handling this question.
func TestWorkspaceDecisionWaitsForBusyLead(t *testing.T) {
	p := &stubCronReplyTargetPlatform{stubPlatformEngine: stubPlatformEngine{n: "discord"}}
	as := newResultAgentSession("answer")
	e := NewEngine("test", midTurnResultAgent{&resultAgent{session: as}}, []Platform{p}, "", LangEnglish)
	defer e.cancel()
	store, err := NewTimerStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	e.timerScheduler = NewTimerScheduler(store)
	e.timerScheduler.SetDefaultSessionMode("new_per_run")
	key := "discord:channel-1:user-1"
	session, state := busySessionWithLiveState(t, e, p, key, as)
	silent := true
	job := &TimerJob{ID: "ask", SessionKey: key, Prompt: "question #7", SessionMode: "reuse", Forward: true, Silent: &silent, ReplyBoard: 7}
	if err := e.ExecuteTimerJob(job); err != nil {
		t.Fatal(err)
	}
	if len(as.sentPrompts) != 0 || len(p.getSent()) != 0 {
		t.Fatalf("question interrupted current turn: prompts=%q posts=%q", as.sentPrompts, p.getSent())
	}
	assertQueuedThenDelivered(t, e, p, session, state, key, job.Prompt, "answer")
	if len(as.sentPrompts) != 1 || !strings.Contains(as.sentPrompts[0], job.Prompt) {
		t.Fatalf("want one separate question turn, got %q", as.sentPrompts)
	}
}
