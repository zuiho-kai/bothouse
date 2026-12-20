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
			switch platform.Type {
			case "youtube":
				if videoID, _ := platform.Options["video_id"].(string); videoID != "" {
					room.Kind, room.ID = "youtube_video", videoID
				} else {
					room.Kind = "youtube_channel"
					room.ID, _ = platform.Options["channel_id"].(string)
				}
			case "twitch":
				room.Kind = "twitch_channel"
				room.ID, _ = platform.Options["broadcaster_id"].(string)
				room.Login, _ = platform.Options["channel_login"].(string)
			default:
				continue
			}
			row := rows[platform.Type]
			row.LivestreamRooms = append(row.LivestreamRooms, room)
			rows[platform.Type] = row
		}
	}
}
