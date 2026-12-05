"""What the user said on Discord and on the cloud_web hub in a time window, read from each by sender (read only).

The one source of the user's words for dream / reflect quotes from bridged sessions (reviewed plans
~/.claude/reviews/dream-quote-source.md and dream-quote-window.md, user 2026-10-23「怎么好像同一个问题错了五六次啊」):
every message whose author id is the user's, in every channel the bots can see (DMs included), within [lo, hi).
No session → channel mapping decides which line is the user's: the author id does. A session's quote check may narrow
which channels are read to the ones its transcript names (said(only=…), #2246); the listing stays for dream/reflect.

  user_id()          the user's Discord id: admin_from, else the first allow_from id, in the bridge config (CONFIG)
  said(lo, hi)       [Msg] the user's messages in [lo, hi), oldest first, across all channels and cloud_web rooms
  cloud_said(lo, hi) [Msg] the cloud_web part: hub messages whose author_kind is "user" (see below)
  deliveries(lo, hi) 📬 deliveries and the user's words after each (今日反思「交付后用户的话」, #1447)

Channels are listed by the API, not by hand (review dream-quote-window.md「频道列表自动列出，含私聊」): each bot's
guilds → their channels, active threads and archived threads, plus each bot's DM with the user. Which bots: the
wiki's own bot for a sub's wiki (her channels and her DM are where the user talks to her), every bot for the main
wiki (the main wiki's dream/reflect covers the whole team; user 2026-10-23「用户说过的话一条都不能丢」).

The bridge config: ~/.bothouse/config.toml (open-source bothouse, since 2026-10-28 11:59; im-bridge 073ea354), else
the old ~/.cc-connect/config.toml; WIKI_BRIDGE_CONFIG (a file) or WIKI_CC_CONNECT (its directory) override. None
readable: Unavailable, never a crash (2026-10-28: ~/.cc-connect gone, every ingest batch died in page_checks).
Tokens: a platform's `token = "..."` in it, either the token itself (bothouse) or `"${VAR}"` (cc-connect), VAR from
the environment or secrets.env next to the config; never logged. Fetching reuses
~/im-bridge/bin/channel-page.py fetch()/get().
"""
import json, os, re, sqlite3, threading, time, urllib.error, urllib.parse, urllib.request
from types import SimpleNamespace
from collections import namedtuple
from datetime import datetime, timezone
from pathlib import Path

def _config_path():
    if os.environ.get("WIKI_BRIDGE_CONFIG"):
        return Path(os.path.expanduser(os.environ["WIKI_BRIDGE_CONFIG"]))
    if os.environ.get("WIKI_CC_CONNECT"):
        return Path(os.path.expanduser(os.environ["WIKI_CC_CONNECT"])) / "config.toml"
    for d in ("~/.bothouse", "~/.cc-connect"):
        if (p := Path(os.path.expanduser(d)) / "config.toml").exists():
            return p
    return Path(os.path.expanduser("~/.bothouse/config.toml"))


