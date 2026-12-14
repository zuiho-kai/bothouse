package discord

import "strings"

// allow_guilds limits a bot to the listed servers. The same bot token can then run in
// several projects or on several machines, each serving its own servers: messages and
// slash commands from any other server are dropped before they reach a session. Direct
// messages are always served (a DM is the most basic way to reach a bot; user 2026-11-06
// 「这个都是基本常识能力」): write "-dm" in the list to turn them off. Several instances of one
// token in this process answer a DM once (the instance registered for the bot id); on several
// machines, keep "-dm" on all but one. Empty means every server and DMs.
func parseAllowGuilds(opts map[string]any) map[string]bool {
	set, _ := parseAllowGuildsChecked(opts)
	return set
}

func parseAllowGuildsLive(opts map[string]any, fallback map[string]bool) map[string]bool {
	set, valid := parseAllowGuildsChecked(opts)
	if !valid {
		return fallback
	}
	return set
}

func parseAllowGuildsChecked(opts map[string]any) (map[string]bool, bool) {
	raw, exists := opts["allow_guilds"]
	if !exists {
		return nil, true
	}
	var items []string
	switch v := raw.(type) {
	case string:
		items = strings.Split(v, ",")
	case []any:
		for _, x := range v {
			s, ok := x.(string)
			if !ok {
				return nil, false
			}
			items = append(items, s)
		}
	case []string:
		items = v
	default:
		return nil, false
	}
	set := map[string]bool{}
	for _, s := range items {
		if s = strings.TrimSpace(s); s != "" {
			set[s] = true
		}
	}
	if len(set) == 0 {
		return nil, true
	}
	return set, true
}

// isDMMarker: "dm" (old way to keep DMs, now the default) and "-dm"/"nodm" (turn DMs off)
// are not server ids.
func isDMMarker(s string) bool { return s == "dm" || s == "-dm" || s == "nodm" }

// guildAllowed reports whether an event from guildID ("" for a DM) is for this instance.
func (p *Platform) guildAllowed(guildID string) bool {
	return p.guildAllowedIn(guildID, p.allowGuildsSet())
}

func (p *Platform) guildAllowedIn(guildID string, allowGuilds map[string]bool) bool {
	if guildID == "" {
		if allowGuilds["-dm"] || allowGuilds["nodm"] {
			return false
		}
		// Same token twice in one process: only the instance registered for the bot id answers.
		if p.selfID() != "" {
			if v, ok := teamPlatforms.Load(p.selfID()); ok && v != p {
				return false
			}
		}
		return true
	}
	servers := false
	for g := range allowGuilds {
		if !isDMMarker(g) {
			servers = true
			break
		}
	}
	return !servers || allowGuilds[guildID]
}

// commandGuilds is where slash commands go: guild_id plus every allowed server, each once.
func (p *Platform) commandGuilds() []string {
	var out []string
	if p.guildID != "" {
		out = append(out, p.guildID)
	}
	for g := range p.allowGuildsSet() {
		if !isDMMarker(g) && g != p.guildID {
			out = append(out, g)
		}
	}
	return out
}
