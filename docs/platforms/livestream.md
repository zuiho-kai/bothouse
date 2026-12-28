# Livestream chat with the desktop pet

## Livestream dashboard

Open **Livestreams**, enter a room name and select **Create room**. Choose [Twitch](twitch.md) or [YouTube Live](youtube.md) in the room to authorize the connection, choose allowed viewers, test and save. Each room can have one of each source. Each input filters and queues its own chat. Both use the same model endpoint, public topic and pet stage. You can set up a room without a project or agent.

### Monitor chat

The dashboard updates every two seconds while visible. Select the platform in the room to edit its settings.

**Connected** means the input is ready for chat. **Connecting** includes YouTube waiting for a broadcast and automatic retries. **Disconnected** shows the reason or a setup action. **Status outdated** means the panel lost its connection to Bothouse. Use **Refresh connection** to retry a loaded listener without restarting other profiles. Refresh uses the running settings. Save changes in the room and restart Bothouse to load them. Rate limits must expire before retrying.

Open **Message queue** to follow the active reply and upcoming entries in dispatch order. Filter to paid messages and gifts without changing dispatch. The queue count excludes the active reply. The dashboard samples every two seconds. It reads room status and the queue separately, so a turn moving from pending to active can briefly disappear. A fast reply can finish between updates. Only admitted chat appears. The panel keeps no chat archive.

**Received** counts normalized viewer events before admission. **Last event** includes filtered events. **Merged** counts repeats. **Dropped** includes rejected and displaced entries and messages addressed only to unknown characters. **Replied** counts viewer turns whose replies were all accepted by the stage. Playback can finish later. **Failed replies** counts skipped model or stage failures, which leave the listener running. Counts reset for a new broadcast or a restarted listener. Refreshing an active input preserves pending replies and counts. A new YouTube poll skips the initial backlog, so messages sent during reconnection can be missed.

### Move an existing connection

Under **Project connections**, select **Move to room**, check the source and enter a new room name. Confirm with **Move to room**. This transfers one input, including credentials, viewer filters, queue settings, disabled state and any saved public settings. Other project platforms stay in place. Bothouse retains the project when its last input moves. Until moved, older connections still run independently of the project agent.

Each save makes a timestamped `config.toml.bak-*` beside the file. Saving may normalize TOML layout and comments. Keep backups private. Restart after moving, before changing the connection further. To undo a move, stop Bothouse, restore the pre-move backup and restart. This also reverses later config edits. Twitch may require a fresh sign-in if its token rotated.

### Choose a public model

1. In **Livestreams**, expand **Public settings**. Enter the model name and the full HTTP or HTTPS URL for a Chat Completions request. Bothouse uses this URL as entered, including its path and query, and never follows redirects. Existing port-only rooms still use `http://127.0.0.1:<port>/v1/chat/completions`.
2. Select **Add header** if your server needs authentication or routing information. For example, enter `Authorization` and the complete value `Bearer <token>`. You can add more headers. The default content type is `application/json`. Bothouse manages transport headers such as `Host` and `Content-Length`.
3. Select **Test model** to check the draft settings. Bothouse runs the pet plugin once with the current URL, model and headers. The plugin requests a synthetic greeting and returns only connection status. It starts no player and sends no viewer chat. The first check can install the pet package using npm. The API must accept non-streaming Chat Completions requests with `tool_choice=none` and return assistant text.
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

Select the pet, start its public stage and restart Bothouse to load the saved settings. Check for **Connected** beside the input and test with an allowed viewer.

## Local preview

Use a dedicated, stateless local inference server with no tools, retrieval, private memory, or upstream forwarding. It must support `POST /v1/chat/completions`, `tool_choice=none` and non-streaming assistant text. Choose its model name and port explicitly. The command-line preview connects only to `127.0.0.1` without proxies, redirects or model credentials. A loopback address alone cannot guarantee how a server processes data.

From `bridge/`, replace `local-chat` and `8080` with the local model name and port. This command reads JSON lines from stdin and prints desktop pet `say` cues to stdout. It does not open a listener, start a show or publish to a streaming platform.

```sh
printf '%s\n' '{"viewer_id":"guest1","text":"收容所里的猫也会挑室友吗？"}' | \
  go run -tags no_web ./cmd/livestream-preview --allow-from guest1 \
  --model local-chat --model-port 8080 --topic '周末怎样帮动物收容所募集猫粮'
```

`bothouse livestream-preview` accepts the same flags. Open the local stage and run the command with `--pet-port PORT --pet main`. Keep stdin open for successive JSON lines. After the operator starts the show, wait for `following stage transitions` on stderr before selecting a topic. `--topic` sets the initial topic. Each subsequent **Transition** replaces it for the next admitted chat and cancels the previous turn. Use a single line of up to 72 characters. An empty transition clears the topic. The stage does not replay past transitions to late subscribers.

The host listens to `/live/events` for the selected pet and only posts `say` to `/live/cue`. One connected playback screen is sufficient. The host's observer subscription does not count as a playback screen. Stopping the show ends the preview. Restart the command after a disconnected event stream.

