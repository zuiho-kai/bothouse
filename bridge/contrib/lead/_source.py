#!/usr/bin/env python3
"""聊天频道讨论原文的导出：ws-handoff 交活时附全文（append_source），续派（ws-handoff --resume）和转话（ws-forward）
时只追加上次导出之后新说的（append_new），转给工作区的话先列用户新原话、主角色写的那句标「只作参考」（relay_text）。
来源：用户 11-21「把我们原文给他，让他自己判断」、11-23「原话转发我们这段聊天记录就行，不要加任何东西」；11-24 批的改法
「交工作区就把整段讨论原样给，我不写目标、范围、词义和做法」「你后面再纠正时，只把你的新原话追加给工作区，我的话照样只作参考」。
11-24 回放后再改：讨论原文里主角色的话只留她问用户的问句，她每条的全文另存 <交接>.主角色的话.md（见 _LEAD_ASK 上面的说明）。
导出出任何错都只是少这一段，不拦交活、不拦转话。"""
import json, os, re
from pathlib import Path

import _bridge
import _handoff_rules

QUOTE_SEC = next(c for c in _handoff_rules.load()["checks"] if c["id"] == "sections")["names"][0]  # 原话节的节名，从规则读
LEAD_SAYS = "主角色的话（只作参考）"
_LEAD_WHO = "主角色（只作参考）"  # 主角色说的话的署名：.主角色的话.md 和 11-24 前导出的 .原话.md 里用
# 11-24 回放：主角色一条里先提议做法再问两个问题，用户只答了问题，工作区把提议写成「做完」。标「只作参考」挡不住，
# 因为用户没反对，模型当成默认同意。所以讨论原文里主角色的话只留她问用户的问句（看得懂用户在答什么），
# 全文另存 <交接>.主角色的话.md，用户的话明显指着她某条说时才去查。用户和队友的话不动。
_LEAD_ASK = "主角色（程序只留了她问用户的问句）"
_LEAD_CUT = "（她这条其余是提议和说明，程序没放进来）"
_LEAD_NONE = "（她这条没有问用户的问句，是提议或说明，程序没放进来）"
_LEAD_NOTE = "# 这些是她自己的提议、打算和说明，不是用户定的。用户明说同意的那部分才算定；用户只答了她的问句、没提到的部分不算同意。\n\n"
_SENT_END = re.compile(r"(?:[。！？]|[!?.](?=\s|$)(?<!\d\.))+[”」』）)]*")  # 句子到哪结束；「1. 」这种编号不算

SOURCE = "原话出处（程序附）"
_STAMP = re.compile(r"(\d{1,2})-(\d{1,2})\s+(\d{1,2}):(\d)([\dxX])")


_CARRYOVER_LINE = re.compile(r"^\s*[-*•]?\s*历史沿用")


def _window_start(text):
    """时间窗起点：用户原话那节里最早的「MM-DD HH:MM」（10:2x 按 10:20）往前 10 分钟；没有或早于 3 天前，取交活前 3 小时。
    原话节找法和交活检查、交回骨架同一个（_handoff_rules._sections，几级标题都认）：原先只认「## 用户原话」，
    写成「# 用户原话」的交接时间窗一律退成交活前 3 小时，11-25 停活通知那件因此漏了用户 01:08「通过更多状态去管理」（#2089）。
    跳过「历史沿用」引用行，避免旧任务时间戳把整频道的导出窗拉长。"""
    import datetime as dt
    now = dt.datetime.now().astimezone()
    lines = [l for seg in _handoff_rules._sections(text.splitlines(), QUOTE_SEC, _handoff_rules.load().get("lead", ""))
             for l in seg if not _CARRYOVER_LINE.match(l)]
    body = "\n".join(lines)
    got = []
    for m in _STAMP.finditer(body):
        mo, d, h, t, u = m.groups()
        try:
            got.append(now.replace(month=int(mo), day=int(d), hour=int(h), minute=int(t) * 10 + (0 if u in "xX" else int(u)),
                                   second=0, microsecond=0))
        except ValueError:
            continue
    got = [g for g in got if now - dt.timedelta(days=3) <= g <= now]
    return (min(got) - dt.timedelta(minutes=10)) if got else now - dt.timedelta(hours=3)


_HDR = re.compile(r'\[bothouse sender_id=(\S+) sender_name="([^"]*)"')
_CTX_HEAD = "（频道里你上次看到之后的消息"
_CTX_LINE = re.compile(r"^\[(\d{1,2}):(\d{2})，[^\]\n]*\] ([^:\n]+?): ", re.M)
_INSERTED = re.compile(r"^\[回复 ([^：\]]+)：(.*)\] ↪ 已插入$", re.S)
_LATEST = re.compile(r"（最新，回这条）\n(?:（用户这条[^\n]*）\n)?")
_TASK_FACT = re.compile(r"^\[任务帖事实，由桥提供\].*?\[/任务帖事实\]\s*", re.S)
_REPLYING = re.compile(r"^\[replying to [^\]]*\]\n", re.S)
_SYS_TAIL = re.compile(r"\n\n\[系统定时消息[^\n]*$", re.S)
_BOT_SENDERS = {"timer", "handoff", "relay", "system"}
_BOT_PREFIX = re.compile(r"^【([^】\n]{1,32})】")
_BOT_STANCE = re.compile(r"^【[^】\n]{1,32}】【(?:接|问|退|升)】")


def reply_parts(text):
    """拆开桥的回复引文和正文；引文可含嵌套方括号。截断引文仍沿用旧匹配。"""
    if not text.startswith(("[replying to ", "[回复 ")):
        return "", text
    depth = 0
    for i, char in enumerate(text):
        if char == "[":
            depth += 1
        elif char == "]":
            depth -= 1
            if depth == 0:
                return text[:i + 1], text[i + 1:].lstrip()
    # 来源：频道历史与 ref.Short 按字符截断引文，可能留下未闭合的内部方括号。
    for ending in ("（你自己的上一条，已在上文）]", "…]"):
        at = text.find(ending)
        if at >= 0:
            end = at + len(ending)
            return text[:end], text[end:].lstrip()
    old = _REPLYING.match(text)
    return (old.group().rstrip(), text[old.end():]) if old else ("", text)