CONFIG = _config_path()  # secrets.env (cc-connect's `${VAR}` tokens) sits next to it
API = "https://discord.com/api/v10"
DISCORD_EPOCH = 1420070400000
FORWARD = "（转发）"
IMAGE = "（图片）"  # the user sent only image(s) (reviewed plan: 「用“（图片）”一类的占位记下」)
FILE = "（附件）"  # only other attachments
EMPTY = "（空消息）"  # no text, no attachment (sticker, embed)
# a bridge command (「/compact」「/new」), not the user's words (派活 2026-10-23「斜杠命令（如 /compact）不算用户原话」).
# A whitelist, not any 「/word」 (派活 2026-10-23「斜杠命令改用白名单…"/tmp 下面有啥" 这类不能丢」): cc-connect's
# builtinCommands names (~/code/cc-connect core/engine.go:6804-6849), matched like its matchPrefix() (core/engine.go:6886,
# exact name, else the one command an unambiguous prefix names). Left out: 「ps」/「btw」 (core/engine.go:6849): their
# text goes into the running turn, so it is the user's words. An unknown 「/x」 falls through to the agent
# (core/engine.go:7129-7131) and is the user's words too; config.toml defines no custom commands.
COMMANDS = {
    "new": ["new"], "list": ["list", "sessions"], "switch": ["switch"], "name": ["name", "rename"],
    "current": ["current"], "status": ["status"], "usage": ["usage", "quota"], "history": ["history"],
    "allow": ["allow"], "model": ["model"], "reasoning": ["reasoning", "effort"], "mode": ["mode"], "lang": ["lang"],
    "quiet": ["quiet"], "provider": ["provider"], "memory": ["memory"], "cron": ["cron"],
    "timer": ["timer", "at", "remind"], "heartbeat": ["heartbeat", "hb"], "compress": ["compress", "compact"],
    "stop": ["stop"], "cancel": ["cancel"], "help": ["help"], "version": ["version"],
    "commands": ["commands", "command", "cmd"], "skills": ["skills", "skill"], "config": ["config"],
    "doctor": ["doctor"], "upgrade": ["upgrade", "update"], "restart": ["restart"], "alias": ["alias"],
    "delete": ["delete", "del", "rm"], "bind": ["bind"], "search": ["search", "find"],
    "shell": ["shell", "sh", "exec", "run"], "show": ["show"], "dir": ["dir", "cd", "chdir", "workdir"],
    "tts": ["tts"], "workspace": ["workspace", "ws"], "whoami": ["whoami", "myid"], "web": ["web"], "diff": ["diff"],
    "ps": ["ps", "btw"],
}
CARRIES_TEXT = {"ps"}  # 「/btw …」: words for the turn in flight
# Discord message types (API docs, Message Types) that a person typed: 0 DEFAULT, 19 REPLY. Pins, thread
# creations, joins and the like are system messages, not the user's words (派活 2026-10-23).
TYPED = {0, 19}
# Discord channel types (API docs, Channel Types): 4 category and 15/16 forum/media hold no messages of their own
NO_MESSAGES = {4, 15, 16}
THREAD_PARENTS = {0, 5, 15, 16}  # text, announcement, forum, media: the channel types that have threads

Msg = namedtuple("Msg", "ts channel name text")  # unix ts, channel id, 「#name」 or 「私聊·<bot>」, the user's text


class Forbidden(Exception):
    """This bot may not read the channel (403); another bot may (said() tries the next token)."""


class Unavailable(Exception):
    """Discord history can't be read (no token, network): the caller must not treat the window as quote-free."""


GONE = set()  # channels skipped while listing/fetching: deleted (404) or unreadable (403); the caller logs them


def _config():
    try:
        return CONFIG.read_text()
    except OSError as e:  # no bridge on this machine (or moved): no history, not a crash
        raise Unavailable(f"no bridge config {CONFIG}: {type(e).__name__}") from None


def user_id():
    """admin_from (cc-connect), else the first allow_from id (bothouse has only allow_from)."""
    text = _config()
    for key in ("admin_from", "allow_from"):
        if m := re.search(rf'(?m)^\s*{key}\s*=\s*"(\d+)', text):
            return m.group(1)
    raise Unavailable("no admin_from / allow_from in config.toml")


def user_ids():
    """Every person the bridge takes messages from (admin_from and allow_from): whose words count as the users'."""
    text = _config()
    return {i for key in ("admin_from", "allow_from")
            for v in re.findall(rf'(?m)^\s*{key}\s*=\s*"([\d,\s]+)"', text) for i in re.findall(r"\d+", v)}


def cached_said():
    """Every typed message of those people in the disk cache (CACHE), every channel and day it holds, no network:
    the record a written quote is checked against when the night's pack doesn't hold it (#2315)."""
    if not CACHE or not Path(CACHE).exists():
        return []
    ids, db = user_ids(), _db()
    try:
        out = []
        for (raw,) in db.execute("select msg from discord_msg"):
            m = json.loads(raw)
            if (m.get("author") or {}).get("id") in ids and m.get("type", 0) in TYPED and not is_command(text_of(m)):
                out.append(text_of(m))
        return out
    finally:
        db.close()


def bot_tokens():
    """{team_name: token ref} of each project's discord platform token: `${VAR}` or the token itself (_token)."""
    out, team, platform = {}, None, None
    for line in _config().splitlines():
        s = line.strip()
        if s == "[[projects]]":
            team, platform = None, None
        elif s == "[[projects.platforms]]":
            platform = None
        elif m := re.match(r'team_name\s*=\s*"([^"]+)"', s):
            team = m[1]
        elif m := re.match(r'type\s*=\s*"([^"]+)"', s):
            platform = m[1]
        elif (m := re.match(r'token\s*=\s*"([^"]+)"', s)) and platform == "discord" and team:
            out[team] = m[1]
    return out


