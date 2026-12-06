#!/usr/bin/env python3
"""交活时搜「旧定案」：按交接的「用户原话」「总目标」抽关键词，搜 wiki（~/wiki/bin/search.py）和历史会话
（resume-session 的 sessions.py 索引 + ~/wiki/bin/sessionlog），再由小模型只留用户定过 / 否过的句子（带来源）。
ws-handoff 交活时把结果追加成交接的「旧定案（程序搜出）」节；（看门查跑偏 2026-11-24 随 ws-handoff 瘦身拿掉。）
真搜了没搜到写「旧定案：没搜到」；小模型超时、出错、没装 claude 写「旧定案：没搜成（原因）」，下次接回时重搜（#1492 P3）。都不拦交活。
来源：10-31 交接跑偏实验（3 案，只有「原话 + 程序搜出的旧定案」那组两件都命中；只看交接两件都没中）。
命令行：_recall.py <交接文件>  → 打出要追加的那一节（不改文件）。"""
import json, os, re, runpy, subprocess, sys, tempfile, time
from datetime import datetime, timezone
from concurrent.futures import ThreadPoolExecutor, wait
from pathlib import Path

channel_records = runpy.run_path(str(Path(__file__).with_name("chanlog")))["records"]

HOME = Path.home()
WIKI_BIN = Path(os.environ.get("WIKI_BIN") or HOME / "wiki" / "bin")
SESSIONS = Path(os.environ.get("RECALL_SESSIONS") or HOME / ".claude" / "skills" / "resume-session" / "sessions.py")
MODEL = os.environ.get("RECALL_MODEL", "haiku")  # 沿用 ../hooks/intent_judge.py 的小模型
SEARCH_BUDGET = 20  # 秒；交接规矩原话「搜索超 20 秒跳过」
MODEL_TIMEOUT = 20  # 秒；沿用 ../hooks/intent_judge.py TIMEOUT
MAX_LINES = 15  # 交接范围原话「限 15 行内」
MAX_SNIPPETS = 100  # 实测 11-01：100 条片段 haiku 14 秒读完（case3）；200 条在 case2 超过 MODEL_TIMEOUT 20 秒，什么都没挑出
SNIP_BEFORE, SNIP_AFTER = 40, 80  # 沿用 sessions.py cmd_search 的 match 片段（前 40 字、后 80 字）
SECTION = "旧定案（程序搜出）"
NONE_LINE = "旧定案：没搜到"
FAIL_LINE = "旧定案：没搜成"  # 后接（原因）；append_to 见到它就删掉整节重搜
LOG = HOME / ".bothouse" / "logs" / "recall.tsv"


def section(text, *names):
    """交接里标题含 names 之一的那些节的正文（# 开头的标题行之间）。"""
    out, on = [], False
    for l in text.splitlines():
        if l.lstrip().startswith("#"):
            on = any(n in l for n in names)
            continue
        if on:
            out.append(l)
    return "\n".join(out).strip()


class Failed(Exception):
    """小模型没调成（超时、出错、退出码非 0、is_error、输出不是 JSON），str 是原因。"""


def claude_ex(system, prompt):
    """claude -p 小模型，无工具、不读设置；返回（结果文字, 花费美元, 出错原因）；调成了原因是 ""。同 ../hooks/intent_judge.py。
    退出码非 0、is_error、超时、输出不是 JSON 都算出错（#1492 P3：原先出错当「没搜到」写进交接）。"""
    try:
        p = subprocess.run(
            ["claude", "-p", "--model", MODEL, "--tools", "", "--setting-sources", "", "--strict-mcp-config",
             "--no-session-persistence", "--system-prompt", system, "--output-format", "json",
             # 只挑行、抽词，不用深想：默认档挑定案要想 3–5 千词元、17–26 秒，常撞 MODEL_TIMEOUT；low 13 秒、挑出的一样（#2062 实测）
             "--effort", "low"],
            input=prompt, capture_output=True, text=True, timeout=MODEL_TIMEOUT, cwd=tempfile.gettempdir())
    except subprocess.TimeoutExpired:
        return "", 0, f"小模型超过 {MODEL_TIMEOUT} 秒"
    except (OSError, subprocess.SubprocessError) as e:
        return "", 0, f"调不起 claude：{type(e).__name__}"
    try:
        d = json.loads(p.stdout)
    except ValueError:
        d = None
    if not isinstance(d, dict):
        return "", 0, f"claude 退出码 {p.returncode}，输出不是 JSON"
    cost = round(d.get("total_cost_usd") or 0, 5)
    if p.returncode != 0 or d.get("is_error"):
        return "", cost, f"claude 退出码 {p.returncode}，出错：{str(d.get('result') or d.get('subtype') or '')[:80]}"
    return (d.get("result") or "").strip(), cost, ""


