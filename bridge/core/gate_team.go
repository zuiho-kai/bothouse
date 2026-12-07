package core

import (
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"slices"
)

// SyncGateTeam derives bridge members from the loaded local-gate configuration.
// The team file retains aliases, collaboration metadata and native DSH members.
// All Python identity and routing tables consume this one generated roster.
func SyncGateTeam(dataDir string, snapshot WizardSnapshot, fallback string) (bool, error) {
	var projects []WizardExistingProject
	for _, p := range snapshot.Projects {
		if UsesLocalGate(p.GateURL) {
			projects = append(projects, p)
		}
	}
	if len(projects) == 0 {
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
	// Keep the canonical empty key stable across runtime lead switches.
	root := ""
	for _, p := range projects {
		u, _ := url.Parse(p.GateURL)
		if u.Query().Get("bot") == "" {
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
			subs[p.Name] = member
		}
	}
	changed, err := saveGateTeam(dataDir, team, prev, true)
	if err != nil || !changed {
		return changed, err
	}
	reloadGateAfterWizard(dataDir, snapshot)
	return true, nil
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
