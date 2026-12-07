//go:build !windows

package core

import (
	"errors"
	"reflect"
	"testing"
)

// #2404: a paused task came back while the old claude was still alive; resuming the
// same saved conversation started a second process on the same worktree (session
// 51ed8057, pids 31643 and 51785). Only this bridge's claude process for that
// conversation in its own group is stopped.
func TestStopAgentProcessesResuming(t *testing.T) {
	dataDir := "/tmp/bh-2414-data"
	marker := dataDir + "/agent-prompts/p.md"
	oldPS, oldKill := psSnapshot, killAgentProcessGroup
	t.Cleanup(func() { psSnapshot, killAgentProcessGroup = oldPS, oldKill })

	cases := []struct {
		name      string
		sessionID string
		procs     []orphanProc
		want      []int
	}{
		{
			name:      "old process still on the same conversation",
			sessionID: "51ed8057",
			procs: []orphanProc{
				{pid: 31643, ppid: 1, pgid: 31643, command: "claude --resume 51ed8057 --append-system-prompt-file " + marker},
				{pid: 51785, ppid: 1, pgid: 51785, command: "claude --resume 51ed8057 --append-system-prompt-file " + marker},
			},
			want: []int{31643, 51785},
		},
		{
			name:      "another conversation is left alone",
			sessionID: "51ed8057",
			procs: []orphanProc{
				{pid: 200, ppid: 1, pgid: 200, command: "claude --resume other-session --append-system-prompt-file " + marker},
			},
		},
		{
			name:      "a claude without this bridge's marker is not ours",
			sessionID: "51ed8057",
			procs: []orphanProc{
				{pid: 300, ppid: 1, pgid: 300, command: "claude --resume 51ed8057"},
			},
		},
		{
			name:      "a non-leader may be another process's child",
			sessionID: "51ed8057",
			procs: []orphanProc{
				{pid: 400, ppid: 399, pgid: 399, command: "claude --resume 51ed8057 --append-system-prompt-file " + marker},
			},
		},
		{
			name:      "unreadable process table leaves everything alone",
			sessionID: "51ed8057",
			procs:     nil,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			psSnapshot = func() ([]orphanProc, error) {
				if tc.name == "unreadable process table leaves everything alone" {
					return nil, errors.New("ps failed")
				}
				return tc.procs, nil
			}
			var killed []int
			killAgentProcessGroup = func(pgid int) error {
				killed = append(killed, pgid)
				return nil
			}
			stopAgentProcessesResuming(dataDir, tc.sessionID)
			if !reflect.DeepEqual(killed, tc.want) {
				t.Fatalf("killed groups = %v, want %v", killed, tc.want)
			}
		})
	}
}

func TestStopAgentProcessesResumingSkipsWithoutSessionID(t *testing.T) {
	oldPS := psSnapshot
	t.Cleanup(func() { psSnapshot = oldPS })
	called := false
	psSnapshot = func() ([]orphanProc, error) {
		called = true
		return nil, nil
	}
	stopAgentProcessesResuming("/tmp/bh-2414-data", "")
	stopAgentProcessesResuming("/tmp/bh-2414-data", ContinueSession)
	if called {
		t.Fatal("listed processes without a saved conversation to resume")
	}
}
