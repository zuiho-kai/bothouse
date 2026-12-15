package core

import (
	"encoding/json"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

type contextAccountAgent struct{ *accountAgent }

func (contextAccountAgent) ReportsContextCompaction() bool { return true }

func TestContextSafetyAccountSwitch(t *testing.T) {
	agent := contextAccountAgent{&accountAgent{home: t.TempDir()}}
	engine := &Engine{name: "fixture"}
	process := &inputTestSession{id: "same-id"}
	state := &interactiveState{agentSession: process}
	session := &Session{AgentSessionID: process.id}
	for _, change := range []bool{false, true} {
		beginContextDelivery(engine, session, state, agent, "test:room", "member", "sender", "work")
		session.takeOnce("rules", "first")
		session.confirmContextDelivery(state, process)
		if change {
			agent.SetAccountHome(t.TempDir())
		}
		beginContextDelivery(engine, session, state, agent, "test:room", "member", "sender", "work")
		if session.TurnCtx.delivery.privateReuse == change || session.TurnCtx.delivery.reuse == change || session.takeOnce("rules", "first") != change {
			t.Fatalf("wrong delivery scope after account switch=%v", change)
		}
		session.confirmContextDelivery(state, process)
	}
}

func TestContextSafetyManagedSources(t *testing.T) {
	data := t.TempDir()
	long := strings.Repeat("说明", 100)
	skill := parseSkillMD("fixture", "---\ndescription: "+long+"\n---\n"+long, data)
	if skill == nil || len([]rune(skill.Description)) > 83 || skill.Prompt != long {
		t.Fatal("skill index must be brief without losing the body")
	}
	writeHouseFile(t, data, "common", "- must ask\n- shared")
	writeHouseFile(t, data, HouseAudienceLead, "- shared\n- lead only")
	writeHouseFile(t, data, HouseAudienceMember, "- member only")
	for _, audience := range []string{HouseAudienceLead, HouseAudienceMember} {
		got := readHouseRules(data, audience)
		if strings.Count(got, "- shared") != 1 || !strings.Contains(got, "- must ask") || !strings.Contains(got, audience+" only") || strings.Count(got, " only") != 1 {
			t.Fatal(got)
		}
	}
	for _, name := range []string{"CLAUDE.md", "AGENTS.md"} {
		path := filepath.Join(t.TempDir(), name)
		old := "handwritten\n\n" + hookRulesBegin + "\nv1\n" + hookRulesEnd + "\nrole difference\n" + hookRulesBegin + "\nv2\n" + hookRulesEnd + "\n"
		if err := os.WriteFile(path, []byte(old), 0600); err != nil {
			t.Fatal(err)
		}
		updated := WithHookRules(old, "v3")
		if strings.Count(updated, hookRulesBegin) != 1 || !strings.Contains(updated, "role difference") || !strings.Contains(updated, "handwritten") || strings.Contains(updated, "v1") || strings.Contains(updated, "v2") || WithHookRules(updated, "v3") != updated {
			t.Fatal(updated)
		}
		if err := syncHookInstructions(path, data, []byte(old), updated); err != nil {
			t.Fatal(err)
		}
		info, err := os.Stat(path)
		if err != nil || info.Mode().Perm()&0077 != 0 {
			t.Fatal("permissions widened", err)
		}
		archive, err := os.ReadFile(filepath.Join(data, "history", sealAheadHash(path), name+"."+sealAheadHash(old)+".bak"))
		if err != nil || string(archive) != old {
			t.Fatal("missing source history", err)
		}
		broken := hookRulesBegin + "\nuser text"
		if WithHookRules(broken, "v3") != broken {
			t.Fatal("unpaired marker ate user text")
		}
	}
}

func TestContextSafetyBackfillAndRetrieval(t *testing.T) {
	engine := &Engine{name: "fixture", dataDir: t.TempDir()}
	long := "[12:00，2 分钟前] someone: " + strings.Repeat("正文", 500) + "\nnot a separate request"
	latest := "[12:01，1 分钟前] user: line one\nline two"
	fitted := (turnBlock{name: "backfill", text: "old\n" + long + "\n" + latest}).fit(engine, "discord:200", 180)
	if !strings.Contains(fitted, latest) || strings.Contains(fitted, "not a separate request") {
		t.Fatal("multiline history was split", fitted)
	}
	back := "（频道旧消息）\n" + strings.Repeat("old material\n", 2200) + "last old message"
	current := "[replying to A: quoted text]\n" + strings.Repeat("用户原文", 2500)
	envelope := turnEnvelope{background: []string{back}, standing: "must-ask"}
	got := envelope.render(engine, &Session{}, "discord:200", back+"\n\n"+current)
	if !strings.HasSuffix(got, current) || !strings.Contains(got, "last old message") || sealTokens(strings.TrimSuffix(got, current)) > 5000 {
		t.Fatal("wrong current message or backfill budget")
	}
	match := regexp.MustCompile(`\[#([a-f0-9]+)\]`).FindStringSubmatch(got)
	if len(match) != 2 {
		t.Fatal("no recovery id")
	}
	stored, err := ReadCtxForCaller(engine.dataDir, match[1], engine.name)
	if err != nil || stored != back {
		t.Fatal("bad recovery", err)
	}
	if fallback := (turnBlock{name: "backfill", text: back}).fit(&Engine{}, "discord:200", 1); fallback != back {
		t.Fatal("lost unstorable history")
	}
}

func TestContextSafetyTaskTransitions(t *testing.T) {
	const key = "discord:200"
	engine := newWorkspaceLead(t, newWorkspaceGuild(), t.TempDir())
	writeReleaseBoard(t, engine, map[string]any{"id": 12, "chat": key, "what": "active", "status": "stop here"}, map[string]any{"id": 18, "chat": "discord:other", "what": "hidden"})
	process := &inputTestSession{id: "stable"}
	state := &interactiveState{agentSession: process}
	agent := compactingTestAgent{&inputTestAgent{session: process}}
	session := &Session{AgentSessionID: process.id}
	turn := func(status TeamTaskState, member, query string, commit bool) string {
		rows := map[int]TeamTask{18: {ID: 18, Chat: "discord:other", State: TeamTaskWorking}}
		if status != "" {
			rows[12] = TeamTask{ID: 12, Chat: key, State: status}
		}
		raw, err := json.Marshal(teamWorkspaceState{Version: teamWorkspaceStateVersion, Tasks: rows})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(teamWorkspacePath(engine.dataDir), raw, 0600); err != nil {
			t.Fatal(err)
		}
		beginContextDelivery(engine, session, state, agent, key, member, member, "work")
		got := (workspaceStateChecker{engine}).taskSnapshot(session, key, query)
		if strings.Contains(got, "hidden") || strings.Contains(got, `"board":18`) {
			t.Fatal("foreign task exposed")
		}
		if commit {
			session.confirmContextDelivery(state, process)
		}
		return got
	}
	if !strings.Contains(turn(TeamTaskWorking, "a", "#18", true), "stop here") || turn(TeamTaskWorking, "b", "", true) != taskStateHead+"无变化" {
		t.Fatal("unchanged shared task repeated or missing")
	}
	for _, status := range []TeamTaskState{TeamTaskFailed, TeamTaskClosed, ""} {
		want := string(status)
		if want == "" {
			want = "unknown"
		}
		for _, commit := range []bool{false, true} {
			if got := turn(status, "a", "", commit); !strings.Contains(got, `"state":"`+want+`"`) {
				t.Fatal("lost transition", got)
			}
		}
	}
	if !strings.Contains(turn("", "a", "#12", true), `"board":12`) {
		t.Fatal("explicit reference not restored")
	}
}
