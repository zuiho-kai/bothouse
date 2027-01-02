#!/usr/bin/env python3 -I
"""写入时的过时检测（用户 11-03「做」）：新写进 wiki 的事实和同页旧事实比对，被新事实推翻的旧行原样挪进同页「## 历史」，
不删（wiki 的「Never forget」约定；bin/lossless.py 照样查得到）。

照抄 Graphiti（Zep，arXiv 2501.13956 §2.2 「Temporal Extraction and Edge Invalidation」）：新 edge 和相关旧 edge 交给模型，
判出「新事实与之不能同时为真」的旧 edge 标作废（t_invalid），不删。提示词抄自 graphiti_core/prompts/dedupe_edges.py
resolve_edge（github.com/getzep/graphiti 提交 7e0342a4）的 contradiction 部分，原文英文照搬；去掉了 duplicate 部分（我们不合并重复行）。
调用流程同 graphiti_core/utils/maintenance/edge_operations.py resolve_extracted_edges：候选 = 新事实相关的旧事实
（Graphiti 取同两端节点的 edge + 检索；这里取同一页的旧行 + search.py 检出的别页相近旧行），模型交回 contradicted_facts 编号。

跨页（#2749，用户 12-10「都做吧，搞快点！」）：别页的旧行被判推翻时不挪、不改，只在两页各追加一行
「CONFLICT（MM-DD）：本页「…」与 [[别页]]「…」不能同时为真；…」互链，并写明哪边是用户原话（人记的决定优先于模型推断）。
照 Claude Knowledge Wiki organizer 的做法：冲突两边都留，写 CONFLICT: A 说…; B 说…。

挂在两条现成链路上：
- ingest.py 每个 model pass 验收前（_one_pass.accept）：这一轮新写的行 vs 同页旧行；ask = 这一轮自己的引擎。
- gate 的 score_night.py（bothouse 装在 <数据目录>/gate）：用户纠正的那一轮，用户那句纠正 vs 那轮推过的条目。

  invalidate.py [--root DIR] [--dry]     对 DIR（默认本 wiki）工作区相对 HEAD 的改动跑一遍；--dry 只打印
"""
import json, os, re, shutil, subprocess, sys, tempfile
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))
import lossless
import memory_zones

from wikiroot import wiki_root  # noqa: E402
WIKI = wiki_root(__file__, __name__)  # see wikiroot.py: one rule for every tool
HISTORY = "历史"  # 同 ingest.HISTORY / lint.SECTIONS
MAX_CHARS = 240_000  # 每次模型调用的输入上限；同 budget.MAX_CHARS（本文件会单独装进主 wiki 的 bin/ 被 gate 引用，那里没有 budget.py；test_wiki_limits 比对）
BULLET = re.compile(r"^(\s*)[-*+] \S")
OVERTURNED = re.compile(r"^\s*[-*+] 曾")  # 「曾以为/曾选 X → 因 Y 改为 Z」本身就是推翻记录，按 wiki 约定「Keep overturned decisions」留在决策与踩坑，不当候选
# ingest.lesson_outcomes 每晚按证据重算的「效果（截至 MM-DD）」行：它自己把被刷掉的旧行挪进「## 历史」，不是事实，不交模型比。
# #2326 12-02：一条新效果行被判推翻「截至 12-01 暂算管用」，四条经验下这句一字不差，按文字全挪走，四个块断了、整晚反思被拒。
SCRIPTED = re.compile(r"^\s*[-*+] 效果（截至 \d\d-\d\d）：")
# 本程序追加的跨页冲突行：不是事实，不当新行也不当候选
CONFLICT = re.compile(r"^\s*[-*+] CONFLICT（")
XPAGE_K = 4  # 每条新行从别页取几条相近旧行（search.py BM25 排名前几）
QUOTE = 100  # CONFLICT 行里引两边原文各最多几个字（整行 ≤ lint.BODY_LINE 300）
SKIP = {"README.md"}  # 目录索引不是事实页（lossless.ROOT_FILES 另外排除 MEMORY.md、log.md、CLAUDE.md）

