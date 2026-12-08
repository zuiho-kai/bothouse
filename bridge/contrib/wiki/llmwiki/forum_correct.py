#!/usr/bin/env python3
"""每晚给「被新结果盖过的旧结论楼」补更正（12-08，用户：「推送核心是…结果一直推1126的，这种就是要推送的点」）。

做什么：新落进 wiki 的、带数字/结果/定案的行（新行），去找讲同一件事、但更旧的「结论楼」（帖号后带「结论」的行）。
模型（DS，同 forum_llm 线路）判「同一件事、新行比它新且盖过它」才动；拿不准不动。
怎么写：在旧结论行正下面加一条缩进子条目（楼内续行，同「缓存版重排服务…」那种），旧行原文一字不动、不删不挪：

    - <旧结论行，原样>
      - 更正（2026-12-08，较新结果见 <页>:<行>）：<新行正文，去掉帖标注>｜源：转述

为什么这样写、不新造格式：wiki 提交钩子不许丢旧行，所以不改旧行；缩进子条目在 search.py 里和旧行同一节显示，
正文带新行原文，搜旧行关键词（记忆推送、重排…）时更正行自己也命中；排序沿用 search.py 现有的日期衰减，不另改。
「推翻」的同页做法（invalidate.py 把旧行挪进历史节、forum_rules 的 restate 接任结论）管同页；本脚本管跨页、跨帖，
不挪行（挪行会让旧帖断楼），只补指针。

增量规则：状态 ~/.bothouse/forum-daily/correct.json 的 commit 之后新增的行；每晚最多 CAP 个新行、PAIRS 个「新行×旧结论」判断。
日志：~/.bothouse/logs/forum-correct.log（一行总计）+ forum-correct-detail.log（每条：旧行、新行、理由）。
撤销：删掉那条「更正（…）」子条目即可（这是本脚本自己加的行）；forum-correct.jsonl 记了每条的页和行文。
"""
import argparse
import datetime
import fcntl
import json
import os
import re
import subprocess
import sys
import time

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import forum_llm  # noqa: E402

HOME = os.path.expanduser("~")
WIKI = os.environ.get("FORUM_WIKI", HOME + "/wiki")
STATE_DIR = os.environ.get("FORUM_DAILY_STATE", HOME + "/.bothouse/forum-daily")
LOGDIR = os.path.dirname(os.environ.get("FORUM_DAILY_LOG", HOME + "/.bothouse/logs/forum-daily.log"))
LOG = os.path.join(LOGDIR, "forum-correct.log")
DETAIL = os.path.join(LOGDIR, "forum-correct-detail.log")
JSONL = os.path.join(STATE_DIR, "forum-correct.jsonl")
CAP = int(os.environ.get("FORUM_CORRECT_ROWS", "60"))  # 每晚新行数：一行 1 次检索 + 至多 3 次判断，60 行约 200 次调用，免费池半小时内
PAIRS = int(os.environ.get("FORUM_CORRECT_PAIRS", "150"))
TOPK = 25  # 每个新行取检索前几名找结论楼
PER_ROW = 3  # 每个新行至多判几条旧结论
FIRST_SINCE = "2026-12-07 00:00"  # 首次运行：只看这之后的提交
RESULT = re.compile(r"出数|命中|改前|改后|基线|→|定案|结论|通过|失败|上线|合并|\d+(?:\.\d+)?%|\d+\s*/\s*\d+|\d{2,}\s*题")
CONCL = re.compile(r"<!-- 帖 (t[0-9a-f]{10})·(\d+)楼 结论")
FLOOR = re.compile(r"<!-- 帖 (t[0-9a-f]{10})·(\d+)楼[^>]*-->")
DATE = re.compile(r"20\d\d-\d\d-\d\d")
CORR = "更正（"

PROMPT = """下面有一条旧结论和一条新记录，都来自团队 wiki。判断：新记录是否讲的是同一件事、并且比旧结论更新、足以盖过它（旧结论里的数字或判断今天已不该照信）。

旧结论（日期 {od}）：
{old}

新记录（日期 {nd}，页 {npage}）：
{new}

规则：
- 只有「同一件事（同一个系统、同一个问题、同一个指标）」且新记录给出了更新的结果、数字或定案，才算盖过。
- 只是相关、只是同一个大话题、只是补充细节、新记录并没有否定或更新旧结论的数字或判断：不算。
- 拿不准就判否。
只输出 JSON：{{"same": true|false, "supersedes": true|false, "reason": "一句话，指出新旧各是什么、为什么盖过或为什么不算"}}"""


def git(*a):
    return subprocess.run(["git", "-C", WIKI, "-c", "core.quotepath=off", *a], capture_output=True, text=True).stdout


