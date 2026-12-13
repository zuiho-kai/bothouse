# Computer use / 操作电脑（#3205）

Members of a channel can operate apps on your Mac: open an app, click, type, scroll, read a window. They work **in the background** and do not take your mouse or keyboard.

频道里的成员可以操作你 Mac 上的应用：打开应用、点按钮、填字、滚动、读窗口内容。它们在**后台**做，不抢你的鼠标键盘。

## Turn it on / 打开

Off by default. Only the macOS desktop app (Bothouse.app) offers it; a bothouse installed from the command line cannot get the system permissions it needs.

默认关着。只有 macOS 桌面版（Bothouse.app）提供；命令行装的 bothouse 拿不到系统权限，不提供。

```sh
bothouse computer install     # downloads cua-driver 0.73.7 (pinned, SHA-256 checked) / 下载并校验驱动
bothouse daemon restart       # or quit and reopen Bothouse / 或退出再打开 Bothouse
bothouse computer status      # is it on, and why not / 看开没开、为什么没开
bothouse computer uninstall   # stop the driver and delete it / 停掉并删除驱动
```

System Settings > Privacy & Security: allow **Bothouse** under Accessibility and Screen Recording. The permissions belong to Bothouse, so you grant them once; reinstalling or updating Bothouse or the driver keeps them.

系统设置 > 隐私与安全性：在「辅助功能」和「录屏」里打开 **Bothouse**。权限记在 Bothouse 头上，只授权一次；重装或升级 Bothouse、驱动都不用重新授权。

## Which members use what / 谁用哪套

| Member / 成员 | Computer use / 用哪套 |
|---|---|
| Codex | Its own (`computer_use`, needs the ChatGPT desktop app's Computer Use service and its permissions). The bridge does not give it the built-in tool. / 用自带的，桥不给它挂内置工具。 |
| Claude Code | Built-in (`bothouse_computer`). Claude Code's own computer use needs an interactive session; the bridge runs it non-interactively. / 用内置的：Claude Code 自带的只在交互会话里可用。 |
| DSH, ACP agents | Built-in (`bothouse_computer`). / 用内置的。 |

## Approval / 审批

- The first time a member operates an app in a session, the channel shows the usual approval card (Allow / Deny / Allow all for this session) with the app's name. It shows even when the member runs in a full-access mode.
- 成员在一个会话里第一次操作某个应用时，频道里出现审批卡（允许 / 拒绝 / 本次会话都允许），写着应用名。成员在完全放开的档位也会出卡。
- Bringing a window to the front asks again every time. The driver never does that by itself.
- 需要把窗口带到前台时每次都再问一次；驱动不会自己抢前台。
- Stop it with `/stop`.
- 用 `/stop` 停。

## What is installed / 装了什么

- `~/.bothouse/tools/cua-driver/0.73.7/`: [cua-driver](https://github.com/trycua/cua) (MIT) as released, vendor-signed (Cua AI, Inc.), not re-signed.
- `~/.bothouse/tools/cua-driver/home/`: the driver's own data. Telemetry and update checks are off. A cua-driver you installed yourself (`~/.cua-driver`) is not used or touched.
- The uninstaller (`uninstall.sh`) removes both with the rest of `~/.bothouse`.

Interfaces for developers: [scope-and-tools.md](architecture/scope-and-tools.md#computer-use).
