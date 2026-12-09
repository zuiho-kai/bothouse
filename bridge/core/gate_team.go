package core

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"sync/atomic"
)

// gateSubs is the roster's subs (project name → true) as of the last SyncGateTeam (gateState.bot).
var gateSubs atomic.Pointer[map[string]bool]

// SyncGateTeam derives bridge members from the configured projects whose gate reads this data dir's
// team file: the local gate, and a gate someone started by hand on another local port.
// The team file retains aliases, collaboration metadata and native DSH members.
// All Python identity and routing tables consume this one generated roster.
//
// Projects that share no platform cannot talk to each other: they are separate teams in the one
// roster. The members of every team but the main one (root's) carry "team": the project leading it.
func SyncGateTeam(dataDir string, snapshot WizardSnapshot, fallback string) (bool, error) {
	if !slices.ContainsFunc(snapshot.Projects, func(p WizardExistingProject) bool { return UsesLocalGate(p.GateURL) }) {
		return false, nil // Gate disabled or external; its team is not ours.
	}
	path := filepath.Join(dataDir, gateTeamFile)
	var prev map[string]any
	if b, err := os.ReadFile(path); err == nil {
		if err := json.Unmarshal(b, &prev); err != nil {
			return false, fmt.Errorf("read gate team: %w", err)
		}
	} else if !os.IsNotExist(err) {
		return false, fmt.Errorf("read gate team: %w", err)
	}
	oldLead, _ := prev["lead"].(map[string]any)
	oldLeadAliases, _ := oldLead["aliases"].([]any)
	oldSubs, _ := prev["subs"].(map[string]any)
	var projects []WizardExistingProject
	whoami := map[string]string{} // address → the data dir its gate serves
	for _, p := range snapshot.Projects {
		if UsesLocalGate(p.GateURL) {
			projects = append(projects, p)
			continue
		}
		u, err := url.Parse(p.GateURL)
		if err != nil || u.Hostname() != "127.0.0.1" || u.Path != "/decide" {
			continue
		}
		who, asked := whoami[u.Host]
		if !asked {
			who = gateWhoami(u.Host)
			whoami[u.Host] = who
		}
		// a gate that is down for now keeps the members it has
		if sameDir(who, dataDir) || who == "" && (oldSubs[p.Name] != nil || gateMemberAlias(oldLead, p.Name)) {
			projects = append(projects, p)
		}
	}
	// Keep the canonical empty key stable across runtime lead switches.
	root := ""
	for _, p := range projects {
		if leadGateURL(p.GateURL) {
			root = p.Name
			break
		}
		if oldLead != nil && !isDSHEntry(oldLead) &&
			(p.DisplayName != "" && p.DisplayName == oldLead["name"] || gateMemberAlias(oldLead, p.Name)) {
			root = p.Name
		}
	}
	if root == "" {
		root = projects[0].Name
		for _, p := range projects {
			if p.Name == fallback {
				root = fallback
			}
		}
	}
	ids := map[string]string{}
	for _, b := range snapshot.DiscordBots() {
		ids[b.Project] = b.BotID
	}
	teamLead := gateTeamLeads(projects, root)
	subKeys := map[string]bool{}
	subs := map[string]any{}
	team := map[string]any{"subs": subs}
	for _, p := range projects {
		old, _ := oldSubs[p.Name].(map[string]any)
		// A promoted sub keeps its own identity; only reuse a matching or legacy lead.
		if old == nil && p.Name == root && oldLead != nil && !isDSHEntry(oldLead) &&
			(p.DisplayName != "" && p.DisplayName == oldLead["name"] ||
				p.Name == oldLead["name"] || gateMemberAlias(oldLead, p.Name) || len(oldLeadAliases) == 0) {
			old = oldLead
		}
		name := p.DisplayName
		oldName, _ := old["name"].(string)
		if name == "" {
			name = oldName
		}
		if name == "" {
			name = p.Name
		}
		aliases := append([]string(nil), gateMemberAliases(old)...)
		if !slices.Contains(aliases, p.Name) {
			aliases = append(aliases, p.Name)
		}
		if oldName != "" && oldName != name && !slices.Contains(aliases, oldName) {
			aliases = append(aliases, oldName)
		}
		botID := ids[p.Name]
		if botID == "" {
			botID, _ = old["id"].(string)
		}
		member := newGateTeamMember(name, aliases, botID, p.WorkDir)
		if p.Name == root {
			team["lead"] = member
		} else {
			if l := teamLead[p.Name]; l != root {
				member["team"] = l
			}
			subs[p.Name] = member
			subKeys[p.Name] = true
		}
	}
	gateSubs.Store(&subKeys)
	changed, err := saveGateTeam(dataDir, team, prev, true)
	if err != nil || !changed {
		return changed, err
	}
	reloadGateAfterWizard(dataDir, snapshot)
	return true, nil
}