def _secret(var):
    t = os.environ.get(var)
    if t:
        return t
    try:
        for line in (CONFIG.parent / "secrets.env").read_text().splitlines():
            if line.startswith(var + "="):
                return line.split("=", 1)[1].strip().strip('"\'')
    except OSError:
        pass
    raise Unavailable(f"no {var}")


def _token(ref):
    """A config token value: `${VAR}` names a secret (_secret), anything else is the token itself."""
    m = re.fullmatch(r"\$\{(\w+)\}", ref)
    return _secret(m[1]) if m else ref


def tokens(assistant, main):
    """The tokens whose channels hold what the user said to `assistant`: all bots' for the main wiki, else hers."""
    bots = bot_tokens()
    names = list(bots) if main else [assistant]
    if not main and assistant not in bots:
        raise Unavailable(f"no discord bot for {assistant} in config.toml")
    return [_token(bots[n]) for n in names]


def _open(req):
    """urlopen → JSON. 429: concurrent ingest batches share one bot's rate limit (#2246, 12-02 13:12 a batch reverted
    on it while listing channels); wait what Discord asks (Retry-After) and go again instead of failing the batch."""
    for attempt in range(6):
        try:
            with urllib.request.urlopen(req, timeout=60) as r:
                return json.loads(r.read().decode("utf-8"))
        except urllib.error.HTTPError as e:
            if e.code != 429 or attempt == 5:
                raise
            time.sleep(min(30.0, float(e.headers.get("Retry-After") or 1) + 0.2))


def _page():
    def get(url, tok):
        req = urllib.request.Request(url, headers={"Authorization": f"Bot {tok}", "User-Agent": "bothouse-wiki/1.0"})
        return _open(req)

    def fetch(channel, start, end, tok):
        """The channel's messages with start <= timestamp < end, oldest first (pages of 100 after a snowflake)."""
        after, out = str((int(start.timestamp() * 1000) - 1 - DISCORD_EPOCH) << 22), []
        while True:
            batch = get(f"{API}/channels/{channel}/messages?limit=100&after={after}", tok)  # 100: Discord's page cap
            if not batch:
                return out
            batch.sort(key=lambda m: int(m["id"]))
            for m in batch:
                ts = datetime.fromisoformat(m["timestamp"])
                if ts >= end:
                    return out
                if ts >= start:
                    out.append(m)
            if len(batch) < 100:
                return out
            after = batch[-1]["id"]
    return SimpleNamespace(get=get, fetch=fetch)


def _get(path, tok, data=None):
    if data is None:
        return _page().get(API + path, tok)
    payload = json.dumps(data).encode()
    req = urllib.request.Request(API + path, data=payload, method="POST",
                                 headers={"Authorization": f"Bot {tok}", "User-Agent": "bothouse-wiki/1.0",
                                          "Content-Type": "application/json"})
    return _open(req)


def _snow_ts(sid):
    return ((int(sid) >> 22) + DISCORD_EPOCH) / 1000


def _skippable(e):
    return getattr(e, "code", None) in (403, 404)  # 403 the bot can't read it, 404 deleted: no history to read


def _datadir():
    import importlib.util
    cands = []
    for k in ("GATE_DIR",):
        if os.environ.get(k):
            cands.append(Path(os.environ[k]).expanduser())
    for k in ("BOTHOUSE_DATA_DIR", "GATE_SETUP_DIR", "CC_DATA_DIR"):
        if os.environ.get(k):
            cands.append(Path(os.environ[k]).expanduser() / "gate")
    cands += [Path(CONFIG).expanduser().parent / "gate",
              Path(__file__).resolve().parents[2] / "gate",
              Path.home() / ".bothouse" / "gate"]
    for g in cands:
        p = g / "datadir.py"
        if p.is_file():
            spec = importlib.util.spec_from_file_location("_iso_datadir", str(p))
            mod = importlib.util.module_from_spec(spec)
            spec.loader.exec_module(mod)
            return mod
    return None


def _iso_denied_cids(dd):
    return dd.denied_channel_ids() if dd else set()