def claude(system, prompt):
    """同 claude_ex，只返回（结果文字, 花费美元）；出错时文字为 ""。"""
    txt, cost, _ = claude_ex(system, prompt)
    return txt, cost


def parse_json(txt):
    m = re.search(r"[\[{].*[\]}]", txt or "", re.S)
    try:
        return json.loads(m.group(0)) if m else None
    except ValueError:
        return None


KW_SYSTEM = ("从一份交活说明里抽几个搜索关键词（最多五个），用来在用户以前的聊天记录和笔记里找他对同一件事定过或否过的话。"
             "选这件活特有的名词（产品名、功能名、东西名、用户自己的说法），不要「用户」「交接」「工作区」「修」这类通用词。"
             "每个都原样取自文中、要短。只输出 JSON 数组，如 [\"L站\",\"图多字少\"]。")

PICK_SYSTEM = """你从一堆搜索片段里挑出「用户本人以前定过或否过」的事，交给执行者参考，免得他照转述做跑偏。
只留：用户的原话里明确定下、选定、否决、纠正过的做法（或笔记里写明「用户定/用户否/用户要/用户说」的记录），并且和这件活有关。
片段大多是助手（橘）和队友（龙娘、鲸鱼娘、彩虹猫、grok娘）说的话，不是用户的；只有片段写明「用户…」「原话」，或明显是人在 @ 机器人下指令时，才算用户说的。拿不准是谁说的就不要。
频道检索中带「【队友原话：名字】」的片段例外：保留和本任务有关的明确批评、否决和改法，输出必须写「队友意见（名字）」并保留来源，不是用户定案，不得冒充用户拍板。
不要：未标明作者的助手主意、计划和对别人的要求；只是陈述现状、进度、事故的；和这件活无关的；已在「本次用户原话」里的重复。
每条一行：先写定了什么（一句短话，尽量带用户原话引号），再写「——来源」，来源照片段给的原样抄（wiki 路径:行号，或 会话id 时间）。
最多 15 条，按和这件活的相关程度排。没有就输出空数组。只输出 JSON 数组（字符串），不要别的字。"""


def keywords(notes):
    quote, goal = section(notes, "用户原话"), section(notes, "总目标")
    txt, _, err = claude_ex(KW_SYSTEM, f"## 用户原话\n{quote}\n\n## 总目标\n{goal}")
    kws = parse_json(txt)
    kws = [str(k).strip() for k in kws if str(k).strip()] if isinstance(kws, list) else []
    if not kws:  # 模型不可用：取原话里「」引起来的词
        kws = re.findall(r"「([^「」\s]{2,8})」", quote + goal)
    if not kws and err:  # 模型没调成、原话里也没引号词：不是没搜到，是没搜成
        raise Failed(f"抽关键词时{err}")
    return list(dict.fromkeys(kws))[:5]  # 五个：同 KW_SYSTEM


def wiki_hits(kw):
    try:
        out = subprocess.run([sys.executable, "-I", str(WIKI_BIN / "search.py"), kw], capture_output=True, text=True,
                             timeout=SEARCH_BUDGET).stdout
    except (OSError, subprocess.SubprocessError):
        return []
    return [(m.group(1), m.group(2)) for m in re.finditer(r"^(~?/\S+\.md:\d+)\s+(.*)$", out, re.M)]


SESSION_CAP = 300  # 每个词只取最近 300 个命中会话：实测 11-27 不设上限 1.8 万个会话读片段要 10 秒，300 个约 3 秒


