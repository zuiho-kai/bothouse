# Livestream chat with the desktop pet

## Livestream dashboard

Open **Livestreams**, enter a room name and select **Create room**. Choose [Twitch](twitch.md) or [YouTube Live](youtube.md) in the room to authorize the connection, choose allowed viewers, test and save. Each room can have one of each source. Each input filters and queues its own chat. Both use the same model endpoint, public topic and pet stage. You can set up a room without a project or agent.

### Move an existing connection

Under **Project connections**, select **Move to room**, check the source and enter a new room name. Confirm with **Move to room**. This transfers one input, including credentials, viewer filters, queue settings, disabled state and any saved public settings. Other project platforms stay in place. Bothouse retains the project when its last input moves. Until moved, older connections still run independently of the project agent.

Each save makes a timestamped `config.toml.bak-*` beside the file. Saving may normalize TOML layout and comments. Keep backups private. Restart after moving, before changing the connection further. To undo a move, stop Bothouse, restore the pre-move backup and restart. This also reverses later config edits. Twitch may require a fresh sign-in if its token rotated.

### Choose a public model

1. In **Livestreams**, expand **Public settings**. Enter the model name and the full HTTP or HTTPS URL for a Chat Completions request. Bothouse uses this URL as entered, including its path and query, and never follows redirects. Existing port-only rooms still use `http://127.0.0.1:<port>/v1/chat/completions`.
2. Select **Add header** if your server needs authentication or routing information. For example, enter `Authorization` and the complete value `Bearer <token>`. You can add more headers. The default content type is `application/json`. Bothouse manages transport headers such as `Host` and `Content-Length`.
3. Select **Test model** to ask for a sample greeting. The bridge sends the current URL, model and headers without saving, broadcasting, or sending viewer chat. The API must accept non-streaming Chat Completions requests with `tool_choice=none` and return assistant text.
4. Enter the pet ID, stage port and optional public topic. Select **Save public settings** and restart Bothouse to apply them. You can save while the server is offline.

Choose a trusted endpoint. Live requests send admitted viewer messages and the public topic to this server. Use HTTPS for remote servers. Keep credentials out of the URL because it is visible in the dashboard and config. Header values go into the Bothouse secret store. The dashboard can replace or clear the full set without displaying saved values. Changing the URL drops existing headers from the room. Old secret references remain usable by configuration backups.

### Deliver public replies to a pet stage

Find the local stage port with `bothouse pet status` and enter the ID of the pet that should speak. The following example shows the room settings before its platform tables.

~~~toml
[[livestream_rooms]]
name = "studio"
public_model = "local-chat"
public_model_url = "http://127.0.0.1:8080/v1/chat/completions"
public_pet_port = 18453
public_pet = "main"
~~~

Select the pet, start its public stage and restart Bothouse to load the saved settings. **Configured** means the connection is saved. Check the bridge log for `platform ready` and test with an allowed viewer. The sample reply in the settings panel never goes on air.

## Local preview

Use a dedicated, stateless local inference server with no tools, retrieval, private memory, or upstream forwarding. It must support `POST /v1/chat/completions`, `tool_choice=none` and non-streaming assistant text. Choose its model name and port explicitly. The command-line preview connects only to `127.0.0.1` without proxies, redirects or model credentials. A loopback address alone cannot guarantee how a server processes data.

From `bridge/`, replace `local-chat` and `8080` with the local model name and port. This command reads JSON lines from stdin and prints desktop pet `say` cues to stdout. It does not open a listener, start a show or publish to a streaming platform.

```sh
printf '%s\n' '{"viewer_id":"guest1","text":"收容所里的猫也会挑室友吗？"}' | \
  go run -tags no_web ./cmd/livestream-preview --allow-from guest1 \
  --model local-chat --model-port 8080 --topic '周末怎样帮动物收容所募集猫粮'
```

`bothouse livestream-preview` accepts the same flags. Open the local stage and run the command with `--pet-port PORT --pet main`. Keep stdin open for successive JSON lines. After the operator starts the show, wait for `following stage transitions` on stderr before selecting a topic. `--topic` sets the initial topic. Each subsequent **Transition** replaces it for the next admitted chat and cancels the previous turn. Use a single line of up to 72 characters. An empty transition clears the topic. The stage does not replay past transitions to late subscribers.