def channels(tok, uid, lo):
    """[(id, label)] every channel this bot can read that may hold a message at or after `lo`."""
    out = []
    dd = _datadir()
    denied = _iso_denied_cids(dd)
    try:
        me = _get("/users/@me", tok)
        dm = _get("/users/@me/channels", tok, {"recipient_id": uid})
        out.append((dm["id"], f"私聊·{me.get('username', '?')}"))
        for g in _get("/users/@me/guilds", tok):
            chans = _get(f"/guilds/{g['id']}/channels", tok)
            threads = _get(f"/guilds/{g['id']}/threads/active", tok).get("threads", [])
            for c in chans:
                if c["id"] in denied:
                    continue
                if c.get("type") in THREAD_PARENTS:
                    for kind in ("public", "private"):
                        threads += archived(c["id"], kind, tok, lo)
            for c in chans + threads:
                if c.get("type") in NO_MESSAGES:
                    continue
                if c["id"] in denied or (c.get("parent_id") or "") in denied:
                    continue
                if dd and dd.isolated_chat_of(f"discord:{c['id']}"):
                    continue
                last = c.get("last_message_id")
                if not last or _snow_ts(last) < lo:
                    continue  # nothing posted since `lo`
                out.append((c["id"], "#" + (c.get("name") or c["id"])))
    except Unavailable:
        raise
    except Exception as e:  # noqa: BLE001 — urllib/HTTP errors: no listing, not "the user said nothing"
        raise Unavailable(f"listing channels: {type(e).__name__} {getattr(e, 'code', '')}") from None
    return out


def archived(channel, kind, tok, lo):
    """The channel's `kind` (public/private) threads archived at or after `lo`, every page (API docs, List Public
    Archived Threads: newest archived first, at most 100 a page, `before` an ISO timestamp, `has_more`)."""
    out, before = [], ""
    # private: the ones the bot joined (List Joined Private Archived Threads); the channel-wide list needs
    # MANAGE_THREADS, which a bot without it gets 403 for (派活 2026-10-23「私有归档帖子改走 …/users/@me/…」)
    path = f"/channels/{channel}/users/@me/threads/archived/private" if kind == "private" else \
        f"/channels/{channel}/threads/archived/{kind}"
    while True:
        try:
            got = _get(f"{path}?limit=100{before}", tok)
        except Exception as e:  # noqa: BLE001
            if _skippable(e):
                GONE.add(f"archived-{kind}:{channel}")  # logged by the caller: not silently "no threads"
                return out
            raise
        page = got.get("threads", [])
        stamps = [(t.get("thread_metadata") or {}).get("archive_timestamp") for t in page]
        out += [t for t, a in zip(page, stamps) if _iso(a) >= lo]
        # newest archived first: once a thread was archived before `lo`, the rest were too
        if not got.get("has_more") or not page or not stamps[-1] or _iso(stamps[-1]) < lo:
            return out
        before = "&before=" + urllib.parse.quote(stamps[-1])


def _iso(s):
    if not s:
        return 0.0
    # Go/Discord write 1–9 fraction digits; fromisoformat before 3.11 takes only 3 or 6
    s = re.sub(r"\.(\d+)", lambda m: "." + (m.group(1) + "000000")[:6], s.replace("Z", "+00:00"), count=1)
    return datetime.fromisoformat(s).timestamp()


def text_of(m):
    """The message's words; a forward (message_snapshots, API docs Message Snapshot Object) is someone else's
    words, so it is only marked （转发）, never quoted as the user's; only attachments → （图片）/（附件）."""
    t = (m.get("content") or "").strip()
    if t:
        return t
    att = m.get("attachments") or []
    if not att:
        if m.get("message_snapshots"):
            return FORWARD
    if any((a.get("content_type") or "").startswith("image/") for a in att):
        return IMAGE
    return FILE if att else EMPTY


def _command(word):
    """cc-connect matchPrefix(): the command id an exact name or an unambiguous prefix names, else ""."""
    for cid, names in COMMANDS.items():
        if word in names:
            return cid
    hits = {cid for cid, names in COMMANDS.items() if any(n.startswith(word) for n in names)}
    return hits.pop() if len(hits) == 1 else ""


def is_command(text):
    """A cc-connect builtin command line (handleCommand lower-cases the first word, core/engine.go:6968)."""
    if not text.startswith("/"):
        return False
    word = text[1:].split(None, 1)[0].lower() if text[1:].strip() else ""
    cid = _command(word) if word and "/" not in word else ""
    return bool(cid) and cid not in CARRIES_TEXT


