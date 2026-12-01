#!/usr/bin/env python3
"""用户原话清单：一件活从派出到收口一张清单，在交接「交回骨架」的「用户原话逐条：」下，每行一句用户原话。
来源：用户 12-01 16:25「把那个原画做成产品，就是以后打回也就是在原画后面加」。12-01 论坛样板：清单里混进了主角色被引用的话
（回复框里引的那段被拆成几十行），用户点名的三问埋在一行长话里；第六版把第五版已有的三问改丢、行上照写「做到」；
打回里夹着原话没有的新要求（「另：查投票为什么这样」）。

- rows(path)：清单该有的行，只取用户自己说的部分：回复时桥带上的「[回复 某某：…]」那段是被回复的人的话，不进行。
- add_rows(path, texts)：用户后来新说的话（续派、转话时补导的）追加成新行。
- hang(text, path)：打回挂行。打回理由按 ①②、换行、「另：」这类切成几段，每段都要引出清单里某一行的原话（「…」，或写「第N行」），
  挂不上的段落不发、报出来；挂上了就写到那一行下面「  - 打回 MM-DD HH:MM：…」，下一轮交回那一行不能再答无关。
- 交回检查在桥本体（core/team/said_rows.go）：每行都要答，答做到要带证据。
这里出任何读写错只返回空，不拦交活和转话（检查在桥里）。"""
import datetime as dt
import re
from pathlib import Path

import _source

LIST = "用户原话逐条："
ROW = re.compile(r"^\s*-\s*「(.*?)」(?:〔[^〕]*〕)?\s*——\s*(.*)$")
BOUNCE = re.compile(r"^\s+-\s*打回")
BLANK = "—— （待填：做到没有、证据；和这件活无关写「无关」）"
# 回复别人时桥在用户原话前带的那段（core 的 replyQuote：「[回复 某某：…] 」，英文界面「[replying to 某某: …] 」）
_REPLY = re.compile(r"^\s*\[(?:回复|replying to)\s")
_SPEAKER = re.compile(r"^\s*[-*•]?\s*[^「」\[\]\s：:]{1,24}（[^）]*原样）[：:]\s*")
# 打回理由里新起一段的地方：换行、圈号、「另：」「另外」「此外」「顺便」「还有」
_ITEM = re.compile(r"\n+|(?=[①②③④⑤⑥⑦⑧⑨⑩])|(?=(?:另[：:]|另外|此外|顺便|还有[，,：:]))")
_HEAD = re.compile(r"^\s*打回\s*[：:]?\s*")
_NTH = re.compile(r"第\s*(\d+)\s*行")
_QUOTED = re.compile(r"「([^」]*)」|“([^”]*)”|『([^』]*)』")
MIN_QUOTE = 4  # 沿用 _bounce.MIN_QUOTE：引的原话去标点后至少几个字才算挂上（「做」「视频」这种短词哪行都有）


def norm(s):
    return re.sub(r"[\W_]+", "", s or "").lower()


def own_words(text):
    """去掉回复引用「[回复 某某：…] 」，只留用户自己说的；没有收尾的引用（被截断）返回 ""。"""
    s = (text or "").strip()
    if not _REPLY.match(s):
        return s
    cut = s.find("…]")
    end = cut + 2 if cut >= 0 else s.rfind("]") + 1
    return s[end:].strip() if end > 0 else ""


def rows(path):
    """这件活的清单行（用户自己的话，去重，按交接原话节的顺序）。交接原话节里一条消息常被拆成几行、混着被引用的主角色的话：
    每行先在讨论原文里找它属于哪条用户消息，整条消息取用户自己说的那部分；找不到才用这行本身。"""
    try:
        items = _source.user_words(path, include_appended=False)
        msgs = [t for _, who, t in _source.read_dump(_source.dump_path(path)) if _source.is_user(who, t)]
    except Exception:  # noqa: BLE001
        return []
    full = [(norm(m), norm(own_words(m)), own_words(m)) for m in msgs]
    out, seen = [], set()
    for _, item in items:
        body = _SPEAKER.sub("", " ".join(item.split()))
        mine, n = own_words(body), norm(body)
        hit = next((o for fn, on, o in full if on and on == norm(mine)), None)
        if hit is None and len(n) >= MIN_QUOTE:
            hit = next((o for fn, on, o in full if n in fn), None)
        if hit is None and n and any(n in fn and n not in on for fn, on, _ in full):
            continue  # 这行是用户回复时引的别人的话（「现象**」这种被拆出来的片段），不是用户说的
        text = " ".join((hit if hit is not None else mine).split())
        if norm(text) and norm(text) not in seen:
            seen.add(norm(text))
            out.append(text)
    return out


