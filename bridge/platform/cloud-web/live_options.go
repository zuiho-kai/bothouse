package cloudweb

import (
	"strings"

	"github.com/chenhg5/cc-connect/core"
)

var (
	_ core.OptionsReloader  = (*Platform)(nil)
	_ core.AllowFromUpdater = (*Platform)(nil)
)

// lead returns team_lead_bot; ReloadOptions may change it while running.
func (p *Platform) lead() string {
	return core.ReadLiveString(&p.liveMu, &p.teamLead)
}

func (p *Platform) allowFromCSV() string {
	return core.ReadLiveString(&p.liveMu, &p.allowFrom)
}

// SetAllowFrom updates allow_from in memory while running.
func (p *Platform) SetAllowFrom(allowFrom string) {
	core.WriteLiveString(&p.liveMu, &p.allowFrom, allowFrom)
}

// replyAll returns group_reply_all; ReloadOptions may change it while running. The 闸门设置页
// (#217) flips this one flag for 智能判断 / 只在被叫到时回, so it must be read under the lock.
func (p *Platform) replyAll() bool {
	p.liveMu.RLock()
	defer p.liveMu.RUnlock()
	return p.groupReplyAll
}

func copyOpts(opts map[string]any) map[string]any {
	out := make(map[string]any, len(opts))
	for k, v := range opts {
		out[k] = v
	}
	return out
}

// ReloadOptions applies the options from config.toml that a running cloud_web bot takes without
// reconnecting: allow_from, team_lead_bot and group_reply_all.
// It returns every other option that differs from what the bot started with (keys injected by
// cc-connect, "cc_*", are skipped); those take effect after a restart.
func (p *Platform) ReloadOptions(opts map[string]any) []string {
	lead, _ := opts["team_lead_bot"].(string)
	all, _ := opts["group_reply_all"].(bool)
	p.liveMu.Lock()
	if allowFrom, ok := core.ParseLiveStringOption(opts, "allow_from", p.allowFrom); ok {
		p.allowFrom = allowFrom
	}
	p.teamLead = strings.TrimSpace(lead)
	p.groupReplyAll = all
	p.liveMu.Unlock()

	return core.ChangedOptionKeys(p.startOpts, opts, "team_lead_bot", "group_reply_all", "allow_from")
}