def history(channel, lo, hi, tok):
    """The channel's messages in [lo, hi); a deleted channel is empty (in GONE); one this bot may not read raises
    Forbidden (said() tries the other bots)."""
    try:
        return _page().fetch(channel, datetime.fromtimestamp(lo, timezone.utc), datetime.fromtimestamp(hi, timezone.utc), tok)
    except Exception as e:  # noqa: BLE001
        if getattr(e, "code", None) == 403:
            raise Forbidden(channel) from None
        if _skippable(e):
            GONE.add(channel)
            return []
        raise Unavailable(f"channel {channel}: {type(e).__name__} {getattr(e, 'code', '')}") from None


_LIST_LOCK = threading.Lock()
_LISTED, _HISTORY = {}, {}  # one process (a night run) lists each bot's channels and reads each channel once


def _listed(tok, uid, lo, hi=None):
    """channels(), cached while the listing covers [lo, hi]: listed from no later a start, and at or after `hi` (a
    channel or thread that got its first message after the listing isn't in it; demo: dream lists, reflect hours
    later must list again). With CACHE the listing is also kept on disk, so the next 30-minute run reuses it."""
    hi = time.time() if hi is None else hi
    with _LIST_LOCK:  # concurrent batches (#2246): one lists, the rest reuse it instead of each hitting Discord
        have = _LISTED.get(tok) or _stored_listing(tok)
        # a listing at most SETTLE s older than `hi` still counts: hi is often "now", so before this every quote check
        # re-listed every guild's channels and threads, and 12-02 13:12 concurrent batches ran into 429 (#2246)
        if not have or have[0] > lo or have[1] < hi - SETTLE:
            at = time.time()
            # list from a week back at least: a backlog's sessions go back days, and each older one re-listed every
            # guild channel and archived thread (3–5 min each, 12-02 14:05–14:13, #2246); a wider listing only adds
            # channels, said() still reads each one over its own [lo, hi)
            start = min(lo, at - LIST_SPAN)
            have = (start, at, channels(tok, uid, start))
            _store_listing(tok, have)
        _LISTED[tok] = have
        return have[2]


def _tok_key(tok):
    import hashlib
    return hashlib.sha256(tok.encode()).hexdigest()[:16]  # the token itself never goes to disk


def _stored_listing(tok):
    if not CACHE:
        return None
    try:  # a cache: unreadable means list again, never a failed batch
        db = _db()
        try:
            row = db.execute("select lo, at, chans from discord_listing where tok=?", (_tok_key(tok),)).fetchone()
        finally:
            db.close()
    except sqlite3.Error:
        return None
    return (row[0], row[1], [tuple(c) for c in json.loads(row[2])]) if row else None


def _store_listing(tok, have):
    if not CACHE:
        return
    try:
        db = _db()
        try:
            db.execute("insert or replace into discord_listing values (?,?,?,?)",
                       (_tok_key(tok), have[0], have[1], json.dumps(have[2], ensure_ascii=False)))
            db.commit()
        finally:
            db.close()
    except sqlite3.Error:
        pass


# #2246: the read history is also kept on disk (CACHE, the caller's state database), so a later process reads only the
# part of [lo, hi) it has not read yet. Before, every 30-minute ingest run re-read every channel over the whole span of a
# batch's sessions, one TLS request per 100 messages: 12-02 a 8-session batch's quote check took ~30 min, the fix round
# then had no time left, and the batch was retried run after run. A channel's stored span is one contiguous [lo, hi)
# ending SETTLE seconds before it was read (a message still arriving is not frozen as absent). Edits and deletions
# after a message was stored are not seen: the quote check reads what the user sent.
CACHE = None  # a sqlite path (ingest sets its .ingest.sqlite); None: this process only
SETTLE = 120
LIST_SPAN = 7 * 86400
KEEP = ("id", "timestamp", "type", "content", "message_reference")


def _slim(m):
    """The fields said() and deliveries() read; attachments only by content type, forwards only as present."""
    out = {k: m[k] for k in KEEP if k in m}
    a = m.get("author") or {}
    out["author"] = {k: a[k] for k in ("id", "username") if k in a}
    if m.get("attachments"):
        out["attachments"] = [{"content_type": x.get("content_type") or ""} for x in m["attachments"]]
    if m.get("message_snapshots"):
        out["message_snapshots"] = [{}]
    return out


def _db():
    db = sqlite3.connect(str(CACHE), timeout=60)
    db.execute("create table if not exists discord_span(channel text primary key, lo real, hi real)")
    db.execute("create table if not exists discord_msg(channel text, id text, ts real, msg text, "
               "primary key(channel, id))")
    db.execute("create table if not exists discord_listing(tok text primary key, lo real, at real, chans text)")
    return db