The host listens to `/live/events` for the selected pet and only posts `say` to `/live/cue`. Its subscription adds one to the displayed receiver count. Delivery still requires another receiver. Stopping the show ends the preview. Restart the command after a disconnected event stream.

The input accepts only `viewer_id` and `text` (up to 300 characters, under 4096 bytes per line). IDs in this local fixture are self-reported. Never expose stdin as an authenticated public adapter. Each request contains the operator's current public topic and one viewer turn. No identity, chat history, project session, agent, tools, or device commands are passed to the model. Missing model settings, unavailable inference and tool-call responses fail explicitly. There is no fallback to a role or canned reply.

## Read a public YouTube live chat

`bothouse livestream-preview` reads stdin by default. Supply `--youtube-chat-id` to switch to YouTube for this run. Use the live chat ID from `liveStreamingDetails.activeLiveChatId` on the video or `snippet.liveChatId` on the broadcast. Video IDs and watch URLs cannot select a chat. Replace both placeholders before running.

```sh
bothouse livestream-preview --youtube-chat-id LIVE_CHAT_ID \
  --allow-from CHANNEL_ID --model local-chat --model-port 8080
```

`--allow-from` accepts comma-separated YouTube channel IDs or `all`. The room checks `snippet.authorChannelId` and ignores display names. Only ordinary `textMessageEvent` messages up to 300 characters enter the existing queue and local model. Paid messages, gifts and system events are skipped. Replies go to stdout by default. Add `--pet-port PORT --pet main` to send `say` cues to an active local pet. The bridge never posts to YouTube.

The only external request is a read-only [liveChatMessages.list](https://developers.google.com/youtube/v3/live/docs/liveChatMessages/list) GET to `https://youtube.googleapis.com/youtube/v3/liveChat/messages` with proxies and redirects disabled. If supplied in the process environment, `YOUTUBE_API_KEY` goes only in the `X-Goog-Api-Key` header. The bridge has no key flag, configuration entry or key logging. Without a key it sends an unauthenticated request, which YouTube may reject. API quota applies. OAuth and restricted chats are unsupported.

The first page establishes a cursor and skips recent history. Each subsequent request waits at least `pollingIntervalMillis` and uses `nextPageToken`. The preview stops on chat end, an offline broadcast, an invalid cursor or interval, or a request failure. Requests time out after 10 seconds. Ctrl-C cancels a poll or wait. There is no automatic retry or fallback to stdin. Restarting skips history again.

## Existing room adapters

Use `NewRoom(source, options)` for a fixed room or `NewFollowingRoom` for successive broadcasts. Set `Options.Model` using `public_model`, `public_model_url` (or legacy `public_model_port`), optional `public_model_headers` and `public_topic` in `ParseOptions`. Supply `Options.Broadcast` as a dedicated public text sink. `Start` requires both and ignores the engine message handler. Adapters remain responsible for verified viewer IDs and paid event kinds. The local preview uses the same queue and model path.

## Viewer access and queue settings

Set `allow_from` in the platform's `[projects.platforms.options]`. Use comma-separated viewer account IDs to admit those viewers, or set `allow_from = "all"` to open the room to the audience. A missing or empty setting is a configuration error. The same rule applies to paid chat and gifts.

| Option | Default | Behavior |
| --- | --- | --- |
| `blocked_terms` | Empty list | Filters all messages by case-insensitive substring after collapsing whitespace. |
| `queue_capacity` | `32` | Maximum pending entries per room, as a positive integer. At capacity, a new entry can evict the oldest ordinary chat. A queue full of paid chat and gifts rejects new entries. |
| `viewer_cooldown` | `"5s"` | Minimum gap between ordinary queued messages from one viewer. Use `"0s"` to disable. |
| `duplicate_window` | `"2s"` | Merge matching ordinary chat from the same viewer while the first message is still pending. Use `"0s"` to disable. |

The room processes one public turn at a time. Paid chat and gifts have priority. Within a priority level, the oldest message goes first.
