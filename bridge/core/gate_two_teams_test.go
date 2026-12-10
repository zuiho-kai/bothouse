package core

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
)

func readGateTeamFile(t *testing.T, dir string) (lead map[string]any, subs map[string]any) {
	t.Helper()
	var gt map[string]any
	if !readJSONFile(filepath.Join(dir, gateTeamFile), &gt) {
		t.Fatal("gate-team.json unreadable")
	}
	lead, _ = gt["lead"].(map[string]any)
	subs, _ = gt["subs"].(map[string]any)
	return lead, subs
}

func on(platforms ...string) map[string]map[string]any {
	m := map[string]map[string]any{}
	for _, p := range platforms {
		m[p] = map[string]any{}
	}
	return m
}

// A Discord team on a gate started by hand and a cloud_web team on the bridge's own gate, both
// serving one data dir: the sync keeps both teams in the one file, each with its own lead.
func TestSyncGateTeamKeepsBothTeams(t *testing.T) {
	wizardGateTestEnv(t)
	t.Cleanup(func() { gateSubs.Store(nil) })
	dir := t.TempDir()
	serves := dir
	hand := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprintf(w, `{"ok":true,"data_dir":%q}`, serves)
	}))
	defer hand.Close()
	snap := WizardSnapshot{Projects: []WizardExistingProject{
		{Name: "alpha", GateURL: hand.URL + "/decide", Platforms: on("discord")},
		{Name: "beta", GateURL: hand.URL + "/decide?bot=beta", Platforms: on("discord")},
		{Name: "web", GateURL: "http://127.0.0.1:9930/decide", Platforms: on("cloud_web")},
		{Name: "web-sub", GateURL: "http://127.0.0.1:9930/decide?bot=web-sub", Platforms: on("cloud_web")},
	}}
	check := func(step string) {
		t.Helper()
		if _, err := SyncGateTeam(dir, snap, ""); err != nil {
			t.Fatal(err)
		}
		lead, subs := readGateTeamFile(t, dir)
		if !gateMemberAlias(lead, "alpha") || len(subs) != 3 {
			t.Fatalf("%s: lead %v, subs %v", step, lead, subs)
		}
		for name, want := range map[string]any{"beta": nil, "web": "web", "web-sub": "web"} {
			if m, _ := subs[name].(map[string]any); m == nil || m["team"] != want {
				t.Errorf("%s: %s = %v, want team %v", step, name, m, want)
			}
		}
	}
	check("both gates up")
	for project, want := range map[string]string{"web": "/decide?bot=web", "alpha": "/decide"} {
		g := &gateState{url: "http://127.0.0.1:9930/decide", project: project}
		if got := g.liveURL(); got != "http://"+localGateAddr()+want {
			t.Errorf("%s asks %s, want %s", project, got, want)
		}
	}
	// what the file looked like after the Discord team had been dropped from it
	if err := writeJSONFile(filepath.Join(dir, gateTeamFile), map[string]any{
		"lead": map[string]any{"name": "web", "aliases": []string{"web"}},
		"subs": map[string]any{"web-sub": map[string]any{"name": "web-sub", "aliases": []string{}}},
	}, 0o644); err != nil {
		t.Fatal(err)
	}
	check("file held one team")

	// another data dir's gate answers there: those roles are not ours
	serves = t.TempDir()
	if _, err := SyncGateTeam(dir, snap, ""); err != nil {
		t.Fatal(err)
	}
	if lead, subs := readGateTeamFile(t, dir); !gateMemberAlias(lead, "web") || len(subs) != 1 || subs["web-sub"].(map[string]any)["team"] != nil {
		t.Fatalf("another data dir's gate: lead %v, subs %v", lead, subs)
	}
	serves = dir
	check("ours again")
	hand.Close()
	check("the hand-started gate is down")

	// a role on both platforms makes it one team
	snap.Projects[1].Platforms = on("discord", "cloud_web")
	if _, err := SyncGateTeam(dir, snap, ""); err != nil {
		t.Fatal(err)
	}
	_, subs := readGateTeamFile(t, dir)
	for name, m := range subs {
		if m.(map[string]any)["team"] != nil {
			t.Errorf("one team: %s = %v", name, m)
		}
	}
}

// A wizard run for one platform keeps the other platform's team in the file.
func TestApplyWizardKeepsOtherPlatformsTeam(t *testing.T) {
	wizardGateTestEnv(t)
	noLocalHub(t)
	ta, tb := fakeToken("111"), fakeToken("222")
	fakeDiscord(t, map[string]string{ta: "Aka", tb: "Bai"})
	dir, store := t.TempDir(), newMemStore()
	env := WizardEnv{Store: store, DataDir: dir, CLIs: testCLIs}
	discord := discordReq("900", WizardRole{Token: ta}, WizardRole{Token: tb})
	if res := ApplyWizard(context.Background(), env, discord); !res.OK {
		t.Fatalf("discord team: %+v", res)
	}
	hub := fakeHub(t, "bot-secret")
	if res := ApplyWizard(context.Background(), env, cloudWebReq(hub.URL, "bot-secret", WizardRole{Name: "Cha"}, WizardRole{Name: "Dan"})); !res.Saved {
		t.Fatalf("cloud_web team: %+v", res)
	}
	lead, subs := readGateTeamFile(t, dir)
	ids := map[string]bool{}
	for _, m := range append([]any{lead}, subs["aka"], subs["bai"], subs["dan"]) {
		mm, _ := m.(map[string]any)
		id, _ := mm["id"].(string)
		ids[id] = true
	}
	if len(subs) != 3 || !ids["111"] || !ids["222"] {
		t.Fatalf("after the cloud_web run: lead %v, subs %v", lead, subs)
	}
}