# 原文照搬 graphiti_core/prompts/dedupe_edges.py:48-49、56-59、85-97、104-110（只删了 duplicate 相关的句子），
# 输入格式改成多页多条：每页 EXISTING FACTS 编号从 0 起，NEW FACTS 也从 0 起，按页交回。
EXAMPLE = (
    "<EXAMPLE>\n"
    # 来源 graphiti dedupe_edges.py:104-106 原文
    'EXISTING FACT: idx=1, "Alice works at Acme Corp as a software engineer"\n'
    'NEW FACT: "Alice works at Acme Corp as a senior engineer"\n'
    "Result: contradicted_facts=[1] (same relationship but updated title — contradiction)\n\n"
    # 来源 graphiti dedupe_edges.py:108-110 原文
    'EXISTING FACT: idx=2, "Bob ran 5 miles on Tuesday"\n'
    'NEW FACT: "Bob ran 3 miles on Wednesday"\n'
    "Result: contradicted_facts=[] (different events on different days — not a contradiction)\n"
    "</EXAMPLE>\n")
PROMPT = """You are a fact deduplication assistant. NEVER mark facts as contradicted unless the new fact explicitly makes the old fact false.

Only mark a fact as contradicted when the NEW FACT and the existing fact cannot both be true.
Do NOT treat additional activity, progress, status, or project-update facts as contradictions of role,
ownership, responsibility, membership, or assignment facts. A person doing work on a project is
compatible with that person remaining responsible for, owning, leading, or being the DRI for the project.

CONTRADICTION DETECTION:
   - Determine which facts the NEW FACT directly contradicts from EXISTING FACTS.
   - A contradiction requires explicit evidence that the old fact stopped being true or was replaced,
     such as clear termination, replacement, transfer, or mutually exclusive current-state language.
   - Do NOT infer contradiction from recency alone, episode dates, meeting dates, weekly snapshots,
     section headings such as "updates" or "status changes", or a new event involving the same entities.
   - Do NOT mark a role/ownership/responsibility/assignment fact as contradicted merely because the
     NEW FACT describes work performed, updates shipped, documents created, progress made, blockers,
     next steps, or collaboration involving the same person and project.
   - Return all contradicted idx values in contradicted_facts.
   - If no contradictions, return an empty list for contradicted_facts.

""" + EXAMPLE + """
Below are one or more GROUPS. Each group has EXISTING FACTS (idx from 0) and NEW FACTS (n from 0). For every NEW FACT,
return the idx values of the EXISTING FACTS of its own group that it contradicts.
Answer only with JSON: {"results": [{"g": group, "n": new fact, "contradicted_facts": [idx, ...]}]}. Do not edit any file.
"""
SCHEMA = {"type": "object", "additionalProperties": False, "required": ["results"], "properties": {"results": {
    "type": "array", "items": {"type": "object", "additionalProperties": False, "required": ["g", "n", "contradicted_facts"],
                               "properties": {"g": {"type": "integer"}, "n": {"type": "integer"},
                                              "contradicted_facts": {"type": "array", "items": {"type": "integer"}}}}}}}


def codex_ask(prompt):
    """独立调用（score_night、命令行）：codex 只读沙箱 + --output-schema，同 score_night.judge。"""
    with tempfile.TemporaryDirectory() as tmp:  # Windows（#2184）：开着的 NamedTemporaryFile 别的进程写不进去
        sf, out = Path(tmp) / "schema.json", Path(tmp) / "out.txt"
        sf.write_text(json.dumps(SCHEMA), encoding="utf-8")
        model = os.environ.get("WIKI_CODEX_MODEL", "").strip()
        cmd = [shutil.which("codex") or "codex", "exec", *(["-m", model] if model else []), "-c", "notify=[]",
               "--skip-git-repo-check", "-s", "read-only", "--output-schema", str(sf), "-o", str(out), "-"]
        r = subprocess.run(cmd, input=prompt, capture_output=True, text=True)
        if r.returncode != 0:
            raise RuntimeError(f"codex 失败：rc={r.returncode} {r.stderr[-400:]}")
        return out.read_text(encoding="utf-8")