def lines(texts):
    return [f"- 「{t}」{BLANK}" for t in texts]


def checklist(path):
    """交接里现有的清单：[(行号, 原话, [挂着的打回])]；没有清单返回 []。"""
    try:
        text = Path(path).read_text(encoding="utf-8").splitlines()
    except OSError:
        return []
    out, start = [], next((i for i, ln in enumerate(text) if ln.strip() == LIST), None)
    if start is None:
        return []
    for i in range(start + 1, len(text)):
        m = ROW.match(text[i])
        if m:
            out.append([i, m.group(1), []])
        elif out and BOUNCE.match(text[i]):
            out[-1][2].append(text[i].strip())
        else:
            break
    return out


def _insert(path, after, new):
    p = Path(path)
    text = p.read_text(encoding="utf-8").splitlines()
    text[after + 1:after + 1] = new
    p.write_text("\n".join(text) + "\n", encoding="utf-8")


def add_rows(path, texts):
    """用户后来新说的话追加成清单新行（已有的不重复加）；交接没有清单不加。返回加了几行。"""
    try:
        have = checklist(path)
        if not have:
            return 0
        seen = {norm(q) for _, q, _ in have}
        new = []
        for t in texts:
            t = " ".join(own_words(t).split())
            if norm(t) and norm(t) not in seen:
                seen.add(norm(t))
                new.append(t)
        if not new:
            return 0
        last = have[-1][0] + len(have[-1][2])
        _insert(path, last, lines(new))
        return len(new)
    except Exception:  # noqa: BLE001
        return 0


def _row_of(seg, have):
    """这一段挂在清单哪一行：写了「第N行」就是那行；否则段里引的「…」去标点后是哪行原话的一部分。没挂上返回 None。"""
    m = _NTH.search(seg)
    if m and 1 <= int(m.group(1)) <= len(have):
        return int(m.group(1)) - 1
    for q in _QUOTED.finditer(seg):
        q = norm(next(g for g in q.groups() if g is not None))
        if len(q) < MIN_QUOTE:
            continue
        for k, (_, said, _) in enumerate(have):
            if q in norm(said):
                return k
    return None


def hang(text, path):
    """打回挂行。返回 (挂上的 [(行序号, 这段)], 报错文字或 None)。交接没有清单时返回 (None, None)：照旧走 _bounce 的检查。"""
    have = checklist(path)
    if not have:
        return None, None
    segs = [s.strip() for s in _ITEM.split(_HEAD.sub("", text or "", count=1)) if s and s.strip()]
    got, loose, cur = [], [], None
    for n, s in enumerate(segs):
        k = _row_of(s, have)
        if k is None and n == 0 and len(segs) > 1:
            continue  # 开头一句交代（「我看了三张截图，下面四处对不上」），后面的段落各自挂行；它不写进清单
        if k is None:
            # 「①」「另：」这类新起的一段必须自己挂行；同一段换行后的接续说明（没有新起标记）跟着上一段
            if cur is not None and not re.match(r"^(?:[①②③④⑤⑥⑦⑧⑨⑩]|另[：:]|另外|此外|顺便|还有)", s):
                got.append((cur, s))
                continue
            loose.append(s)
            continue
        cur = k
        got.append((k, s))
    if loose or not got:
        listing = "\n".join(f"  第{i + 1}行「{q[:40]}{'…' if len(q) > 40 else ''}」" for i, (_, q, _) in enumerate(have))
        bad = "\n".join(f"  ✗ {s[:80]}" for s in (loose or segs or [text or ""]))
        return got, ("打回只能挂在清单某一行用户原话后面（每段引出那行原话「…」或写「第N行」，写那行哪里没做到）；"
                     f"原话里没有的要求进不了打回。下面这几段没挂上：\n{bad}\n清单：\n{listing}")
    return got, None


def attach(path, got, when=None):
    """把挂上的打回写到清单对应行下面（「  - 打回 MM-DD HH:MM：…」）。出错返回 False。"""
    try:
        stamp = (when or dt.datetime.now()).strftime("%m-%d %H:%M")
        by = {}
        for k, s in got:
            by.setdefault(k, []).append(" ".join(s.split()))
        for k in sorted(by, reverse=True):  # 从下往上插，前面的行号不变
            have = checklist(path)
            i, _, old = have[k]
            _insert(path, i + len(old), [f"  - 打回 {stamp}：{'；'.join(by[k])}"])
        return True
    except Exception:  # noqa: BLE001
        return False
