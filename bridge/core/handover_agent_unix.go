//go:build !windows

package core

// agentProcessLeft: something of an agent process recorded in a journal entry is still running —
// its process group (background commands it started live there too), else the process. Nothing
// recorded counts as alive: it cannot be told.
func agentProcessLeft(pid, pgid int) bool {
	switch {
	case pgid > 1:
		return groupAlive(pgid)
	case pid > 0:
		return processAlive(pid)
	}
	return true
}
