package claudecode

import "testing"

// #2687: the CLI's stream for each case, checked with claude 2026-12-10 (stream-json,
// --replay-user-messages): an echo (isReplay) when it takes a message, a result per turn.
func TestQueuedInputs(t *testing.T) {
	cases := []struct {
		name  string
		steps string // w=write e=echo r=result
		want  int
	}{
		{"plain turn", "wer", 0},
		{"folded mid-turn", "wewer", 0},
		{"injected after the final answer", "wewr", 1},
		{"taken after the result, its turn still running", "wewre", 1},
		{"its own turn after the result", "wewrer", 0},
		{"local slash command, no echo", "wr", 0},
		{"slash command queued behind a turn", "wewr", 1},
		{"turn the CLI started itself", "werr", 0},
		{"write after a self-started turn", "werrw", 1},
	}
	for _, c := range cases {
		var q queuedInputs
		for _, s := range c.steps {
			switch s {
			case 'w':
				q.wrote()
			case 'e':
				q.echoed()
			case 'r':
				q.resulted()
			}
		}
		if got := q.pending(); got != c.want {
			t.Errorf("%s (%s): pending = %d, want %d", c.name, c.steps, got, c.want)
		}
	}
}
