"""产品数据目录：gate、任务板、lead 脚本共用这一处解析（Go 侧是 brand.go 的 DataDir，规则相同）。

- data_dir()：BOTHOUSE_DATA_DIR → GATE_SETUP_DIR → CC_DATA_DIR → ~/.bothouse；~/.bothouse 不存在而旧名 ~/.cc-connect 在时用旧的
  （只选不搬，同 brand.go DataDir）。lead.json 在这里。
- setup_dir()：GATE_SETUP_DIR → data_dir()。gate-team.json、jev.json、secrets.env、任务板（<setup_dir>/team）在这里。
  两个变量都设时：lead.json 跟 BOTHOUSE_DATA_DIR，其余跟 GATE_SETUP_DIR（显式指定的那一项各管各的）。
  bothouse 拉起 gate 时两个都设成同一个数据目录（core/gate_proc.go）。
"""
import os
import sys
import tempfile
import threading
from pathlib import Path

def _temp_roots():
    # _TEMP 只做前缀比对，沙盒（如 workspace-write/read-only）无可用临时目录时不能在 import 期崩掉
    cands = {"/tmp", "/private/tmp", "/var/folders", "/private/var/folders"}
    for key in ("TMPDIR", "TEMP", "TMP"):
        if os.environ.get(key):
            cands.add(os.environ[key])
    try:
        cands.add(tempfile.gettempdir())
    except OSError:
        pass
    return tuple(str(Path(t).resolve()) for t in cands if os.path.isdir(t))


_TEMP = _temp_roots()


def _in_test():
    """测试进程：设了 BOTHOUSE_TEST、载了 unittest/pytest，或 HOME 在临时目录（iso-check 的做法）。"""
    if os.environ.get("BOTHOUSE_TEST") or "unittest" in sys.modules or "pytest" in sys.modules:
        return True
    home = str(Path(os.environ.get("HOME") or "/").resolve())
    return any(home == t or home.startswith(t + "/") for t in _TEMP)


def _live_dir(p):
    """p 自己或上级里放着 config.toml、又不在临时目录里的那一层：一份在用的数据目录（桥读的真实配置在那里）。"""
    for d in (p, *p.parents):
        s = str(d)
        if any(s == t or s.startswith(t + os.sep) for t in _TEMP):
            return None  # 往上走先碰到临时目录：测试自己建的数据目录，放行
        if (d / "config.toml").is_file():
            return d
    return None


def guard(path):
    """测试碰到在用的数据目录（它自己或上级放着真实 config.toml，且不在临时目录里）就中止。
    起因 2026-11-01：bot 会话带着 BOTHOUSE_DATA_DIR/CC_DATA_DIR，测试只换了 HOME，安装测试把团队记录、hooks、tools 写进了线上目录。
    2026-11-22：原来只认真实主目录下的 ~/.bothouse、~/.cc-connect，本机线上目录 ~/.cc-connect-maomao 漏网，
    单测夹具整份覆盖了线上任务板；改成按「真实配置在哪」判，不再写死目录名单。"""
    if path is None or str(path) == "" or not _in_test():
        return path
    p = Path(path).expanduser().resolve()
    live = _live_dir(p)
    if live is not None:
        raise SystemExit(f"测试碰到了线上数据目录 {p}（{live} 有真实 config.toml）：先清掉 BOTHOUSE_DATA_DIR / CC_DATA_DIR / BOARD_DIR，HOME 放进 iso-check 的隔离目录")
    return path


def _default():
    preferred, legacy = Path.home() / ".bothouse", Path.home() / ".cc-connect"
    return legacy if not preferred.exists() and legacy.is_dir() else preferred


def data_dir():
    for key in ("BOTHOUSE_DATA_DIR", "GATE_SETUP_DIR", "CC_DATA_DIR"):
        if os.environ.get(key):
            return guard(Path(os.environ[key]).expanduser())
    return guard(_default())


def setup_dir():
    if os.environ.get("GATE_SETUP_DIR"):
        return guard(Path(os.environ["GATE_SETUP_DIR"]).expanduser())
    return data_dir()