def _json(text):
    """模型回答里的 JSON（ingest 的引擎没有 --output-schema，答案可能夹在文字里）。"""
    for m in [(text or "").strip()] + re.findall(r"\{[\s\S]*\}", text or ""):
        try:
            v = json.loads(m)
            if isinstance(v, dict) and isinstance(v.get("results"), list):
                return v["results"]
        except ValueError:
            pass
    return []


def render(g, old, new):
    ex = "\n".join(f'idx={i}, "{t.strip()}"' for i, t in enumerate(old))
    nw = "\n".join(f'n={j}, "{t.strip()}"' for j, t in enumerate(new))
    return f"## GROUP {g}\n<EXISTING FACTS>\n{ex}\n</EXISTING FACTS>\n<NEW FACTS>\n{nw}\n</NEW FACTS>"


def judge(groups, ask=None, by=None):
    """groups = [(旧行列表, 新事实列表)] → (每组被推翻的旧行编号集合, 调模型几次)。按 MAX_CHARS 分批，一批一次调用。
    by（可选 dict）填 {(组, 旧行编号): {推翻它的新事实编号…}}：落帖要知道哪条新行接哪条旧行的帖。"""
    ask = ask or codex_ask
    hit = [set() for _ in groups]
    calls = 0
    idx = [i for i, (o, n) in enumerate(groups) if o and n]
    while idx:
        batch, size = [], len(PROMPT)
        while idx and (not batch or size + len(render(0, *groups[idx[0]])) <= MAX_CHARS):
            size += len(render(0, *groups[idx[0]]))
            batch.append(idx.pop(0))
        text = PROMPT + "\n\n" + "\n\n".join(render(g, *groups[i]) for g, i in enumerate(batch))
        calls += 1
        for v in _json(ask(text)):
            try:
                i = batch[int(v["g"])]
                got = {int(x) for x in v["contradicted_facts"] if 0 <= int(x) < len(groups[i][0])}
                hit[i] |= got
                if by is not None:
                    for x in got:
                        by.setdefault((i, x), set()).add(int(v.get("n", 0)))
            except (KeyError, ValueError, TypeError, IndexError):
                pass
    return hit, calls


def body(text):
    """[(行号, 行)]：页面正文里的条目行（不含 frontmatter、标题、「## 历史」节、人工定稿区）。"""
    out, sec, lines = [], "", text.split("\n")
    human_lines = memory_zones.human_line_indices(text)
    m = lossless.FRONT.match(text)
    start = m.group(0).count("\n") if m else 0
    for i, l in enumerate(lines[start:], start):
        if i in human_lines:
            continue
        if l.startswith("## "):
            sec = l[3:]
            continue
        if not sec.startswith(HISTORY) and BULLET.match(l):
            out.append((i, l))
    return out


def block(lines, i):
    """第 i 行和它下面缩进更深的子行（一起挪，结构不断）。"""
    ind = len(lines[i]) - len(lines[i].lstrip())
    j = i + 1
    while j < len(lines) and lines[j].strip() and len(lines[j]) - len(lines[j].lstrip()) > ind:
        j += 1
    return list(range(i, j))


def to_history(text, olds, at=None):
    """把 olds（原文行）连同子行原样挪到页末「## 历史」（没有就建），首行顶格。返回 (新文本, 挪了几行)。
    at（可选，行号集合）：只挪这几行；同一句在页里出现多次时（如各条经验下的「11-21 频道」）不连带挪走别处的。"""
    lines = text.rstrip("\n").split("\n")
    human_lines = memory_zones.human_line_indices(text)
    keep = set(olds)
    take = []
    for i, l in body("\n".join(lines)):
        if i in human_lines:
            continue
        if l in keep and (at is None or i in at) and not any(i in b for b in take):
            blk = block(lines, i)
            if not (set(blk) & human_lines):
                take.append(blk)
    if not take:
        return text, 0
    gone = {i for b in take for i in b}
    moved = []
    for b in take:
        ind = len(lines[b[0]]) - len(lines[b[0]].lstrip())
        moved += [lines[i][ind:] if not lines[i][:ind].strip() else lines[i] for i in b]
    rest = [l for i, l in enumerate(lines) if i not in gone]
    h = next((k for k, l in enumerate(rest) if l.startswith("## " + HISTORY)), None)
    if h is None:
        while rest and not rest[-1].strip():
            rest.pop()
        rest += ["", "## " + HISTORY]
        h = len(rest) - 1
    e = next((k for k in range(h + 1, len(rest)) if rest[k].startswith("## ")), len(rest))
    while e > h + 1 and not rest[e - 1].strip():
        e -= 1
    return "\n".join(rest[:e] + moved + rest[e:]) + "\n", len(moved)