def _stored(channel, lo, hi, tok):
    """history() through the disk cache: fetch only [lo, stored lo) and [stored hi, hi), then keep the union."""
    db = _db()
    try:
        span = db.execute("select lo, hi from discord_span where channel=?", (channel,)).fetchone()
        now = time.time()
        if span and span[0] <= lo and span[1] >= hi:
            rows = db.execute("select msg from discord_msg where channel=? and ts>=? and ts<? order by ts",
                              (channel, span[0], span[1])).fetchall()
            return span[0], span[1], [json.loads(r[0]) for r in rows]
        new_lo, new_hi = (min(lo, span[0]), max(hi, span[1])) if span else (lo, hi)
        got = []
        if span and new_lo < span[0]:
            got += history(channel, new_lo, span[0], tok)
        if not span or new_hi > span[1]:
            got += history(channel, span[1] if span else new_lo, new_hi, tok)
        keep_hi = min(new_hi, now - SETTLE)
        db.executemany("insert or replace into discord_msg values (?,?,?,?)",
                       [(channel, m["id"], _iso(m["timestamp"]), json.dumps(_slim(m), ensure_ascii=False))
                        for m in got if _iso(m["timestamp"]) < keep_hi])
        if keep_hi > new_lo:
            db.execute("insert or replace into discord_span values (?,?,?)", (channel, new_lo, keep_hi))
        db.commit()
        rows = db.execute("select msg from discord_msg where channel=? and ts>=? and ts<? order by ts",
                          (channel, new_lo, keep_hi)).fetchall()
        late = [_slim(m) for m in got if _iso(m["timestamp"]) >= keep_hi]
        return new_lo, new_hi, [json.loads(r[0]) for r in rows] + late
    finally:
        db.close()


def _history(channel, lo, hi, tok):
    have = _HISTORY.get((channel, tok))
    if not have or have[0] > lo or have[1] < hi:
        if have:
            lo, hi = min(lo, have[0]), max(hi, have[1])
        _HISTORY[(channel, tok)] = have = (_stored(channel, lo, hi, tok) if CACHE else
                                           (lo, hi, history(channel, lo, hi, tok)))
    return have[2]


# ── cloud_web: the role-household hub (~/code/role-household/rh/hub.py), the other place the user talks to the bots.
# Its messages table stores the sender of every message (author_kind "user" = the person at the web page or the
# voice host; "role" a bot; "system"), so the user's words there are read the same way: by sender, in [lo, hi).
# Rooms are listed with the hub's web token (GET /api/rooms?archived=1 takes only it, rh/hub.py make_app auth);
# messages are paged with the bot token cc-connect's cloud_web uses (GET /api/rooms/{room}/messages?before=&limit=,
# oldest first, `has_more`; conest bridge/platform/cloud-web/history.go reads it the same way).
HUB_WEB_TOKEN = "RH_HUB_TOKEN"  # the hub's web token in secrets.env next to the config (bothouse 2026-10-28: no cloud_web) (wiki conest/role-household-conest-sync-current.md)
HUB_PAGE = 200  # rh/hub.py HISTORY_LIMIT: the most one page returns


def hubs(assistant, main):
    """{hub http origin: bot token ref (_token)} of the cloud_web platforms of the projects whose words count (all for
    the main wiki, else hers). Origin from ws_url like history.go historyBaseURL: wss → https, ws → http."""
    out, team, platform, opts = {}, None, None, {}
    def flush():
        if platform == "cloud_web" and team and (main or team == assistant) and opts.get("ws_url") and opts.get("token"):
            u = urllib.parse.urlparse(opts["ws_url"])
            scheme = {"wss": "https", "ws": "http"}.get(u.scheme)
            if scheme and u.netloc:
                out.setdefault(f"{scheme}://{u.netloc}", opts["token"])
    for line in _config().splitlines():
        s = line.strip()
        if s in ("[[projects]]", "[[projects.platforms]]"):
            flush()
            platform, opts = None, {}
            if s == "[[projects]]":
                team = None
        elif m := re.match(r'team_name\s*=\s*"([^"]+)"', s):
            team = m[1]
        elif m := re.match(r'type\s*=\s*"([^"]+)"', s):
            platform = m[1]
        elif m := re.match(r'ws_url\s*=\s*"([^"]+)"', s):
            opts["ws_url"] = m[1]
        elif m := re.match(r'token\s*=\s*"([^"]+)"', s):
            opts["token"] = m[1]
    flush()
    return out