# ── 桥的数据文件：Python 侧只在这里认文件名和格式（#2051 第 5 件）。写者见各函数说明，这里只读。 ──

def _toml_reader():
    """Return stdlib tomllib (3.11+) or vendored third_party/tomli (3.9/3.10), else raise ImportError."""
    try:
        import tomllib
        return tomllib
    except ImportError:
        pass
    cached = sys.modules.get("datadir_tomli")
    if cached is not None:
        return cached
    import importlib.util
    here = Path(__file__).resolve().parent
    cands = [
        here / "third_party" / "tomli",
        here.parent / "hooks" / "third_party" / "tomli",
        data_dir() / "hooks" / "third_party" / "tomli",
    ]
    for pkg in cands:
        init = pkg / "__init__.py"
        if init.is_file():
            spec = importlib.util.spec_from_file_location(
                "datadir_tomli", str(init), submodule_search_locations=[str(pkg)])
            mod = importlib.util.module_from_spec(spec)
            sys.modules[spec.name] = mod
            spec.loader.exec_module(mod)
            return mod
    raise ImportError("no tomllib or vendored third_party/tomli found")


def load_config(path=None):
    """config.toml（默认 setup_dir() 下那份）解析成 dict（写者：桥）；文件没有、坏了、或无 TOML 库都回 None，
    调用方按「没配」走默认（桥给角色会话设了 BOARD_DIR，老 Python 上用不到配置）。"""
    try:
        toml = _toml_reader()
        with open(path or setup_dir() / "config.toml", "rb") as f:
            return toml.load(f)
    except (ImportError, OSError, ValueError):
        return None


def projects(path=None):
    """config.toml 的 [[projects]] 列表；读不了回 []。"""
    p = (load_config(path) or {}).get("projects")
    return [x for x in p if isinstance(x, dict)] if isinstance(p, list) else []


def board_dir():
    """任务板目录：BOARD_DIR → config.toml 里第一处 team_status_dir（顶层的，或第一个设了它的 project）→ setup_dir()/team；
    结果过测试守卫。"""
    if os.environ.get("BOARD_DIR"):
        return guard(Path(os.environ["BOARD_DIR"]).expanduser())
    cfg = load_config() or {}
    for p in [cfg] + projects():
        d = str(p.get("team_status_dir") or "").strip() if isinstance(p, dict) else ""
        if d:
            return guard(Path(d).expanduser())
    return guard(setup_dir() / "team")


def read_json(name, default=None):
    """data_dir()/name 的 JSON；文件没有或坏了回 default。"""
    import json
    try:
        return json.loads((data_dir() / name).read_text(encoding="utf-8"))
    except (OSError, ValueError):
        return default


# Stat-keyed caches for isolation rules, team_workspaces.json, and board rows.
# Known boundary: replacing a file in-place with identical byte size while preserving mtime
# will not invalidate the stat stamp until mtime or size changes.
_cache_lock = threading.Lock()
_rules_cache = {}
_tw_cache = {}
_board_cache = {}


def _stat_stamp(path):
    try:
        st = Path(path).stat()
        return (True, st.st_mtime_ns, st.st_size)
    except OSError:
        return (False, 0, 0)


def _isolation_config_path():
    cfg_env = os.environ.get("CC_CONFIG_PATH", "").strip()
    if cfg_env:
        p = Path(cfg_env).expanduser()
        if (not _in_test() or _live_dir(p.resolve()) is None) and p.is_file():
            return p
    p = setup_dir() / "config.toml"
    return p if p.is_file() else None


def team_workspaces():
    """team_workspaces.json 整份（写者：桥 core/team_workspace*.go）；没有回 {}。"""
    p = data_dir() / "team_workspaces.json"
    key = (str(p), _stat_stamp(p))
    with _cache_lock:
        hit = _tw_cache.get(str(p))
        if hit is not None and hit[0] == key:
            return hit[1]
    st = read_json("team_workspaces.json", {})
    out = st if isinstance(st, dict) else {}
    with _cache_lock:
        _tw_cache[str(p)] = (key, out)
    return out


