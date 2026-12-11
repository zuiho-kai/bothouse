# YouTube Live chat credentials

Enable YouTube Data API v3 for your Google Cloud project. Set `YOUTUBE_API_KEY` in the bridge process environment or use the local `api_key` option.

~~~toml
[[projects.platforms]]
type = "youtube"

[projects.platforms.options]
video_id = "your-video-id"
allow_from = "UCaaaaaaaaaaaaaaaaaaaaaa,UCbbbbbbbbbbbbbbbbbbbbbb"
~~~

Use the video ID from the public livestream's watch URL. Set `allow_from = "all"` to admit any viewer in the live chat. For restricted access, list comma-separated YouTube channel IDs beginning with `UC`. The adapter follows the active chat for that video and skips the initial backlog. See the shared guide for access options, queue settings, and pet binding. [Livestream chat with the desktop pet](livestream.md)