def git(root, *a):
    return subprocess.run(["git", "-c", "core.quotepath=off", *a], cwd=root, capture_output=True, text=True).stdout


def changed(root, head="HEAD"):
    """工作区相对 head 改过、新加的事实页。"""
    names = git(root, "diff", "--name-only", head).splitlines() + git(root, "ls-files", "--others", "--exclude-standard").splitlines()
    return sorted({n for n in names if lossless.wanted(n) and Path(n).name not in SKIP and n not in lossless.ROOT_FILES
                   and (Path(root) / n).is_file()})


def _search_index(root):
    """search.Index(root)；gate 单独装的那份 invalidate 旁边没有 search.py 时返回 None（跨页这步跳过，同页照旧）。"""
    try:
        import search
    except Exception:  # noqa: BLE001 — 缺 search.py 或它的依赖：只是少了跨页候选
        return None
    return search.Index(root)


def nearby(idx, rel, line, seen, k=XPAGE_K):
    """别页里和 line 相近的旧行 [(页, 原行)]：search.py 同一套 BM25 排名，只要 head 里就有的、正文（非「## 历史」）条目行。"""
    out = []
    for i in idx.rank(lossless.norm(line), k * 5):
        r, _, t, _ = idx.lines[i]
        if r == rel or Path(r).name in SKIP or idx.sec[i].startswith(HISTORY) or not BULLET.match(t):
            continue
        if OVERTURNED.match(t) or SCRIPTED.match(t) or CONFLICT.match(t) or lossless.norm(t) not in seen:
            continue
        out.append((r, t))
        if len(out) >= k:
            break
    return out


def said(line):
    """这行记的是不是用户原话：来源标「｜源：原话」（lint.PROV_TAG）。行里顺带引的「用户原话「…」」只是背景，不算。"""
    return "｜源：原话" in line


def _quote(line, n=QUOTE):
    """引文：去掉条目符号、论坛标注和来源标（引进来的「｜源：…」会被 lint 当成本行的来源值，截断后还会报错，整批被拒）。"""
    t = re.sub(r"^\s*[-*+] ", "", lossless.FLOOR_TAG.sub("", line).strip())
    t = re.sub(r"\s*｜源：.*$", "", t).replace("｜源：", "")
    return t if len(t) <= n else t[:n - 1] + "…"


def conflict_line(here, there, there_page, date, here_said, there_said):
    """本页那条 here 与 [[there_page]] 那条 there 不能同时为真：追加在本页的一行。"""
    if here_said and there_said:
        who = "两边都是用户原话，待用户定"
    elif here_said:
        who = "本页这条是用户原话，以它为准"
    elif there_said:
        who = f"[[{there_page}]] 那条是用户原话，以它为准"
    else:
        who = "两边都不是用户原话，待人定"
    # 本行自带来源标：lint 见到「｜源：」就不再按 META 词拦引文里的说法；判定出自整理模型，记作转述
    n = QUOTE
    while True:  # 整行 ≤ lint.BODY_LINE（300）：页名长时引文再缩
        line = (f"- CONFLICT（{date}）：本页「{_quote(here, n)}」与 [[{there_page}]]「{_quote(there, n)}」不能同时为真；{who}。"
                "｜源：转述 · 整理模型跨页比对")
        if len(line) <= 300 or n <= 20:
            return line
        n -= 10