def latest_parts(body):
    """读取桥发送者头或群聊署名，不根据邻居或正文相似度猜发言人。"""
    marker = _LATEST.search(body)
    if not marker:
        return None, "", ""
    tail = _SYS_TAIL.sub("", _TASK_FACT.sub("", body[marker.end():])).strip()
    # 最贴近这条话的头算数：重启后补送的一条外面还包着 timer 的头（core/restart_drain.go heldWithSender）
    heads = list(_HDR.finditer(body[:marker.start()]))
    header = heads[-1] if heads else None
    who = header.group(2) if header else None
    # 来源：core/engine_bind.go senderText 只为群聊真人添加「名字：」前缀。
    label = re.match(r"([^：\n\[]+)：", tail) if "[Chat identity: type=group " in body[:marker.start()] else None
    if label and (not who or who == label.group(1)):
        who, tail = label.group(1), tail[label.end():]
    quoted, text = reply_parts(tail)
    return who, quoted, text.strip()


def _leading_bot(text):
    """桥在转发或跨成员消息开头加的「【成员名】」前缀：命中的是队友或标准表态前缀时返回成员名。"""
    s = (text or "").lstrip()
    m = _BOT_PREFIX.match(s)
    if not m:
        return None
    name = m.group(1).strip()
    if _teammate(name) or _BOT_STANCE.match(s):
        return name
    return None


HELD_HEAD = "（桥重启前发来、等重启后处理的消息，按顺序，一并处理）"  # core/restart_drain.go buildHeldTurnPrompt


def _held_items(body):
    """桥重启后一次送来的几条扣下的消息（HELD_HEAD 后面「\n\n1. 」「\n\n2. 」…）拆成每条原文；不是这种包装返回 None。
    每条自己带发言人头（core/restart_drain.go heldWithSender，#2505）；整条的头是 timer，不是发的人。"""
    at = body.find(HELD_HEAD)
    if at < 0:
        return None
    rest, items, i = body[at + len(HELD_HEAD):], [], 1
    starts = []
    pos = 0
    while True:
        cands = [rest.find(f"\n\n{i}. {k}", pos) for k in ("[bothouse sender_id=", _CTX_HEAD, "")]
        hit = next((c for c in cands if c >= 0), -1)
        if hit < 0:
            break
        starts.append((hit, hit + len(f"\n\n{i}. ")))
        pos, i = hit + 1, i + 1
    for k, (_, s) in enumerate(starts):
        items.append(rest[s:starts[k + 1][0] if k + 1 < len(starts) else len(rest)].strip())
    return items or None


def _split_bridge(body, when):
    """桥包好的一条用户消息拆成频道里的每句话：[(时刻, 谁, 原文)]。谁 = None 表示最新那条没有结构化署名。
    没 @ 到主角色的话在「频道里你上次看到之后的消息」那段（行头「[时:分，…] 名字: 」），主角色做事时插进来的在
    「[回复 名字：原文] ↪ 已插入」，最新一条在「（最新，回这条）」之后。没有这些包装就返回 []（由调用方原样留一条）。"""
    import datetime as dt
    held = _held_items(body)
    if held is not None:  # 重启后一起送来的几条：每条单独拆，第一条的「最新」不吞掉后面几条（#2505）
        out = []
        for item in held:
            parts = _split_bridge(item, when)
            if not parts:  # 没有频道包装的一条：发言人看它自己的头
                h = _HDR.match(item)
                parts = [(when, h.group(2) if h else None, (item[h.end():] if h else item).strip())]
            out += parts
        return out
    out = []
    lm = _LATEST.search(body)
    ctx_at = body.find(_CTX_HEAD)
    if ctx_at >= 0:
        ctx = body[ctx_at:lm.start() if lm and lm.start() > ctx_at else len(body)]
        ctx = ctx.split("\n", 1)[1] if "\n" in ctx else ""
        hits = list(_CTX_LINE.finditer(ctx))
        for i, h in enumerate(hits):
            seg = ctx[h.end():hits[i + 1].start() if i + 1 < len(hits) else len(ctx)].split("\n\n（", 1)[0].strip()
            who = h.group(3).strip()
            try:
                t = when.replace(hour=int(h.group(1)), minute=int(h.group(2)), second=0, microsecond=0)
            except ValueError:
                t = when
            if t > when:
                t -= dt.timedelta(days=1)
            if who.startswith("Claude橘") or "你这个账号" in who:
                im = _INSERTED.match(seg)
                if im:
                    out.append((t, im.group(1), im.group(2).strip()))
                continue  # 主角色自己账号发的（定时任务输出等），不是讨论
            out.append((t, who, seg))
    if lm:
        who, _, text = latest_parts(body)
        out.append((when, who, text))
    elif body.lstrip().startswith("[任务帖事实，由桥提供]"):
        stripped = reply_parts(_TASK_FACT.sub("", body.lstrip()))[1].strip()
        if stripped:  # 桥写明了「任务帖里的真人回话」（core/team_task_forum_inbound.go）
            out.append((when, "用户", stripped))
    return out


def _jsonl_text(content):
    if isinstance(content, str):
        return content
    return "\n".join(b.get("text", "") for b in content or [] if isinstance(b, dict) and b.get("type") == "text")


def _unique_senders(pairs):
    """正文 → 唯一发言人：同一正文出现多个不同发言人时放弃补名，避免把真人的话归给机器人后过滤掉。"""
    by_text = {}
    for text, who in pairs:
        if text and who:
            by_text.setdefault(text, set()).add(who)
    return {text: next(iter(speakers)) for text, speakers in by_text.items() if len(speakers) == 1}


