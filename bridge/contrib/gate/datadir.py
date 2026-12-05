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
from pathlib import Path

_TEMP = tuple(str(Path(t).resolve()) for t in {tempfile.gettempdir(), "/tmp", "/private/tmp", "/var/folders", "/private/var/folders"} if os.path.isdir(t))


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

def load_config(path=None):
    """config.toml（默认 setup_dir() 下那份）解析成 dict（写者：桥）；文件没有、坏了、Python 没有 tomllib（3.10 及以下）都回 None，
    调用方按「没配」走默认（桥给角色会话设了 BOARD_DIR，老 Python 上用不到配置）。"""
    try:
        import tomllib
    except ImportError:
        return None
    try:
        with open(path or setup_dir() / "config.toml", "rb") as f:
            return tomllib.load(f)
    except (OSError, ValueError):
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


def team_workspaces():
    """team_workspaces.json 整份（写者：桥 core/team_workspace*.go）；没有回 {}。"""
    st = read_json("team_workspaces.json", {})
    return st if isinstance(st, dict) else {}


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
    """Normalize session key: unwrap relay:<bot>:... and strip user/thread suffixes to <platform>:<chat>."""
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
        parts = s.split(":", 2)
        if len(parts) >= 2 and parts[0] and parts[1]:
            return f"{parts[0]}:{parts[1]}"
        return ""
    return s


def _isolation_config_enabled():
    """Return True only when config.toml enables [channel_isolation], or exists and fails to parse (fail-safe)."""
    candidates = []
    cfg_env = os.environ.get("CC_CONFIG_PATH", "").strip()
    if cfg_env:
        p = Path(cfg_env).expanduser()
        if not _in_test() or _live_dir(p.resolve()) is None:
            candidates.append(p)
    candidates.append(setup_dir() / "config.toml")
    for p in candidates:
        if not p.is_file():
            continue
        try:
            import tomllib
            with open(p, "rb") as f:
                cfg = tomllib.load(f)
        except (ImportError, OSError, ValueError) as e:
            print(f"channel isolation: failed to parse {p} ({e}); treating isolation as enabled", file=sys.stderr)
            return True
        sec = cfg.get("channel_isolation")
        return isinstance(sec, dict) and sec.get("enabled") is True
    return False


def isolation_rules():
    """Read channel_isolation.json → {channel_key: set(deny_bots)} for non-empty deny_bots rules."""
    import json
    if not _isolation_config_enabled():
        return {}
    env = os.environ.get("CC_CHANNEL_ISOLATION", "").strip()
    path = Path(env).expanduser() if env else (data_dir() / "channel_isolation.json")
    try:
        raw = json.loads(path.read_text(encoding="utf-8"))
    except (OSError, ValueError):
        return {}
    if isinstance(raw, dict) and raw.get("enabled") is False:
        return {}
    chans = raw.get("channels") if isinstance(raw, dict) else None
    if not isinstance(chans, dict):
        return {}
    out = {}
    for ch, cfg in chans.items():
        if not isinstance(cfg, dict):
            continue
        bots = {str(b).strip().removeprefix("dsh:") for b in (cfg.get("deny_bots") or []) if str(b).strip()}
        if bots and str(ch).strip():
            out[str(ch).strip()] = bots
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


def isolated_chat_of(key, ts=None, bot=""):
    """Return isolated owner channel key if `key` directly matches or belongs to a workspace serving one (at `ts`), else None.
    When `bot` is non-empty, returns owner channel only if `bot` is denied by that channel's rule."""
    rules = isolation_rules()
    if not rules:
        return None
    k = norm_chat_key(key)
    direct = _bare_rule_match(k, rules)
    if direct:
        return direct if (not bot or _bot_denied(rules[direct], bot)) else None
    tw = team_workspaces()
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
                    m = _bare_rule_match(ch, rules)
                    if m and (not bot or _bot_denied(rules[m], bot)):
                        return m
                    return None
        else:
            for r in reversed(rows):
                if not isinstance(r, dict) or r.get("closed"):
                    continue
                ch = norm_chat_key(r.get("chat"))
                m = _bare_rule_match(ch, rules)
                if m and (not bot or _bot_denied(rules[m], bot)):
                    return m
                return None
    if t_ep is None:
        ws_id = k.split(":", 1)[1] if ":" in k else k
        plat = k.split(":", 1)[0] if ":" in k else ""
        for pchat, items in (tw.get("parents") or {}).items():
            m = _bare_rule_match(norm_chat_key(pchat), rules)
            if not m:
                continue
            if plat and ":" in pchat and pchat.split(":", 1)[0] != plat:
                continue
            if any(isinstance(w, dict) and str(w.get("id") or "") == ws_id for w in (items or [])):
                # Only treat as active parent isolation if workspace isn't currently closed & reassigned away
                if not rows or norm_chat_key((rows[-1] or {}).get("chat")) == m and not (rows[-1] or {}).get("closed"):
                    return m if (not bot or _bot_denied(rules[m], bot)) else None
    return None