def add_conflict(path, anchor, line):
    """把 line 追加到 anchor 所在节的末尾（anchor 原行不改不挪）；找不到 anchor 就放在「## 历史」前或页末。
    这一对已经写过（同两段引文）就不再写：accept() 修正轮会重跑。返回是否写了。"""
    text = path.read_text(encoding="utf-8")
    key = line.split("：", 1)[1].split("不能同时为真")[0]
    lines = text.rstrip("\n").split("\n")
    if any(CONFLICT.match(l) and key in l for l in lines):
        return False
    at = next((i for i, l in body(text) if l.strip() == anchor.strip()), None)
    if at is None:
        end = next((k for k, l in enumerate(lines) if l.startswith("## " + HISTORY)), len(lines))
    else:
        end = next((k for k in range(at + 1, len(lines)) if lines[k].startswith("## ")), len(lines))
    while end > 0 and not lines[end - 1].strip():
        end -= 1
    lines.insert(end, line)
    path.write_text("\n".join(lines) + "\n", encoding="utf-8")
    return True


def run(root=None, head="HEAD", ask=None, dry=False, log=print, order=None, links=None, xpage=True, conflicts=None):
    """这次改动里新写的行（整库 head 里都没有的）vs 同页 head 里就有、现在还在正文的旧行 + 别页相近旧行（xpage）。
    同页被推翻的挪进同页「## 历史」；别页被推翻的不动，两页各追加一行 CONFLICT 互链（#2749）。
    返回 (挪了几行, 调模型几次, [(页, 旧行, 同组新行)])。
    links（可选 list）追加 [(页, 旧行原文（带论坛标注）, 推翻它的那条新行原文)]：ingest 落帖用，新行接旧行的帖号和结论。
    conflicts（可选 list）追加 [(新行页, 新行, 别页, 别页旧行)]。"""
    root = Path(root or WIKI)
    pages = changed(root, head)
    if not pages:
        return 0, 0, []
    seen = {lossless.norm(l) for t in lossless.corpus(head, root).values() for l in t.splitlines()}
    idx = _search_index(root) if xpage else None
    # groups[g] = (候选旧行, 新行)：前 nold[g] 条是同页旧行（gat 是它们的行号），后面的是别页旧行 xs[g] = [(页, 原行)]
    groups, meta, gat, nold, xs = [], [], [], [], []

    def add(rel, old, at, new):
        x, got = [], set()
        if idx is not None:
            for line in new:
                for r, t in nearby(idx, rel, line, seen):
                    if (r, t) not in got:
                        got.add((r, t))
                        x.append((r, t))
        if new and (old or x):
            groups.append((list(old) + [t for _, t in x], new))
            meta.append(rel)
            gat.append(list(at))
            nold.append(len(old))
            xs.append(x)

    for rel in pages:
        now = (root / rel).read_text(encoding="utf-8", errors="ignore")
        was = {l.strip() for l in git(root, "show", f"{head}:{rel}").splitlines()}
        rows = [(i, l) for i, l in body(now) if not SCRIPTED.match(l) and not CONFLICT.match(l)]
        pos = {}  # 新行 → 行号（新行整库没出现过，同页重复时取第一处）
        for i, l in rows:
            pos.setdefault(l, i)
        new = [l for _, l in rows if lossless.norm(l) not in seen]
        old_at = [i for i, l in rows if l.strip() in was and not OVERTURNED.match(l)]
        old = [now.split("\n")[i] for i in old_at]
        if order is None:
            add(rel, old, old_at, new)
            continue
        # `order` (the proposal pass: new row → its fact's place in the session): one batch can append an old value
        # and then its explicit correction. Each new row is compared against HEAD plus the new rows before it,
        # never the later correction in reverse.
        new.sort(key=lambda line: order[lossless.norm(line)])
        earlier, earlier_at = list(old), list(old_at)
        for line in new:
            add(rel, earlier, earlier_at, [line])
            if not OVERTURNED.match(line):
                earlier.append(line)
                earlier_at.append(pos[line])
    if idx is not None:
        log(f"invalidate xpage: {len(groups)} 组，别页候选 {sum(len(x) for x in xs)} 行")
    by = {}
    hit, calls = judge(groups, ask, by)
    moved, pairs, todo, found = 0, [], {}, []
    for g, (rel, (cand, new), h) in enumerate(zip(meta, groups, hit)):
        same = {i for i in h if i < nold[g]}
        for i in sorted(h - same):
            ns = sorted(n for n in by.get((g, i), ()) if 0 <= n < len(new)) or [0]
            r, t = xs[g][i - nold[g]]
            found += [(rel, new[n], r, t) for n in ns]
        if not same:
            continue
        old = cand[:nold[g]]
        olds = [old[i] for i in sorted(same)]
        pairs += [(rel, o.strip(), " / ".join(n.strip() for n in new)) for o in olds]
        if links is not None:
            for i in sorted(same):
                ns = sorted(n for n in by.get((g, i), ()) if 0 <= n < len(new)) or [0]
                links += [(rel, old[i], new[n]) for n in ns]
        if dry:
            continue
        olds_, at = todo.setdefault(rel, ([], set()))
        olds_ += olds
        at |= {gat[g][i] for i in same}
    for rel, (olds, at) in todo.items():  # 一页一次挪：分组之间的行号都按挪之前的页算
        p = root / rel
        text, n = to_history(p.read_text(encoding="utf-8"), olds, at=at)
        p.write_text(text, encoding="utf-8")
        moved += n
    for rel, o, n in pairs:
        log(f"invalidate {rel}: 「{o[:120]}」→ 历史（新：{n[:120]}）")
    date = __import__("datetime").date.today().strftime("%m-%d")
    for a, na, b, ob in dict.fromkeys(found):
        if conflicts is not None:
            conflicts.append((a, na, b, ob))
        log(f"invalidate CONFLICT {a} ↔ {b}: 「{_quote(na, 80)}」 vs 「{_quote(ob, 80)}」")
        if dry:
            continue
        sa, sb = said(na), said(ob)
        add_conflict(root / a, na, conflict_line(na, ob, Path(b).stem, date, sa, sb))
        add_conflict(root / b, ob, conflict_line(ob, na, Path(a).stem, date, sb, sa))
    return moved, calls, pairs