def _transcript_names(agent_ids, start):
    """主角色的 Claude 会话记录（~/.claude/projects/*/<id>.jsonl）里，每条最新消息的原文 → 发言人（sender_name）。
    桥的记录里最新那条不带名字，靠这里补；不是 Claude 的主角色找不到就只写「用户」。"""
    import datetime as dt
    pairs = []
    for aid in dict.fromkeys(agent_ids):
        for f in sorted(Path.home().glob(f".claude/projects/*/{aid}.jsonl")):
            for line in open(f, encoding="utf-8"):
                try:
                    o = json.loads(line)
                except ValueError:
                    continue
                if o.get("type") != "user" or not o.get("timestamp"):
                    continue
                text = _jsonl_text((o.get("message") or {}).get("content"))
                m = _HDR.search(text)
                if not m or m.group(1) in _BOT_SENDERS:
                    continue
                when = dt.datetime.fromisoformat(o["timestamp"].replace("Z", "+00:00")).astimezone()
                if when < start:
                    continue
                _, _, own = latest_parts(text[m.end():])
                if own:
                    pairs.append((own, m.group(2)))
    return _unique_senders(pairs)


def _channel_senders(chat, project):
    """非 Claude 会话没有本地 transcript 时，从运行中的桥 socket 取最近消息发言人；不可用时静默返回空。"""
    try:
        import _team
        if not chat or ":" not in chat or not _team.api_socket().exists():
            return {}
        msgs = _team.channel_history(chat, project) or []
    except Exception:  # noqa: BLE001
        return {}
    pairs = []
    for m in msgs:
        if not isinstance(m, dict):
            continue
        c = (m.get("content") or "").strip()
        author = (m.get("author_name") or "").strip()
        if not c or not author:
            continue
        who = f"{author}（bot）" if (m.get("is_bot") or m.get("is_self")) and "（bot）" not in author else author
        pairs.append((c, who))
    return _unique_senders(pairs)


def _discussion(msgs, agent_ids, start, extra_names=None, *, per_message=False, message_names=None):
    """桥的记录 [(时刻 iso, role, content)] → 讨论原文 [(时刻 iso, 谁, 原文)]：用户消息拆成每句并标发言人，
    主角色的话标「只作参考」，同一句只留一次；同一分钟里按出现先后（频道旧消息只记到分钟）。"""
    import datetime as dt
    try:
        names = {**(extra_names or {}), **_transcript_names(agent_ids, start)}
    except Exception:  # noqa: BLE001  补名字失败不影响导出
        names = dict(extra_names or {})
    out, seen = [], set()

    def add(ts, who, text):
        key = (ts[:16], who, text) if per_message else (who, text)
        if text and key not in seen:
            seen.add(key)
            out.append((ts, len(out), who, text))

    for ts, role, c in msgs:
        if role == "assistant":
            if c.strip().upper() != "NO_REPLY":  # 没发出去的不算讨论
                add(ts, _LEAD_WHO, re.sub(r"\n*NO_REPLY\s*$", "", c.strip(), flags=re.I))
            continue
        system = "[系统定时消息，不是用户发的" in c and not _LATEST.search(c)  # 定时任务、工作区交回：只留它前面那段频道旧消息
        try:
            when = dt.datetime.fromisoformat(ts.replace("Z", "+00:00")).astimezone()
        except ValueError:
            when = None
        parts = _split_bridge(c, when) if when else []
        if not parts:
            if not system:
                add(ts, "用户和队友", c.strip())
            continue
        for t, who, text in parts:
            if t >= start:
                resolved = who or (message_names or {}).get((t.isoformat(), text)) or names.get(text)
                if not resolved:  # 认不出是谁：不当用户原话（#2505，队友的话被兜底标成「用户」进了交接顶部）
                    bot = _leading_bot(text) or (_BOT_PREFIX.match(text.lstrip()) or [None, None])[1]
                    resolved = f"{bot}（bot）" if bot else UNKNOWN_WHO
                add(t.isoformat(), resolved, text)
    out.sort(key=lambda x: (x[0][:16], x[1]))
    return [(ts, who, text) for ts, _, who, text in out]

def dump_path(path):
    """交接文件 → 它的讨论原文文件（<交接>.原话.md）。"""
    return Path(path).with_suffix("").as_posix() + ".原话.md"


def lead_path(path):
    """交接文件 → 主角色每条话的全文（<交接>.主角色的话.md）。"""
    return Path(path).with_suffix("").as_posix() + ".主角色的话.md"


def session_history(chat, project, start=None):
    """读取这个项目在聊天频道的原始会话消息，不把时间窗当任务边界。
    记录在 sessions/<项目>_*.json 旁的 .history/<会话 id>.jsonl（core/session_history.go），旧桥内嵌在 json 的 history 也读。"""
    data = Path(os.environ.get("CC_DATA_DIR") or Path.home() / ".bothouse")
    msgs, agent_ids = [], []
    for f in sorted((data / "sessions").glob(f"{project}_*.json")):
        d = json.loads(f.read_text(encoding="utf-8"))
        sids = (d.get("user_sessions") or {}).get(chat) or []
        for sid in sids:
            s = (d.get("sessions") or {}).get(sid) or {}
            if s.get("agent_session_id"):
                agent_ids.append(s["agent_session_id"])
            name = "".join(c if c.isascii() and (c.isalnum() or c in "-_") else "_" for c in sid) or "_"
            hist = list(s.get("history") or [])
            hf = f.parent / (f.name.removesuffix(".json") + ".history") / (name + ".jsonl")  # core/session_history.go
            if hf.is_file():
                for ln in hf.read_text(encoding="utf-8").splitlines():
                    try:
                        hist.append(json.loads(ln))
                    except ValueError:
                        continue
            for m in hist:
                if not isinstance(m, dict):
                    continue
                ts = m.get("timestamp") or ""
                if ts and (start is None or ts >= start.isoformat()):
                    msgs.append((ts, m.get("role") or "?", m.get("content") or ""))
    msgs.sort(key=lambda m: m[0])  # 只按时间；同一时刻保持记录里的先后（不按 role 字母排）
    return msgs, agent_ids


