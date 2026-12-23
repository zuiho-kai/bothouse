#!/usr/bin/env python3
"""缺口清单：干活时「搜了没搜到 / 发现记错了」当场记一行，夜里整理先读（#2467，用户 12-10「都做吧，搞快点！」）。

三处写同一份清单（只追加，不删不改旧行，也不碰 wiki 旧记忆）：
  ① search.py 零命中自动记（src=search）；
  ② 记忆推送服务这一轮搜了、推空了、而这个频道在干活时记（src=gate，写在 gate/ctxsvc.py，格式同这里）；
  ③ 角色主动报：python3 ~/wiki/bin/gaps.py report "<找什么 / 哪条错了>" [--wrong] [--ref <行尾编号>] [--fix "<该怎么写>"]。

夜里（ingest.py --nightly 的 gaps 一步，也可手跑 gaps.py night）先读清单里还没分过的行：
  - 原始会话里搜得到 → 记 verdict=recall：答案在原料里，是召回问题，归 #2467 召回线修；
  - 原始会话里也没有 → 记 verdict=missing：交夜间整理补；带了 --fix 的当场把这句作为「更正 / 补充」追加进相关页，
    记 filled（补到哪页）；没原料又没建议的留着，等有人补了再记 filled。
分类和补到哪页都是新追加的一行（type=triage / filled，按 id 指回原行），原行不改。

文件：$WIKI_GAPS，没设就是 <桥数据目录>/wiki/gaps.jsonl（数据目录取 $CC_DATA_DIR，默认 ~/.bothouse）。
"""
import argparse, datetime, glob, hashlib, json, os, re, subprocess, sys, time
from pathlib import Path


def path():
    p = os.environ.get("WIKI_GAPS")
    if p:
        return Path(p).expanduser()
    return Path(os.environ.get("CC_DATA_DIR") or "~/.bothouse").expanduser() / "wiki" / "gaps.jsonl"


def _now():
    return time.strftime("%Y-%m-%d %H:%M:%S")


def _write(rec):
    p = path()
    p.parent.mkdir(parents=True, exist_ok=True)
    with open(p, "a", encoding="utf-8") as fh:
        fh.write(json.dumps(rec, ensure_ascii=False) + "\n")


def add(src, q, kind="missing", **meta):
    """记一行缺口；永不抛错（搜索、推送不能因为记不上而失败）。返回 id，记不上返回 None。"""
    try:
        q = re.sub(r"\s+", " ", q or "").strip()[:300]
        if not q or os.environ.get("WIKI_GAPS_OFF"):
            return None
        t = _now()
        rec = {"id": hashlib.sha1(f"{t}|{src}|{q}".encode()).hexdigest()[:10], "type": "gap", "t": t, "src": src,
               "kind": kind, "q": q, "role": os.environ.get("CC_PROJECT", ""), "session": os.environ.get("CC_SESSION_KEY", "")}
        rec.update({k: v for k, v in meta.items() if v})
        _write(rec)
        return rec["id"]
    except Exception:
        return None


def records():
    try:
        lines = path().read_text(encoding="utf-8", errors="ignore").splitlines()
    except OSError:
        return []
    out = []
    for ln in lines:
        try:
            out.append(json.loads(ln))
        except ValueError:
            pass
    return out


def status():
    """id → {gap, triage, filled}：每个缺口最新的分类和补到哪页。"""
    st = {}
    for r in records():
        if r.get("type") == "gap":
            st.setdefault(r["id"], {})["gap"] = r
        elif r.get("type") in ("triage", "filled") and r.get("id") in st:
            st[r["id"]][r["type"]] = r
    return st


# ---- 夜里：先查原始会话里有没有答案 ----

def transcript_roots():
    roots = [Path("~/.claude/projects").expanduser()]
    roots += [Path(p) for p in glob.glob(os.path.expanduser("~/.bothouse/cli-accounts/*/*/home/.claude/projects"))]
    extra = os.environ.get("WIKI_GAPS_RAW")
    if extra:
        roots = [Path(p).expanduser() for p in extra.split(os.pathsep)]
    return [r for r in roots if r.is_dir()]


def terms(q):
    """查询里拿去原始会话搜的词：按空格和标点切开的词（角色搜时打的关键词）；英文/数字至少 3 个字，中文 2 到 8 个字
    （更长的是整句，原话里几乎不会一字不差出现），取最长的三个。"""
    toks = [t for t in re.split(r"[\s,，。、；;：:！!？?（）()「」\"'“”/|]+", q or "")
            if re.fullmatch(r"[A-Za-z0-9_.\-]{3,}", t) or re.fullmatch(r"[一-鿿A-Za-z0-9]{2,8}", t)]
    seen = []
    for t in sorted(toks, key=len, reverse=True):
        if t not in seen:
            seen.append(t)
    return seen[:3]


