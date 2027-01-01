package core

import "testing"

func TestWorkspaceExecSettings(t *testing.T) {
	e := &Engine{}
	e.workspaceChatForTest = func(s string) bool { return s == "discord:ws" }
	e.SetWorkspaceRouting(WorkspaceRoutingConfig{
		Lanes: []WorkspaceRouteLane{{Name: "local-box", Provider: "local-prov", Model: "local-model"}},
	})
	// A workspace with no handoff file routes direct to the primary model.
	if got := e.sessionSettingsFor("discord:ws"); got.Provider != "" || got.Model != "" {
		t.Fatalf("unrouted workspace must stay on primary model: %+v", got)
	}
	if got := e.sessionSettingsFor("discord:chat"); got.Provider != "" || got.Model != "" {
		t.Fatalf("chat channel must keep primary model: %+v", got)
	}
	if err := e.saveSessionSelection("discord:ws", "custom-model", ""); err != nil {
		t.Fatal(err)
	}
	if got := e.sessionSettingsFor("discord:ws"); got.Provider != "" || got.Model != "custom-model" {
		t.Fatalf("hand-picked model must win: %+v", got)
	}
	e.SetWorkspaceRouting(WorkspaceRoutingConfig{})
	if got := e.sessionSettingsFor("discord:ws2"); got.Provider != "" {
		t.Fatalf("empty routing config must stay direct: %+v", got)
	}
}
