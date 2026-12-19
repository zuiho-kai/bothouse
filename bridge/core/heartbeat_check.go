package core

// runCheck runs the deployment's explicit heartbeat probe through the poller's shell execution:
// exit 0 with empty stdout means no work; any stdout means work; an error is not evidence either
// way. The output only gates the beat and is not injected into the prompt. Callers must gate on
// a configured check themselves: an empty probe here would classify as "no work".
func (entry *heartbeatEntry) runCheck(cfg HeartbeatConfig) (string, error) {
	var timeout *int
	if cfg.TimeoutMins > 0 {
		timeout = &cfg.TimeoutMins
	}
	return entry.engine.runPollCheck(&CronJob{
		ID:          "heartbeat:" + entry.project,
		Project:     entry.project,
		SessionKey:  cfg.SessionKey,
		Exec:        cfg.Check,
		Poll:        true,
		WorkDir:     entry.workDir,
		TimeoutMins: timeout,
	})
}
