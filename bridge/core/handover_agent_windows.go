//go:build windows

package core

// agentProcessLeft: the agent process recorded in a journal entry is still running. Nothing
// recorded counts as alive: it cannot be told.
func agentProcessLeft(pid, pgid int) bool {
	if pid > 0 {
		return processAlive(pid)
	}
	return true
}