def run_lines(fixes, root=None, ask=None, dry=False):
    """score_night 的纠正轮：fixes = [(用户那句纠正, [(页, 原行)])]（那轮推过的条目），全部轮合成一批问（judge 按
    MAX_CHARS 分批）。被推翻的挪进各自页的「## 历史」；角色 wiki（~/…）不在这个库，不动。
    返回 (挪了几行, 调模型几次, [(页, 旧行, 推翻它的那句)], 改了的页)。"""
    root = Path(root or WIKI)
    fixes = [(f, [(r, l) for r, l in refs if l.strip() and not OVERTURNED.match(l)]) for f, refs in fixes if f.strip()]
    fixes = [(f, refs) for f, refs in fixes if refs]
    hit, calls = judge([([l for _, l in refs], [f]) for f, refs in fixes], ask)
    out = [(refs[i][0], refs[i][1], f) for (f, refs), h in zip(fixes, hit) for i in sorted(h)]
    moved, pages = 0, []
    for rel in dict.fromkeys(r for r, _, _ in out):
        p = root / rel
        if dry or rel.startswith("~") or not p.is_file():
            continue
        whole = {l.strip(): l for l in p.read_text(encoding="utf-8").split("\n")}
        olds = list(dict.fromkeys(whole[l.strip()] for r, l, _ in out if r == rel and l.strip() in whole))
        text, n = to_history(p.read_text(encoding="utf-8"), olds)
        if n:
            p.write_text(text, encoding="utf-8")
            moved += n
            pages.append(rel)
    return moved, calls, out, pages


if __name__ == "__main__":
    a = sys.argv[1:]
    root = a[a.index("--root") + 1] if "--root" in a else None
    m, c, _ = run(root, dry="--dry" in a)
    print(f"调模型 {c} 次，挪进历史 {m} 行")