def session_ids(kw):
    """sessions.py 索引（index-v2.sqlite，只读）里命中 kw 的会话 id，按最近排，最多 SESSION_CAP 个。
    不调 sessions.py search：它给每个命中会话读整份原文打印摘要，命中几千个要读上 GB，
    11-27 实测每次都跑满 SEARCH_BUDGET 20 秒被掐、一条也没拿到（#2062）。查询和它的 cmd_search 同一写法。"""
    import sqlite3
    db_path = SESSIONS.with_name("index-v2.sqlite")
    if not db_path.is_file():
        return []
    try:
        db = sqlite3.connect(f"file:{db_path}?mode=ro", uri=True, timeout=5)
        try:
            if len(kw) >= 3:  # trigram 索引
                ids = {r[0] for r in db.execute("select id from docs where docs match ?", ('"' + kw.replace('"', '""') + '"',))}
            else:  # 太短，trigram 用不上：LIKE 扫
                ids = {r[0] for r in db.execute("select id from docs where text like ?", (f"%{kw}%",))}
            if not ids:
                return []
            rows = db.execute(f"select id from sessions where id in ({','.join('?' * len(ids))}) order by mtime desc limit ?",
                              (*ids, SESSION_CAP)).fetchall()
        finally:
            db.close()
    except sqlite3.Error:
        return []
    return [(r[0], kw) for r in rows]


# 进来的消息里不是人说的行：任务板行（｜分列）、桥和定时任务的提示、角色转发、注入的系统块
NOISE = ("｜", "📋", "⏰", "📬", "📤", "--seq", "[Public", "[Task", "[Bridge", "[Request", "Claude橘", "【橘】",
         "你是工作区", "接手一整块大活", "交接 /", "notes/")


_ISO = {}  # 一次搜索里共用一个隔离检查器：每条记录都 datadir.isolator() 重读规则和路径，4 万条记录要 11 秒（#2410 量到）


def _checker(datadir):
    """隔离检查器：datadir 有 isolator() 就在本次搜索里建一次反复用，没有（旧版）就用模块函数。"""
    if "d" not in _ISO:
        _ISO["d"] = datadir.isolator() if hasattr(datadir, "isolator") else datadir
    return _ISO["d"]


def _recall_denied(chat_key="", ts=None, sid="", text=""):
    """True when recall should hide an isolated channel/session/record from the current context."""
    sys.path.insert(0, os.environ.get("GATE_DIR") or str(Path(__file__).resolve().parent.parent / "gate"))
    try:
        import datadir  # noqa: PLC0415
    except ImportError:
        return False
    d = _checker(datadir)
    viewer = (os.environ.get("CC_PROJECT") or "").strip()
    cur_owner = d.isolated_chat_of(os.environ.get("CC_SESSION_KEY") or "")
    if sid and sid in d.isolated_session_ids(viewer):
        return True
    if chat_key:
        owner = d.isolated_chat_of(chat_key, ts=ts)
        if owner:
            if viewer and d.is_chat_denied(viewer, owner):
                return True
            if not cur_owner or cur_owner != owner:
                return True
    if text and d.is_text_isolated(text, viewer):
        return True
    return False


def session_snips(pairs, before):
    """（会话, 关键词）命中会话里 before 之前、进来的消息（用户和队友说的），含关键词、不像系统噪音的行的片段。"""
    sys.path.insert(0, str(WIKI_BIN))
    try:
        import sessionlog  # noqa: E402
    except ImportError:
        return []
    want = {}
    for sid, kw in pairs:
        if not _recall_denied(sid=sid):
            want.setdefault(sid, set()).add(kw)
    out = []
    for s in sessionlog.sessions():
        if s.id not in want:
            continue
        try:
            recs, _ = sessionlog.read(s.path, 0)
        except (OSError, ValueError):
            continue
        for r in recs:
            if r.get("kind") != "message" or r.get("dir") != "in":
                continue
            ts = str(r.get("ts") or "")
            if ts and ts > before:
                continue
            if _recall_denied(chat_key=r.get("channel") or "", ts=ts, text=r.get("text") or ""):
                continue
            for line in (r.get("text") or "").splitlines():
                if any(n in line for n in NOISE):
                    continue
                for kw in want[s.id]:
                    i = line.find(kw)
                    if i >= 0:
                        out.append((f"会话 {s.id[:8]} {ts[:16].replace('T', ' ')}",
                                    " ".join(line[max(0, i - SNIP_BEFORE): i + len(kw) + SNIP_AFTER].split())))
                        break
    return out


