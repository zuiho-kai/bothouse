"""记忆推送附原对话（#2423 方案第 2 条，默认开，不要模型）：推送命中的 wiki 行带着出处引文时，把引文所在那几条原对话一起推。

为什么：#2423 LoCoMo 错题里约四成五是「找到了那条记忆，但它被提炼成一句话后丢了细节」；小批 233 题给作答模型附上记忆引用的
原对话，严格 62.7%→78.1%（~/work/locomo-2409/plan-2423.md，做法照 PowerContext --answer-source-content）。

出处怎么认（不另加编号，wiki 行里本来就有，ingest.py 写入时核过逐字引文）：
  sid8「原话」                     会话记录里的会话（ingest.py HAND_CITE；前面可带 MM-DD 或 YYYY-MM-DD）
  MM-DD HH:MM #频道「原话」        频道消息（ingest.py CHAT_CITE；私聊·、云端· 同）
会话记录 = sessionlog.py 的存储（AGENT_SESSIONS_DIR，默认 ~/.local/share/agent-sessions）：
  <runtime>/native/<会话 id>.jsonl、<runtime>/bridge/<sid8>-<频道>.jsonl，一行一条 {"ts", "dir", "kind", "text", "speaker", "role"}。
找到含引文的那条记录，取它前后各 TURNS 条消息，每条最多 TURN_CHARS 字。
找不到（没引文、记录删了、在别的机器上）：这行照旧只推一句，不报错。

关掉：GATE_SOURCES=off（bothouse 配置 [gate] sources = false 时桥传）。
"""
import json, os, re
from pathlib import Path

ON = os.environ.get("GATE_SOURCES", "").strip().lower() not in ("off", "0", "false")
STORE = Path(os.path.expanduser(os.environ.get("AGENT_SESSIONS_DIR") or "~/.local/share/agent-sessions"))  # 同 sessionlog.store()
ROWS = 3  # 来源：#2428 LoCoMo 小批实测（~/work/locomo-2409/plan-2428.md「附原对话调参」）
TURNS = 2  # 来源：同上
TURN_CHARS = 200  # 来源：沿用 ctxsvc.INLINE_CHARS（正文不超过 200 字原样给）

HAND_CITE = re.compile(r"(?<![0-9a-f])(?:(?:\d{4}-)?(?P<day>\d{2}-\d{2})[ \t]+)?(?P<sid>[0-9a-f]{8})「(?P<quote>[^」]+)」")  # 同 ingest.py
CHAT_CITE = re.compile(r"\b(?P<day>\d\d-\d\d) \d\d:\d\d (?P<chan>(?:#|私聊·|云端·)[^「\n]*)「(?P<quote>[^」]+)」")  # 同 ingest.py
_SPACE = re.compile(r"\s+")


def _norm(t):
    return _SPACE.sub("", t or "")


def cites(line):
    """[(sid8 或 None, MM-DD 或 None, 引文)]，按在行里出现的顺序。"""
    out = [(m.start(), None, m.group("day"), m.group("quote")) for m in CHAT_CITE.finditer(line)]
    out += [(m.start(), m.group("sid"), m.group("day"), m.group("quote")) for m in HAND_CITE.finditer(line)]
    return [x[1:] for x in sorted(out)]


# 桥和 Claude Code 往会话记录里塞的系统块，不是人说的话（#2442：附的原对话里混进 <task-notification>、「队友状态」）。
# 整条都不是人说的（Claude Code 自己注入的）：同 hooks/lessons.py _NOT_USER_HEAD / _NOT_USER_ANY
NOT_SAID_HEAD = ("<task-notification>", "<command-name>", "<command-message>", "<local-command-",
                 "Stop hook feedback", "This session is being continued from a previous conversation")
NOT_SAID_ANY = ("[SYSTEM NOTIFICATION - NOT USER INPUT]", "<task-notification>")
# 桥每轮发给角色的消息 = 前面一串附带块（身份段、规矩、wiki 推荐、队友状态、交接、频道补漏）+ 这条消息本身。
# 这条消息本身从最后一个「这轮的消息」小标题后开始（桥 core 的 gate.go / backfill.go 写的，同 llmwiki/ingest.py speakers 认的那些）；
# 没有这类小标题的，从 [bothouse sender_id=…] 那行后面开始，再去掉「（…）」开头的附带块（到空行为止）和交接块。
LATEST_HEAD = re.compile(r"(?m)^（(?:最新，回这条|之前没回复的消息|定时任务，回这条|只 @ 了你|以下是补充信息)[^）\n]{0,80}）[ \t]*$")
SENDER_LINE = re.compile(r"(?m)^\[bothouse sender_id=[^\n]*\][ \t]*$")
CURRENT_LINE = re.compile(r"(?m)^\[Current request and context\][ \t]*$")  # 旧版桥（10 月）的消息起点
# 有这些段就是桥发的整包（同 ingest.py BRIDGE_PREAMBLE 的开头；旧版桥前面还有进度频道、cc-connect 说明）
PREAMBLE = re.compile(r"(?m)^(?:\[(?:Task lifecycle|Bridge identity — current responder|Public progress channel|Task progress journal)\]"
                      r"|Before answering, follow these project-level instructions)")