// leadGateURL: a gate_url without ?bot= is a team lead's.
func leadGateURL(gateURL string) bool {
	u, err := url.Parse(gateURL)
	return err == nil && u.Query().Get("bot") == ""
}

// gateTeamLeads maps every project to the lead of its team. Projects are one team when a platform
// connects them, directly or through others; one without platforms is in root's. A team's lead is
// root, else its first project with a lead's gate_url, else its first project.
func gateTeamLeads(projects []WizardExistingProject, root string) map[string]string {
	lead := map[string]string{}
	pick := func(members []WizardExistingProject) string {
		l := members[0].Name
		if i := slices.IndexFunc(members, func(p WizardExistingProject) bool { return leadGateURL(p.GateURL) }); i >= 0 {
			l = members[i].Name
		}
		if slices.ContainsFunc(members, func(p WizardExistingProject) bool { return p.Name == root || len(p.Platforms) == 0 }) {
			l = root
		}
		return l
	}
	for _, first := range projects {
		if lead[first.Name] != "" {
			continue
		}
		in, platforms := map[string]bool{first.Name: true}, maps.Clone(first.Platforms)
		for grew := true; grew; {
			grew = false
			for _, p := range projects {
				if in[p.Name] {
					continue
				}
				for t := range p.Platforms {
					if _, shared := platforms[t]; shared {
						in[p.Name], grew = true, true
						maps.Copy(platforms, p.Platforms)
						break
					}
				}
			}
		}
		var members []WizardExistingProject
		for _, p := range projects {
			if in[p.Name] {
				members = append(members, p)
			}
		}
		l := pick(members)
		for _, p := range members {
			lead[p.Name] = l
		}
	}
	return lead
}

// keepOtherGateTeams puts into gt, the team file a wizard run on platform is about to write, the
// members prev has of teams that run did not touch: projects still configured, not on platform.
// The next SyncGateTeam says which team each is in.
func keepOtherGateTeams(gt, prev map[string]any, s WizardSnapshot, platform string) {
	subs := gt["subs"].(map[string]any)
	oldLead, _ := prev["lead"].(map[string]any)
	oldSubs, _ := prev["subs"].(map[string]any)
	for _, p := range s.Projects {
		if _, on := p.Platforms[platform]; on || p.GateURL == "" || subs[p.Name] != nil {
			continue
		}
		if old := oldSubs[p.Name]; old != nil && !isDSHEntry(old) {
			subs[p.Name] = old
		} else if oldLead != nil && !isDSHEntry(oldLead) && gateMemberAlias(oldLead, p.Name) {
			subs[p.Name] = oldLead
		}
	}
}

// saveGateTeam merges preserved metadata and DSH entries into gt and writes gate-team.json atomically.
func saveGateTeam(dataDir string, gt, prev map[string]any, skipUnchanged bool) (bool, error) {
	path := filepath.Join(dataDir, gateTeamFile)
	if prev == nil {
		readJSONFile(path, &prev)
	}
	if prev != nil {
		mergeGateTeam(gt, prev)
		preserveDSHGateTeamEntries(gt, prev)
	}
	if skipUnchanged && prev != nil {
		data, err := json.MarshalIndent(gt, "", "  ")
		if err != nil {
			return false, fmt.Errorf("encode gate team: %w", err)
		}
		var normalized map[string]any
		if err := json.Unmarshal(data, &normalized); err != nil {
			return false, err
		}
		if reflect.DeepEqual(prev, normalized) {
			return false, nil
		}
	}
	if err := writeJSONFile(path, gt, 0o644); err != nil { // source: existing gate team file permissions.
		return false, fmt.Errorf("write gate team: %w", err)
	}
	return true, nil
}

func gateMemberAliases(member map[string]any) []string {
	if member == nil {
		return nil
	}
	switch raw := member["aliases"].(type) {
	case []string:
		return raw
	case []any:
		out := make([]string, 0, len(raw))
		for _, v := range raw {
			if s, ok := v.(string); ok {
				out = append(out, s)
			}
		}
		return out
	default:
		return nil
	}
}

func gateMemberAlias(member map[string]any, name string) bool {
	if name == "" {
		return false
	}
	return slices.Contains(gateMemberAliases(member), name)
}
