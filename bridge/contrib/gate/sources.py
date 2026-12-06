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
            if q in _norm(r.get("text")):
                lo, hi = max(0, i - TURNS), min(len(recs), i + TURNS + 1)
                return [(_who(x), (x.get("ts") or "")[5:16].replace("T", " "), _clip(x.get("text"), quote if x is r else ""))
                        for x in recs[lo:hi]]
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