def _history(chat, project, start):
    """桥的会话记录 → 时间窗内讨论原文及主角色的 agent 会话 id。"""
    msgs, agent_ids = session_history(chat, project, start)
    return _discussion(msgs, agent_ids, start, _channel_senders(chat, project)), agent_ids


def _entries(msgs):
    return "".join(f"### {ts[5:16].replace('T', ' ')} {who}\n{c}\n\n" for ts, who, c in msgs)


def _lead_asks(text):
    """主角色一条话里问用户的问句：以问号结尾的句子，按原来的行留；代码块里的不看。没有就返回空串。"""
    keep, fence = [], False
    for line in (text or "").splitlines():
        if line.lstrip().startswith("```"):
            fence = not fence
            continue
        if fence:
            continue
        at, hit = 0, []
        for m in _SENT_END.finditer(line):
            sent, at = line[at:m.end()], m.end()
            if "？" in m.group(0) or "?" in m.group(0):
                hit.append(sent)
        if hit:
            keep.append("".join(hit).strip())
    return "\n".join(keep)


def _lead_out(msgs):
    """讨论 [(时刻, 谁, 原文)] 拆成两份：给工作区看的（主角色的话只留问句，别人的话原样）和主角色每条的全文。"""
    shown, full = [], []
    for ts, who, c in msgs:
        if who != _LEAD_WHO:
            shown.append((ts, who, c))
            continue
        full.append((ts, who, c))
        asks = _lead_asks(c)
        shown.append((ts, _LEAD_ASK, _LEAD_NONE if not asks else asks if _norm(asks) == _norm(c) else asks + "\n" + _LEAD_CUT))
    return shown, full


def _write_dump(path, chat, start, msgs):
    """写 <交接>.原话.md（主角色的话只留问句）和 <交接>.主角色的话.md（她每条全文）。返回 (.原话.md 路径, 条数)。
    .原话.md 第二行的说明会随开工提示整份附上，工作区先读到它。"""
    shown, full = _lead_out(msgs)
    dump = dump_path(path)
    with open(dump, "w", encoding="utf-8") as fh:
        fh.write(f"# 聊天频道 {chat} 讨论原文（{start:%m-%d %H:%M} 到交活，{len(shown)} 条）\n"
                 "# 程序从桥的会话记录导出，按时间。每条标了是谁说的。用户的话全文原样，是准绳；队友的话是意见。"
                 "主角色的话只留了她问用户的问句，方便看懂用户在答什么；她的提议、打算和说明没放进来，"
                 "用户没明说同意的做法都不算定了，用户答了她的问句不等于同意她别的话。"
                 f"用户的话明显指着她某条说（「做」「可以」「就这个」）时，才去 {lead_path(path)} 查那一条全文。"
                 "交接里没有主角色的概括，做什么照用户原话自己判断。\n\n" + _entries(shown))
    with open(lead_path(path), "w", encoding="utf-8") as fh:
        fh.write(f"# 聊天频道 {chat} 里主角色说的每条话全文（{start:%m-%d %H:%M} 到交活，{len(full)} 条，程序导出）\n"
                 + _LEAD_NOTE + _entries(full))
    return dump, len(shown)


def append_source(path, chat, project=None, *, start=None):
    """给交接追加「原话出处」节：聊天频道 id、交活人的会话记录、时间窗，并把时间窗里这个聊天频道的原始对话
    （来自桥的会话记录，见 _history）导出到 <交接>.原话.md：用户和队友的话按时间原样，主角色的话只留问句，她的全文另存
    <交接>.主角色的话.md（_write_dump）。
    已有就不再加；出任何错只返回 None，不拦交活。来源：用户 11-01「工作区…他也可以看我们的会话原话啊，解决人类之间这种传递有损的问题」；
    11-21「你把整个讨论内容给他」「我是说之后给工作区都要这样做」（此前只读内嵌 history，桥挪到 .history/ 后导出一直是 0 条）。"""
    try:
        text = Path(path).read_text(encoding="utf-8")
        if SOURCE in text or ":" not in (chat or ""):
            return None
        project = project or os.environ.get("CC_PROJECT", "")
        start = start or _window_start(text)
        msgs, agent_ids = _history(chat, project, start)
        dump, _ = _write_dump(path, chat, start, msgs)
        tr = ""
        if agent_ids:
            hits = sorted(Path.home().glob(f".claude/projects/*/{agent_ids[-1]}.jsonl"))
            tr = str(hits[0]) if hits else ""
        lines = [f"## {SOURCE}",
                 f"（交活时程序附：做什么照这里的原始对话定，用户的话是准绳；交接里「{LEAD_SAYS}」那节是主角色自己的理解，和原话冲突时信原话）",
                 f"- 聊天频道：{chat}",
                 f"- 时间窗：{start:%m-%d %H:%M} 到交活",
                 f"- 讨论原文：{dump}（{len(msgs)} 条，按时间；用户的话全文原样，主角色的话只留了她问用户的问句）",
                 f"- 主角色的话全文：{lead_path(path)}（她的提议和说明，用户没明说同意的不算定；用户的话明显指着她某条说时才查）",
                 f"- 读原话：sed -n '1,400p' '{dump}'"]
        if tr:
            lines.append(f"- 主角色交活时的会话记录：{tr}")
        lines.append(f"- 时间窗外再找：{Path(__file__).resolve().parent / 'chanlog'} <关键词> --since {start:%m-%d} --full")
        with open(path, "a", encoding="utf-8") as fh:
            fh.write(("" if text.endswith("\n") else "\n") + "\n" + "\n".join(lines) + "\n")
        return dump
    except Exception:  # noqa: BLE001
        return None


