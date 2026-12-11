package core

import (
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

// #2751: a message carrying its channel's folder runs in a per-folder agent whose work_dir is
// the folder and which knows the role directory and extra folders; changing the folder starts
// another agent, changing back reuses the first (its session store), clearing it returns to
// the role's own directory.
func TestChannelFolder_RoutesToFolderAgentAndBack(t *testing.T) {
	agentName := "test-channel-folder-agent"
	roleDir := t.TempDir()
	dirA := t.TempDir()
	dirB := t.TempDir()
	extra := t.TempDir()
	sessionKey := "test:room-1:user1"

	var mu sync.Mutex
	created := map[string]map[string]any{}
	sessions := map[string]*multiResultSession{}
	RegisterAgent(agentName, func(opts map[string]any) (Agent, error) {
		workDir, _ := opts["work_dir"].(string)
		s := &multiResultSession{events: make(chan Event, 8), result: "answer from " + workDir}
		mu.Lock()
		created[workDir] = opts
		sessions[workDir] = s
		mu.Unlock()
		return &sendWorkDirAgent{name: agentName, workDir: workDir, session: s}, nil
	})
	platform := &stubCronReplyTargetPlatform{stubPlatformEngine: stubPlatformEngine{n: "test"}}
	base := &multiResultSession{events: make(chan Event, 8), result: "answer from role dir"}
	engine := NewEngine("test", &sendWorkDirAgent{name: agentName, workDir: roleDir, session: base},
		[]Platform{platform}, filepath.Join(t.TempDir(), "sessions.json"), LangEnglish)

	send := func(text, workDir string, adds ...string) string {
		t.Helper()
		platform.clearSent()
		engine.handleMessage(platform, &Message{SessionKey: sessionKey, Platform: "test", UserID: "user1",
			UserName: "U", Content: text, ReplyCtx: "rc", Folder: &MessageFolder{WorkDir: workDir, AddDirs: adds}})
		sent := waitForPlatformSend(&platform.stubPlatformEngine, 1, 3*time.Second)
		return strings.Join(sent, "\n")
	}

	if got := send("one", dirA, extra); !strings.Contains(got, "answer from "+dirA) {
		t.Fatalf("folder A reply = %q, want the agent in %s", got, dirA)
	}
	mu.Lock()
	optsA := created[dirA]
	mu.Unlock()
	if optsA[OptChannelRoleDir] != roleDir {
		t.Fatalf("folder agent role dir = %#v, want %s", optsA[OptChannelRoleDir], roleDir)
	}
	if adds, _ := optsA[OptChannelAddDirs].([]string); len(adds) != 1 || adds[0] != extra {
		t.Fatalf("folder agent extra folders = %#v, want [%s]", optsA[OptChannelAddDirs], extra)
	}

	if got := send("two", dirB); !strings.Contains(got, "answer from "+dirB) {
		t.Fatalf("folder B reply = %q, want the agent in %s", got, dirB)
	}
	// Back to A with the same extra folder: the same pool entry (no new agent for A).
	mu.Lock()
	firstA := sessions[dirA]
	mu.Unlock()
	if got := send("three", dirA, extra); !strings.Contains(got, "answer from "+dirA) {
		t.Fatalf("back to A reply = %q", got)
	}
	mu.Lock()
	againA := sessions[dirA]
	mu.Unlock()
	if firstA != againA || len(firstA.sentPrompts) != 2 {
		t.Fatalf("back to A made a new agent or lost the session: first=%p again=%p prompts=%d", firstA, againA, len(firstA.sentPrompts))
	}

	// Folder cleared: the role's own directory again.
	if got := send("four", ""); !strings.Contains(got, "answer from role dir") {
		t.Fatalf("cleared folder reply = %q, want the role's own agent", got)
	}
}

// The role's own directory, or a folder that does not exist, is not a channel folder.
func TestChannelFolder_IgnoresRoleDirAndMissing(t *testing.T) {
	roleDir := t.TempDir()
	e := &Engine{agent: &sendWorkDirAgent{name: "x", workDir: roleDir}}
	if k := channelFolderRoute(e, MessageFolder{WorkDir: roleDir}); k != "" {
		t.Fatalf("role dir routed to %q", k)
	}
	if k := channelFolderRoute(e, MessageFolder{WorkDir: filepath.Join(roleDir, "missing")}); k != "" {
		t.Fatalf("missing dir routed to %q", k)
	}
	if k := channelFolderRoute(e, MessageFolder{WorkDir: "relative/dir"}); k != "" {
		t.Fatalf("relative dir routed to %q", k)
	}
}

// multiResultSession answers every prompt (resultAgentSession answers only the first).
type multiResultSession struct {
	mu          sync.Mutex
	events      chan Event
	result      string
	sentPrompts []string
}

func (s *multiResultSession) Send(prompt string, _ string, _ []ImageAttachment, _ []FileAttachment) error {
	s.mu.Lock()
	s.sentPrompts = append(s.sentPrompts, prompt)
	s.mu.Unlock()
	s.events <- Event{Type: EventResult, Content: s.result, Done: true}
	return nil
}
func (s *multiResultSession) RespondPermission(_ string, _ PermissionResult) error { return nil }
func (s *multiResultSession) Events() <-chan Event                                 { return s.events }
func (s *multiResultSession) CurrentSessionID() string                             { return "multi-session" }
func (s *multiResultSession) Alive() bool                                          { return true }
func (s *multiResultSession) Close() error                                         { return nil }

// A message that says nothing about the channel's folder (Message.Folder nil: a scheduled job's
// prompt, a button click, a relay, another platform's message) keeps the session in its folder;
// only a chat message stating "no folder" takes it out.
func TestChannelFolder_UnstatedMessageKeepsFolder(t *testing.T) {
	agentName := "test-channel-folder-keep-agent"
	roleDir := t.TempDir()
	dir := t.TempDir()
	sessionKey := "test:room-keep:user1"

	RegisterAgent(agentName, func(opts map[string]any) (Agent, error) {
		workDir, _ := opts["work_dir"].(string)
		s := &multiResultSession{events: make(chan Event, 8), result: "answer from " + workDir}
		return &sendWorkDirAgent{name: agentName, workDir: workDir, session: s}, nil
	})
	platform := &stubCronReplyTargetPlatform{stubPlatformEngine: stubPlatformEngine{n: "test"}}
	base := &multiResultSession{events: make(chan Event, 8), result: "answer from role dir"}
	engine := NewEngine("test", &sendWorkDirAgent{name: agentName, workDir: roleDir, session: base},
		[]Platform{platform}, filepath.Join(t.TempDir(), "sessions.json"), LangEnglish)

	send := func(msg *Message) string {
		t.Helper()
		platform.clearSent()
		msg.SessionKey, msg.Platform, msg.ReplyCtx = sessionKey, "test", "rc"
		engine.handleMessage(platform, msg)
		return strings.Join(waitForPlatformSend(&platform.stubPlatformEngine, 1, 3*time.Second), "\n")
	}
	inFolder := func(step string) {
		t.Helper()
		if key := engine.sendWorkDirForSession(sessionKey); key != channelFolderKey(dir, nil) {
			t.Fatalf("%s: session routes to %q, want the channel folder %s", step, key, dir)
		}
	}

	if got := send(&Message{UserID: "user1", Content: "one", Folder: &MessageFolder{WorkDir: dir}}); !strings.Contains(got, "answer from "+dir) {
		t.Fatalf("chat message reply = %q, want the agent in %s", got, dir)
	}
	inFolder("chat message with the folder")

	// A prompt put into the session by the bridge itself (cron, heartbeat, relay, webhook).
	if got := send(&Message{UserID: "system", Content: "scheduled"}); !strings.Contains(got, "answer from "+dir) {
		t.Fatalf("unstated message reply = %q, want the agent in %s", got, dir)
	}
	inFolder("message without a folder statement")

	// A late permission click: dropped as stale, and the folder stays.
	engine.handleMessage(platform, &Message{SessionKey: sessionKey, Platform: "test", UserID: "system",
		Content: "allow", ReplyCtx: "rc", IsPermissionResponse: true})
	inFolder("permission click")

	// A recall of a message.
	engine.handleMessage(platform, &Message{SessionKey: sessionKey, Platform: "test", MessageID: "m1", Recalled: true, ReplyCtx: "rc"})
	inFolder("recall")

	// Scheduled turns do not pass the message route; they leave the folder alone too.
	if err := engine.ExecuteCronJob(&CronJob{ID: "cron-keep", SessionKey: sessionKey, Prompt: "cron"}); err != nil {
		t.Logf("cron job: %v", err)
	}
	inFolder("cron job")
	if err := engine.ExecuteTimerJob(&TimerJob{ID: "timer-keep", SessionKey: sessionKey, Prompt: "timer"}); err != nil {
		t.Logf("timer job: %v", err)
	}
	inFolder("timer job")
	if err := engine.ExecuteHeartbeat(sessionKey, "heartbeat", true); err != nil {
		t.Logf("heartbeat: %v", err)
	}
	inFolder("heartbeat")

	if got := send(&Message{UserID: "user1", Content: "two", Folder: &MessageFolder{}}); !strings.Contains(got, "answer from role dir") {
		t.Fatalf("cleared folder reply = %q, want the role's own agent", got)
	}
	if key := engine.sendWorkDirForSession(sessionKey); key != "" {
		t.Fatalf("after the chat message cleared the folder the session still routes to %q", key)
	}
}