def _hub_get(url, tok):
    import json, urllib.request
    req = urllib.request.Request(url, headers={"Authorization": f"Bearer {tok}"})
    with urllib.request.urlopen(req, timeout=20) as r:  # 20 s: history.go historyTimeout
        return json.loads(r.read())


def cloud_said(lo, hi, assistant, main, get=None, strict=False):
    """[Msg] the user's own messages (author_kind "user") on the cloud_web hub(s) in [lo, hi), every room including
    archived ones. `get(url, tok)` is injectable (tests). Any failure is Unavailable, as for Discord."""
    get = get or _hub_get
    dd = _datadir()
    denied = dd.denied_chats() if dd else set()
    out = []
    for base, botvar in hubs(assistant, main).items():
        try:
            web, bot = _secret(HUB_WEB_TOKEN), _token(botvar)
            for room in get(f"{base}/api/rooms?archived=1", web):
                rid = str(room["id"])
                if f"cloud_web:{rid}" in denied or f"cloud:{rid}" in denied or rid in denied:
                    continue
                before = ""
                while True:
                    try:
                        page = get(f"{base}/api/rooms/{room['id']}/messages?limit={HUB_PAGE}{before}", bot)
                    except Exception as e:  # noqa: BLE001
                        if strict and getattr(e, "code", None) == 403:
                            raise Unavailable(f"cloud room {room['id']}: history forbidden") from None
                        if _skippable(e):
                            GONE.add(f"cloud:{room['id']}")
                            break
                        raise
                    msgs = page.get("messages", [])
                    for m in msgs:
                        ts = float(m.get("created_at") or 0)
                        if m.get("author_kind") != "user" or not (lo <= ts < hi):
                            continue
                        if dd and (dd.isolated_chat_of(f"cloud_web:{rid}", ts=ts) or dd.isolated_chat_of(f"cloud:{rid}", ts=ts)):
                            continue
                        # the hub stores text only (rh/hub.py:149-162 has no attachment column); attachments, if
                        # a later hub sends them, are marked like Discord's
                        text = text_of({"content": m.get("text"), "attachments": m.get("attachments")})
                        if not is_command(text):
                            out.append(Msg(ts, f"cloud:{room['id']}", f"云端·{room.get('name') or room['id']}", text))
                    if not page.get("has_more") or not msgs or float(msgs[0].get("created_at") or 0) < lo:
                        break  # oldest first: the page's first message is its oldest
                    before = f"&before={msgs[0]['id']}"
        except Unavailable:
            raise
        except Exception as e:  # noqa: BLE001 — no listing/page: not "the user said nothing there"
            raise Unavailable(f"cloud_web {base}: {type(e).__name__} {getattr(e, 'code', '')}") from None
    return out


def said(lo, hi, assistant, main, list_channels=None, fetch=None, cloud=None, strict=False, only=None):
    """The user's own messages in [lo, hi) across every Discord channel (DMs included) and every cloud_web room,
    oldest first. `list_channels(tok, uid, lo)`, `fetch(channel, lo, hi, tok)` and `cloud(lo, hi, assistant, main)`
    are injectable (tests). `only`: Discord channel ids to read instead of listing every channel of every bot."""
    uid = user_id()
    out = cloud(lo, hi, assistant, main) if cloud else cloud_said(lo, hi, assistant, main, strict=strict)
    for ch, label, msgs in _channel_msgs(uid, lo, hi, assistant, main, list_channels, fetch, strict, only):
        for m in msgs:
            ts = _iso(m["timestamp"])
            if not (lo <= ts < hi) or not _users(m, uid):
                continue
            out.append(Msg(ts, ch, label, text_of(m)))
    out.sort()
    return out


def _users(m, uid):
    """The user's own typed message, not a bridge command (said() and deliveries() read the user's words alike)."""
    return ((m.get("author") or {}).get("id") == uid and m.get("type", 0) in TYPED and not is_command(text_of(m)))


