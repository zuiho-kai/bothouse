package main

import (
	"github.com/chenhg5/cc-connect/config"
	"github.com/chenhg5/cc-connect/core"
)

func addLivestreamModuleRooms(rows map[string]core.PlatformModule, projects []config.ProjectConfig) {
	for _, project := range projects {
		for _, platform := range project.Platforms {
			room := core.LivestreamRoomConfig{
				Project: project.Name, DisplayName: project.TeamName,
				Agent: core.AgentDisplayName(project.Agent.Type), Disabled: platform.Disabled,
			}
			room.Kind, room.ID = config.LivestreamRoomID(platform)
			if room.Kind == "" {
				continue
			}
			if platform.Type == "twitch" {
				room.Login, _ = platform.Options["channel_login"].(string)
			}
			room.PublicModel, _ = platform.Options["public_model"].(string)
			room.PublicModelPort, _ = platform.Options["public_model_port"].(int64)
			row := rows[platform.Type]
			row.LivestreamRooms = append(row.LivestreamRooms, room)
			rows[platform.Type] = row
		}
	}
}
