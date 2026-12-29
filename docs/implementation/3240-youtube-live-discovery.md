# YouTube live stream discovery

[Issue #3240](https://github.com/zuiho-kai/bothouse/issues/3240) follows the [YouTube chat adapter in PR #3014](https://github.com/zuiho-kai/bothouse/pull/3014).

Configure a broadcaster channel ID once so BotHouse can join the active public broadcast's chat as the creator goes live. An explicit video ID still selects a single broadcast and takes precedence when both settings are present.

Channel mode searches at startup and after a broadcast ends. It waits 20 minutes between searches while offline to stay within the standard daily allowance for one role. It checks candidate videos for public, active chat and chooses the latest actual start time, breaking ties by video ID. The shared room keeps a separate queue and role session for each broadcast, with viewer admission applied to each.

Simulated API tests cover offline-to-live, broadcast rollover, and the explicit video override. A real-stream test must still confirm an allowed viewer's message reaches the bound desktop pet.