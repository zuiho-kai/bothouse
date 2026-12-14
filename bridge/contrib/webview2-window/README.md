# Bothouse window for Windows

`BothouseWindow.exe` is the Windows app window of bothouse (#2453): a frameless WinForms +
WebView2 window with its own title bar and native-style caption buttons, showing one page —
the panel's `/desktop` page, whose left sidebar switches between the channels, the management
panel, device pairing and settings. That page is the same web UI a phone or another computer
opens in a browser; the window adds nothing but the frame.

Release builds ship it as the asset `bothouse-window-windows.exe`; `install.ps1` puts it next to
`bothouse.exe` as `BothouseWindow.exe`. bothouse.exe (tray mode) waits until its panel answers,
then starts the window with `BOTHOUSE_WINDOW_URL=http://127.0.0.1:<port>/login?token=…&next=%2Fdesktop`;
the tray's "Open Bothouse", its info rows and a second double-click on bothouse.exe do the same.
When the window exe is missing, bothouse opens the page in the browser instead.

First added as an optional contrib in
[Issue #2008](https://github.com/zuiho-kai/bothouse/issues/2008#issuecomment-7003715680).

## Requirements

- Windows 10 1607 or later / Windows 11 (x64)
- [WebView2 Runtime](https://developer.microsoft.com/microsoft-edge/webview2/) — usually
  preinstalled on Windows 10/11; the window shows an actionable error otherwise
- .NET Framework 4.8 (ships with Windows 10/11) to build from source

## Build

```powershell
# dev build: bin\BothouseWindow.exe + the 3 WebView2 DLLs
powershell -NoProfile -ExecutionPolicy Bypass -File .\build.ps1

# single-file build: one exe with the WebView2 DLLs embedded as resources
powershell -NoProfile -ExecutionPolicy Bypass -File .\build.ps1 -SingleFile
```

The script downloads a pinned `Microsoft.Web.WebView2` NuGet package (default
`1.0.4314.35`, the version this helper was tested with). Downloads are cached per version
under `.webview2-sdk/<version>/` and verified by their `.nuspec`; deleting a file or asking
for another version triggers a refetch. Pass `-NuGetVersion ""` to fetch the latest, or a
specific version explicitly. The build uses `csc.exe` from .NET Framework and targets x64;
no Visual Studio, Node.js, or Electron required.

The icon defaults to `bridge/cmd/cc-connect/tray-icon.ico` (the tray icon, 16–256 px); pass
`-Icon <path.ico>` for another or `-Icon ""` for none. Release CI runs
`build.ps1 -SingleFile` on `windows-latest` (job `build-window` in `.github/workflows/release.yml`).

## Run

```powershell
.\run.ps1                                         # http://127.0.0.1:9820/desktop
.\run.ps1 -Url "http://127.0.0.1:9821/desktop"
```

Or start `BothouseWindow.exe` directly. URL order: `--url <url>` (or `--url=<url>`) →
`BOTHOUSE_WINDOW_URL` → `http://127.0.0.1:9820/desktop`. bothouse.exe uses the environment
variable, because the URL carries the panel login token and a command line is readable by other
processes. The debug log (`BOTHOUSE_WINDOW_DEBUG=1`, `bothouse-window.log` next to the exe) only
ever shows `scheme://host:port`.

## Behavior

- **One instance per user session.** A named mutex (`Local\BothouseWindow-<SID>-<session>`)
  guards the window. A second start sends its URL over a named pipe to the running window and
  exits: the window comes to the front, and navigates only when the URL differs from the one it
  was opened on (the same URL never reloads the page).
- **Links.** Pages on the start URL's origin and on loopback hosts stay in the window.
  Other `http(s)` and `mailto:` links — including `target=_blank` and `window.open` — open in the
  system browser; anything else is blocked.
- **Messages.** An injected script forwards only F5 / Ctrl+R as `shell:reload` through
  `window.chrome.webview.postMessage`; the host accepts a message only from a page on the
  start URL's origin.
- Frameless window, owner-drawn 36 DIP title bar (app icon, "Bothouse", minimize /
  maximize-restore / close; close hover `#C42B1C`). Drag to move, double-click to maximize,
  drag an edge or corner to resize.
- **DPI.** PerMonitorV2 (app.manifest). Sizes come from `GetDpiForWindow`, not WinForms'
  `DeviceDpi` (which stays 96 on .NET Framework without an app.config opt-in). The window opens at
  1320×860 DIP, at most 90% of the screen. Tested at 250% (3840×2560).
- A failed load shows a native error panel with **retry**.
- The light/dark app theme is read at startup.

## Single-file build

`-SingleFile` embeds `Microsoft.Web.WebView2.Core.dll`,
`Microsoft.Web.WebView2.WinForms.dll` and `WebView2Loader.dll`. On first run they are
published to a content-addressed directory (`<sha256-prefix>` from the embedded bytes):

1. `%LOCALAPPDATA%\bothouse-window\lib\<hash>\`
2. `%TEMP%\bothouse-window\lib\<hash>\`
3. `<exe folder>\bothouse-window-libs\<hash>\`

Each file is written to a unique temp file, verified with SHA256, then atomically
published; a locked file fails with an actionable message instead of silently loading a
stale DLL. The resolver only accepts the two expected managed WebView2 assemblies.

WebView2 user data uses `%LOCALAPPDATA%\bothouse-window\webview2-data` when writable, then
`%TEMP%\bothouse-window\webview2-data`, then `<exe folder>\webview2-data`; if none is
writable, WebView2's default folder is used. The single-file exe is a distribution format,
not a "zero writes to disk" guarantee.

## Troubleshooting

1. Do **not** pass a custom `userDataFolder` together with custom browser arguments to
   `CoreWebView2Environment.CreateAsync` here: on some Windows 10 machines
   `EnsureCoreWebView2Async` then fails with `0x8000FFFF` (`E_UNEXPECTED`). A plain custom
   user data folder is tried first and falls back automatically.
2. `Start-Process` can fail with "已添加项" when the environment contains both `NO_PROXY` and
   `no_proxy`; `run.ps1` turns that into an error message instead of a false success. Start
   the process with `Win32_Process.Create` or clean the duplicate variables if needed.
3. Embedded DLLs cannot be resolved with `Assembly.LoadFrom` reliably; use
   `Assembly.Load(File.ReadAllBytes(path))`.

## Limitations

- Windows 10/11 only; macOS has its own window in bothouse itself.
- Windows 10 has square corners; Windows 11 gets DWM rounded corners.
- No Snap Layout hover menu and no window position/size memory.

## Third-party

The WebView2 SDK is redistributed under its own license, not the repository's Apache-2.0:
see [third-party/WebView2-SDK-LICENSE.txt](third-party/WebView2-SDK-LICENSE.txt)
and [third-party/WebView2-SDK-NOTICE.txt](third-party/WebView2-SDK-NOTICE.txt).
The WebView2 **Runtime** itself is not bundled; it is installed by the user or the OS.