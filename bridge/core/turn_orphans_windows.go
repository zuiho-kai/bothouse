//go:build windows

package core

import "time"

// No process groups to reap on Windows (#618 K4).
func (e *Engine) reapTurnOrphan(en TurnJournalEntry) error { return nil }

// stopAgentProcessesResuming: Windows has no process groups to stop this way.
func stopAgentProcessesResuming(string, string) {}

func reapStrayAgentProcesses(dataDir string, start time.Time) {}