SESSIONS_PY = Path(os.environ.get("WIKI_SESSIONS_PY") or "~/.claude/skills/resume-session/sessions.py").expanduser()


def session_hits(ts, gap_t, limit=3):
    """用会话全文索引（resume-session 的 sessions.py：Claude Code、Codex 等全部角色的会话，三字索引，几秒）找同时含这几个词、
    且最后活动早于记缺口前 30 分钟的会话；记缺口的那段会话本身（刚问的那句、搜索命令）因此不算答案。没有这个工具返回 None。"""
    if not SESSIONS_PY.exists():
        return None
    try:
        r = subprocess.run([sys.executable, "-I", str(SESSIONS_PY), "search", *ts, "--limit", "30"],
                           capture_output=True, text=True, timeout=180)
    except Exception:
        return None
    if r.returncode:
        return None
    try:
        t0 = time.mktime(time.strptime(gap_t, "%Y-%m-%d %H:%M:%S"))
        cutoff = time.strftime("%m-%d %H:%M", time.localtime(t0 - 1800))
    except ValueError:
        cutoff = "99"
    out = []
    for ln in r.stdout.splitlines():
        m = re.match(r"(\S+)\s+(\d\d-\d\d \d\d:\d\d)\s", ln)
        if m and m.group(2) < cutoff:
            out.append(f"会话 {m.group(1)}（最后活动 {m.group(2)}）")
            if len(out) >= limit:
                break
    return out


_TS = re.compile(r'"timestamp":\s*"(\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d)')


def _before(line, cutoff):
    """这行记录早于 cutoff（UTC，ISO 到秒）才算「原料里早有答案」；没有时间戳的行照算。"""
    m = _TS.search(line)
    return not m or m.group(1) < cutoff


def raw_hits(q, gap_t="", limit=3):
    """原始会话（Claude Code 记录）里同时出现这几个词、且早于记缺口前 30 分钟的行：原料里早就有答案，搜不到才是召回问题。
    记缺口那一刻前后的行（用户刚问的那句、角色的搜索命令和输出）不算答案。"""
    ts = terms(q)
    if not ts:
        return []
    got = session_hits(ts, gap_t, limit)
    if got is not None:
        return got
    cutoff = "9999"
    if gap_t:
        try:
            t = time.mktime(time.strptime(gap_t, "%Y-%m-%d %H:%M:%S")) - 1800
            cutoff = time.strftime("%Y-%m-%dT%H:%M:%S", time.gmtime(t))
        except ValueError:
            pass
    if not ts:
        return []
    rg = next((p for p in ("/opt/homebrew/bin/rg", "/usr/local/bin/rg", "/usr/bin/rg") if os.path.exists(p)), None)
    files = None
    for t in ts:
        cmd = ([rg, "-l", "-F", "--glob", "*.jsonl", t] if rg else ["grep", "-rlF", "--include=*.jsonl", t]) + \
              [str(r) for r in transcript_roots()]
        try:
            got = set(subprocess.run(cmd, capture_output=True, text=True, timeout=60).stdout.split("\n")) - {""}
        except Exception:
            return []
        files = got if files is None else files & got
        if not files:
            return []
    out = []
    for f in sorted(files, key=lambda p: -os.path.getmtime(p) if os.path.exists(p) else 0):
        try:
            for i, ln in enumerate(open(f, encoding="utf-8", errors="ignore"), 1):
                # 自己那句搜索命令和 search.py 的输出也含这几个词：这类行不算答案
                if all(t in ln for t in ts) and _before(ln, cutoff) and "gaps.py" not in ln and "(no hits)" not in ln:
                    out.append(f"{f}:{i}")
                    break
        except OSError:
            continue
        if len(out) >= limit:
            break
    return out


def target_page(rec, wiki):
    """补到哪页：报错时给了行尾编号就是那行所在页；否则拿建议（没有就拿查询）去 search 取第一页。"""
    try:
        import importlib.util
        spec = importlib.util.spec_from_file_location("search", Path(__file__).resolve().parent / "search.py")
        search = importlib.util.module_from_spec(spec)
        spec.loader.exec_module(search)
        idx = search.Index(wiki)
        ref = (rec.get("ref") or "").strip("[]# ")
        if re.fullmatch(r"[0-9a-f]{10}", ref):
            for rel, ln, t, _ in idx.lines:
                if hashlib.sha1(search._bare(t).encode()).hexdigest()[:10] == ref:
                    return rel
        hits = idx.search_pages(rec.get("fix") or rec.get("q") or "")
        return hits[0][0] if hits else None
    except Exception:
        return None