def _channel_msgs(uid, lo, hi, assistant, main, list_channels=None, fetch=None, strict=False, only=None):
    """(channel, label, raw messages in [lo, hi)) of every Discord channel the bots list: said()'s reading, shared.
    `only` (channel ids): read just those, no listing. #2246: a session's quote check needs the user's words in the
    channels the session names (its bridge headers' chat_id, a handoff's discord:<id>), not every guild channel,
    active and archived thread of every bot — that listing was most of a batch's Discord requests and its 429s."""
    dd = _datadir()
    denied = _iso_denied_cids(dd)
    toks = tokens(assistant, main)
    listing = list_channels or (lambda tok, uid_, lo_: _listed(tok, uid_, lo_, hi))
    found = {}  # channel → (label, the bots that list it first, then the rest): a channel every bot sees is read once
    if only is not None:
        found = {ch: ("#" + ch, []) for ch in dict.fromkeys(only) if ch not in denied}
    for tok in (toks if only is None else ()):
        for ch, label in listing(tok, uid, lo):
            if ch in denied:
                continue
            found.setdefault(ch, (label, []))[1].append(tok)
    for ch, (label, first) in found.items():
        if dd and dd.isolated_chat_of(f"discord:{ch}") and dd.isolation_rules():
            # Active isolated workspace may still hold older non-isolated messages: filter per-message timestamp below
            pass
        msgs = None
        for tok in first + [t for t in toks if t not in first]:
            try:
                msgs = (fetch or _history)(ch, lo, hi, tok)
                break
            except Forbidden:
                continue  # this bot may not read it: try the next one (one bot's 403 is not the channel's)
        if msgs is None:
            if strict:
                raise Unavailable(f"Discord channel {ch}: history forbidden for every credential")
            GONE.add(ch)  # every bot got 403: logged by the caller
            continue
        if dd and msgs:
            msgs = [m for m in msgs if not dd.isolated_chat_of(f"discord:{ch}", ts=m.get("timestamp"))]
        yield ch, label, msgs


# 交付后用户的话（#1447，用户 11-11「做，你端到端看护一下，不要做了然后还要我帮你看」）：被骂的做法多半只在用户事后的
# 反应里（工作区自己的轨迹没有弯路信号），今日反思要看得到「哪份交付 → 用户说了什么」。认法同影子回放 shadow-replay：
# 频道里 📬「标题」开头的交付汇报，反应 = 同频道 3 小时内、下一份交付之前用户的话；另加直接回复这份交付的话（不限 3 小时）。
DELIVERY = re.compile(r"📬「([^」\n]*)」")
REACT_HOURS = 3  # 来源：影子回放 deliveries(hours=3)，同一口径


def deliveries(lo, hi, assistant, main, list_channels=None, fetch=None):
    """[{ts, channel, name, who, title, mail, reacts: [Msg]}]: 📬 deliveries posted in [lo - 3 h, hi) that the user
    reacted to in [lo, hi), oldest first. Reads the same channels and the same (cached) history as said()."""
    uid, out = user_id(), []
    for ch, label, msgs in _channel_msgs(uid, lo - REACT_HOURS * 3600, hi, assistant, main, list_channels, fetch):
        msgs = sorted(msgs, key=lambda m: _iso(m["timestamp"]))
        mails = [m for m in msgs if (m.get("author") or {}).get("id") != uid and DELIVERY.search(text_of(m)[:40])]
        for n, m in enumerate(mails):
            t = _iso(m["timestamp"])
            nxt = _iso(mails[n + 1]["timestamp"]) if n + 1 < len(mails) else hi
            stop = min(t + REACT_HOURS * 3600, nxt)
            who = (m.get("author") or {}).get("id")
            # a long delivery comes in several messages, and the bot may answer a follow-up: a reply to any of them is
            # a reply to this delivery
            mine = {x.get("id") for x in msgs if (x.get("author") or {}).get("id") == who and t <= _iso(x["timestamp"]) < nxt}
            reacts = []
            for u in msgs:
                ts = _iso(u["timestamp"])
                ref = (u.get("message_reference") or {}).get("message_id")
                if ts <= t or not (lo <= ts < hi) or not _users(u, uid):
                    continue
                if (ref and ref in mine) or (t < ts <= stop and not ref):
                    reacts.append(Msg(ts, ch, label, text_of(u)))
            if reacts:
                text = text_of(m)
                out.append({"ts": t, "channel": ch, "name": label, "who": (m.get("author") or {}).get("username", ""),
                            "title": DELIVERY.search(text).group(1), "mail": text, "reacts": reacts})
    return sorted(out, key=lambda d: d["ts"])
