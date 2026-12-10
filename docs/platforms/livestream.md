# Livestream chat with the desktop pet

Add a livestream platform under the project for the role that should answer. Enable that role's desktop pet binding on the Plugins page. Start or restart the bridge, then run `bothouse pet start`. After the platform reports ready, send a line from an allowed account. The bound pet displays the role's reply.

Each room has a separate project session. The session key combines the platform name and the room ID, for example `twitch:<broadcaster_id>` or `youtube:<video_id>`. Viewer input enters that session as guest chat. Slash commands and approval replies are treated as ordinary text. The configured role retains its execution permissions.

## Viewer access and queue settings

Set `allow_from` in the platform's `[projects.platforms.options]`. Use comma-separated viewer account IDs to admit those viewers, or set `allow_from = "all"` to open the room to the audience. A missing or empty setting is a configuration error. The same rule applies to paid chat and gifts.

Nightbot custom commands and Streamer.bot commands default to public access and support per-command permissions. StreamElements assigns access levels per command, including moderator-only controls. Livestream viewers can submit free-form prompts to a bothouse role with its configured tools, so bothouse requires an explicit audience. [Nightbot command levels](https://docs.nightbot.tv/commands/commands#userlevel-values) · [StreamElements command levels](https://support.streamelements.com/hc/en-us/articles/10474423416722-StreamElements-Chatbot-Complete-Guide-Resources) · [Streamer.bot command permissions](https://docs.streamer.bot/guide/core/commands#permissions)

| Option | Default | Behavior |
| --- | --- | --- |
| `blocked_terms` | Empty list | Filters all messages by case-insensitive substring after collapsing whitespace. |
| `queue_capacity` | `32` | Maximum pending entries per room, as a positive integer. At capacity, a new entry can evict the oldest ordinary chat. A queue full of paid chat and gifts rejects new entries. |
| `viewer_cooldown` | `"5s"` | Minimum gap between ordinary queued messages from one viewer. Use `"0s"` to disable. |
| `duplicate_window` | `"2s"` | Merge matching ordinary chat from the same viewer while the first message is still pending. Use `"0s"` to disable. |

The room hands the engine one message at a time as its session becomes idle. Paid chat and gifts have priority. Within a priority level, the oldest message goes first.