def fill(rec, wiki, dry=False):
    """有 --fix 的缺口：把建议作为新的一行追加进相关页（wiki-note 记事，不改旧行）。返回页相对路径或 None。"""
    fix = (rec.get("fix") or "").strip()
    if not fix:
        return None
    page = target_page(rec, wiki)
    if not page:
        return None
    day = rec.get("t", _now())[:10]
    head = "更正" if rec.get("kind") == "wrong" else "补充"
    who = rec.get("role") or "角色"
    line = f"{head}（{day}，{who} 干活时上报）：{fix}｜源：缺口清单 {rec['id']}"
    if dry:
        return page
    note = Path(wiki) / "bin" / "wiki-note"
    if not note.exists():
        return None
    r = subprocess.run([str(note), str(Path(page).with_suffix("")), line, "--节", "关键事实"], cwd=wiki,
                       capture_output=True, text=True, timeout=120)
    return page if r.returncode == 0 else None


def night(wiki=None, limit=40, log=print, dry=False):
    """读还没分过的缺口：原始会话里有答案 → recall；没有 → missing，带建议的当场补。返回计数。"""
    wiki = Path(wiki or os.environ.get("WIKI_ROOT") or "~/wiki").expanduser()
    # 清单只有一份，归主 wiki：单测、试跑副本、子 wiki 的 nightly 不许碰它（12-11 03:02 单测把真清单读走，当晚正式那次读到 0 条）
    if not os.environ.get("WIKI_GAPS") and wiki.resolve() != Path("~/wiki").expanduser().resolve():
        log(f"gaps: skip, {wiki} is not the main wiki")
        return {"read": 0, "recall": 0, "missing": 0, "filled": 0}
    st = status()
    todo = [v["gap"] for v in st.values() if "gap" in v and "triage" not in v][:limit]
    n = {"read": len(todo), "recall": 0, "missing": 0, "filled": 0}
    for g in todo:
        where = raw_hits(g["q"], g.get("t", ""))
        verdict = "recall" if where else "missing"
        n[verdict] += 1
        rec = {"id": g["id"], "type": "triage", "t": _now(), "verdict": verdict, "raw": where,
               "next": "召回问题：原料里有，归 #2467 召回线修" if where else "交夜间整理补"}
        if not dry:
            _write(rec)
        page = fill(g, wiki, dry=dry) if not where or g.get("kind") == "wrong" else None
        if page:
            n["filled"] += 1
            if not dry:
                _write({"id": g["id"], "type": "filled", "t": _now(), "page": page})
        log(f"gaps: {g['id']} {verdict} {g['src']} 「{g['q'][:40]}」" + (f" → 已补到 {page}" if page else ""))
    log(f"gaps: read={n['read']} recall={n['recall']} missing={n['missing']} filled={n['filled']} file={path()}")
    return n


# ---- 夜里：待办里引用的活都已收口 → 这行原样挪「## 历史」（老给旧的根因，#2467）----
# 12-07 橘被问 LoCoMo 评测跑到哪，搜到的是 12-05 的待办「还没跑完」：评测 12-06 就跑完了，结果写进了别的页，
# 这行待办没人收。查 12-11：wiki 待办 1085 行里 250 行引用的任务早已收口。修法照 invalidate.to_history（原样挪进同页历史，不删不改）。
# 写明还在等人定的（待用户、拍板、等用户、待定）不挪：活收口了，那件事还没定。

PENDING_WORDS = re.compile(r"待用户|等用户|拍板|待定|没定|未定|待确认|等你|剩|仍|待核|未核|没核|没做|未做|另开|下一步")
TASK_REF = re.compile(r"(?<![Rr] )(?<![Rr])(?<!pull/)#(\d{3,5})\b")  # 任务编号；「PR #1849」「pull/1849」是合并请求号，不算


def board_done():
    """收口的活：编号 → 收口时间（board-done.jsonl；自动收起或作废归档的条目不算已完成收口）。"""
    d = Path(os.environ.get("BOARD_DIR") or Path(os.environ.get("CC_DATA_DIR") or "~/.bothouse").expanduser() / "team")
    out = {}
    try:
        for ln in open(Path(d).expanduser() / "board-done.jsonl", encoding="utf-8", errors="ignore"):
            try:
                r = json.loads(ln)
            except ValueError:
                continue
            nid = r.get("id")
            if not isinstance(nid, int):
                continue
            if r.get("auto_pruned") or r.get("archived"):
                out.pop(nid, None)
            else:
                out[nid] = r.get("done_at") or ""
    except OSError:
        pass
    return out


