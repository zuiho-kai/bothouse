package core

import "sync"

// agentStartLocks: one lock per agent object, held from "set this session's env" to "the process
// has read it". SetSessionEnv stores the env on the shared agent and StartSession reads it a moment
// later; between the two the engine lets go of interactiveMu, so another session of the same agent
// could set its own env in between and the first process started with the second session's
// CC_SESSION_KEY / CC_HANDOFF (#2470, 12-07: workspace 1's process carried workspace 6's key; its
// bgrun woke and was held for workspace 6 instead, and the watch reported workspace 1 stuck twice).
var agentStartLocks sync.Map // Agent -> *sync.Mutex

// startWithSessionEnv sets env on agent and runs start under the agent's start lock, so the
// process start reads this env and no other session's. An agent that takes no env just starts.
func startWithSessionEnv(agent Agent, env []string, start func() (AgentSession, error)) (AgentSession, error) {
	inj, ok := agent.(SessionEnvInjector)
	if !ok {
		return start()
	}
	v, _ := agentStartLocks.LoadOrStore(agent, &sync.Mutex{})
	mu := v.(*sync.Mutex)
	mu.Lock()
	defer mu.Unlock()
	inj.SetSessionEnv(env)
	return start()
}
