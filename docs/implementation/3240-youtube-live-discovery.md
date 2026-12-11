# YouTube live stream discovery

[Issue #3240](https://github.com/zuiho-kai/bothouse/issues/3240) follows the [YouTube chat adapter in PR #3014](https://github.com/zuiho-kai/bothouse/pull/3014).

Configure a broadcaster channel ID once so BotHouse can join the active public broadcast's chat as the creator goes live. An explicit video ID still selects a single broadcast and takes precedence when both settings are present.

In channel mode, keep discovery running at a bounded rate while the channel is offline. Check the YouTube API quota cost before choosing the discovery method and interval. Use a deterministic selection rule if several live broadcasts are available. When chat ends, resume discovery and give the next broadcast its own session keyed by video ID. Keep the shared viewer admission and queue behavior.

Verify the offline-to-live transition, broadcast rollover, and explicit override with simulated responses. Then verify that an allowed viewer's message reaches the bound desktop pet on a real stream.\n