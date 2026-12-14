package core

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/fstest"
)

func TestApplyWizardInstallsLeadToolsOnlyForNewPrimary(t *testing.T) {
	noLocalGate(t)
	noLocalHub(t)
	old := LeadToolFS
	LeadToolFS = fstest.MapFS{
		"contrib/lead/board":       {Data: []byte("bundled board\n")},
		"contrib/lead/PLAYBOOK.md": {Data: []byte("primary playbook\n")},
	}
	t.Cleanup(func() { LeadToolFS = old })
	hub := fakeHub(t, "bot-secret")

	for _, tc := range []struct {
		name     string
		primary  string
		roles    []WizardRole
		dryRun   bool
		wantLead string
	}{
		{"default", "", []WizardRole{{Name: "alpha"}, {Name: "beta"}}, false, "alpha"},
		{"selected", "beta", []WizardRole{{Name: "alpha"}, {Name: "beta"}}, false, "beta"},
		{"single", "", []WizardRole{{Name: "alpha"}}, false, "alpha"},
		{"dry run", "", []WizardRole{{Name: "alpha"}}, true, "alpha"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			req := cloudWebReq(hub.URL, "bot-secret", tc.roles...)
			req.FallbackRole, req.DryRun = tc.primary, tc.dryRun
			res := ApplyWizard(context.Background(), WizardEnv{
				Store: newMemStore(), DataDir: dir, CLIs: testCLIs,
			}, req)
			if res.FallbackRole != tc.wantLead || (!tc.dryRun && !res.Saved) {
				t.Fatalf("wizard result: %+v", res)
			}
			bin := filepath.Join(dir, "collaboration", "runtime", "lead")
			if tc.dryRun {
				if _, err := os.Stat(bin); !os.IsNotExist(err) {
					t.Fatalf("dry run wrote collaboration tools: %v", err)
				}
				return
			}
			solo := len(tc.roles) == 1
			if b, err := os.ReadFile(filepath.Join(bin, "board")); !solo && (err != nil || string(b) != "bundled board\n") {
				t.Fatalf("primary collaboration tools missing: board=%q, err=%v", b, err)
			}
			for _, role := range res.Roles {
				b, err := os.ReadFile(role.PersonaFile)
				if err != nil {
					t.Fatal(err)
				}
				want := 0
				if role.Project == tc.wantLead && !solo {
					want = 1 // a lone role gets no collaboration block (#2353)
				}
				if got := strings.Count(string(b), "<!-- bothouse:lead-tools -->"); got != want {
					t.Errorf("%s collaboration blocks=%d, want %d", role.Project, got, want)
				}
			}
		})
	}
}

// #2353: a lone first role gets no collaboration block; when a second member joins (the channel page sends the
// whole member list again), the primary, now an existing role, gets it once.
func TestApplyWizardLeadToolsWhenTeamGrows(t *testing.T) {
	noLocalGate(t)
	noLocalHub(t)
	old := LeadToolFS
	LeadToolFS = fstest.MapFS{"contrib/lead/board": {Data: []byte("bundled board\n")}}
	t.Cleanup(func() { LeadToolFS = old })
	hub := fakeHub(t, "bot-secret")
	dir := t.TempDir()
	env := WizardEnv{Store: newMemStore(), DataDir: dir, CLIs: testCLIs}
	count := func(res *WizardResult, project string) int {
		for _, r := range res.Roles {
			if r.Project == project {
				b, err := os.ReadFile(r.PersonaFile)
				if err != nil {
					t.Fatal(err)
				}
				return strings.Count(string(b), "<!-- bothouse:lead-tools -->")
			}
		}
		t.Fatalf("no role %s in %+v", project, res.Roles)
		return 0
	}
	res := ApplyWizard(context.Background(), env, cloudWebReq(hub.URL, "bot-secret", WizardRole{Name: "alpha"}))
	if !res.Saved || count(res, "alpha") != 0 {
		t.Fatalf("lone role: saved=%v blocks=%d", res.Saved, count(res, "alpha"))
	}
	req := cloudWebReq(hub.URL, "bot-secret", WizardRole{Name: "alpha"}, WizardRole{Name: "beta"})
	req.FallbackRole = "alpha"
	res = ApplyWizard(context.Background(), env, req)
	if !res.Saved || count(res, "alpha") != 1 || count(res, "beta") != 0 {
		t.Fatalf("team of two: saved=%v alpha=%d beta=%d", res.Saved, count(res, "alpha"), count(res, "beta"))
	}
}