# 讨论原文里哪些条是用户说的：不是主角色、不是队友 bot（名字带「（bot）」）、不是没拆开的整段（「用户和队友」，
# 分不清谁说的），也不是整句括号的系统占位（如「（附了 1 个图片/文件…）」）。
UNKNOWN_WHO = "来源不明（程序没认出是谁发的，不算用户原话）"
_NOT_USER = ("主角色", "（bot）", "(bot)", "（你这个账号", "用户和队友", "来源不明")
_PLACEHOLDER = re.compile(r"[（(][^\n]*[）)]")
_BARE_MENTION = re.compile(r"<@!?\d+>")
_SELF_SUFFIX = ("(你)", "（你）")
_ENTRY = re.compile(r"### (\d\d-\d\d \d\d:\d\d) (.+)")
_AUTO_HANDOFF = "handoff-auto-"


def _teammate(who):
    """名字是团队文件里的队友或主角色：频道旧消息里队友有时不带「（bot）」后缀。"""
    try:
        import _team, lead
        if _team._load() is None:  # 没有团队文件不拿示例团队认人
            return False
        w = re.sub(r"\s*[（(][^）)]*[）)]\s*$", "", (who or "").strip()).strip()
        return bool(w) and lead.resolve(w) is not None
    except Exception:  # noqa: BLE001  认不出就照旧按名字标记判
        return False


def _bare_mention(s):
    """只把平台 mention token 或「@已知成员名」（可带 (你)/（你））且无其余正文的整句当成纯点名。"""
    if _BARE_MENTION.fullmatch(s):
        return True
    if not s.startswith("@") or len(s) <= 1 or s[1].isspace():
        return False
    has_self = s.endswith(_SELF_SUFFIX)
    name = s[1:-3].strip() if has_self else s[1:]
    if not name or re.search(r"[（()）]", name):
        return False
    if _teammate(name):
        return True
    if has_self and re.fullmatch(r"[^\s(（]+", name):
        try:
            import _team
            if _team._load() is None:
                return True
        except Exception:  # noqa: BLE001
            return True
    return False


def is_user(who, text):
    w = (who or "").strip()
    s = (text or "").strip()
    if not s or w in _BOT_SENDERS or any(k in w for k in _NOT_USER):
        return False
    if _PLACEHOLDER.fullmatch(s) or _bare_mention(s) or s.startswith("[任务帖事实，由桥提供]"):
        return False
    if _teammate(w):
        return False
    if w in ("", "用户") and _leading_bot(s):
        return False
    return True


def read_dump(dump, appended_only=False):
    """<交接>.原话.md → [(「MM-DD HH:MM」, 谁, 原文)]；读不到返回 []。
    appended_only=True 时只读「# 追加：」之后（续派/转话补导的）条目，跳过建活时全频道初始导出。"""
    try:
        lines = Path(dump).read_text(encoding="utf-8").splitlines()
    except OSError:
        return []
    out, cur, in_appended = [], None, not appended_only
    for ln in lines:
        m = _ENTRY.fullmatch(ln)
        if m or ln.startswith("# 追加："):
            if cur and in_appended:
                out.append((cur[0], cur[1], "\n".join(cur[2]).strip()))
            if ln.startswith("# 追加："):
                in_appended = True
            cur = (m.group(1), m.group(2), []) if (m and in_appended) else None
        elif cur:
            cur[2].append(ln)
    if cur and in_appended:
        out.append((cur[0], cur[1], "\n".join(cur[2]).strip()))
    return out


def _norm(t):
    return re.sub(r"\s+", "", t)


_QUOTE_BRACKET_WHO = re.compile(r"^\[([^\]]+)\]")
_QUOTE_LEAD_TS = re.compile(
    r"^(?:更早\s+)?(?:(?:\d{2,4}-)?\d{1,2}-\d{1,2}(?:\s+\d{1,2}:[\dxX]{2}(?:[:：]\d{2})?(?:[–—-]\d{1,2}:[\dxX]{2})?)?"
    r"|\d{1,2}:[\dxX]{2}(?:[:：]\d{2})?(?:[–—-]\d{1,2}:[\dxX]{2})?)\s*"
)
_QUOTE_DATE_TAIL = re.compile(
    r"(?:^|\s+)(?:(?:\d{2,4}-)?\d{1,2}-\d{1,2}(?:\s+\d{1,2}:[\dxX]{2}(?:[:：]\d{2})?(?:[–—-]\d{1,2}:[\dxX]{2})?)?"
    r"|\d{1,2}:[\dxX]{2}(?:[:：]\d{2})?(?:[–—-]\d{1,2}:[\dxX]{2})?|上午|下午|晚上|原样)+\s*$"
)
_QUOTE_LEAD_ROLE = re.compile(r"^(?:(?:本轮|现任|上任|时任|当时)\s*)?主角色")
_QUOTE_PAREN_REL = re.compile(r"^(?:回复|对(?=\S))|(?:转述|转达)")
_NON_USER_LABELS = {"队友", "机器人", "用户和队友", "不是用户说的"}


def _is_non_user_who(who):
    """单个署名主体是否属于队友、bot 或主角色。"""
    w = (who or "").strip()
    if not w:
        return False
    return (
        w.lower() == "bot"
        or w in _NON_USER_LABELS
        or "（你这个账号" in w
        or bool(_QUOTE_LEAD_ROLE.match(w))
        or _teammate(w)
    )