def parse_stamp(value):
    # Go RFC3339Nano has variable fractional precision; Python 3.9 accepts six digits.
    value = re.sub(r"\.(\d+)", lambda m: "." + (m.group(1) + "000000")[:6], value)
    stamp = datetime.fromisoformat(value.replace("Z", "+00:00"))
    return stamp if stamp.tzinfo else stamp.replace(tzinfo=timezone.utc)


def channel_hits(kws, before):
    """Reuse chanlog's channel transcript parser; exclude ambiguous user/system blocks."""
    cutoff = parse_stamp(before)
    out = []
    for ts, speaker, text, where, src in channel_records():
        if speaker == "用户/系统" or not ts:
            continue
        if _recall_denied(chat_key=where, ts=ts, text=text):
            continue
        try:
            stamp = parse_stamp(ts)
        except ValueError:
            continue
        if stamp > cutoff:
            continue
        # 「用户」是 chanlog 给最新那条（桥没带名字）的署名，「用户:名字」是频道里别的真人；原先只认后者，最新那条被标成队友（#2089）
        label = "用户原话" if speaker.startswith("用户") else "队友原话"
        for line in text.splitlines():
            if any(noise in line for noise in NOISE):
                continue
            for kw in kws:
                i = line.lower().find(kw.lower())
                if i >= 0:
                    snippet = " ".join(line[max(0, i-SNIP_BEFORE):i+len(kw)+SNIP_AFTER].split())
                    out.append((f"频道 {speaker} @{where} {src} {ts}", f"【{label}：{speaker}】{snippet}"))
                    break
    return out


DECIDED = re.compile(r"用户(定|要|说|否|嫌|点名|改)|原话|不要|别再|就这样|定了|改成|不用|先不|以后")


def gather(kws, before):
    """wiki、会话和频道命中的片段 [(来源, 正文)]；整段最多 SEARCH_BUDGET 秒，超时的那路跳过。"""
    t0 = time.time()
    _ISO.clear()
    pool = ThreadPoolExecutor(max_workers=2 * len(kws) + 3)
    wf = [pool.submit(wiki_hits, k) for k in kws]
    sf = [pool.submit(session_ids, k) for k in kws]
    cf = pool.submit(channel_hits, kws, before)
    wait(sf, timeout=SEARCH_BUDGET)  # 会话索引查询很快（零点几秒）：先拿到命中会话，读片段和 wiki、频道两路同时跑（原先排在它们后面，白等 2–3 秒）

    def ok(f):  # #1492：一路出错只丢那一路，别的路已回来的照用
        if not f.done():
            return []
        try:
            return f.result()
        except Exception as e:  # noqa: BLE001
            print(f"_recall: 一路搜索出错，跳过这一路（{type(e).__name__}: {e}）", file=sys.stderr)
            return []
    pairs = [p for f in sf for p in ok(f)]
    sn = pool.submit(session_snips, pairs, before) if pairs else None
    wait(wf + [cf] + ([sn] if sn else []), timeout=max(0, SEARCH_BUDGET - (time.time() - t0)))
    snips = [h for f in wf for h in ok(f)]
    snips += ok(cf)
    if sn:
        snips += ok(sn)
    pool.shutdown(wait=False, cancel_futures=True)
    seen, out = set(), []
    for src, body in snips:
        if body not in seen:
            seen.add(body)
            out.append((src, body))
    # 先给小模型最像用户定案的：命中关键词多、带定案说法、来自 wiki（整理过的）
    out.sort(key=lambda x: -(sum(k in x[1] for k in kws) + 2 * bool(DECIDED.search(x[1])) + (".md:" in x[0])))
    return out[:MAX_SNIPPETS]


def _log(n_kw, n_snip, n_out, ms, cost, title):
    try:
        LOG.parent.mkdir(parents=True, exist_ok=True)
        with LOG.open("a", encoding="utf-8") as f:
            f.write(f"{time.strftime('%Y-%m-%d %H:%M:%S')}\t{n_kw}\t{n_snip}\t{n_out}\t{ms}\t{cost}\t{title}\n")
    except OSError:
        pass