def stale_todos(wiki, done=None):
    """[(页相对路径, 行号, 行)]：「## 待办」节里顶格的条目，引用的任务编号全都收口了，且没写还在等人定。"""
    done = board_done() if done is None else done
    out = []
    for p in sorted(Path(wiki).rglob("*.md")):
        rel = p.relative_to(wiki)
        if any(part.startswith(".") for part in rel.parts) or rel.parts[0] in ("raw", "history"):
            continue
        sec = ""
        try:
            lines = p.read_text(encoding="utf-8", errors="ignore").split("\n")
        except OSError:
            continue
        for i, l in enumerate(lines):
            if l.startswith("## "):
                sec = l[3:].strip()
                continue
            if sec.startswith("待办") and l.startswith("- "):
                ids = [int(x) for x in TASK_REF.findall(l)]
                if ids and all(x in done for x in ids) and not PENDING_WORDS.search(l):
                    out.append((str(rel), i, l))
    return out


def close_todos(wiki=None, dry=False, log=print):
    """把 stale_todos 原样挪进同页「## 历史」，一次 git 提交。返回挪了几行。"""
    wiki = Path(wiki or os.environ.get("WIKI_ROOT") or "~/wiki").expanduser()
    import importlib.util
    spec = importlib.util.spec_from_file_location("invalidate", Path(__file__).resolve().parent / "invalidate.py")
    inv = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(inv)
    by_page = {}
    for rel, i, l in stale_todos(wiki):
        by_page.setdefault(rel, []).append((i, l))
    moved, pages = 0, []
    for rel, rows in by_page.items():
        p = wiki / rel
        text = p.read_text(encoding="utf-8")
        new, n = inv.to_history(text, [l for _, l in rows], at={i for i, _ in rows})
        if n and not dry:
            p.write_text(new, encoding="utf-8")
            pages.append(rel)
        moved += len(rows) if n else 0
    log(f"todos: 收口活的待办 {moved} 行挪历史，{len(by_page)} 页" + ("（预演）" if dry else ""))
    if pages and not dry:
        subprocess.run(["git", "-C", str(wiki), "add", "--", *pages], capture_output=True)
        subprocess.run(["git", "-C", str(wiki), "commit", "-q", "-m",
                        f"todo-close: 引用的活都已收口的待办 {moved} 行原样挪历史（#2467）", "--", *pages], capture_output=True)
    return moved


def show(only_open=False, days=None):
    since = (datetime.date.today() - datetime.timedelta(days=days)).isoformat() if days else ""
    for gid, v in status().items():
        g = v.get("gap")
        if not g or g["t"] < since:
            continue
        tri, fil = v.get("triage"), v.get("filled")
        if only_open and fil:
            continue
        state = f"已补到 {fil['page']}" if fil else (tri["verdict"] if tri else "未读")
        print(f"{g['t'][5:16]} {gid} [{g['src']}/{g['kind']}] {state}  {g['q'][:80]}" + (f"  建议：{g['fix'][:60]}" if g.get("fix") else ""))


def main(argv=None):
    ap = argparse.ArgumentParser(description="缺口清单：搜不到 / 记错了当场记一笔，夜里整理先读")
    sub = ap.add_subparsers(dest="cmd", required=True)
    r = sub.add_parser("report", help="角色主动报：这条是错的 / 缺的")
    r.add_argument("what", help="找什么没找到，或哪条错了")
    r.add_argument("--wrong", action="store_true", help="是「记错了」，不是「找不到」")
    r.add_argument("--ref", default="", help="错的那行行尾的 [#编号]")
    r.add_argument("--fix", default="", help="该怎么写（夜里照这句追加进页里，不改旧行）")
    l = sub.add_parser("list", help="看清单")
    l.add_argument("--open", action="store_true", help="只看还没补的")
    l.add_argument("--days", type=int, default=None)
    nt = sub.add_parser("night", help="夜里整理读清单（ingest --nightly 自动跑）")
    nt.add_argument("--dry", action="store_true")
    nt.add_argument("--limit", type=int, default=40)
    td = sub.add_parser("todos", help="引用的活都已收口的待办原样挪历史（夜里自动跑）")
    td.add_argument("--dry", action="store_true")
    a = ap.parse_args(argv)
    if a.cmd == "report":
        gid = add("report", a.what, kind="wrong" if a.wrong else "missing", ref=a.ref, fix=a.fix)
        print(f"记下了 {gid}：{path()}（夜里整理先读）" if gid else "没记上（WIKI_GAPS_OFF 或内容为空）")
    elif a.cmd == "list":
        show(a.open, a.days)
    elif a.cmd == "todos":
        close_todos(dry=a.dry)
    else:
        night(limit=a.limit, dry=a.dry)


if __name__ == "__main__":
    main()