def _split_quote_prefix(prefix):
    """条目前缀去掉开头/结尾时间戳后，拆成 (署名主体, 顶层括号列表)。"""
    s = _QUOTE_LEAD_TS.sub("", (prefix or "").strip()).strip()
    head, groups, depth, start = [], [], 0, -1
    for i, ch in enumerate(s):
        if ch in "（(":
            if depth == 0:
                start = i + 1
            depth += 1
        elif ch in "）)" and depth > 0:
            depth -= 1
            if depth == 0:
                groups.append(s[start:i].strip())
                start = -1
        elif depth == 0 and not groups:
            head.append(ch)
    if depth > 0 and start >= 0:
        groups.append(s[start:].strip())
    subj = _QUOTE_DATE_TAIL.sub("", "".join(head).strip()).strip()
    return subj, groups


def _split_paren_segs(group):
    """按顶层分隔符拆括号说明，保留嵌套括号整体（如「回复 helper (bot)」）。"""
    segs, buf, depth = [], [], 0
    for ch in group:
        if ch in "（(":
            depth += 1
            buf.append(ch)
        elif ch in "）)" and depth > 0:
            depth -= 1
            buf.append(ch)
        elif depth == 0 and ch in "，,、；;":
            seg = "".join(buf).strip()
            if seg:
                segs.append(seg)
            buf = []
        else:
            buf.append(ch)
    tail = "".join(buf).strip()
    if tail:
        segs.append(tail)
    return segs


def _is_non_user_subject(subj, groups):
    """只把署名主体或直接标在主体上的标签判为非用户；括号里的回复/对/转述不参与排除。"""
    if _is_non_user_who(subj):
        return True
    is_user_head = subj.startswith("用户") and not subj.startswith("用户和队友")
    for group in groups:
        for seg in _split_paren_segs(group):
            if _QUOTE_PAREN_REL.search(seg):
                continue
            cand = _QUOTE_DATE_TAIL.sub("", seg).strip()
            if cand.lower() == "bot":
                return True
            if is_user_head:
                continue
            if _is_non_user_who(cand):
                return True
    return False


def _quote_colon_prefix(s):
    """条目前到顶层冒号前的署名/说明串；先遇到正文引号或没有顶层冒号返回 None。"""
    depth = 0
    for i, ch in enumerate(s):
        if ch in "（([":
            depth += 1
        elif ch in "）)]":
            depth = max(0, depth - 1)
        elif depth == 0:
            if ch in ("「", "“"):
                return None
            if ch in (":", "："):
                if s[i:i + 3] == "://":
                    continue
                if i > 0 and s[i - 1].isdigit() and i + 1 < len(s) and (
                    s[i + 1].isdigit() or (s[i + 1] in "xX" and i + 2 < len(s) and s[i + 2] in "xX")
                ):
                    continue
                return s[:i].strip()
    return None


def _quote_is_user(item):
    """手写交接「用户原话」一条是否属于用户：按条目前的署名主体排除队友、bot 与主角色。"""
    s = re.sub(r"^\d+[.)、]\s*", "", (item or "").strip()).strip()
    if not s or _leading_bot(s):
        return False
    bm = _QUOTE_BRACKET_WHO.match(s)
    if bm:
        tag = bm.group(1).strip()
        if not tag.startswith(("回复 ", "replying to ", "任务帖事实")):
            subj, groups = _split_quote_prefix(tag)
            if _is_non_user_subject(subj, groups):
                return False
    prefix = _quote_colon_prefix(s)
    if prefix:
        subj, groups = _split_quote_prefix(prefix)
        if _is_non_user_subject(subj, groups):
            return False
    return True


def _handoff_quote_items(path):
    """从交接正文「用户原话」节提取本活用户条目列表：(过滤后条目, 节内是否存在非空原话行)。"""
    try:
        notes = Path(path).read_text(encoding="utf-8")
    except OSError:
        return [], False
    lead = _handoff_rules.load().get("lead", "")
    items, had_raw, pending = [], False, None  # pending = (indent, text, has_children)
    for seg in _handoff_rules._sections(notes.splitlines(), QUOTE_SEC, lead):
        for ln in seg[1:]:
            raw = ln.strip()
            indent = len(ln) - len(ln.lstrip())
            item = raw.lstrip(lead + "•").strip()
            if not item:
                continue
            had_raw = True
            if pending is not None and indent > pending[0] and raw.startswith(("-", "*", "•")):
                pending = (pending[0], pending[1], True)
                if _quote_is_user(pending[1]) and _quote_is_user(item):
                    items.append(item)
                continue
            if pending is not None:
                _, p_text, _ = pending
                pending = None
                if not raw.startswith(("-", "*", "•")):
                    merged = p_text + item
                    if _quote_is_user(merged):
                        items.append(merged)
                    continue
            if item.endswith((":", "：")) and "「" not in item:
                pending = (indent, item, False)
                continue
            if _quote_is_user(item):
                items.append(item)
        if pending is not None:
            if not pending[2] and _quote_is_user(pending[1]):
                items.append(pending[1])
            pending = None
    return items, had_raw


def _handoff_quotes(path):
    """从交接正文「用户原话」节提取本活条目列表；将独立的「发言人：」前置行与紧随其后的原话行合并。"""
    return _handoff_quote_items(path)[0]


_AUTO_SPEAKER = re.compile(r"^(.+?)（(\d{2}-\d{2} \d{2}:\d{2})，原样）：$")
AUTO_BODY = "<!-- message-body -->"