TIMES = {}  # 各阶段耗时（秒）：抽关键词、搜索、挑定案；ws-handoff 交活时打到回执里


def old_decisions(notes, before=None):
    """返回旧定案行（每行带来源）；没搜到返回 []；小模型没调成抛 Failed（不当没搜到）。before：ISO 时间（UTC），只看这之前的会话消息（默认现在）。"""
    t0 = time.time()
    before = before or time.strftime("%Y-%m-%dT%H:%M:%S", time.gmtime())
    title = (notes.splitlines() or [""])[0].lstrip("# ")
    t1 = time.time()
    kws = keywords(notes)
    TIMES["抽关键词"] = time.time() - t1
    t1 = time.time()
    snips = gather(kws, before) if kws else []
    TIMES["搜索"] = time.time() - t1
    t1 = time.time()
    rows, cost = [], 0
    if snips:
        task = f"## 本次用户原话\n{section(notes, '用户原话')}\n\n## 总目标\n{section(notes, '总目标')}"
        body = "\n".join(f"[{src}] {txt}" for src, txt in snips)
        txt, cost, err = claude_ex(PICK_SYSTEM, f"{task}\n\n## 搜索片段（来源在方括号里）\n{body}")
        TIMES["挑定案"] = time.time() - t1
        if err:
            _log(len(kws), len(snips), -1, int((time.time() - t0) * 1000), cost, title)
            raise Failed(f"挑定案时{err}")
        got = parse_json(txt)
        if not isinstance(got, list):
            # 模型没答或答的不是列表：是没查成，不是没有（11-01～11-12 recall.tsv 66 次）
            _log(len(kws), len(snips), -1, int((time.time() - t0) * 1000), cost, title)
            return None
        rows = [str(x).strip() for x in got if str(x).strip()]
        rows = [r for r in rows if not repeats_task(r, section(notes, "用户原话"))][:MAX_LINES]
    _log(len(kws), len(snips), len(rows), int((time.time() - t0) * 1000), cost, title)
    return rows


_QUOTE = re.compile(r"「([^「」]{6,})」")
_NORM = re.compile(r"[\s，。,.!！?？…、]")


def repeats_task(row, task_words):
    """#2407（12-05 交接旧定案第 1、10 条就是本次原话本身）：来源写「本次用户原话」，或引的话就在本次原话里的，不算旧定案。
    提示里已叫小模型别重复，它照样放进来，这里按字面去掉。"""
    if "来源：本次" in row:
        return True
    base = _NORM.sub("", task_words or "")
    return any(_NORM.sub("", q) in base for q in _QUOTE.findall(row) if len(_NORM.sub("", q)) >= 6)


def render(rows, failed=""):
    lines = [f"## {SECTION}", "（交活时程序按原话和总目标搜 wiki、历史会话和频道原话，区分用户定案与具名队友意见；队友意见不等于用户拍板，和交接冲突时以用户原话为准，"
             "拿不准先问聊天频道的主角色，不直接问用户）"]
    lines += ([f"- {FAIL_LINE}（{failed}）"] if failed else
              [f"- {r.lstrip('-* ')}" for r in rows] if rows else [f"- {NONE_LINE}"])
    return "\n".join(lines) + "\n"


def _drop_failed(text, sec=SECTION):
    """去掉写着「没搜成」的旧定案节（标题到下一个标题前），好重搜。"""
    out, skip = [], False
    for l in text.splitlines(keepends=True):
        if l.lstrip().startswith("#"):
            skip = l.strip() == f"## {sec}"
        if not skip:
            out.append(l)
    return "".join(out).rstrip("\n") + "\n"


