# Twitch EventSub credentials

> [!WARNING]
> Twitch viewer messages enter the role as guest chat. The role keeps its configured tools and execution permissions, so viewers can ask it to use those tools. Setting `allow_from = "all"` admits everyone who can post in the channel.
>
> Use a dedicated livestream role with its tools disabled, no access to secrets, and read-only workspace permissions. For a trusted audience, list their numeric Twitch account IDs in `allow_from`.

Use a Twitch application Client ID and a user access token with the `user:read:chat` scope. Set `user_id` to the token owner's numeric Twitch account ID and `broadcaster_id` to the channel owner's numeric Twitch account ID. Twitch's token validation endpoint returns the token owner's ID, Client ID, and scopes. [Get a Twitch user access token](https://dev.twitch.tv/docs/authentication/getting-tokens-oauth/) · [Validate a token](https://dev.twitch.tv/docs/authentication/validate-tokens/)

~~~toml
[[projects.platforms]]
type = "twitch"

[projects.platforms.options]
client_id = "your-twitch-client-id"
broadcaster_id = "123456"
user_id = "654321"
refresh_token = "your-user-refresh-token"
client_secret = "your-twitch-app-secret"
allow_from = "654321,789012"
~~~

For automatic renewal, obtain a Twitch user refresh token with `user:read:chat` from the same app and Twitch account as above. For example, the official Twitch CLI prints a refresh token when you run `twitch token -u -s user:read:chat`. Put that value on one line in `refresh_token`. For a Confidential app, set `client_secret` in the same options table. When that field is empty or omitted, Bothouse reads `TWITCH_CLIENT_SECRET` from its process environment. For a Public app, omit the secret. [Twitch CLI token command](https://dev.twitch.tv/docs/cli/token-command/#user-access-token) · [Twitch refresh rules](https://dev.twitch.tv/docs/authentication/refresh-tokens/)

Setting `refresh_token` opts in to renewal. Bothouse exchanges it at startup and when Twitch rejects the current access token. The access token lives in memory. If Twitch rotates the refresh token, bothouse replaces that field in the same TOML file so the next start can use it. If Twitch rejects the refresh token, obtain a new one, update the field, and restart.

For manual setup, omit `refresh_token` and set `access_token` locally or `TWITCH_ACCESS_TOKEN` in the bridge process environment.

Use numeric Twitch account IDs in `allow_from`. See the shared guide for access options, queue settings, and pet binding. [Livestream chat with the desktop pet](livestream.md)
