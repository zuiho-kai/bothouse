package core

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// fakeWiki makes $WIKI_DIR a wiki (bin/ingest.py present) with the given config.json ("" = none).
func fakeWiki(t *testing.T, config string) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.MkdirAll(filepath.Join(dir, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "bin", "ingest.py"), []byte("#\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if config != "" {
		if err := os.WriteFile(filepath.Join(dir, "config.json"), []byte(config), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	t.Setenv("WIKI_DIR", dir)
	return dir
}

func TestApplyWikiModels(t *testing.T) {
	dir := fakeWiki(t, `{"assistant": "lead", "bots": {"lead": ["lead"]}, "split_engine": "sonnet"}`)
	if w := LoadWikiSetup(); w == nil || w.Current.Daily != "haiku" || w.Current.Night != "codex:high" || w.Current.Split != "sonnet" {
		t.Fatalf("current: %+v", w)
	}
	// the values in effect: nothing written
	keys, err := ApplyWikiModels(dir, WizardWiki{Daily: "haiku", Night: "codex:high", Split: "sonnet"})
	if err != nil || len(keys) != 0 {
		t.Fatalf("unchanged wrote %v %v", keys, err)
	}
	keys, err = ApplyWikiModels(dir, WizardWiki{Night: "sonnet"})
	if err != nil || strings.Join(keys, ",") != "night_engine,review_engine,dream_engine,lint_engine" {
		t.Fatalf("night: %v %v", keys, err)
	}
	b, _ := os.ReadFile(filepath.Join(dir, "config.json"))
	var got map[string]any
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatal(err)
	}
	if got["assistant"] != "lead" || got["split_engine"] != "sonnet" || got["lint_engine"] != "sonnet" || got["ingest_engine"] != nil {
		t.Fatalf("config.json: %s", b)
	}
	if !strings.HasPrefix(string(b), "{\n  \"assistant\"") {
		t.Fatalf("key order lost: %s", b)
	}
	keys, _ = ApplyWikiModels(dir, WizardWiki{Night: "codex:high"})
	b, _ = os.ReadFile(filepath.Join(dir, "config.json"))
	if len(keys) != 4 || !strings.Contains(string(b), `"lint_engine": "codex:max"`) {
		t.Fatalf("codex lint: %s", b)
	}
	if _, err := ApplyWikiModels(dir, WizardWiki{Daily: "gpt-9"}); err == nil {
		t.Fatal("unknown model accepted")
	}
}

func TestAddWikiCronJobsOnce(t *testing.T) {
	data := t.TempDir()
	st, err := NewCronStore(data)
	if err != nil {
		t.Fatal(err)
	}
	sub := filepath.Join(t.TempDir(), "sub-wiki.py")
	_ = os.WriteFile(sub, []byte("#\n"), 0o755)
	if got := SubWikiScriptFromHooks([]string{"/bin/sh " + strings.TrimSuffix(sub, ".py") + ".sh hook"}); got != sub {
		t.Fatalf("sub script from an old sh hook: %q", got)
	}
	if got := SubWikiScriptFromHooks([]string{subWikiCommand("/usr/bin/python3", sub, "hook")}); got != sub {
		t.Fatalf("sub script: %q", got)
	}
	added, kept, err := AddWikiCronJobs(storeCron{st}, "lead", "discord:1", "/w", sub)
	if err != nil || len(added) != 3 || len(kept) != 0 {
		t.Fatalf("first: %v %v %v", added, kept, err)
	}
	for _, j := range st.List() {
		if !j.Mute || j.TimeoutMins == nil || *j.TimeoutMins != 0 || !strings.Contains(j.Exec, "ingest.py") || !strings.Contains(j.Exec, "sub-wiki.py") {
			t.Fatalf("job: %+v", j)
		}
	}
	added, kept, _ = AddWikiCronJobs(storeCron{st}, "lead", "discord:1", "/w", sub)
	if len(added) != 0 || len(kept) != 3 || len(st.List()) != 3 {
		t.Fatalf("second: %v %v %d", added, kept, len(st.List()))
	}
}

func TestAddWikiCronJobsAddsSubToOldJob(t *testing.T) {
	st, err := NewCronStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := AddWikiCronJobs(storeCron{st}, "lead", "discord:1", "/w", ""); err != nil { // as #35 made them
		t.Fatal(err)
	}
	sub := filepath.Join(t.TempDir(), "sub-wiki.py")
	if _, _, err := AddWikiCronJobs(storeCron{st}, "lead", "discord:1", "/w", sub); err != nil {
		t.Fatal(err)
	}
	if len(st.List()) != 3 {
		t.Fatalf("jobs: %d", len(st.List()))
	}
	for _, j := range st.List() {
		if !strings.Contains(j.Exec, "sub-wiki.py") {
			t.Fatalf("old job not updated: %s", j.Exec)
		}
	}
}

func TestAddWikiCronJobsRewritesShJob(t *testing.T) {
	st, err := NewCronStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	sub := filepath.Join(dir, "sub-wiki.py")
	if _, _, err := AddWikiCronJobs(storeCron{st}, "lead", "discord:1", "/w", ""); err != nil {
		t.Fatal(err)
	}
	old := []string{"zsh -f", "sh"}
	for i, j := range st.List() { // as made before sub-wiki.py: zsh, then POSIX sh
		sh := filepath.Join(dir, "sub-wiki.sh")
		if err := (storeCron{st}).SetExec(j.ID, j.Exec+"; "+old[i%2]+" '"+sh+"' pending"); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := AddWikiCronJobs(storeCron{st}, "lead", "discord:1", "/w", sub); err != nil {
		t.Fatal(err)
	}
	py := wikiPython()
	for _, j := range st.List() {
		if strings.Contains(j.Exec, "sub-wiki.sh") || !strings.Contains(j.Exec, subWikiCommand(py, sub, "")) {
			t.Fatalf("sh job not rewritten: %s", j.Exec)
		}
	}
}

func TestSubWikiCommandShell(t *testing.T) {
	got := subWikiCommand(`C:\Program Files\Python\python.exe`, `C:\it's\sub-wiki.py`, "hook")
	want := `'C:\Program Files\Python\python.exe' -X utf8 -I 'C:\it'\''s\sub-wiki.py' hook`
	if runtime.GOOS == "windows" {
		want = `& 'C:\Program Files\Python\python.exe' -X utf8 -I 'C:\it''s\sub-wiki.py' hook`
	}
	if got != want {
		t.Fatalf("got %s want %s", got, want)
	}
}

func TestApplyWizardAddsWikiCron(t *testing.T) {
	noLocalGate(t)
	wiki := fakeWiki(t, "")
	if err := os.WriteFile(filepath.Join(wiki, mainWikiMark), []byte("juzi\n"), 0o644); err != nil { // one the wizard made
		t.Fatal(err)
	}
	t1 := fakeToken("111")
	fakeDiscord(t, map[string]string{t1: "Juzi"})
	dir := t.TempDir()
	req := WizardRequest{Platform: "discord", Language: "en", Roles: []WizardRole{{Token: t1}}, Wiki: &WizardWiki{Split: "opus"}}
	req.Discord = &struct {
		GuildID   string `json:"guild_id"`
		ChannelID string `json:"channel_id"`
	}{GuildID: "900", ChannelID: "1"}
	for i := 0; i < 2; i++ {
		res := ApplyWizard(context.Background(), WizardEnv{Store: newMemStore(), DataDir: dir, CLIs: testCLIs}, req)
		if !res.Saved {
			t.Fatalf("apply: %+v", res)
		}
	}
	st, _ := NewCronStore(dir)
	if n := len(st.List()); n != 7 { // the three wiki runs + forum reflection, settlement and threading + role's hourly 想不想说 (setup_defaults.go)
		t.Fatalf("want 7 jobs after two runs, got %d", n)
	}
	if j := st.List()[0]; j.SessionKey != "discord:1" || j.Project == "" {
		t.Fatalf("job: %+v", j)
	}
	foundReflector := false
	for _, j := range st.List() {
		if j.Description == reflectorCronDesc {
			foundReflector = j.CronExpr == "* * * * *" && j.Mute && strings.Contains(j.Exec, "reflector.py")
		}
	}
	if !foundReflector {
		t.Fatal("forum reflector cron missing or misconfigured")
	}
	b, _ := os.ReadFile(filepath.Join(wiki, "config.json"))
	if !strings.Contains(string(b), `"split_engine": "opus"`) {
		t.Fatalf("config.json: %s", b)
	}
	bad := req
	bad.Wiki = &WizardWiki{Night: "nope"}
	if r := ApplyWizard(context.Background(), WizardEnv{Store: newMemStore(), DataDir: t.TempDir(), CLIs: testCLIs}, bad); r.Saved || r.Error == "" {
		t.Fatalf("bad model saved: %+v", r)
	}
}

// An install that already had the wiki and reflector checks (agentm) gets the nightly threading job once on the next
// start of the new build; a second start, or a user who deleted it, adds nothing.
func TestEnsureWizardWikiCronAddsThreadsOnce(t *testing.T) {
	wiki := fakeWiki(t, "")
	if err := os.WriteFile(filepath.Join(wiki, mainWikiMark), []byte("juzi\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	for _, f := range []string{wikiCronEnsuredFile, reflectorCronEnsuredFile} {
		if err := os.WriteFile(filepath.Join(dir, f), []byte("x\n"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := writeJSONFile(filepath.Join(dir, setupStateFile), SetupState{Platform: "discord", ChannelID: "1", FallbackRole: "juzi"}, 0o644); err != nil {
		t.Fatal(err)
	}
	cron := &memCron{}
	added, err := EnsureWizardWikiCron(dir, cron, "")
	if err != nil || len(added) != 1 || added[0] != threadsCronDesc || len(cron.jobs) != 1 {
		t.Fatalf("added %v err %v jobs %d", added, err, len(cron.jobs))
	}
	j := cron.jobs[0]
	if j.Project != "juzi" || j.SessionKey != "discord:1" || !j.Mute || j.CronExpr != "0 6 * * *" ||
		!strings.Contains(j.Exec, filepath.Join(dir, "gate", "forum_threads.py")) || !strings.Contains(j.Exec, wiki) {
		t.Fatalf("job = %+v", j)
	}
	cron.jobs = nil // the user deleted it: the mark keeps it deleted
	if added, err := EnsureWizardWikiCron(dir, cron, ""); err != nil || len(added) != 0 || len(cron.jobs) != 0 {
		t.Fatalf("second start added %v err %v", added, err)
	}
}

// #2184: wiki / memory-forum jobs made with whatever python3 was first on PATH (3.8 on an outside user's
// machine: reflector.py crashed every minute) get the product Python on the next start; only their
// interpreter changes, and a user's own job is left alone.
func TestRefreshWikiCronPython(t *testing.T) {
	stubPythonEnv(t)
	pathPython312 = func() string { return "/opt/py/bin/python3.12" }
	dataDir := t.TempDir()
	st, err := NewCronStore(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	old := shellRun("/usr/bin/python3", "-X", "utf8", "-I", cmdQuote("/d/gate/reflector.py"))
	refl := &CronJob{ID: "r1", Project: "p", SessionKey: "discord:1", CronExpr: "* * * * *", Exec: "GATE_DEFAULT_BOT='p' " + old,
		Description: reflectorCronDesc, Enabled: false, Mute: true}
	ingest := &CronJob{ID: "w1", Project: "p", SessionKey: "discord:1", CronExpr: "*/30 * * * *", Description: "wiki ingest",
		Exec: shellRun("/usr/bin/python3", "-X", "utf8", "-I", cmdQuote("/w/bin/ingest.py"), "--pending") + "; " + subWikiCommand("/usr/bin/python3", "/s/sub-wiki.py", "pending")}
	mine := &CronJob{ID: "u1", Project: "p", SessionKey: "discord:1", CronExpr: "0 * * * *", Description: "my job", Exec: old}
	for _, j := range []*CronJob{refl, ingest, mine} {
		if err := st.Add(j); err != nil {
			t.Fatal(err)
		}
	}
	changed, err := RefreshWikiCronPython(dataDir, storeCron{st})
	if err != nil || len(changed) != 2 {
		t.Fatalf("changed %v, %v; want the reflector and the ingest job", changed, err)
	}
	py := cmdQuote("/opt/py/bin/python3.12") + " -X utf8 -I "
	for _, j := range st.List() {
		switch j.ID {
		case "r1":
			if j.Exec != "GATE_DEFAULT_BOT='p' "+strings.Replace(old, cmdQuote("/usr/bin/python3")+" -X utf8 -I ", py, 1) || j.Enabled {
				t.Fatalf("reflector job: %q enabled=%v", j.Exec, j.Enabled)
			}
		case "w1":
			if strings.Contains(j.Exec, "/usr/bin/python3") || strings.Count(j.Exec, py) != 2 {
				t.Fatalf("ingest job: %q", j.Exec)
			}
		case "u1":
			if j.Exec != old {
				t.Fatalf("user's job changed: %q", j.Exec)
			}
		}
	}
	if changed, err := RefreshWikiCronPython(dataDir, storeCron{st}); err != nil || len(changed) != 0 {
		t.Fatalf("second refresh changed %v, %v", changed, err)
	}
}