def start(path):
    """开始搜旧定案（后台线程），返回给 finish() 的句柄；交接里已有这一节就返回 None。
    交活时和挑工作区、上任务板同时跑，开工不用先等它（#1732：搜一次 30–40 秒，原先排在挑工作区前面）。"""
    import threading
    try:
        text = Path(path).read_text(encoding="utf-8")
        if SECTION in text:
            if FAIL_LINE not in section(text, SECTION):
                return None
            text = _drop_failed(text)
            Path(path).write_text(text, encoding="utf-8")
    except Exception as e:  # noqa: BLE001  搜旧定案只是附加，不能让交活失败
        print(f"ws-handoff: 搜旧定案出错，跳过（{type(e).__name__}: {e}）", file=sys.stderr)
        return None
    box = {}

    def run():
        try:
            box["block"] = render(old_decisions(text))
        except Failed as e:
            box["block"] = render([], failed=str(e))
        except Exception as e:  # noqa: BLE001
            box["error"] = e
    t = threading.Thread(target=run, daemon=True)
    t.start()
    return t, box


def finish(handle, path):
    """等 start() 搜完，把「旧定案（程序搜出）」节追加进交接，返回追加的文字；出任何错都只返回 None，不拦交活。"""
    if handle is None:
        return None
    t, box = handle
    t.join()
    try:
        if "error" in box:
            raise box["error"]
        text = Path(path).read_text(encoding="utf-8")
        with open(path, "a", encoding="utf-8") as f:
            f.write(("" if text.endswith("\n") else "\n") + "\n" + box["block"])
        return box["block"]
    except Exception as e:  # noqa: BLE001
        print(f"ws-handoff: 搜旧定案出错，跳过（{type(e).__name__}: {e}）", file=sys.stderr)
        return None


def append_to(path):
    """给交接文件追加「旧定案（程序搜出）」节（已有就不再加；上次写的是「没搜成」就删掉重搜），返回追加的文字。
    出任何错都只返回 None，不拦交活。"""
    return finish(start(path), path)


# ---- 同类活上次被纠正（#2339，#2337 方案「② 喂回记忆」第 3 条「开工推送」；用户 12-04 16:41「做吧」）----
# 不按关键词搜（#2335：字面关键词或向量只推出 3% 对口经验，便宜模型直接看原话挑到 13%）：
# 便宜模型把这件新活归到一类（scorecard.KINDS），再从成绩单（scorecard.CARDS）取同类、最近被用户纠正过的几件，按步骤汇总。
LESSON_SECTION = "同类活上次被纠正（程序查出）"
LESSON_NONE = "同类活上次被纠正：没查到"
LESSON_FAIL = "同类活上次被纠正：没查成"  # 后接（原因）；下次接回时删掉整节重查，同旧定案
LESSON_CARDS = 5  # 取同类最近几件被纠正过的活（要少，给接活的人一眼看懂）
LESSON_QUOTES = 2  # 每步最多几句原话
LESSON_CHARS = 60  # 每句原话最多几字
LESSON_TASK_CHARS = 1500  # 给便宜模型看的原话和总目标上限


def _scorecard():
    """载入 gate/scorecard.py（和 ws-handoff 找 gate 目录同一个办法：GATE_DIR，否则 ../gate）。"""
    import importlib
    d = os.environ.get("GATE_DIR") or str(Path(__file__).resolve().parent.parent / "gate")
    if d not in sys.path:
        sys.path.insert(0, d)
    return importlib.import_module("scorecard")


def classify(notes, sc):
    """便宜模型把这件活归到 sc.KINDS 的一类；调不成抛异常（不当「其他」）。"""
    task = f"【用户原话】\n{section(notes, '用户原话')}\n\n【总目标】\n{section(notes, '总目标')}"[:LESSON_TASK_CHARS]
    o = sc.ask(f"下面是团队要交给工作区的一件新活。请判断它属于哪一类，只能从 {'、'.join(sc.KINDS)} 里选一个。\n"
               f'只输出 JSON：{{"kind":"…"}}\n\n{task}', "kickoff-kind")
    k = o.get("kind") if isinstance(o, dict) else None
    if k not in sc.KINDS:
        raise ValueError(f"归类答非所问（{k!r}）")
    return k