def load_state():
    p = os.path.join(STATE_DIR, "correct.json")
    return json.load(open(p)) if os.path.exists(p) else {}


def save_state(st):
    os.makedirs(STATE_DIR, exist_ok=True)
    tmp = os.path.join(STATE_DIR, "correct.json.tmp")
    with open(tmp, "w") as f:
        json.dump(st, f)
    os.replace(tmp, os.path.join(STATE_DIR, "correct.json"))


def bare(s):
    return FLOOR.sub("", s).strip()


def date_of(t):
    today = time.strftime("%F")
    m = [d for d in DATE.findall(t) if d <= today]
    return max(m) if m else ""


def base_commit(st):
    if st.get("commit"):
        return st["commit"]
    return git("rev-list", "-1", f"--before={FIRST_SINCE}", "HEAD").strip() or git("rev-list", "--max-parents=0", "HEAD").strip().split()[0]


def new_rows(base):
    """base..HEAD 新增的行：[(页, 行号, 文本)]。只看带日期、带数字/结果词的行；更正行自己和历史节之外的也不管。"""
    out, page, ln = [], None, 0
    for line in git("diff", "-U0", "--no-color", base, "HEAD", "--", "*.md").split("\n"):
        if line.startswith("+++ b/"):
            page = line[6:]
        elif line.startswith("@@"):
            m = re.search(r"\+(\d+)", line)
            ln = int(m.group(1)) if m else 0
        elif line.startswith("+") and not line.startswith("+++"):
            t = line[1:]
            if (page and not page.startswith(("log.md", "MEMORY.md")) and re.match(r"\s*[-*] ", t)
                    and CORR not in t and date_of(t) and RESULT.search(t) and re.search(r"\d", t) and len(bare(t)) >= 40):
                out.append((page, ln, t))
            ln += 1
    return out


def sub_of(t):
    return bare(t).lstrip(" -*").strip()


def find_old(idx, page, ln, text, lines_of):
    """这个新行的旧结论候选：检索前 TOPK 里「结论」楼、日期更旧、不是新行同一帖。"""
    nd = date_of(text)
    own = FLOOR.search(text)
    own_tid = own.group(1) if own else None
    qs = [bare(text)]
    if own_tid:  # 再用新行所在帖的结论楼当问句：新行里没有话题词（「记忆推送」）时也能找到旧帖
        for rel, k, t, _ in idx.lines:
            if rel == page and CONCL.search(t) and own_tid in t:
                qs.append(bare(t))
                break
    seen, cands = set(), []
    for q in qs:
        for i in idx.rank(q, TOPK):
            rel, k, t, _ = idx.lines[i]
            m = CONCL.search(t)
            if not m or (rel, k) in seen or m.group(1) == own_tid or (rel, k) == (page, ln):
                continue
            seen.add((rel, k))
            od = date_of(t)
            if not od or od >= nd:
                continue  # 只处理新行确实更新的；同日不动
            nxt = lines_of(rel)[k:k + 6]
            if any(CORR in x and f"{os.path.basename(page)}:{ln}）" in x for x in nxt):
                continue  # 已经补过
            cands.append((rel, k, t, od))
    return cands[:PER_ROW]


_cache = {}


def lines_of(rel):
    if rel not in _cache:
        _cache[rel] = open(os.path.join(WIKI, rel), encoding="utf-8").read().split("\n")
    return _cache[rel]


def judge(llm, old, od, new, nd, npage):
    r = llm.ask_json(PROMPT.format(old=bare(old)[:900], od=od, new=bare(new)[:900], nd=nd, npage=npage), label="更正",
                     check=lambda j: None if isinstance(j, dict) and isinstance(j.get("same"), bool) and isinstance(j.get("supersedes"), bool) else "缺 same/supersedes")
    return bool(r["same"] and r["supersedes"]), str(r.get("reason", ""))[:200]


TITLE = re.compile(r"题「([^」]{2,80})」")


def correction(npage, nln, new, today, old="", new_title=""):
    """加上旧结论的题和新结果所在帖的题：搜旧话题的词（如「记忆推送」）时，更正行自己也命中。"""
    body = sub_of(new)
    body = re.sub(r"[｜|]\s*源[：:].*$", "", body).strip()
    t = TITLE.search(old)
    tail = (f"（更正的是帖「{t.group(1)}」的结论" if t else "（更正旧结论") + (f"；新结果所在帖「{new_title}」" if new_title else "") + "）"
    return f"  - {CORR}{today}，较新测试结果见 {os.path.basename(npage)}:{nln}）：{body[:120]}{tail}｜源：转述 · forum-correct"


def thread_title(idx, page, text):
    m = FLOOR.search(text)
    if m:
        for rel, k, t, _ in idx.lines:
            if rel == page and CONCL.search(t) and m.group(1) in t:
                tt = TITLE.search(t)
                return tt.group(1) if tt else ""
    return ""