The input accepts only `viewer_id` and `text` (up to 300 characters, under 4096 bytes per line). IDs in this local fixture are self-reported. Never expose stdin as an authenticated public adapter. Each request contains the operator's current public topic and one viewer turn. A multi-character turn also carries its public character name and the previous co-host reply, when present. Viewer identity, private chat history, project sessions, agents, tools and device commands stay outside the model request. Missing model settings, unavailable inference and tool-call responses fail explicitly. There is no fallback to a role or canned reply.

## Read a public YouTube live chat

`bothouse livestream-preview` reads stdin by default. Supply `--youtube-chat-id` to switch to YouTube for this run. Use the live chat ID from `liveStreamingDetails.activeLiveChatId` on the video or `snippet.liveChatId` on the broadcast. Video IDs and watch URLs cannot select a chat. Replace both placeholders before running.

```sh
bothouse livestream-preview --youtube-chat-id LIVE_CHAT_ID \
  --allow-from CHANNEL_ID --model local-chat --model-port 8080
```

`--allow-from` accepts comma-separated YouTube channel IDs or `all`. The room checks `snippet.authorChannelId` and ignores display names. Only ordinary `textMessageEvent` messages up to 300 characters enter the existing queue and local model. Paid messages, gifts and system events are skipped. Replies go to stdout by default. Add `--pet-port PORT --pet main` to send `say` cues to an active local pet. The bridge never posts to YouTube.