def is_chat_denied(bot, key, ts=None):
    """True when `bot` is denied access to channel/workspace `key` (optionally at `ts`)."""
    if not bot:
        return False
    return isolated_chat_of(key, ts=ts, bot=bot) is not None


def denied_chats(bot=""):
    """Set of directly isolated channel keys (filtered to `bot` when non-empty)."""
    rules = isolation_rules()
    if not bot:
        return set(rules.keys())
    return {ch for ch, bots in rules.items() if _bot_denied(bots, bot)}


def denied_channel_ids(bot=""):
    """Raw numeric/bare IDs of denied channels (filtered to `bot` when non-empty)."""
    return {ch.split(":", 1)[1] if ":" in ch else ch for ch in denied_chats(bot)}


def _read_board_rows():
    import json
    bd = board_dir()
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
    return out


def item_owner_chat(it):
    """Canonical owner chat key of a board record (chat field only, no sk/ch fallback)."""
    if not isinstance(it, dict):
        return ""
    return norm_chat_key(it.get("chat"), default_platform="discord")


def is_item_denied(it, bot=""):
    """True if a board item belongs to an isolated channel (and `bot` is denied when provided)."""
    rules = isolation_rules()
    if not rules:
        return False
    ch = item_owner_chat(it)
    m = _bare_rule_match(ch, rules) if ch else None
    if m:
        return True if not bot else _bot_denied(rules[m], bot)
    return False


def isolated_handoff_markers(bot=""):
    """Return (board_ids: set[str], where_basenames: set[str], where_paths: set[str]) for isolated channels."""
    bids, bases, paths = set(), set(), set()
    rules = isolation_rules()
    if not rules:
        return bids, bases, paths
    for it in _read_board_rows():
        if not is_item_denied(it, bot):
            continue
        if it.get("id") is not None:
            bids.add(str(it["id"]))
        w = str(it.get("where") or "").strip()
        if w:
            paths.add(w)
            bases.add(Path(w).name)
    return bids, bases, paths


def isolated_session_ids(bot=""):
    """Agent session IDs belonging to isolated channels directly or via pooled workspace handoff windows."""
    import json
    rules = isolation_rules()
    if not rules:
        return set()
    target_chats = denied_chats(bot)
    if not target_chats:
        return set()
    tw = team_workspaces()
    sids = set()
    # 1. Explicit task→session mappings from team_workspaces.json
    for tid, tinfo in (tw.get("tasks") or {}).items():
        if not isinstance(tinfo, dict):
            continue
        m = _bare_rule_match(norm_chat_key(tinfo.get("chat")), rules)
        if m and m in target_chats and tinfo.get("session"):
            sids.add(str(tinfo["session"]))
    # 2. Pooled workspace handoff windows for isolated chats
    ws_windows = {}
    ws_last_closed = {}
    for wkey, rows in (tw.get("handoffs") or {}).items():
        wins = []
        last_cl = 0.0
        for r in rows or []:
            if not isinstance(r, dict):
                continue
            cl_ep = _iso_epoch(r.get("closed"))
            m = _bare_rule_match(norm_chat_key(r.get("chat")), rules)
            if m and m in target_chats:
                at_ep = _iso_epoch(r.get("at"))
                if at_ep is not None:
                    wins.append((at_ep, cl_ep))
            elif cl_ep is not None and cl_ep > last_cl:
                last_cl = cl_ep
        if wins:
            ws_windows[wkey] = wins
            ws_last_closed[wkey] = last_cl
    # 3. Scan bridge session stores (data_dir()/sessions/*.json)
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
                m = _bare_rule_match(nk, rules)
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
    return sids


def matched_isolated_chats(text, bot=""):
    """Return sorted isolated channel keys referenced by `text` (via channel ID or isolated handoff markers)."""
    if not text:
        return []
    rules = isolation_rules()
    if not rules:
        return []
    target_chats = denied_chats(bot) if bot else set(rules.keys())
    if not target_chats:
        return []
    matched = set()
    for ch in target_chats:
        cid = ch.split(":", 1)[1] if ":" in ch else ch
        if cid and cid in text:
            matched.add(ch)
    for it in _read_board_rows():
        ch = item_owner_chat(it)
        m = _bare_rule_match(ch, rules) if ch else None
        if not m or m not in target_chats:
            continue
        w = str(it.get("where") or "").strip()
        if w and (w in text or Path(w).name in text):
            matched.add(m)
    return sorted(matched)


def is_text_isolated(text, bot=""):
    """True if `text` references an isolated channel id or isolated handoff file."""
    return bool(matched_isolated_chats(text, bot))