def _auto_quotes(path):
    """自动交接的署名行标记消息边界；保留整条多行正文。"""
    try:
        text = Path(path).read_text(encoding="utf-8")
    except OSError:
        return []
    out = []
    for seg in _handoff_rules._sections(text.splitlines(), QUOTE_SEC, _handoff_rules.load().get("lead", "")):
        current, body, quoted = None, [], False
        for line in seg[1:] + [""]:
            speaker = _AUTO_SPEAKER.fullmatch(line)
            if speaker:
                if current and is_user(current[0], "\n".join(body).strip()):
                    out.append((current[1], "\n".join(body).strip()))
                current, body, quoted = speaker.groups(), [], False
            elif current and line == AUTO_BODY and not body:
                quoted = True
            elif current:
                body.append(line[2:] if quoted and line.startswith("> ") else line)
        if current and is_user(current[0], "\n".join(body).strip()):
            out.append((current[1], "\n".join(body).strip()))
    return out


def user_words(path, include_appended=True):
    """这件活里用户说过的每句话 [(时刻或 ""，原文)]。
    显式交接（非手写为空、非自动一句话交活）只认交接「用户原话」节自身条目（加上可选的续派追加），
    自动交接同样只认选中的整条消息；读不到原话时才回退讨论原文。"""
    own_items, had_raw = _handoff_quote_items(path)
    is_auto = Path(path).name.startswith(_AUTO_HANDOFF)
    auto_items = _auto_quotes(path) if is_auto else []
    out, seen = [], []
    if auto_items or (not is_auto and had_raw):
        for when, item in auto_items if is_auto else [("", item) for item in own_items]:
            n = _norm(item)
            if n not in seen:
                seen.append(n)
                out.append((when, item))
        if include_appended:
            for when, who, text in read_dump(dump_path(path), appended_only=True):
                # 新原话已被 promote 提到「用户原话」节顶上（条目带时间和标记）：按包含认同一句，不列两遍
                if is_user(who, text) and not any(_norm(text) in s for s in seen):
                    seen.append(_norm(text))
                    out.append((when, text))
        return out
    for when, who, text in read_dump(dump_path(path)):
        if is_user(who, text) and _norm(text) not in seen:
            seen.append(_norm(text))
            out.append((when, text))
    for item in own_items:
        said = [_norm(q) for q in re.findall(r"「([^」]+)」", item)] or [_norm(item)]
        if all(any(q in s or s in q for s in seen) for q in said):
            continue  # 讨论原文里已有这句
        seen.append(_norm(item))
        out.append(("", item))
    return out


GOAL_CHANGED = "> ⚠️ 用户后来又说了话"
_OLD_MARKS = ("> ⚠️ 目标已被用户新原话改动", GOAL_CHANGED)  # 旧交接里的标记行，改写时认出来换掉
_NEW_TAG = "后来又说，和前面各句一起算"


def promote(path, rows):
    """用户新说的话 [(「MM-DD HH:MM」, 原文, 来源频道或 "")] 按时间接进交接「用户原话」节末尾，
    并在标题下写一行「用户后来又说了话」，说明节里每句都有效、合起来读（#2505）：接手的人先读顶部，原先新话只挂在文末「转交结果」，
    标题里的旧目标照旧被执行（#2294：14:17「差不多就测一下」进了文末，工作区照旧跑全库三小时，#2303）。
    已在节里的不重复插。返回插了几条；出错返回 0，不拦转话。"""
    try:
        f = Path(path)
        lines = f.read_text(encoding="utf-8").splitlines()
        # 节名要整行对上：标题里写着「用户原话」四个字的不算（#2505：17:59 那句插到了标题和原话节之间）
        at = next((i for i, l in enumerate(lines) if _handoff_rules._head(l) and l.lstrip("#").strip() == QUOTE_SEC), None)
        if at is None:
            return 0
        end = next((j for j in range(at + 1, len(lines)) if _handoff_rules._head(lines[j])), len(lines))
        sec = _norm("\n".join(lines[at:end]))
        auto = any(l == AUTO_BODY or _AUTO_SPEAKER.fullmatch(l) for l in lines[at + 1:end])
        add = []
        for when, text, where in rows:
            text = (text or "").strip()
            # 短答复（「可以」「走 B」）常是前面某句里的几个字：整句在引号里才算已有，不能当成说过
            if not text or (_norm(text) in sec if len(_norm(text)) >= 4 else f"「{_norm(text)}」" in sec):
                continue
            sec += _norm(text)
            src = f"，别的频道 {where}" if where else ""
            if auto:  # 自动交接按署名行认边界（_auto_quotes）：署名照它的格式，标记放名字后
                add.append([f"用户·{_NEW_TAG}{src}（{when}，原样）：", AUTO_BODY, *("> " + t for t in text.splitlines()), ""])
            else:
                add.append([f"- {when}（{_NEW_TAG}{src}）「{text}」"])
        if not add:
            return 0
        # 按时间接在节末尾（#2505：原先新话插最上面、标「照新原话做」，工作区只追最新一句，前面说的范围和限制全丢了）
        body = [l for blk in add for l in blk]
        pos = end
        while pos > at + 1 and not lines[pos - 1].strip():
            pos -= 1
        lines[pos:pos] = ([""] if auto and lines[pos - 1].strip() else []) + body
        newest = max([w for w, _, _ in rows if w] or ["?"])
        mark = (f"{GOAL_CHANGED}（最近一次 {newest}）：「用户原话」节里每一句都还有效，合起来读成一个目标。"
                f"后说的只改它明说到的那一点；前面说过的范围、限制、方向，没被明说收回就照旧。")
        old = next((i for i, l in enumerate(lines) if l.startswith(_OLD_MARKS)), None)
        if old is not None:
            lines[old] = mark
        else:
            title = next((i for i, l in enumerate(lines) if _handoff_rules._head(l)), None)
            ins = title + 1 if title is not None and title < at else 0
            lines[ins:ins] = ["", mark] if ins else [mark, ""]
        tmp = f.with_name(f".{f.name}.promote.tmp")
        tmp.write_text("\n".join(lines) + "\n", encoding="utf-8")
        os.replace(tmp, f)
        return len(add)
    except Exception:  # noqa: BLE001
        return 0


