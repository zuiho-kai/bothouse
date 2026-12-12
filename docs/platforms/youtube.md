# YouTube Live chat setup

Connect a public livestream's chat to an existing role. Its replies appear on the desktop pet bound to that role.

## Set up in Bothouse

1. Enable **YouTube Data API v3** in your Google Cloud project and create an API key restricted to that API. [Open YouTube Data API v3](https://console.cloud.google.com/apis/library/youtube.googleapis.com)
2. In **Connected apps**, open **YouTube Live** and choose a role. Enter the watch or share link for a current or scheduled livestream. You can also enter its video ID.
3. Enter the Google API key in the password field. To reuse the saved key or the bridge's `YOUTUBE_API_KEY` environment variable, leave it blank. Bothouse keeps a newly entered key in its local secret store and places a reference in `config.toml`.
4. Enter a comma-separated list of YouTube `@handles` or channel IDs beginning with `UC`. Enter `all` to allow the full audience. On an existing connection, a blank field keeps its viewer list.
5. Select **Test connection**, then **Save**. A scheduled broadcast can be saved before chat becomes active. Restart Bothouse to start listening to it.

Use **Change broadcast** to switch a role to a new video. Each video's chat uses a separate session. The adapter skips the initial chat backlog.

Bind the role's pet on the **Plugins** page. When the broadcast goes live and Bothouse reports the platform ready, send a line from an allowed account to verify the reply on the pet. [Viewer access, queues, and the desktop pet](livestream.md)

## Terminal setup

With Bothouse running, ask for the key in its local secret popup. Use its name in `module add`.

~~~sh
bothouse secret ask --name youtube-live --desc "YouTube Data API key for livestream chat"
bothouse module add youtube --project my-role --broadcast "<your livestream link>" --allow-from "@myhandle" --api-key-secret youtube-live --dry-run
~~~

When the result shows `ok: true`, repeat the module command without `--dry-run`, then restart Bothouse. Omit `--api-key-secret` to use the role's previously saved credential or the bridge's `YOUTUBE_API_KEY` environment variable.

To configure manually using that same secret name:

~~~toml
[[projects.platforms]]
type = "youtube"

[projects.platforms.options]
video_id = "your-video-id"
api_key = "${secret:youtube-live}"
allow_from = "UCaaaaaaaaaaaaaaaaaaaaaa,UCbbbbbbbbbbbbbbbbbbbbbb"
~~~

Manual configuration uses channel IDs or `all`. The wizard or module command resolves `@handles` into channel IDs before saving.