def workspace_keys():
    """桥记过的所有工作区频道 key：handoffs 的键，加各聊天频道 parents 里工作区的 <平台>:<id>。"""
    st = team_workspaces()
    out = set((st.get("handoffs") or {}).keys())
    for parent, rows in (st.get("parents") or {}).items():
        plat = str(parent).split(":", 1)[0]
        out |= {f"{plat}:{w.get('id')}" for w in rows or [] if isinstance(w, dict) and w.get("id")}
    return out


def lead():
    """lead.json（写者：桥 core/api_handoff.go writeLeadSelectionFile）：{lead, name, at, auto}；没有回 {}。"""
    st = read_json("lead.json", {})
    return st if isinstance(st, dict) else {}


def _iso_epoch(val):
    """ISO timestamp string or numeric seconds → float epoch seconds (None if invalid)."""
    if isinstance(val, (int, float)):
        return float(val)
    if not isinstance(val, str) or not val.strip():
        return None
    from datetime import datetime
    try:
        return datetime.fromisoformat(val.strip().replace("Z", "+00:00")).timestamp()
    except ValueError:
        return None


def norm_chat_key(key, default_platform=""):
    """Match the Go secretary board: unwrap relays and preserve the adapter's chat ID."""
    s = str(key or "").strip()
    if not s:
        return ""
    if s.startswith("relay:"):
        parts = s.split(":", 2)
        if len(parts) == 3 and parts[2]:
            s = parts[2]
    if ":" not in s and default_platform:
        s = f"{default_platform}:{s}"
    if ":" in s:
        parts = s.split(":", 3)
        platform, chat = parts[:2]
        if (platform == "qq" and chat == "g") or (platform == "dingtalk" and chat in ("g", "d")):
            # Older rows stored just the kind. Never infer the missing ID from sk or ch.
            if len(parts) < 3 or not parts[2]:
                return ""
            return f"qq:g:{parts[2]}" if platform == "qq" else f"dingtalk:{parts[2]}"
        # Non-shared QQ group sessions include a user ID. qq:<id> alone is a DM.
        if platform == "qq" and len(parts) == 3 and all(p.isascii() and p.isdecimal() for p in parts[1:]):
            return f"qq:g:{chat}"
        if platform and chat:
            return f"{platform}:{chat}"
        return ""
    return s


def _isolation_config_enabled(cfg_path=None):
    """Return True only when config.toml enables [channel_isolation], or exists and fails to parse (fail-safe)."""
    p = _isolation_config_path() if cfg_path is None else cfg_path
    if p is None:
        return False
    try:
        toml = _toml_reader()
        with open(p, "rb") as f:
            cfg = toml.load(f)
    except (ImportError, OSError, ValueError) as e:
        print(f"channel isolation: failed to parse {p} ({e}); treating isolation as enabled", file=sys.stderr)
        return True
    sec = cfg.get("channel_isolation")
    return isinstance(sec, dict) and sec.get("enabled") is True


def isolation_rules():
    """Read channel_isolation.json → {channel_key: set(deny_bots)} for non-empty deny_bots rules."""
    import json
    cfg_p = _isolation_config_path()
    env = os.environ.get("CC_CHANNEL_ISOLATION", "").strip()
    rules_p = Path(env).expanduser() if env else (data_dir() / "channel_isolation.json")
    cache_key = (
        str(cfg_p or ""),
        _stat_stamp(cfg_p) if cfg_p else (False, 0, 0),
        str(rules_p),
        _stat_stamp(rules_p),
    )
    with _cache_lock:
        hit = _rules_cache.get(str(rules_p))
        if hit is not None and hit[0] == cache_key:
            return hit[1]

    out = {}
    if _isolation_config_enabled(cfg_p):
        try:
            raw = json.loads(rules_p.read_text(encoding="utf-8"))
        except (OSError, ValueError):
            raw = None
        if not (isinstance(raw, dict) and raw.get("enabled") is False):
            chans = raw.get("channels") if isinstance(raw, dict) else None
            if isinstance(chans, dict):
                for ch, cfg in chans.items():
                    if not isinstance(cfg, dict):
                        continue
                    bots = {str(b).strip().removeprefix("dsh:") for b in (cfg.get("deny_bots") or []) if str(b).strip()}
                    if bots and str(ch).strip():
                        out[str(ch).strip()] = bots
    with _cache_lock:
        _rules_cache[str(rules_p)] = (cache_key, out)
    return out


