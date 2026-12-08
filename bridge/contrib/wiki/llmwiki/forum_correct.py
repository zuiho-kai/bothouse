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
12-08 收紧（试跑 6 条里 2 条判错：两处不是同一对象；旧行是用户抱怨/历史事件）：宁可不更正，也不错更正。要同时过六关，任一不过就「不更正」：
  1 模型逐字引出新旧两行里对应的片段（代码核对确在原文里）；2 同一对象、同一属性；3 旧行是「当前状态/数字/决定」（用户原话、
  历史事件、待办不算），新行是「实测结果/已落地定案」（推测、转述的设想、待办不算）；4 新行日期严格晚于旧行、来源等级不低于旧行
  （亲验/实测/原话 3 > 转述或没标 2 > 推论 1）；5 置信分 >= 80；6 另一次调用只看两个片段，判「新句是否表明旧句现在不成立」。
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

MIN_CONF = int(os.environ.get("FORUM_CORRECT_MIN_CONF", "80"))
MAX_COST = float(os.environ.get("FORUM_CORRECT_MAX_COST", "2.0"))  # 估计花费超过就停（只对付费线路有意义）
WORKERS = 4
OLD_OK = ("状态或数字", "决定")
NEW_OK = ("实测结果", "已落地定案")
PENDING = re.compile(r"待|尚未|还没|未定|未量|计划|打算|准备|拟|将要|要等|想要|考虑|可能|或许|大概|估计|应该")
SRC = re.compile(r"[｜|]\s*源[：:]\s*([^\s·（(）)｜|]+)")

PROMPT = """下面有一条旧行和一条新行，都来自团队 wiki。判断新行是否让旧行里的判断或数字「今天不该再照信」。要求非常严：宁可判否。

旧行（日期 {od}）：
{old}

新行（日期 {nd}，页 {npage}）：
{new}

先逐字引出两行里讲同一个对象同一个属性的片段（必须是原文里连续的字，不许改写、不许拼接），再判：
- same_object：两行讲的是不是同一个对象（同一个系统、同一个问题、同一个指标；只是同一个大话题不算）。
- same_attribute：是不是这个对象的同一个属性（同一个数字、同一个状态、同一个决定）。
- old_type：旧片段是「状态或数字」「决定」「历史事件或用户原话」「待办」里的哪一种。用户的抱怨、要求、当时发生过的事，都是「历史事件或用户原话」，后来的结果推翻不了它。
- new_type：新片段是「实测结果」「已落地定案」「推测或设想」「待办计划」「其他」里的哪一种。
- overrides：新片段是否直接表明旧片段说的情形现在不成立（被改掉、被纠正、被作废）。只是另一次测量、另一个时间点的数字、相关的新进展、补充细节：判否。
- confidence：0 到 100，你对 overrides 为真的把握。拿不准给低分。
只输出 JSON：{{"old_quote": "...", "new_quote": "...", "same_object": true|false, "same_attribute": true|false, "old_type": "...", "new_type": "...", "overrides": true|false, "confidence": 0-100, "reason": "一句话，指出新旧各是什么、为什么盖过或为什么不算"}}"""

PROMPT2 = """下面是同一个 wiki 里两句话，各带日期。只回答：晚的那句，是否明确表明早的那句描述的情形「现在已经不成立」（被改掉、被纠正、被作废、被替代）？
只是另一次测量、另一个时间点的数字、相关的新进展、补充细节、改了评测方法或口径：答 false。拿不准答 false。

早的那句（{od}）：{old}
晚的那句（{nd}）：{new}
只输出 JSON：{{"contradicts": true|false, "reason": "一句话"}}"""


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


def src_rank(t):
    """行里「｜源：」标注的等级：亲验/实测/原话 3，转述或没标 2，推论 1。取最后一个标注。"""
    m = SRC.findall(t)
    if not m:
        return 2
    s = m[-1]
    if any(k in s for k in ("推论", "推测", "猜")):
        return 1
    if any(k in s for k in ("亲验", "实测", "原话")):
        return 3
    return 2


def _squash(x):
    return re.sub(r"\s+", "", x)


def in_text(quote, text):
    q = _squash(str(quote or ""))
    return len(q) >= 8 and q in _squash(text)


def check1(j):
    ok = isinstance(j, dict) and all(isinstance(j.get(k), bool) for k in ("same_object", "same_attribute", "overrides"))
    ok = ok and isinstance(j.get("confidence"), (int, float)) and not isinstance(j.get("confidence"), bool)
    return None if ok else "缺 same_object/same_attribute/overrides/confidence"


