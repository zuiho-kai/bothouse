package core

import (
	"os/exec"
	"strings"
	"testing"
)

func TestModelSwitchPromptShellQuotesExecutable(t *testing.T) {
	path := "/tmp/bot's tools/$(false)/bothouse"
	prompt := modelSwitchPromptForPath(path)
	start := strings.Index(prompt, "Run "+string(rune(96))) + len("Run ") + 1
	end := strings.Index(prompt[start:], string(rune(96))) + start
	command := prompt[start:end]
	// Parsing the documented command must yield the literal binary path and args.
	out, err := exec.Command("sh", "-c", "set -- "+command+"; printf '%s\n' "+string(rune(34))+"$@"+string(rune(34))).Output()
	if err != nil {
		t.Fatal(err)
	}
	if got, want := string(out), path+"\nmodel\nlist\n--json\n"; got != want {
		t.Fatalf("shell argv = %q, want %q", got, want)
	}
}

func TestModelSwitchPromptPreservesUserContentAndNativeInstructions(t *testing.T) {
	const user = "请把模型换成列表里的另一个。"
	got := PrependModelSwitchInstructions(user)
	if !strings.HasSuffix(got, user) || strings.Count(got, ModelGuidePath()) != 1 {
		t.Fatalf("bad prompt: %s", got)
	}
	if !strings.Contains(AgentSystemPrompt(), ModelGuidePath()) {
		t.Fatal("native system prompt lost the pointer to the shared skill")
	}
	// #2907: the skill itself is on demand, one file for every CLI.
	if modelGuideFull() != modelSwitchPromptForExe() || !strings.Contains(modelGuideFull(), "# Switching your own model") {
		t.Fatal("model guide is not the shared skill")
	}
}
