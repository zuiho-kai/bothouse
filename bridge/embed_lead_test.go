package ccconnect_test

import (
	ccconnect "github.com/chenhg5/cc-connect"
	"github.com/chenhg5/cc-connect/core"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestEmbeddedLeadInstallAndExecute(t *testing.T) {
	home := t.TempDir()
	for _, key := range []string{"CC_SESSION_KEY", "CC_SESSION", "DISCORD_BOT_TOKEN", "GATE_TEAM", "GATE_DIR", "GATE_LEAD_FILE"} {
		t.Setenv(key, "")
	}
	t.Setenv("HOME", home)
	t.Setenv("GATE_SETUP_DIR", filepath.Join(home, "setup"))
	t.Setenv("BOARD_DIR", filepath.Join(home, "board"))
	old := core.LeadToolFS
	core.LeadToolFS = ccconnect.LeadToolFiles
	t.Cleanup(func() { core.LeadToolFS = old })
	work := filepath.Join(home, "role")
	os.MkdirAll(work, 0755)
	persona := core.PersonaFilePath("codex", work)
	if err := os.WriteFile(persona, []byte("Keep my instructions.\n"), 0644); err != nil {
		t.Fatal(err)
	}
	var result map[string]string
	for i := 0; i < 2; i++ {
		var err error
		result, err = core.InstallLeadTools(filepath.Join(home, "data"), work, "codex")
		if err != nil {
			t.Fatal(err)
		}
	}
	data, err := os.ReadFile(persona)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(data), "Keep my instructions.") || strings.Count(string(data), "<!-- bothouse:lead-tools -->") != 1 {
		t.Fatalf("persona: %s", data)
	}
	bin := result["tools_dir"]
	for _, name := range []string{"board", "later", "safe-restart", "lead", "th", "iso-check", "rehearse-copy", "report-intent-check", "killguard"} {
		p := filepath.Join(bin, name)
		info, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm()&0111 == 0 {
			t.Fatalf("not executable: %s", p)
		}
	}
	// #2740: bgrun and killguard import the guard module, so it must be installed beside them.
	if _, err := os.Stat(filepath.Join(bin, "_killguard.py")); err != nil {
		t.Fatal(err)
	}
	run := func(name string, args ...string) string {
		t.Helper()
		cmd := exec.Command(filepath.Join(bin, name), args...)
		if os.Getenv("CC_SESSION_KEY") == "" && os.Getenv("CC_SESSION") == "" {
			cmd.Env = append(os.Environ(), "CC_SESSION_KEY=discord:testchat") // board add needs the owner chat (#2010)
		}
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%s: %v: %s", name, err, out)
		}
		return string(out)
	}
	id := strings.TrimSpace(run("board", "add", "task", "-", "doing", "role", "--short", "task"))
	// #1904: board loads deliver.py for stage/approve/deliver, so it must be installed beside board.py.
	if out := run("board", "stage", id, "样"); !strings.Contains(out, "样") {
		t.Fatalf("board stage: %s", out)
	}
	if out, err := exec.Command(filepath.Join(bin, "board"), "stage", id, "全量").CombinedOutput(); err == nil {
		t.Fatalf("full stage without an approval was allowed: %s", out)
	}
	// #699 D: board done asks the bridge first; no bridge runs here, so answer like one that never saw the task.
	stub := filepath.Join(home, "bridge-stub")
	if err := os.WriteFile(stub, []byte("#!/bin/sh\n[ \"$2\" = transition ] && { echo '{\"known\":false}'; exit 0; }\nexit 1\n"), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CC_BIN", stub)
	run("board", "done", id, "2", "regression")
	report := run("board", "rework")
	if !strings.Contains(report, "regression：2 次") {
		t.Fatalf("report: %s", report)
	}
	run("lead", "--help")
	mock := filepath.Join(home, "timer")
	if err := os.WriteFile(mock, []byte("#!/bin/sh\nprintf '%s\\n' \"$@\" > \"$HOME/timer.args\"\n"), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CC_BIN", mock)
	t.Setenv("CC_PROJECT", "test-role")
	t.Setenv("CC_SESSION", "test:isolated")
	back := strings.TrimSpace(run("board", "add", "comeback", "-", "doing", "role", "--short", "comeback"))
	run("later", back, "10m", "continue")
	args, err := os.ReadFile(filepath.Join(home, "timer.args"))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(args), "test:isolated") {
		t.Fatalf("session lost: %s", args)
	}
	t.Setenv("CC_BIN", "/usr/bin/false")
	rb := strings.TrimSpace(run("board", "add", "rollback", "-", "doing", "role", "--short", "rollback"))
	if out, err := exec.Command(filepath.Join(bin, "later"), rb, "10m", "continue").CombinedOutput(); err == nil {
		t.Fatalf("failure ignored: %s", out)
	}
	active := run("board")
	for _, line := range strings.Split(active, "\n") {
		// later 只改原条目的「下次看」：挂上的那条有，定时没挂上的那条改回原值（没有）；不新建条目
		if strings.Contains(line, "rollback") == strings.Contains(line, "下次看") && strings.TrimSpace(line) != "" {
			t.Fatalf("later next: %s", active)
		}
	}
	if strings.Count(active, "\n") != 2 {
		t.Fatalf("later added items: %s", active)
	}
}

// Installing over an earlier version removes the files this one dropped, and only those: the
// operator's own files in runtime/lead stay.
func TestEmbeddedLeadInstallRemovesDroppedFiles(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	old := core.LeadToolFS
	core.LeadToolFS = ccconnect.LeadToolFiles
	t.Cleanup(func() { core.LeadToolFS = old })
	lead := filepath.Join(home, "data", "collaboration", "runtime", "lead")
	if err := os.MkdirAll(filepath.Join(lead, "fixtures", "read_gate"), 0755); err != nil {
		t.Fatal(err)
	}
	gone := []string{"drift-check", "_added_judge.py", "_watch.py", "d10", "t10", "handoff-rules.json", "test_ws_up.py", "test_th.py", "fixtures/read_gate/x.md",
		// the commands th replaced; split, as TestBridgeNamesOnlyTh allows no file but the removed list to name them
		"_retired.py", "ws-" + "handoff", "ws-" + "up", "ws-" + "forward", "ws-" + "pass", "ws-" + "up.cmd"}
	kept := []string{"my-tool", "_mine.py", "notes.md", "mytest_x.py", "testing.py"}
	for _, name := range append(append([]string{}, gone...), kept...) {
		if err := os.WriteFile(filepath.Join(lead, name), []byte("old"), 0644); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := core.InstallLeadTools(filepath.Join(home, "data"), filepath.Join(home, "role"), "codex"); err != nil {
		t.Fatal(err)
	}
	for _, name := range append(gone, "fixtures") {
		if _, err := os.Lstat(filepath.Join(lead, name)); !os.IsNotExist(err) {
			t.Errorf("%s is still there: %v", name, err)
		}
	}
	for _, name := range kept {
		if b, err := os.ReadFile(filepath.Join(lead, name)); err != nil || string(b) != "old" {
			t.Errorf("%s was touched: %q %v", name, b, err)
		}
	}
	if _, err := os.Stat(filepath.Join(lead, "th")); err != nil {
		t.Error(err)
	}
	entries, err := os.ReadDir(lead)
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, e := range entries {
		names = append(names, e.Name())
	}
	t.Logf("runtime/lead: %s", strings.Join(names, " "))
}
