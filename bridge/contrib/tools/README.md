# Small tools for agents

Three command-line tools every role can use with its own shell tool. They come with bothouse: new roles from the
setup wizard get them, and `bothouse setup tools on --work-dir <dir> --agent <type>` adds them to an existing
role. "on" copies the scripts to `<data_dir>/tools` (default `~/.bothouse/tools`) and writes a block between
`<!-- conest:tools -->` markers into the role's persona file saying what each tool is for and how to run it.
`off` removes the block (or one tool with `--only`); `status` shows what is on.

| tool | what it does | needs |
|---|---|---|
| `peek.py` | what each bot is doing right now: last action, how long ago, last steps (read-only). DSH logs, plain or zstd (the DSH default), are read by `dshlog.py`, installed next to it | uv |
| `watchvid.py` | turns a video link (Bilibili, YouTube, anything yt-dlp reads) into frames, transcript, bullet comments, top comments and a `watchvid-index.md` | uv, ffmpeg + ffprobe |
| `websearch.py` | free web search (DuckDuckGo/Bing/Brave via ddgs; Baidu/Sogou/360/Bilibili for Chinese) and page text | uv |
| `videoread.py` | optional standalone video analyzer via Responses API (`server` `video_read` or `inline` `input_video`) | uv, OpenAI-compatible key |

## Install what they need

- **uv** runs every tool and installs its Python packages on first use (requests, yt-dlp, trafilatura, …):
  <https://docs.astral.sh/uv/getting-started/installation/> (`curl -LsSf https://astral.sh/uv/install.sh | sh`).
- **ffmpeg** (watchvid only): macOS `brew install ffmpeg`, Debian/Ubuntu `sudo apt install ffmpeg`,
  Windows `winget install Gyan.FFmpeg`. watchvid says so and stops when it is missing.

No API key, account or cookie is required for `peek.py`, `watchvid.py`, or `websearch.py` (`videoread.py` requires an OpenAI-compatible key).

## Use by hand

```sh
T=~/.bothouse/tools
uv run -q --script $T/peek.py                 # one line per bot
uv run -q --script $T/peek.py <bot> -n 20     # one bot's last 20 steps
uv run -q --script $T/watchvid.py 'https://www.youtube.com/watch?v=jNQXAC9IVRw'   # last line: index path
uv run -q --script $T/websearch.py search "query" 5
uv run -q --script $T/websearch.py fetch https://example.com
uv run -q --script $T/videoread.py /path/to/video.mp4 --model <model> --prompt "Summarize scenes and audio"
```

Each script's `--help` (or its docstring) has the details.

### peek

Reads bothouse's `config.toml` (`--config`, else `$CC_CONFIG_PATH` / `$BOTHOUSE_CONFIG` / `$CC_CONNECT_CONFIG`,
`$BOTHOUSE_DATA_DIR` / `$GATE_SETUP_DIR` / `$CC_DATA_DIR` (`<dir>` or `<dir>/..`), `./config.toml`, the instance
`<data_dir>` this script is installed under, or `~/.bothouse/config.toml`).
Each `[[projects]]` entry is a bot, named by `team_name` or `name`; its agent type and `work_dir` say where the
session log is: Claude Code (`~/.claude/projects/…`), Codex (`~/.codex/sessions`, matched by cwd), DSH
(`$DSH_HOME/sessions`, matched by cwd; `DSH_HOME` from the project's agent env or its cmd script). Antigravity only
reports whether its conversation file changed; other agent types are listed as not supported.

### watchvid

Output goes to `--out`, else `$WATCHVID_DIR`, else `<data_dir>/media`. Transcript: the site's own subtitles or
auto-captions when it has them; for real speech-to-text set `WATCHVID_ASR_URL` to any OpenAI-compatible
`/v1/audio/transcriptions` endpoint (plus `WATCHVID_ASR_KEY`, `WATCHVID_ASR_MODEL`, default `whisper-1`).
Optional: a Bilibili `Cookie` header in `~/.config/watchvid/bilibili.cookie` for higher quality (logged out works,
about 480P); `WATCHVID_CN_PROXY` for an HTTP proxy with a mainland-China exit when Bilibili blocks your IP.

Site adapters: for a site that neither Bilibili's API nor yt-dlp can read (Douyin needs signed requests), drop a
`<name>.py` into `~/.config/watchvid/adapters` (or the folders in `$WATCHVID_ADAPTERS`). It defines `MATCH` (a regex
tried against the link) and `fetch(url, folder)`, which saves `folder/video.mp4` and returns the title and other
metadata; a matching adapter goes first, everything else works as before. `watchvid-adapters/douyin.py.example` is
a commented stub that points to existing open-source Douyin extractors (Douyin_TikTok_Download_API, f2); it does no
scraping until you fill in its `play_url()` with one of them.

### websearch

`search "query" [n] [engine]` with engine `auto` (default), `global`, `cn`, `baidu`, `sogou`, `so360`, `zhihu`, `bili`,
`keenable`. Optional `WEBSEARCH_CN_PROXY` for the Chinese engines. Zhihu answers that need a login come back partial.

`fetch URL [chars] [backend]` with backend `local` (default: download the page here, main text via trafilatura) or
`keenable`.

`keenable` is the [Keenable](https://keenable.ai) search and fetch API. It is used only when you name it (`keenable`,
or combined like `keenable+cn`) and needs no key (1000 requests per hour per IP); `KEENABLE_API_KEY` raises the
limits. The query or URL is sent to api.keenable.ai.

### videoread

Analyzes a local video via Responses API (`--mode auto|server|inline`, default `auto`):
- `server` (default for non-Gemini models): uploads via Files API (`purpose=user_data`), calls Responses API `video_read` (`execution="server"`), and deletes the uploaded file in `finally` (logging redacted cleanup failures to stderr).
- `inline` (auto-selected for `gemini*` models, or `--mode inline`): sends a base64 `input_video` data URI directly to `/v1/responses` without calling `/v1/files`, for gateways without Files API support.

Requires a configured model via `--model`, `VIDEOREAD_MODEL`, or `MODEL` in `~/.config/bothouse/videoread.env`. Reads credentials from `VIDEOREAD_API_KEY`, `OPENAI_API_KEY`, or `~/.config/bothouse/videoread.env` (mode `0600`, optional `API_KEY`, `BASE_URL`, `MODEL`, `MODE`).