OTHER_CHAT_WINDOW = 30 * 60  # 别的频道往回找这么久的用户话


def _caller_chat(owner):
    """跑命令的聊天频道（CC_SESSION_KEY 的 <平台>:<id>），跟这件活归属的频道不同才返回。"""
    sk = _bridge.session_key()
    c = ":".join(sk.split(":", 2)[:2]) if ":" in sk else ""
    return c if c and c.split(":")[-1] != (owner or "").split(":")[-1] else ""


def _plain(t):
    return re.sub(r"[\W_]+", "", t or "").lower()


def cited(text, cite):
    """用户这句是不是转话里引了的（「…」里一段去标点后至少 4 个字、和这句互相包含）。
    用户 12-03 17:47「是我在任何的频道说，然后会更新新的东西到工作区，这个是a+b因素，单纯别的频道说，然后没对工作有任何新需求，就不用管」：
    频道里说的不一定是这件活，转话的人引了它，才算这件活的新要求。"""
    try:
        import _said
        own = _plain(_said.own_words(text) or text)
    except Exception:  # noqa: BLE001
        own = _plain(text)
    if len(own) < 4:
        return False
    for q in re.findall(r"「([^」]+)」", cite or ""):
        q = _plain(q)
        if len(q) >= 4 and (q in own or own in q):
            return True
    return False


def append_new(path, chat, project=None, cite=""):
    """续派、转话时：聊天频道里上次导出之后新说的话追加进 <交接>.原话.md，返回其中用户说的 [(「MM-DD HH:MM」, 谁, 原文)]。
    上次导出到哪 = 原话文件的修改时间；没有原话文件（旧交接、当时没导成）就不导。出任何错返回 []，不拦续派和转话。
    主角色的新话照样只留问句进 .原话.md，全文追加到 <交接>.主角色的话.md。"""
    try:
        import datetime as dt
        dump = Path(dump_path(path))
        if not dump.is_file() or ":" not in (chat or ""):
            return []
        start = dt.datetime.fromtimestamp(dump.stat().st_mtime).astimezone()
        msgs, _ = _history(chat, project or os.environ.get("CC_PROJECT", ""), start)
        mine = Path(lead_path(path))
        old = {(who, _norm(text)) for _, who, text in read_dump(dump) + read_dump(mine)}  # 主角色的话按全文对，全文在她那份里
        msgs = [m for m in msgs if (m[1], _norm(m[2])) not in old]
        other = _caller_chat(chat)
        said_other = []
        if other and cite:  # 别的频道说到这件活、由那边的主角色转过来：转话引了的那几句用户原话一起导进来（#2303）
            o_start = max(start, dt.datetime.now().astimezone() - dt.timedelta(seconds=OTHER_CHAT_WINDOW))
            o_msgs, _ = _history(other, project or os.environ.get("CC_PROJECT", ""), o_start)
            hit = [m for m in o_msgs if is_user(m[1], m[2]) and (m[1], _norm(m[2])) not in old and cited(m[2], cite)]
            if hit:
                said_other = [(ts[5:16].replace("T", " "), who, text) for ts, who, text in hit]
                with open(dump, "a", encoding="utf-8") as fh:
                    fh.write(f"# 追加：别的频道 {other} 里用户说到这件活（主角色从那边转来，程序导出）\n\n" + _entries(hit))
        if not msgs:
            if said_other:
                import _said
                _said.add_rows(path, [t for _, _, t in said_other])
                promote(path, [(w, t, other) for w, _, t in said_other])
            return said_other
        msgs, full = _lead_out(msgs)
        if full:
            head = "" if mine.is_file() else f"# 聊天频道 {chat} 里主角色说的每条话全文（程序导出）\n" + _LEAD_NOTE  # 改法前交的旧交接没有这份
            with open(mine, "a", encoding="utf-8") as fh:
                fh.write(head + _entries(full))
        with open(dump, "a", encoding="utf-8") as fh:
            fh.write(f"# 追加：{start:%m-%d %H:%M} 之后聊天频道里新说的（{len(msgs)} 条，程序导出；主角色的话照样只留问句）\n\n" + _entries(msgs))
        said = [(ts[5:16].replace("T", " "), who, text) for ts, who, text in msgs if is_user(who, text)]
        import _said  # 用户新说的话追加成用户原话清单的新行（_said.add_rows；交接没有清单就不加）
        _said.add_rows(path, [t for _, _, t in said + said_other])
        # 顶部原话节 + 目标已改标记：只提转话引了的（频道里别的话题不算这件活的新要求，用户 17:47）
        promote(path, [(w, t, "") for w, _, t in said if cited(t, cite)] + [(w, t, other) for w, _, t in said_other])
        return said + said_other
    except Exception:  # noqa: BLE001
        return []


# 用户原话原样转给工作区时的开头（th say / th again --user）：不是主角色的转述，不标「只作参考」
USER_REPLY = "打断：按新要求做。用户在聊天频道回复这件活："
USER_ANSWER = "用户在聊天频道答复了这件活的提问（原话）："
BRIDGE_RAW = (USER_REPLY, USER_ANSWER)


def relay_text(fresh, said):
    """转给工作区的一段话：先列聊天频道里用户新说的原话（append_new 的结果，是准绳），主角色写的那句标「只作参考」排后面。
    said 是桥原样转来的用户原话（BRIDGE_RAW）时照原样，不标参考，也不把同一句再列一遍。"""
    said = (said or "").strip()
    raw = said.startswith(BRIDGE_RAW)
    rows = [f"- {when} {who}：「{text}」" for when, who, text in fresh if not (raw and _norm(text) in _norm(said))]
    out = []
    if rows:
        out.append("用户新原话（程序从聊天频道原样导出，是准绳）：\n" + "\n".join(rows))
    if said:
        out.append(said if raw else f"{LEAD_SAYS}：{said}")
    return "\n".join(out)
