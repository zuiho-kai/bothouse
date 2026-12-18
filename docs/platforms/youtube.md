# YouTube Live chat setup

Connect a public livestream's chat to an existing role. A separate local public-chat model sends replies to the selected desktop pet stage.

## Set up in Bothouse

1. Enable **YouTube Data API v3** in your Google Cloud project and create an API key restricted to that API. [Open YouTube Data API v3](https://console.cloud.google.com/apis/library/youtube.googleapis.com)
2. In **Connected apps**, open **YouTube Live** and choose a role. Enter the broadcaster's channel ID (starting with `UC`) to follow its public livestreams automatically. A watch link, share link, or video ID selects a single broadcast.
3. Enter the Google API key in the password field. To reuse the saved key or the bridge's `YOUTUBE_API_KEY` environment variable, leave it blank. Bothouse keeps a newly entered key in its local secret store and places a reference in `config.toml`.
4. Enter a comma-separated list of YouTube `@handles` or channel IDs beginning with `UC`. Enter `all` to allow the full audience. On an existing connection, a blank field keeps its viewer list.
5. Select **Test connection**, then **Save**. You can save a channel while it is offline or save a scheduled broadcast before chat opens. Restart Bothouse to apply the settings.

In channel mode, Bothouse checks immediately at startup and after each broadcast ends. While offline it checks every 20 minutes. If several of the 50 most recent live search results have public chat, it chooses the latest actual start time and breaks ties by video ID. Each video has its own chat session, and Bothouse skips its initial chat backlog.

A role that stays offline can use about 72 discovery searches per day. Roles using the same Google Cloud project share its search and chat quotas. If either quota is exhausted, the adapter stops until you restart the bridge with quota available. A fixed video ID uses the chat quota and skips discovery searches. [YouTube Data API quotas](https://developers.google.com/youtube/v3/determine_quota_cost)

Before restarting, set `public_model`, `public_model_port` and `public_pet_port` in the room's `[projects.platforms.options]` in `config.toml`. Set `public_pet` if the stage uses a pet other than `main`. With the stage running and the broadcast live, send a line from an allowed account to verify the reply on the pet. [Viewer access, queues, and the desktop pet](livestream.md)

## Terminal setup

With Bothouse running, ask for the key in its local secret popup. Use its name in `module add`.

~~~sh
bothouse secret ask --name youtube-live --desc "YouTube Data API key for livestream chat"
bothouse module add youtube --project my-role --channel-id "<your channel ID>" --allow-from "@myhandle" --api-key-secret youtube-live --dry-run
~~~

When the result shows `ok: true`, repeat the module command without `--dry-run`, then restart Bothouse. Omit `--api-key-secret` to use the role's previously saved credential or the bridge's `YOUTUBE_API_KEY` environment variable.

Use `--broadcast "<your livestream link>"` to choose a single broadcast. When both flags are present, `--broadcast` takes precedence.

You can also configure the role manually using the same secret name.

~~~toml
[[projects.platforms]]
type = "youtube"

[projects.platforms.options]
channel_id = "UCaaaaaaaaaaaaaaaaaaaaaa"
# video_id = "your-video-id"  # Takes precedence when set.
api_key = "${secret:youtube-live}"
allow_from = "UCaaaaaaaaaaaaaaaaaaaaaa,UCbbbbbbbbbbbbbbbbbbbbbb"
~~~

Manual configuration uses channel IDs or `all`. The wizard or module command resolves `@handles` into channel IDs before saving.
