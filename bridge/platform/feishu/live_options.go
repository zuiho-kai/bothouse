package feishu

import "github.com/chenhg5/cc-connect/core"

// maomao fork: options a running Feishu bot takes from a reloaded config.toml, as on Discord
// (platform/discord/live_options.go): allow_from, allow_chat, allow_bots and team_lead_bot.
// They apply from the next message.

var (
	_ core.OptionsReloader  = (*Platform)(nil)
	_ core.AllowFromUpdater = (*Platform)(nil)
)

// PlatformType returns the config platform type name.
func (p *Platform) PlatformType() string {
	return p.platformName
}

// lead returns the configured team_lead_bot; ReloadOptions may change it while running.
func (p *Platform) lead() string {
	return core.ReadLiveString(&p.liveMu, &p.teamLead)
}

func (p *Platform) allowBotsCSV() string {
	return core.ReadLiveString(&p.liveMu, &p.allowBots)
}

func (p *Platform) allowFromCSV() string {
	return core.ReadLiveString(&p.liveMu, &p.allowFrom)
}

func (p *Platform) allowChatCSV() string {
	return core.ReadLiveString(&p.liveMu, &p.allowChat)
}

func (p *Platform) accessPolicy() (allowBots, allowFrom, allowChat string) {
	p.liveMu.RLock()
	defer p.liveMu.RUnlock()
	return p.allowBots, p.allowFrom, p.allowChat
}

// SetAllowFrom updates allow_from in memory while running.
func (p *Platform) SetAllowFrom(allowFrom string) {
	core.WriteLiveString(&p.liveMu, &p.allowFrom, allowFrom)
}

// ReloadOptions implements core.OptionsReloader. It returns every other key whose value differs
// from what this bot was started with: those still need a restart.
func (p *Platform) ReloadOptions(opts map[string]any) []string {
	allow, _ := opts["allow_bots"].(string)
	lead, _ := opts["team_lead_bot"].(string)
	p.liveMu.Lock()
	if allowFrom, ok := core.ParseLiveStringOption(opts, "allow_from", p.allowFrom); ok {
		p.allowFrom = allowFrom
	}
	if allowChat, ok := core.ParseLiveStringOption(opts, "allow_chat", p.allowChat); ok {
		p.allowChat = allowChat
	}
	p.allowBots, p.teamLead = allow, lead
	p.liveMu.Unlock()
	return core.ChangedOptionKeys(p.startOpts, opts, "allow_bots", "team_lead_bot", "allow_from", "allow_chat")
}