def _bot_denied(bots, bot):
    b = str(bot or "").strip().removeprefix("dsh:")
    return bool(bots) and ("*" in bots or (bool(b) and b in bots))


def _bare_rule_match(k, rules):
    if k in rules:
        return k
    if ":" not in k and k:
        for rc in rules:
            if rc.split(":", 1)[-1] == k:
                return rc
    return None


def _read_board_rows():
    import json
    bd = board_dir()
    stamp = (_stat_stamp(bd / "board.jsonl"), _stat_stamp(bd / "board-done.jsonl"))
    with _cache_lock:
        hit = _board_cache.get(str(bd))
        if hit is not None and hit[0] == stamp:
            return hit[1]
    out = []
    for name in ("board.jsonl", "board-done.jsonl"):
        try:
            lines = (bd / name).read_text(encoding="utf-8", errors="ignore").splitlines()
        except OSError:
            continue
        for ln in lines:
            if not ln.strip():
                continue
            try:
                it = json.loads(ln)
            except ValueError:
                continue
            if isinstance(it, dict):
                out.append(it)
    with _cache_lock:
        _board_cache[str(bd)] = (stamp, out)
    return out


class ChannelIsolator:
    """Pre-loaded isolation rules, workspace bindings, and lazy board/session indexes for batch checks."""

    def __init__(self, rules=None, tw=None):
        self.rules = isolation_rules() if rules is None else rules
        self.tw = (team_workspaces() if self.rules else {}) if tw is None else tw
        self._board_markers = None
        self._iso_sids = {}

    def denied_chats(self, bot=""):
        if not self.rules:
            return set()
        if not bot:
            return set(self.rules.keys())
        return {ch for ch, bots in self.rules.items() if _bot_denied(bots, bot)}

    def denied_channel_ids(self, bot=""):
        return {ch.split(":", 1)[1] if ":" in ch else ch for ch in self.denied_chats(bot)}

    def isolated_chat_of(self, key, ts=None, bot=""):
        if not self.rules:
            return None
        k = norm_chat_key(key)
        direct = _bare_rule_match(k, self.rules)
        if direct:
            return direct if (not bot or _bot_denied(self.rules[direct], bot)) else None
        tw = self.tw
        if not tw or not k:
            return None
        t_ep = _iso_epoch(ts)
        rows = (tw.get("handoffs") or {}).get(k) or []
        if isinstance(rows, list) and rows:
            if t_ep is not None:
                for r in reversed(rows):
                    if not isinstance(r, dict):
                        continue
                    at_ep = _iso_epoch(r.get("at"))
                    cl_ep = _iso_epoch(r.get("closed"))
                    if at_ep is not None and t_ep + 1 >= at_ep and (cl_ep is None or t_ep <= cl_ep + 5):
                        ch = norm_chat_key(r.get("chat"))
                        m = _bare_rule_match(ch, self.rules)
                        if m and (not bot or _bot_denied(self.rules[m], bot)):
                            return m
                        return None
            else:
                for r in reversed(rows):
                    if not isinstance(r, dict) or r.get("closed"):
                        continue
                    ch = norm_chat_key(r.get("chat"))
                    m = _bare_rule_match(ch, self.rules)
                    if m and (not bot or _bot_denied(self.rules[m], bot)):
                        return m
                    return None
        if t_ep is None:
            ws_id = k.split(":", 1)[1] if ":" in k else k
            plat = k.split(":", 1)[0] if ":" in k else ""
            for pchat, items in (tw.get("parents") or {}).items():
                m = _bare_rule_match(norm_chat_key(pchat), self.rules)
                if not m:
                    continue
                if plat and ":" in pchat and pchat.split(":", 1)[0] != plat:
                    continue
                if any(isinstance(w, dict) and str(w.get("id") or "") == ws_id for w in (items or [])):
                    if not rows or norm_chat_key((rows[-1] or {}).get("chat")) == m and not (rows[-1] or {}).get("closed"):
                        return m if (not bot or _bot_denied(self.rules[m], bot)) else None
        return None

    def is_chat_denied(self, bot, key, ts=None):
        if not bot:
            return False
        return self.isolated_chat_of(key, ts=ts, bot=bot) is not None

    def is_item_denied(self, it, bot=""):
        if not self.rules:
            return False
        ch = item_owner_chat(it)
        m = _bare_rule_match(ch, self.rules) if ch else None
        if m:
            return True if not bot else _bot_denied(self.rules[m], bot)
        return False

    def _get_board_markers(self):
        if self._board_markers is None:
            markers = []
            for it in _read_board_rows():
                ch = item_owner_chat(it)
                m = _bare_rule_match(ch, self.rules) if ch else None
                if not m:
                    continue
                w = str(it.get("where") or "").strip()
                markers.append((m, it.get("id"), w, Path(w).name if w else ""))
            self._board_markers = markers
        return self._board_markers

    def isolated_handoff_markers(self, bot=""):
        bids, bases, paths = set(), set(), set()
        if not self.rules:
            return bids, bases, paths
        target_chats = self.denied_chats(bot)
        for m, bid, w, base in self._get_board_markers():
            if m not in target_chats:
                continue
            if bid is not None:
                bids.add(str(bid))
            if w:
                paths.add(w)
                bases.add(base)
        return bids, bases, paths

    def isolated_session_ids(self, bot=""):
        if not self.rules:
            return set()
        if bot in self._iso_sids:
            return set(self._iso_sids[bot])
        import json
        target_chats = self.denied_chats(bot)
        if not target_chats:
            self._iso_sids[bot] = set()
            return set()
        tw = self.tw
        sids = set()
        for tid, tinfo in (tw.get("tasks") or {}).items():
            if not isinstance(tinfo, dict):
                continue
            m = _bare_rule_match(norm_chat_key(tinfo.get("chat")), self.rules)
            if m and m in target_chats and tinfo.get("session"):
                sids.add(str(tinfo["session"]))
        ws_windows = {}
        ws_last_closed = {}
        for wkey, rows in (tw.get("handoffs") or {}).items():
            wins = []
            last_cl = 0.0
            for r in rows or []:
                if not isinstance(r, dict):
                    continue
                cl_ep = _iso_epoch(r.get("closed"))
                m = _bare_rule_match(norm_chat_key(r.get("chat")), self.rules)
                if m and m in target_chats:
                    at_ep = _iso_epoch(r.get("at"))
                    if at_ep is not None:
                        wins.append((at_ep, cl_ep))
                elif cl_ep is not None and cl_ep > last_cl:
                    last_cl = cl_ep
            if wins:
                ws_windows[wkey] = wins
                ws_last_closed[wkey] = last_cl
        sess_dir = data_dir() / "sessions"
        if sess_dir.is_dir():
            for p in sess_dir.glob("*.json"):
                try:
                    doc = json.loads(p.read_text(encoding="utf-8", errors="ignore"))
                except (OSError, ValueError):
                    continue
                sessions = doc.get("sessions") if isinstance(doc, dict) else None
                us = doc.get("user_sessions") if isinstance(doc, dict) else None
                if not isinstance(sessions, dict) or not isinstance(us, dict):
                    continue
                for sk, slist in us.items():
                    nk = norm_chat_key(sk)
                    m = _bare_rule_match(nk, self.rules)
                    is_direct = bool(m and m in target_chats)
                    wins = ws_windows.get(nk, [])
                    if not is_direct and not wins:
                        continue
                    sids_list = slist if isinstance(slist, list) else [slist]
                    has_open_win = any(cl is None for _, cl in wins)
                    for idx, sref in enumerate(sids_list):
                        sobj = sessions.get(sref) if isinstance(sref, str) else None
                        if not isinstance(sobj, dict):
                            continue
                        match_win = is_direct
                        if not match_win and wins:
                            up_ep = _iso_epoch(sobj.get("updated_at"))
                            cr_ep = _iso_epoch(sobj.get("created_at"))
                            for at_ep, cl_ep in wins:
                                if up_ep is not None and up_ep >= at_ep and (cl_ep is None or up_ep <= cl_ep + 5):
                                    match_win = True
                                    break
                            if not match_win and has_open_win and not str(sk).startswith("relay:") and idx == len(sids_list) - 1:
                                prev_cl = ws_last_closed.get(nk, 0.0)
                                if (up_ep is None or up_ep >= prev_cl - 5) and (cr_ep is None or cr_ep >= prev_cl - 5):
                                    match_win = True
                        if match_win:
                            if sobj.get("agent_session_id"):
                                sids.add(str(sobj["agent_session_id"]))
                            for old_id in (sobj.get("past_agent_session_ids") or []):
                                if old_id:
                                    sids.add(str(old_id))
        self._iso_sids[bot] = sids
        return set(sids)

    def matched_isolated_chats(self, text, bot=""):
        if not text or not self.rules:
            return []
        target_chats = self.denied_chats(bot) if bot else set(self.rules.keys())
        if not target_chats:
            return []
        matched = set()
        for ch in target_chats:
            cid = ch.split(":", 1)[1] if ":" in ch else ch
            if cid and cid in text:
                matched.add(ch)
        for m, _, w, base in self._get_board_markers():
            if m in target_chats and w and (w in text or base in text):
                matched.add(m)
        return sorted(matched)

    def is_text_isolated(self, text, bot=""):
        return bool(self.matched_isolated_chats(text, bot))