The only external request is a read-only [liveChatMessages.list](https://developers.google.com/youtube/v3/live/docs/liveChatMessages/list) GET to `https://youtube.googleapis.com/youtube/v3/liveChat/messages` with proxies and redirects disabled. If supplied in the process environment, `YOUTUBE_API_KEY` goes only in the `X-Goog-Api-Key` header. The bridge has no key flag, configuration entry or key logging. Without a key it sends an unauthenticated request, which YouTube may reject. API quota applies. OAuth and restricted chats are unsupported.

The first page establishes a cursor and skips recent history. Each subsequent request waits at least `pollingIntervalMillis` and uses `nextPageToken`. Network failures, HTTP 429 and server errors retry at the same cursor with backoff. The listener respects the polling interval and Retry-After header. Requests time out after 10 seconds. Ctrl-C cancels a poll or wait. The preview stops on chat end, an offline broadcast, a permanent request error or an invalid response. Restarting skips history again.

## Existing room adapters

Use `NewRoom(source, options)` for a fixed room or `NewFollowingRoom` for successive broadcasts. Set `Options.Model` using `public_model`, `public_model_url` (or legacy `public_model_port`), optional `public_model_headers` and `public_topic` in `ParseOptions`. Supply `Options.Broadcast` as a dedicated public text sink. `Start` requires both and ignores the engine message handler. Adapters remain responsible for verified viewer IDs and paid event kinds. The local preview uses the same queue and model path.

A failed local model request or rejected stage cue (including HTTP 429 when the playback queue fills) skips that turn. The room keeps listening for new messages on the same connection. Stop the listener to end it explicitly. Source shutdown, stream end and permanent platform errors still follow the adapter lifecycle. The stdin preview returns reply errors so scripts can detect a failed rehearsal.

## Viewer access and queue settings

Set `allow_from` in the platform's `[projects.platforms.options]`. Use comma-separated viewer account IDs to admit those viewers, or set `allow_from = "all"` to open the room to the audience. A missing or empty setting is a configuration error. The same rule applies to paid chat and gifts.

| Option | Default | Behavior |
| --- | --- | --- |
| `blocked_terms` | Empty list | Filters all messages by case-insensitive substring after collapsing whitespace. |
| `queue_capacity` | `32` | Maximum pending entries per room, as a positive integer. At capacity, a new entry can evict the oldest ordinary chat. A queue full of paid chat and gifts rejects new entries. |
| `viewer_cooldown` | `"5s"` | Minimum gap between ordinary queued messages from one viewer. Use `"0s"` to disable. |
| `duplicate_window` | `"2s"` | Merge matching ordinary chat from the same viewer while the first message is still pending. Use `"0s"` to disable. |

The room processes one public turn at a time. Paid chat and gifts have priority. Within a priority level, the oldest message goes first.

## Live-only rehearsal

In pet settings, open **Local rehearsal**. The **Pet ID** and **Stage pet IDs** fields save when you leave each field. The profile remembers the IDs across restarts and port changes. Only the IDs are saved in `$DSH_HOME/dsh-pet/live-selection.json`. A blank list uses the single pet, initially `main`. Select **Start** to rehearse in the current window, or run the following command separately.

```sh
bothouse pet start --live --room Studio
```

The foreground process prints JSON with its bound port, `playerUrl` and `model` status. Open that URL in a browser or OBS. Stop with Ctrl+C. This command starts no desktop window, chat listener or real broadcast. It uses `live-runtime.json` beside the ordinary desktop registration. Keep the runtime token private.

Replace `Studio` with the room name from **Bothouse → Livestreams**. With one room, you can omit `--room`. With several rooms, specify one explicitly. With no rooms, manual rehearsal still works. The regular Bothouse desktop pet also uses the sole room for rehearsal. A standalone pet launched without Bothouse has no room model.

On Start, the plugin checks the room’s saved **Public model** with a short synthetic request to its configured endpoint, including custom headers. Personal AI settings are never used for this check. Restart the pet after changing room settings. `ok` describes stage startup. Check `model` separately for `ready`, `unconfigured` or `unavailable`. Manual playback still works if the model is offline. Authenticated `GET /live/model-status` returns the last result without a new request and can also report `unchecked` or `checking`.

## Multiple characters on a stage

In the pet settings, open **Local rehearsal** and enter the stage pet IDs, separated by commas (for example, `main,other`). Open the OBS source and start the stage. The preview URL is `/live?pets=main,other`. Choose the target in **Pet ID** when submitting a line manually. Each character has its own animation and subtitles, and the speaking character is highlighted.

For a configured livestream room, set `public_pets = "main,other"` under its platform options. For local rehearsal, pass `--pets main,other` to `bothouse livestream-preview`. A viewer message mentioning `@other` is routed to that public character. Messages without a mention use the first configured pet; a message addressed only to an unknown pet is skipped. Mention several characters (`@main @other`) to let each speak once in mention order. A following character receives the preceding character's public reply so it can respond to it. Each selected character is represented by its public pet ID in the local model prompt, using only that public exchange and no private role context or tools.

Start a multi-character stage through the authenticated cue API with `{"type":"start","pets":["main","other"]}`. A single `pet` on a start cue continues to select a single-character stage. `say` cues select the target pet, while interrupt, transition and stop apply to the whole public stage.

## Reply playback queue API

Twitch, YouTube, local preview and private user-chat replies share one playback FIFO across all participating pets. Each enqueue event carries its target `pet` and destination. The host dispatches the head entry to that pet's playback consumer and advances after the current entry finishes. Public replies use the active stage, which keeps its audio available until all participating playback screens finish or disconnect. Private replies use an authenticated desktop playback stream.

The authenticated `POST /live/cue` request uses the existing `X-DSH-Pet-Token` header:

```json
{"type":"say","pet":"main","text":"Thanks for joining!"}
```

A successful request returns HTTP 200 with a queue receipt.

```json
{"ok":true,"type":"say","pet":"main","receivers":1,"id":"<reply-id>","status":"queued"}
```

`receivers` counts playback screens. A receipt acknowledges acceptance into the queue, and the observer event stream at `/live/events?pet=main` reports the eventual outcome as a `reply-status` event with the same `id` and a status of `played`, `failed`, `expired` or `interrupted`. Failure events include a reason.

The host accepts up to 10 waiting replies in addition to one active reply across all pets. Waiting replies expire after 60 seconds. If the queue is full, the API returns HTTP 429 with `reply-queue-full`. A stopped stage or a destination without a playback screen returns HTTP 409. An explicit stage interrupt, transition or stop clears the stage's public replies. Loss of a pet's last public playback screen clears that pet's public replies. When a delivered reply is interrupted, its consumer acknowledges that playback has stopped before the shared queue releases the slot. Private user replies continue in the same queue.

Playback screens subscribe with `/live/events?pet=main&playback=1`. Each `say` event includes the selected `pet`, an audio URL and a receipt capability unique to that screen and reply. The screen posts `{"ack":"<capability>","played":true}` to `/live/played` after the audio ends, or `played:false` on a playback error. The host disconnects screens that fail to complete within 120 seconds. This capability only authorizes the associated playback receipt; stage controls still require the pet token. A late subscriber begins with the current stage actor for its selected pet and receives subsequent replies.

### Private user reply API

All private endpoints require the pet token, including event subscriptions and playback receipts. A desktop playback client subscribes to `GET /replies/events?pet=main&playback=1`. A private user reply can then be submitted independently of the public stage:

```http
POST /replies/queue
X-DSH-Pet-Token: <token>
Content-Type: application/json

{"pet":"main","text":"Your task is complete."}
```

The response has the same queue receipt fields as public replies. The authenticated observer stream at `/replies/events?pet=main` receives only private reply outcomes. A private playback `say` event contains the full text and a receipt capability; the desktop player uses its own presentation and voice service. It posts `{"ack":"<capability>","played":true}` to `/replies/played` when finished, or `played:false` on failure. An authenticated `POST /replies/interrupt` with `{"pet":"main"}` clears that pet's private replies. Public stage subscriptions and public audio URLs never receive private reply content.

The Bothouse-managed desktop pet now connects its direct user-chat replies to this queue through the existing private reply broadcast route. The desktop helper displays each reply with its question preview and details, waits for speech to finish when enabled, and acknowledges playback before the next reply. Text-only replies use the configured bubble duration. Starting microphone input interrupts the private playback queue. When there is no connected private playback screen, ordinary chat delivery continues through the existing pet-state response.
