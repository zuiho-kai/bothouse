# Twitch EventSub credentials

Use a Twitch application Client ID and a user access token with the `user:read:chat` scope. Set `user_id` to the token owner's numeric Twitch account ID and `broadcaster_id` to the channel owner's numeric Twitch account ID. Twitch's token validation endpoint returns the token owner's ID, Client ID, and scopes. [Get a Twitch user access token](https://dev.twitch.tv/docs/authentication/getting-tokens-oauth/) · [Validate a token](https://dev.twitch.tv/docs/authentication/validate-tokens/)

Set `TWITCH_ACCESS_TOKEN` in the bridge process environment or use the local `access_token` option. If Twitch rejects an expired token, update it and restart the bridge.

~~~toml
[[projects.platforms]]
type = "twitch"

[projects.platforms.options]
client_id = "your-twitch-client-id"
broadcaster_id = "123456"
user_id = "654321"
allow_from = "654321,789012"
~~~

Use numeric Twitch account IDs in `allow_from`. See the shared guide for access options, queue settings, and pet binding. [Livestream chat with the desktop pet](livestream.md)
