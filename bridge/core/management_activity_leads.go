package core

import "slices"

type activityLead struct {
	Name      string `json:"name"`
	AgentType string `json:"agent_type,omitempty"`
	Model     string `json:"model,omitempty"`
}

type activityChannelScope struct {
	platform string
	projects map[*Engine]bool
}

func activityChannelLeads(snapshot *activitySnapshot, dsh *dshState, engines map[string]*Engine) map[string]activityLead {
	scopes := map[string]activityChannelScope{}
	add := func(key, platform string, e *Engine) {
		if key == "" {
			return
		}
		scope, present := scopes[key]
		if !present {
			scope = activityChannelScope{platform: platform, projects: map[*Engine]bool{}}
			scopes[key] = scope
		}
		if e != nil {
			scope.projects[e] = true
		}
	}
	for _, project := range snapshot.Projects {
		for _, session := range project.Sessions {
			add(session.ChannelKey, session.Platform, engines[project.Name])
			if from := session.RelayFrom; from != nil {
				add(from.ChannelKey, from.Platform, engines[from.Project])
			}
		}
	}
	for _, row := range snapshot.DSHChannels {
		add(row.ChannelKey, "dsh", nil)
	}

	leads := map[string]activityLead{}
	if dsh != nil {
		members := map[string]activityLead{}
		for _, member := range dsh.Members {
			if member.ID == "" || member.Kind == "human" {
				continue
			}
			name := member.Name
			if name == "" {
				name = member.ID
			}
			lead := activityLead{Name: name, AgentType: member.CLI, Model: string(member.Model)}
			if e := engines[member.ID]; member.Kind == "bot" && e != nil {
				lead = activityEngineLead(e)
				lead.Name = name
			}
			members[member.ID] = lead
		}
		for _, room := range dsh.Rooms {
			key := activityChannelKey("dsh:" + room.ID.String())
			if lead, found := members[room.EffectiveLeadID]; found && scopes[key].platform == "dsh" {
				leads[key] = lead
			}
		}
	}

	// The bridge may serve several teams on the same platform. A configured
	// primary qualifies through a saved conversation or a shared team scope.
	type candidate struct {
		engine   *Engine
		channels map[string]bool
		teamDir  string
	}
	candidates := map[string][]candidate{}
	neededPlatforms := map[string]bool{}
	for _, scope := range scopes {
		if scope.platform != "dsh" {
			neededPlatforms[scope.platform] = true
		}
	}
	if len(neededPlatforms) == 0 {
		return leads
	}
	for _, engine := range engines {
		teamLead := engine.team != nil && engine.isTeamLead()
		if engine.team != nil && !teamLead {
			continue
		}
		engine.platformLifecycleMu.Lock()
		platforms := slices.Clone(engine.platforms)
		engine.platformLifecycleMu.Unlock()
		c := candidate{engine: engine, channels: map[string]bool{}, teamDir: engine.teamStatusDir()}
		for _, p := range platforms {
			platform := p.Name()
			if !neededPlatforms[platform] {
				continue
			}
			if !teamLead {
				if _, lead := engine.teamRole(p); !lead {
					continue
				}
			}
			for _, key := range engine.sessions.UserKeys() {
				channel := activityChannelKey(key)
				if _, isActive := scopes[channel]; isActive {
					c.channels[channel] = true
				}
			}
			candidates[platform] = append(candidates[platform], c)
		}
	}

	for key, scope := range scopes {
		if scope.platform == "dsh" {
			continue
		}
		var match *Engine
		for _, c := range candidates[scope.platform] {
			inChannel := scope.projects[c.engine] || c.channels[key]
			if !inChannel && c.teamDir != "" {
				for project := range scope.projects {
					if project.teamStatusDir() == c.teamDir {
						inChannel = true
						break
					}
				}
			}
			if !inChannel || match == c.engine {
				continue
			}
			if match != nil {
				// Conflicting team scopes do not establish a channel lead.
				match = nil
				break
			}
			match = c.engine
		}
		if match != nil {
			leads[key] = activityEngineLead(match)
		}
	}
	return leads
}

func activityEngineLead(e *Engine) activityLead {
	return activityLead{Name: e.DisplayName(), AgentType: e.agent.Name(), Model: replyFooterModel(nil, e.agent)}
}
