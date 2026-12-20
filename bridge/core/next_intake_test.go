package core

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestNextProposalCannotChangeScope(t *testing.T) {
	e := NewEngine("qa", &stubAgent{}, nil, "", LangEnglish)
	defer e.Stop()
	in := &nextIntake{names: []string{"a", "b"}}
	in.order.msg.SessionKey = "here"
	in.order.msg.Platform = "discord"
	e.relaySessions.orders.intakes = map[string]*nextIntake{"live": in}
	try := func(key, params string) bool {
		_, err := proposeNextWork(context.Background(), TapCall{Engine: e, Caller: TapResult{SessionKey: key}, Args: json.RawMessage(params)})
		return err == nil
	}
	proposal := `{"ticket":"live","lead":"b","reviewer":"a","artifact":"tool.py","criteria":"verify output","repair":true}`
	if try("other", proposal) || try("here", `{"ticket":"live","lead":"a","reviewer":"a","artifact":"x","criteria":"x"}`) ||
		try("here", `{"ticket":"live","lead":"a","artifact":"../file","criteria":"x"}`) ||
		try("here", `{"ticket":"live","lead":"a","text":"different brief","criteria":"x"}`) ||
		try("here", `{"ticket":"live","lead":"a","artifact":"x","criteria":"x","channelFile":true}`) ||
		!try("here", proposal) || !in.plan.ChannelFile || try("here", proposal) || in.plan.Lead != "b" || in.plan.Reviewer != "a" || in.plan.Limit != 4 {
		t.Fatal("invalid proposal accepted or distinct roles lost")
	}
	endNextIntake(e, "live")
	if try("here", proposal) {
		t.Fatal("replayed ticket")
	}
}

func TestNextReviewRejectsBareHashAndWrongFile(t *testing.T) {
	step := nextStep{Role: "review", digest: "abc", file: "tool.py"}
	good, code := true, 0
	event := Event{ToolName: "Bash", ToolSuccess: &good, ToolExitCode: &code, ToolInput: "shasum tool.py", ToolResult: "abc  tool.py"}
	step.checked(event)
	event.ToolResult = `{"sha256":"def","observed":"42"}`
	step.checked(event)
	event.ToolResult = `{"sha256":"abc","observed":"42"}`
	event.ToolInput = "run other.py"
	step.checked(event)
	event.ToolInput = "run tool.py"
	code = 1
	step.checked(event)
	if step.Checks != 0 {
		t.Fatal("unverified artifact passed")
	}
	code = 0
	step.reference = "/src/contract"
	step.checked(event)
	if step.Checks != 0 {
		t.Fatal("missing source in review")
	}
	event.ToolInput = "run tool.py /src/contract"
	step.checked(event)
	if step.Checks != 1 || step.observed != "42" {
		t.Fatal("missing tool receipt")
	}
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "other.py"), []byte("private"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink("other.py", filepath.Join(dir, "tool.py")); err != nil {
		t.Skip(err)
	}
	if _, _, err := nextFile(dir, "tool.py"); err == nil {
		t.Fatal("symlink attachment")
	}
}