def judge(llm, old, od, new, nd, npage):
    """返回 dict：ok 是否更正；stage 在哪一关停的（pass 表示全过）；reason；j1/j2 模型原答。任一关不过就不更正。"""
    o, n = bare(old), bare(new)
    v = {"ok": False, "stage": "", "reason": "", "j1": None, "j2": None}
    if not (od and nd and nd > od):
        v.update(stage="日期", reason=f"新行 {nd} 不晚于旧行 {od}")
        return v
    ro, rn = src_rank(o), src_rank(n)
    if rn < ro:
        v.update(stage="来源", reason=f"新行来源等级 {rn} 低于旧行 {ro}")
        return v
    j = llm.ask_json(PROMPT.format(old=o[:900], od=od, new=n[:900], nd=nd, npage=npage), label="更正", check=check1)
    v["j1"] = j
    v["reason"] = str(j.get("reason", ""))[:200]
    if not (in_text(j.get("old_quote"), o) and in_text(j.get("new_quote"), n)):
        v["stage"] = "引文"  # 引不出原文片段：多半是拼接或编造
        return v
    if not (j["same_object"] and j["same_attribute"]):
        v["stage"] = "同一对象属性"
        return v
    if j.get("old_type") not in OLD_OK or j.get("new_type") not in NEW_OK:
        v["stage"] = "类型"
        return v
    if PENDING.search(str(j.get("new_quote"))):
        v["stage"] = "新句像待办或推测"
        return v
    if not j["overrides"] or j["confidence"] < MIN_CONF:
        v["stage"] = "置信"
        return v
    j2 = llm.ask_json(PROMPT2.format(old=str(j["old_quote"])[:400], od=od, new=str(j["new_quote"])[:400], nd=nd), label="更正复核",
                      check=lambda x: None if isinstance(x, dict) and isinstance(x.get("contradicts"), bool) else "缺 contradicts")
    v["j2"] = j2
    if not j2["contradicts"]:
        v.update(stage="复核", reason=v["reason"] + "｜复核：" + str(j2.get("reason", ""))[:100])
        return v
    v.update(ok=True, stage="pass", reason=v["reason"] + "｜复核：" + str(j2.get("reason", ""))[:100])
    return v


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


def run(llm=None, dry=False, index=None, limit=None, only=None, max_pairs=None, out=None, workers=WORKERS):
    """dry=True：只判不写（不改 wiki、不记 jsonl、不推基线）；out=文件：每个候选一行 JSON（含没过哪一关）。"""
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
    npairs = max_pairs or PAIRS
    cands = []  # 先收齐候选（不调模型），再并发判断
    for page, ln, text in rows_run:
        if len(cands) >= npairs:
            break
        for rel, k, old, od in find_old(index, page, ln, text, lines_of):
            if len(cands) < npairs:
                cands.append((page, ln, text, rel, k, old, od))

    def one(c):
        page, ln, text, rel, k, old, od = c
        if llm.cost() > MAX_COST:
            return {"ok": False, "stage": "超预算", "reason": f"估计花费超过 ${MAX_COST}，停", "j1": None, "j2": None, "stop": True}
        try:
            return judge(llm, old, od, text, date_of(text), page)
        except Exception as e:  # 模型断了：这个新行下一晚再来（不推进基线）
            return {"ok": False, "stage": "出错", "reason": f"判断失败：{str(e)[:80]}", "j1": None, "j2": None, "error": True}

    if workers > 1 and len(cands) > 1:
        from concurrent.futures import ThreadPoolExecutor
        with ThreadPoolExecutor(max_workers=min(workers, WORKERS)) as ex:
            verdicts = list(ex.map(one, cands))
    else:
        verdicts = [one(c) for c in cands]
    plans, judged, claimed = [], 0, set()
    outf = open(out, "w", encoding="utf-8") if out else None
    for (page, ln, text, rel, k, old, od), v in zip(cands, verdicts):
        judged += 1
        if v.get("error"):
            st["_failed"] = True
        ok = v["ok"] and (rel, k) not in claimed
        if ok:
            claimed.add((rel, k))
            plans.append((rel, k, correction(page, ln, text, today, old, thread_title(index, page, text)), page, ln, bare(old), bare(text), v["reason"]))
        forum_llm.log_line(DETAIL, "更正" if ok else f"不动[{v['stage']}]", f"旧 {rel}:{k} 【{bare(old)[:120]}】", f"新 {page}:{ln} 【{bare(text)[:120]}】", v["reason"])
        if outf:
            outf.write(json.dumps({"verdict": "更正" if ok else "不更正", "stage": v["stage"], "reason": v["reason"], "old_page": rel, "old_line": k, "old_date": od,
                                   "old_text": bare(old), "new_page": page, "new_line": ln, "new_date": date_of(text), "new_text": bare(text),
                                   "j1": v.get("j1"), "j2": v.get("j2")}, ensure_ascii=False) + "\n")
    if outf:
        outf.close()
    pairs = len(cands)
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
    ap.add_argument("--dry", "--dry-run", dest="dry", action="store_true", help="只判不写：不改 wiki、不记 jsonl、不推基线")
    ap.add_argument("--max-pairs", type=int, help="至多判几对（试跑用）")
    ap.add_argument("--out", help="每个候选一行 JSON，写到这个文件（含没过哪一关）")
    ap.add_argument("--workers", type=int, default=WORKERS, help="并发判断数，上限 4")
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
    run(dry=a.dry, limit=a.limit, only=a.only, max_pairs=a.max_pairs, out=a.out, workers=a.workers)
    return 0


if __name__ == "__main__":
    sys.exit(main())
