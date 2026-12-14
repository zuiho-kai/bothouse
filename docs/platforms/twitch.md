# Connect Twitch chat to a desktop pet

> [!WARNING]
> Twitch viewer messages enter the role as guest chat. The role keeps its configured tools and execution permissions, so viewers can ask it to use those tools. Setting `allow_from = "all"` admits everyone who can post in the channel.
>
> Use a dedicated livestream role with its tools disabled, no access to secrets, and read-only workspace permissions. For a trusted audience, list their numeric Twitch account IDs in `allow_from`.

BotHouse reads chat, Bits cheers, and subscription gifts from one Twitch channel. It queues messages from allowed viewers for the selected role and sends the role’s replies to its bound desktop pet. Twitch chat can run while the broadcast is offline.

## Connect from the management panel

1. Open the [Twitch Developer Console](https://dev.twitch.tv/console/apps) and register an app. Add this exact OAuth redirect URL.

   ~~~text
   http://localhost:17563/twitch/callback
   ~~~

2. In BotHouse, open **Connected apps → Twitch → Add**. Choose an existing role and enter the app’s Client ID. Click **Sign in with Twitch**, then **Authorize on Twitch**. To switch browsers, click **Copy authorization link** and paste it into the address bar on the computer running the bridge. Keep the setup page open. Sign in as the account that should read chat and allow the `user:read:chat` permission.
3. Enter a channel login or URL. Leave it empty to keep a saved channel or use the signed-in account’s channel for a new connection. Under **Allowed viewers**, enter comma-separated Twitch logins or numeric user IDs. Enter `all` for the full audience or `broadcaster` for the channel owner only. Leave the field blank to keep the saved list for the same channel. A new connection defaults to the broadcaster.
4. Click **Test connection** and review the account and channel. The test opens temporary EventSub subscriptions and sends no chat message. Save and restart when prompted.

For a Confidential app, collect the Client Secret in the local secret prompt before signing in. Enter the stored name under **Confidential app**. Config stores the name as a reference and the bridge resolves it locally. A Public app can leave that field blank.

~~~powershell
bothouse secret ask --name twitch_app_secret --desc "Twitch Confidential app client secret"
~~~

To finish, bind a desktop pet to the role in **Plugins**. Look for `platform ready` with `platform=twitch` in the bridge log. A message from an allowed account should produce a pet reply in the role’s `twitch:<broadcaster_id>` session. See the [shared room guide](livestream.md) for queue settings and pet binding.

## Command-line setup

An existing role is required. For a new connection from the terminal, store a Twitch **user** access token with `user:read:chat` using the local secret prompt. Supply the name with `--access-token-name`. You can also supply the token through `TWITCH_ACCESS_TOKEN` in both the CLI and service environments.

~~~powershell
bothouse secret ask --name twitch_access --desc "Twitch user access token with user:read:chat"

bothouse module add twitch --project my-role --client-id myclientid --channel mychannel --allow-from 'mychannel,cohost' --access-token-name twitch_access --dry-run
~~~

Check `ok` and `twitch.code`. Run the same command without `--dry-run` to save, then restart. Set `--allow-from broadcaster` to allow only the broadcaster or `--allow-from all` to allow everyone. Omitting it keeps the audience for an existing channel.

The equivalent request to `bothouse setup apply --json <file> --dry-run` is:

~~~json
{
  "platform": "twitch",
  "roles": [{ "reuse_project": "my-role" }],
  "twitch": {
    "client_id": "myclientid",
    "access_token_name": "twitch_access",
    "channel": "mychannel",
    "allow_from": "mychannel,cohost"
  }
}
~~~

You can change numeric viewer IDs for an existing refresh-token connection without another sign-in. Omit the channel and the access-token name. A result of `settings_ready` means the settings passed local validation and the bridge will verify the authorization at startup. To test a new channel, resolve viewer logins, or replace the saved authorization, sign in from the panel.

## Credentials and renewal

Browser sign-in saves the rotating refresh token in the role’s Twitch options in `config.toml`. Each access token issued from it stays in memory. The adapter replaces a rotated refresh token in that file. Twitch refresh tokens from Public apps expire after 30 days. If renewal stops working, sign in again through **Connected apps → Twitch → Configure** and restart.

An existing TOML connection can keep using `access_token` or `TWITCH_ACCESS_TOKEN`. For manual refresh setup, place the original refresh token on a single line in the writable Twitch options table, and keep the Client ID and the numeric Twitch account IDs. For a Confidential app, set `client_secret` to a local secret reference or provide `TWITCH_CLIENT_SECRET` to the service.

~~~toml
[[projects.platforms]]
type = "twitch"

[projects.platforms.options]
client_id = "your-twitch-client-id"
broadcaster_id = "123456"
user_id = "654321"
refresh_token = "your-user-refresh-token"
client_secret = "${secret:twitch_app_secret}"
allow_from = "654321,789012"
~~~

[Register a Twitch app](https://dev.twitch.tv/docs/authentication/register-app/) · [Get OAuth tokens](https://dev.twitch.tv/docs/authentication/getting-tokens-oauth/) · [Refresh tokens](https://dev.twitch.tv/docs/authentication/refresh-tokens/)