def apply(plans):
    """plans = [(旧页, 旧行号, 更正行)]；同页从后往前插，行号不乱。返回改动的页。"""
    byp = {}
    for rel, k, line in plans:
        byp.setdefault(rel, []).append((k, line))
    for rel, items in byp.items():
        p = os.path.join(WIKI, rel)
        ls = open(p, encoding="utf-8").read().split("\n")
        for k, line in sorted(items, reverse=True):
            ls.insert(k, line)  # 紧接在旧结论行之后（k 是 1 起的行号，insert 下标 k = 该行之后）
        with open(p, "w", encoding="utf-8") as f:
            f.write("\n".join(ls))
    return list(byp)


def run(llm=None, dry=False, index=None, limit=None, only=None):
    t0 = time.time()
    st = load_state()
    base, head = base_commit(st), git("rev-parse", "HEAD").strip()
    rows = new_rows(base)
    if only:
        rows = [r for r in rows if only in r[0]]
    rows.sort(key=lambda r: date_of(r[2]), reverse=True)
    cap = limit or CAP
    rows_run = rows[:cap]
    if index is None:
        sys.path.insert(0, os.path.join(WIKI, "bin"))
        import search
        index = search.Index(WIKI, scored=True)
    llm = llm or forum_llm.Llm(log_path=os.path.join(LOGDIR, "forum-correct-model.log"))
    today = time.strftime("%F")
    plans, pairs, judged, claimed = [], 0, 0, set()
    for page, ln, text in rows_run:
        if pairs >= PAIRS:
            break
        for rel, k, old, od in find_old(index, page, ln, text, lines_of):
            if (rel, k) in claimed or pairs >= PAIRS:
                continue
            pairs += 1
            try:
                ok, why = judge(llm, old, od, text, date_of(text), page)
            except Exception as e:  # 模型断了：这个新行下一晚再来（不推进基线）
                why, ok = f"判断失败：{str(e)[:80]}", False
                st["_failed"] = True
            judged += 1
            forum_llm.log_line(DETAIL, "更正" if ok else "不动", f"旧 {rel}:{k} 【{bare(old)[:120]}】", f"新 {page}:{ln} 【{bare(text)[:120]}】", why)
            if ok:
                claimed.add((rel, k))
                plans.append((rel, k, correction(page, ln, text, today, old, thread_title(index, page, text)), page, ln, bare(old), bare(text), why))
    done = 0
    if plans and not dry:
        dirty = {p for p in {p[0] for p in plans} if git("status", "--porcelain", "--", p).strip()}  # 别人正改着的页不碰
        plans = [p for p in plans if p[0] not in dirty]
        pages = apply([(p[0], p[1], p[2]) for p in plans]) if plans else []
        with open(JSONL, "a", encoding="utf-8") as f:
            for rel, k, line, npg, nln, o, n, why in plans:
                f.write(json.dumps({"date": today, "old_page": rel, "old_line": k, "line": line, "new": f"{npg}:{nln}", "old_text": o, "new_text": n, "reason": why}, ensure_ascii=False) + "\n")
        if pages:
            git("add", "--", *pages)
            subprocess.run(["git", "-C", WIKI, "commit", "-q", "-m", f"wiki: forum-correct {len(plans)} cross-page corrections ({today})", "--", *pages], capture_output=True)
        done = len(plans)
    if not dry and not only and not st.get("_failed") and len(rows) <= cap and pairs < PAIRS:
        st["commit"] = head  # 本晚取完才推基线，没取完明晚接着做
        save_state(st)
    forum_llm.log_line(LOG, "知识论坛更正", f"新行{len(rows)} 本晚看{len(rows_run)} 判断{judged} 补更正{done}{'（试跑未写）' if dry else ''}", f"耗时{int(time.time() - t0)}s",
                       f"模型 免费{llm.stats['free']}次/relay{llm.stats['relay']}次", f"花费≈${llm.cost():.2f}（估计）")
    return {"rows": len(rows), "judged": judged, "corrected": done, "plans": plans}


def main(argv=None):
    ap = argparse.ArgumentParser()
    ap.add_argument("--dry", action="store_true")
    ap.add_argument("--limit", type=int)
    ap.add_argument("--only", help="只看页路径含这段的新行（验收用）")
    a = ap.parse_args(argv)
    os.makedirs(STATE_DIR, exist_ok=True)
    lock = open(os.path.join(STATE_DIR, "correct.lock"), "w")
    try:
        fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
    except OSError:
        print("另一轮在跑，退出")
        return 0
    run(dry=a.dry, limit=a.limit, only=a.only)
    return 0


if __name__ == "__main__":
    sys.exit(main())