SCHEDULED = "[系统定时消息，不是用户发的。"  # 桥给定时、看门消息加的尾注：整条是系统发的
NOTE_LINE = re.compile(r"(?m)^（(?:用户这条明确 @ 了你|队友 [^ ）]{1,20} 报错了)[^\n]*）[ \t]*\n?")  # 桥在消息前加的一行提示（同 ingest.py）
SIDE_BLOCK = re.compile(r"(?ms)^（(?:队友状态|可能相关的 wiki|你的记忆 wiki 目录页|我的小日子|频道里你上次看到|本频道进展总结)[^\n]*\n.*?(?:^[ \t]*$|\Z)")
HANDOFF = re.compile(r"(?ms)^（新会话。.*^（交接结束）[ \t]*$")


def said(r):
    """这条记录里人真说的话：发出去的原样；发进来的去掉桥和 Claude Code 加的系统块，整条都是系统块的回 ""。"""
    t = r.get("text") or ""
    if r.get("dir") != "in":
        return t
    head = re.sub(r"^\s*(<system-reminder>\s*)?", "", t[:300])
    if head.startswith(NOT_SAID_HEAD) or any(m in t[:300] for m in NOT_SAID_ANY) or SCHEDULED in t:
        return ""
    last = None
    for last in LATEST_HEAD.finditer(t):
        pass
    if last:
        t = t[last.end():]
    else:
        m = SENDER_LINE.search(t) or CURRENT_LINE.search(t)
        if m:
            t = t[m.end():]
        elif PREAMBLE.search(t[:3000]):  # 桥发的整包却找不到消息从哪开始：分不清，整条不要
            return ""
        t = SIDE_BLOCK.sub("", HANDOFF.sub("", t))
    return NOTE_LINE.sub("", t).strip()


def _records(path):
    recs = []
    try:
        with open(path, encoding="utf-8", errors="ignore") as f:
            for line in f:
                try:
                    d = json.loads(line)
                except ValueError:
                    continue
                if isinstance(d, dict) and d.get("kind", "message") == "message" and d.get("dir") in ("in", "out") \
                        and (d.get("text") or "").strip():
                    recs.append(d)
    except OSError:
        return []
    if path.parent.name == "bridge":  # 同 sessionlog.in_time_order：桥的钩子异步写，按时间排
        recs.sort(key=lambda r: r.get("ts") or "")
    return recs


def _candidates(sid, day):
    """可能含这条引文的会话记录文件。sid8 = 会话文件名前 8 位（sessionlog.bridge_path「hex first: the wiki cites sessions by sid8」）；
    频道引文没有 sid8：桥记的各频道文件里，那天之后还写过的。"""
    if not STORE.is_dir():
        return []
    if sid:
        return sorted(STORE.glob(f"*/native/{sid}*.jsonl")) + sorted(STORE.glob(f"*/bridge/{sid}-*.jsonl"))
    return sorted(STORE.glob("*/bridge/*.jsonl"), key=lambda p: -p.stat().st_mtime)


def _who(r):
    """说话人：发进来的是记录里的 speaker（桥记的频道消息），没有就是用户；发出去的是这个角色自己（role）。"""
    if r.get("dir") == "out":
        return str(r.get("role") or "助手")
    return str(r.get("speaker") or "用户")


def _clip(text, quote=""):
    t = " ".join((text or "").split())
    if len(t) <= TURN_CHARS:
        return t
    i = t.find(quote) if quote else -1
    if i < 0:
        return t[:TURN_CHARS] + "…"
    a = max(0, i - TURN_CHARS // 3)
    return ("…" if a else "") + t[a:a + TURN_CHARS] + "…"


def window(sid, day, quote):
    """含引文那条消息和前后各 TURNS 条：[(说话人, 时间, 文字)]；找不到 []。"""
    q = _norm(quote)
    if len(q) < 4:  # 同 ingest.py：引文至少四个字才算能定位
        return []
    for path in _candidates(sid, day):
        recs = _records(path)
        for i, r in enumerate(recs):
            if day and not sid and day != (r.get("ts") or "")[5:10]:
                continue  # 频道引文按日子先筛（ts 是 UTC，跨零点的漏掉就漏掉，不猜时区）
            if q in _norm(r.get("text")) and q in _norm(said(r)):  # 引文只在系统块里（交接、频道补漏的抄件）的不算
                # 前后各取 TURNS 条人说的话：整条是系统块的跳过（#2442）。只清洗用到的几条，不整文件清（整文件清慢三倍）
                before, after = [], []
                for j in range(i - 1, -1, -1):
                    if len(before) >= TURNS:
                        break
                    t = said(recs[j])
                    if t:
                        before.insert(0, (recs[j], t))
                for j in range(i + 1, len(recs)):
                    if len(after) >= TURNS:
                        break
                    t = said(recs[j])
                    if t:
                        after.append((recs[j], t))
                return [(_who(x), (x.get("ts") or "")[5:16].replace("T", " "), _clip(t, quote if x is r else ""))
                        for x, t in before + [(r, said(r))] + after]
    return []


def for_line(line):
    """这行 wiki 的原对话，拼成一段接在推送行后面；没有出处或找不到 ""。"""
    if not ON:
        return ""
    for sid, day, quote in cites(line):
        try:
            got = window(sid, day, quote)
        except Exception:
            got = []
        if got:
            when = got[0][1]
            return f"（原对话{' ' + when if when else ''}：" + " ／ ".join(f"{who}：{text}" for who, _, text in got) + "）"
    return ""
