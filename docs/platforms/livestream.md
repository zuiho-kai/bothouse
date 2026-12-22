# Livestream chat with the desktop pet

## Livestream dashboard

Open **Livestreams** from the management panel's page launcher or **Chat platforms**. YouTube and Twitch each list the associated agent, room and configuration status. The dashboard updates while open and reconnects automatically if the bridge connection drops. **Connect room** opens the platform's setup. **Configure** opens the form with that row's role selected.

### Choose a public model

1. In **Livestreams**, expand **Public model** under a saved Twitch or YouTube room. Use a dedicated local server on the computer running Bothouse. The host is fixed to `127.0.0.1`.
2. Enter the server port. For Ollama, the default is `11434`. **Find Ollama models** reads the installed catalog from `/api/tags`. Select an installed model such as `qwen2.5:1.5b`, or type the model name if the server has no catalog. Bothouse does not install or download models.
3. **Test model** asks for a short greeting. It uses the public chat request with streaming and tools disabled. The answer appears only in the panel. Testing leaves the room settings unchanged and requires no broadcast.
4. **Save model** updates only `public_model` and `public_model_port` for that room. You can save while the server is offline. Restart Bothouse to apply the change after checking the stage port below.

### Deliver public replies to a pet stage

Connection setup stores the platform authorization and its room. In that room's platform options in **config.toml**, check the stage port with `bothouse pet status` and set the stage pet ID. The example below includes the two model settings saved by the panel.

~~~toml
public_model = "local-chat"
public_model_port = 8080
public_pet_port = 18453
public_pet = "main"
~~~

Start the public stage on the pet, then restart the bridge to apply saved connections. The role identifies which project owns the connection. Viewer messages go to the local model running public chat. The pet stage still requires the operator to select a pet and start the show.

## Local preview

Use a dedicated, stateless local inference server with no tools, retrieval, private memory, or upstream forwarding. It must support `POST /v1/chat/completions`, `tool_choice=none` and non-streaming assistant text. Choose its model name and port explicitly. The bridge connects only to `127.0.0.1` without proxies, redirects or model credentials. A loopback address alone cannot guarantee how a server processes data.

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

Use `NewRoom(source, options)` for a fixed room or `NewFollowingRoom` for successive broadcasts. Set `Options.Model` using `public_model`, `public_model_port` and optional `public_topic` in `ParseOptions`. Supply `Options.Broadcast` as a dedicated public text sink. `Start` requires both and ignores the engine message handler. Adapters remain responsible for verified viewer IDs and paid event kinds. The local preview uses the same queue and model path.

## Viewer access and queue settings

Set `allow_from` in the platform's `[projects.platforms.options]`. Use comma-separated viewer account IDs to admit those viewers, or set `allow_from = "all"` to open the room to the audience. A missing or empty setting is a configuration error. The same rule applies to paid chat and gifts.

| Option | Default | Behavior |
| --- | --- | --- |
| `blocked_terms` | Empty list | Filters all messages by case-insensitive substring after collapsing whitespace. |
| `queue_capacity` | `32` | Maximum pending entries per room, as a positive integer. At capacity, a new entry can evict the oldest ordinary chat. A queue full of paid chat and gifts rejects new entries. |
| `viewer_cooldown` | `"5s"` | Minimum gap between ordinary queued messages from one viewer. Use `"0s"` to disable. |
| `duplicate_window` | `"2s"` | Merge matching ordinary chat from the same viewer while the first message is still pending. Use `"0s"` to disable. |

The room processes one public turn at a time. Paid chat and gifts have priority. Within a priority level, the oldest message goes first.
