package core

import (
	"testing"
	"time"
)

// #2137, the 11-29 timeline: #2132 was handed back from 工作区10 at 13:55:03; a forward queued
// there at 13:49 still ran at 13:55:20, and after the 14:11 restart the journal resumed its turn
// in the freed workspace. A program's turn (queued or fresh) in a workspace that holds no task in
// work is refused; a person's message and the holding workspace's own turns are not.
func TestWorkspaceTurnRefusedOnceItsTaskLeft(t *testing.T) {
	e, _, _, _ := progressFixtureBoard(t, "", 2132)
	const ws = "discord:ws1"
	if why := workspaceTurnRefused(e, ws, TurnTriggerTimer, false); why != "" {
		t.Fatalf("the workspace holds #2132 (dispatched): timer turn refused: %s", why)
	}
	teamWorkspaceStore.mu.Lock()
	_, err := transitionTeamTaskLocked(e.dataDir, teamTaskEvent{ID: 2132, To: TeamTaskReturned, By: "test"}, time.Now())
	teamWorkspaceStore.mu.Unlock()
	if err != nil {
		t.Fatal(err)
	}
	for _, tr := range []string{TurnTriggerTimer, TurnTriggerWorkspace, TurnTriggerCron} {
		if workspaceTurnRefused(e, ws, tr, false) == "" {
			t.Fatalf("13:55:20: a %s turn ran in 工作区10 after #2132 was handed back", tr)
		}
	}
	if why := workspaceTurnRefused(e, ws, TurnTriggerUser, false); why != "" {
		t.Fatalf("a person writing in the workspace is refused: %s", why)
	}
	// #2216 follow-up: a teammate's post in the handed-back workspace is not a person writing.
	// At 07:52:39 a bot's @ there woke a fresh session with no task; ws-forward already refuses
	// to send there (「话发过去没人接」), so the turn takes the same check.
	if why := workspaceTurnRefused(e, ws, TurnTriggerUser, true); why == "" {
		t.Fatal("a teammate's post woke a workspace that holds no task")
	}
	if why := workspaceTurnRefused(e, "discord:chatA", TurnTriggerTimer, false); why != "" {
		t.Fatalf("a chat channel is not a workspace: %s", why)
	}

	// The queue: the forward queued behind the handing-back turn is dropped, a person's message kept.
	st := &interactiveState{pendingMessages: []queuedMessage{
		{content: "转交", userID: "timer", turnTrigger: TurnTriggerTimer},
		{content: "用户说的", userID: "u1"},
	}}
	st.mu.Lock()
	dropWorkspaceRefusedLocked(e, st, ws, workspaceHoldsNoTask(e, ws))
	st.mu.Unlock()
	if len(st.pendingMessages) != 1 || st.pendingMessages[0].content != "用户说的" {
		t.Fatalf("queue after the task left = %+v, want only the person's message", st.pendingMessages)
	}
}

// #2137: 工作区10 sent its sample with `send -s <chat> --file`; media from a workspace reaches a
// chat channel only through acceptance. Text still goes, and media to the workspace itself.
func TestWorkspaceMediaToChatRefused(t *testing.T) {
	e, _, _, _ := progressFixtureBoard(t, "", 2132)
	const ws, chat = "discord:ws1", "discord:chatA"
	if workspaceProductProblem(e, ws, chat, true) == "" {
		t.Fatal("14:12: a workspace's file went straight to the chat channel")
	}
	if why := workspaceProductProblem(e, ws, chat, false); why != "" {
		t.Fatalf("text from a workspace to its chat refused: %s", why)
	}
	if why := workspaceProductProblem(e, ws, ws, true); why != "" {
		t.Fatalf("media in the workspace itself refused: %s", why)
	}
	if why := workspaceProductProblem(e, chat, chat, true); why != "" {
		t.Fatalf("the lead's own send (ws-pass) refused: %s", why)
	}
}
