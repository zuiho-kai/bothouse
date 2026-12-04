package core

import "testing"

// #2351: the channel page lists the CLIs bothouse supports from cliSpecs; a CLI with an agent type is listed once,
// in cliSpecs order, and one with no adapter (WorkBuddy) is not.
func TestSupportedCLIsComeFromCLISpecs(t *testing.T) {
	got := SupportedCLIs()
	var want []string
	for _, s := range cliSpecs {
		if s.agentType != "" {
			want = append(want, s.agentType)
		}
	}
	if len(got) != len(want) {
		t.Fatalf("got %d CLIs, want %d", len(got), len(want))
	}
	for i, c := range got {
		if c.AgentType != want[i] || c.Label == "" || len(c.Bins) == 0 {
			t.Fatalf("entry %d = %+v, want agent type %s with a label and a binary", i, c, want[i])
		}
		if c.AgentType == "dsh" && c.Install != DSHInstallHint {
			t.Fatalf("dsh install = %q, want %q", c.Install, DSHInstallHint)
		}
	}
}