def isolator():
    """Load isolation rules and workspace state once for repeated checks."""
    return ChannelIsolator()


def isolated_chat_of(key, ts=None, bot=""):
    """Return isolated owner channel key if `key` directly matches or belongs to a workspace serving one (at `ts`), else None.
    When `bot` is non-empty, returns owner channel only if `bot` is denied by that channel's rule."""
    return isolator().isolated_chat_of(key, ts=ts, bot=bot)


def is_chat_denied(bot, key, ts=None):
    """True when `bot` is denied access to channel/workspace `key` (optionally at `ts`)."""
    return isolator().is_chat_denied(bot, key, ts=ts)


def denied_chats(bot=""):
    """Set of directly isolated channel keys (filtered to `bot` when non-empty)."""
    return isolator().denied_chats(bot)


def denied_channel_ids(bot=""):
    """Raw numeric/bare IDs of denied channels (filtered to `bot` when non-empty)."""
    return isolator().denied_channel_ids(bot)


def item_owner_chat(it):
    """Canonical owner chat key of a board record (chat field only, no sk/ch fallback)."""
    if not isinstance(it, dict):
        return ""
    return norm_chat_key(it.get("chat"), default_platform="discord")


def is_item_denied(it, bot=""):
    """True if a board item belongs to an isolated channel (and `bot` is denied when provided)."""
    return isolator().is_item_denied(it, bot)


def isolated_handoff_markers(bot=""):
    """Return (board_ids: set[str], where_basenames: set[str], where_paths: set[str]) for isolated channels."""
    return isolator().isolated_handoff_markers(bot)


def isolated_session_ids(bot=""):
    """Agent session IDs belonging to isolated channels directly or via pooled workspace handoff windows."""
    return isolator().isolated_session_ids(bot)


def matched_isolated_chats(text, bot=""):
    """Return sorted isolated channel keys referenced by `text` (via channel ID or isolated handoff markers)."""
    return isolator().matched_isolated_chats(text, bot)


def is_text_isolated(text, bot=""):
    """True if `text` references an isolated channel id or isolated handoff file."""
    return isolator().is_text_isolated(text, bot)