def lessons(notes):
    """返回 (类型, 行们)；成绩单里这一类没有被纠正过的活，行们是 []。归类调不成、成绩单读不了抛异常（由调用方写没查成）。"""
    sc = _scorecard()
    cards = list(sc._recs(sc.CARDS))
    if not cards:
        raise FileNotFoundError(f"成绩单没有内容（{sc.CARDS}）")
    kind = classify(notes, sc)
    if kind == "其他":  # 没归到具体类：同类没有意义，不推不相干的话
        return kind, []
    hit = sorted((c for c in cards if c.get("kind") == kind and c.get("corrections")), key=lambda c: c.get("accepted") or "", reverse=True)[:LESSON_CARDS]
    by, seen = {}, set()  # 步骤 -> [(任务号, 原话)]，新的在前；同一句话（用户一句纠正了几件活）只列一次
    for c in hit:
        for x in c["corrections"]:
            said = " ".join(str(x.get("said") or "").split())
            if said and said not in seen:
                seen.add(said)
                by.setdefault(x.get("step") or "成品质量", []).append((c.get("id"), said))
    rows = []
    for step, qs in sorted(by.items(), key=lambda kv: -len({i for i, _ in kv[1]})):
        qs = qs[:LESSON_QUOTES]
        rows.append(f"〔{step}〕" + "；".join(f"#{i}「{q[:LESSON_CHARS]}{'…' if len(q) > LESSON_CHARS else ''}」" for i, q in qs))
    return kind, rows


def render_lessons(kind="", rows=(), failed=""):
    lines = [f"## {LESSON_SECTION}",
             "（交活时程序请便宜模型把这件活归类，取成绩单里同类最近被用户纠正过的几件，按栽在哪一步列原话和那件活的编号；做到那一步前先对一下，别再犯）"]
    lines += ([f"- {LESSON_FAIL}（{failed}）"] if failed else
              [f"- 这件活归为「{kind}」类，同类上次被纠正："] + [f"- {r}" for r in rows] if rows else
              [f"- {LESSON_NONE}（这件活归为「{kind}」类，成绩单里这类没有被用户纠正过的）"])
    return "\n".join(lines) + "\n"


def start_lessons(path):
    """开始查同类活上次被纠正（后台线程，和搜旧定案同时跑），返回给 finish_lessons() 的句柄；交接里已有这一节就返回 None。"""
    import threading
    try:
        text = Path(path).read_text(encoding="utf-8")
        if LESSON_SECTION in text:
            if LESSON_FAIL not in section(text, LESSON_SECTION):
                return None
            text = _drop_failed(text, LESSON_SECTION)
            Path(path).write_text(text, encoding="utf-8")
    except Exception as e:  # noqa: BLE001  只是附加，不能让交活失败
        print(f"ws-handoff: 查同类活被纠正出错，跳过（{type(e).__name__}: {e}）", file=sys.stderr)
        return None
    box = {}

    def run():
        try:
            box["block"] = render_lessons(*lessons(text))
        except Exception as e:  # noqa: BLE001  归类调不成、成绩单读不了：写没查成，不当没有
            box["block"] = render_lessons(failed=f"{type(e).__name__}: {e}"[:120])
    t = threading.Thread(target=run, daemon=True)
    t.start()
    return t, box


def finish_lessons(handle, path):
    """等 start_lessons() 查完，把节追加进交接，返回追加的文字；出任何错只返回 None，不拦交活。"""
    if handle is None:
        return None
    t, box = handle
    t.join()
    try:
        text = Path(path).read_text(encoding="utf-8")
        with open(path, "a", encoding="utf-8") as f:
            f.write(("" if text.endswith("\n") else "\n") + "\n" + box["block"])
        return box["block"]
    except Exception as e:  # noqa: BLE001
        print(f"ws-handoff: 查同类活被纠正出错，跳过（{type(e).__name__}: {e}）", file=sys.stderr)
        return None


if __name__ == "__main__":
    if len(sys.argv) != 2:
        sys.exit("用法：_recall.py <交接文件>")
    if os.environ.get("RECALL_LESSONS"):  # 离线看「同类活上次被纠正」这一节
        try:
            print(render_lessons(*lessons(Path(sys.argv[1]).read_text(encoding="utf-8"))))
        except Exception as e:  # noqa: BLE001
            print(render_lessons(failed=f"{type(e).__name__}: {e}"[:120]))
        sys.exit(0)
    try:
        print(render(old_decisions(Path(sys.argv[1]).read_text(encoding="utf-8"))))
    except Failed as e:
        print(render([], failed=str(e)))
