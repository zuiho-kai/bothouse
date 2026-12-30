# BothouseWindow (macOS)

Standalone `WKWebView` desktop window helper for macOS.

## Why separate process

Keeping `WKWebView` inside `cc-connect` / `bothouse` forces the main bridge binary to link `WebKit.framework`, which reserves 4.0 GB of virtual address space (`JS VM Reservations`) even when no window is open. Running the window as `BothouseWindow` keeps the bridge process free of WebKit and isolates window faults from the bridge.

## Build

```sh
clang -arch arm64 -fobjc-arc -framework Cocoa -framework WebKit -o BothouseWindow main.m
```

For a universal binary matching the release deployment target:

```sh
MACOSX_DEPLOYMENT_TARGET=13.0 clang -arch arm64 -fobjc-arc -framework Cocoa -framework WebKit -o BothouseWindow-arm64 main.m
MACOSX_DEPLOYMENT_TARGET=13.0 clang -arch x86_64 -fobjc-arc -framework Cocoa -framework WebKit -o BothouseWindow-x86_64 main.m
lipo -create BothouseWindow-arm64 BothouseWindow-x86_64 -output BothouseWindow
```

Place `BothouseWindow` next to the `bothouse` binary (`Bothouse.app/Contents/MacOS/BothouseWindow` or `~/.local/bin/BothouseWindow`).

## Protocol (`--ipc`)

The bridge launches `BothouseWindow --ipc` and sends newline-delimited commands over `stdin` so URLs containing panel tokens never appear in process arguments:

- `SHOW <url>\n` — load URL (if changed) and bring the window to the front.
- `SHOW\n` — bring the existing window to the front without reloading.
- `QUIT\n` — close the window process cleanly.

Closing `stdin` (EOF) exits the helper so no orphan window survives a bridge exit or restart.

Events written to `stdout`:

- `READY\n` — app initialized.
- `CLOSED\n` — user closed the window; helper is exiting.
- `QUIT\n` — user pressed Command-Q; bridge should shut down.

Direct launches accept `BOTHOUSE_WINDOW_URL` (cleared from the environment right after reading) or `--url <url>`, and coordinate via a `0600` Unix domain socket (`window.sock`) guarded by `flock` (`window.lock`) inside `BOTHOUSE_WINDOW_IPC_DIR` (default `~/Library/Application Support/bothouse`).
