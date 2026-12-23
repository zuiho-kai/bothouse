#!/usr/bin/env python3 -I
"""记忆论坛的共用规则（用户 11-30「我们要搭好框架……先给通用方案」，放行 Fable 设计）：标注语法、粒度、标题、归帖提示词、落帖。
写标注的（ingest、夜里整理、06:00 归帖、回填脚本）和读标注的（lint、lossless、gate 的 forum_scores）都引这一份，不各抄正则。
只用标准库：gate（<数据目录>/gate、hooks、gate-exp）按 forum_scores._rules() 的路径找到它直接载入。

帖子怎么分（用户 11-24「标题应该是一个功能，一个项目，一个模块」照 NGA 集中帖；11-07「不断的在上面加新回答」）：
- 主题 = 一页；按节拆出去的兄弟页（<d>/<X>/ 目录里有 <X>.md 总览，ingest SOP_SPLIT 的拆法）整个目录算一个主题。帖不跨主题。
- 帖 = 主题里一个有名字的对象（项目、功能、模块、版本、实验、论文）。小页整页一帖；一页多对象才拆。
- 每帖至少 MIN_FLOORS 条非历史楼，不够就并回主题的总览帖（标题 = 主题名）；整个主题都不够时一帖装下。
- 1 楼 = 这个对象的当前结论（多半是「现状」节那一行），标「结论」；历史节的楼只做「旧说法」，不当结论。

标注语法（行尾，存储仍是 wiki 页，用户 11-07「只给行标帖子和楼层」）：
    <!-- 帖 t0123456789·3楼 -->
    <!-- 帖 t0123456789·1楼 结论 题「H3 本机出视频」 述「本机 H3 原版出短视频：能不能出、怎么起、多快」 -->
- 编号 t + 10 位十六进制；N楼 从 1 起；「结论」每帖恰一行；题、述每帖只写在一行（落帖写在 1 楼）。
- 楼编号（票、推送记录用）仍按「页 + 去掉标注后的行文」算：加标注、改标题、换结论都不动旧编号和旧票。
- 一楼一行：wiki 里顶格的条目行。缩进的续行（lint --wrap 拆出来的）和原话证据行跟着上面那条，不单独标（标了会成空楼，11-07 实测 218 条）。
"""
import hashlib, json, os, re
from collections import namedtuple

# ---- 标注语法 ----
# 宽松：只认「帖 编号·N楼 …-->」在行尾，用来去标注、算编号（同改之前 lint/lossless/ctxsvc 各自那份 FLOOR_TAG，一字不差）
FLOOR_TAG = re.compile(r"\s*<!-- 帖 t[0-9a-f]{10}·\d+楼.*?-->\s*$")
# 严格：读出编号、楼号、结论、题、述（题、述里可以有「」，靠后面的「 述「」「 -->」定界；同改之前 forum_scores.TAG，加了「 结论」）
TAG = re.compile(r"\s*<!-- 帖 (t[0-9a-f]{10})·(\d+)楼( 结论)?(?: 题「(.*?)」(?= 述「| -->))?(?: 述「(.*?)」(?= -->))? -->\s*$")
Tag = namedtuple("Tag", "tid floor conclusion title desc")


def parse(line):
    """行尾标注 → Tag(tid, floor, conclusion, title, desc)；没有或写坏了返回 None。"""
    m = TAG.search(line)
    if not m:
        return None
    return Tag(m.group(1), int(m.group(2)), bool(m.group(3)), m.group(4) or "", m.group(5) or "")


def bare(line):
    """去掉行尾标注、首尾空白：楼编号、比对原文都用它。"""
    return FLOOR_TAG.sub("", line).strip()


def body(line):
    """去掉行尾标注、保留行首缩进：写回 wiki 时换标注用。"""
    return FLOOR_TAG.sub("", line)


def line_hash(line):
    """楼编号里 # 后那段：去标注行文的 sha1 前 10 位（同 forum_scores.entry_id、ctxsvc.exp_id）。"""
    return hashlib.sha1(bare(line).encode()).hexdigest()[:10]


def _clean(x):
    return re.sub(r"\s+", " ", (x or "").replace("-->", "->")).strip()


def render(tid, floor, conclusion=False, title="", desc=""):
    """标注文字（开头带一个空格，直接接在行尾）。"""
    t = f" <!-- 帖 {tid}·{int(floor)}楼"
    if conclusion:
        t += " 结论"
    if title or desc:
        t += f" 题「{_clean(title)}」" + (f" 述「{_clean(desc)}」" if desc else "")
    return t + " -->"


def with_tag(line, tag):
    """换上新标注（tag 为空串 = 去掉标注）；行文一字不动。"""
    return body(line).rstrip() + tag if tag else body(line)


def new_tid(seed):
    """新帖编号：t + seed 的 sha1 前 10 位（同 forum_threads.new_tid 的位数）。"""
    return "t" + hashlib.sha1(seed.encode()).hexdigest()[:10]


# ---- 页的节和楼 ----
SECTIONS = ("现状", "关键事实", "决策与踩坑", "待办", "历史")  # 同 lint.SECTIONS
HISTORY = "历史"  # 同 invalidate.HISTORY：被推翻的旧行原样挪到这节
CURRENT = "现状"
ITEM_MIN = 6  # 同 ctxsvc.ITEM_MIN：去掉前缀后短于 6 字的行不当一条（「- 见上」）
# 同 ctxsvc._EVIDENCE：缩进的原话证据行是上一条的正文
EVIDENCE = re.compile(r"^\s+[-*]\s+(?:\d\d-\d\d \d\d:\d\d #|\d\d-\d\d [0-9a-f]{8}「|\d\d-\d\d #\S+「)")
# 同 lossless.STRUCTURE / ingest.STRUCTURE：标题、代码围栏、表格分隔、分隔线
STRUCTURE = re.compile(r"\s*(#|```|~~~|\|?\s*:?-{3,}:?\s*(\|\s*:?-{3,}:?\s*)*\|?\s*$|([-*_]\s*){3,}$)")


def _short(line):
    t = re.sub(r"^[-*\s]+", "", bare(line))
    return re.sub(r"^(?:经验|用户定|助手定)[：:]\s*", "", t).replace("**", "").replace("`", "")


def is_item(line):
    """能不能当一条记忆（同 ctxsvc.is_item）。"""
    s = line.strip()
    return bool(s) and not s.startswith("#") and not EVIDENCE.match(line) and len(_short(s)) >= ITEM_MIN


def is_history(sec):
    return (sec or "").startswith(HISTORY)


def floors(lines):
    """一页的行（不带换行符）→ 楼 [{ln: 行下标, sec: 所在节, hist: 是否历史节, kids: [跟着它的行下标]}]。
    楼 = 顶格的条目行；缩进行、太短的行跟着同一节里上一楼；节开头没有上一楼的缩进条目自成一楼。
    frontmatter、代码块、标题、空行不是楼。"""
    out, sec, fence, i = [], "", False, 0
    if lines and lines[0].strip() == "---":
        for j in range(1, len(lines)):
            if lines[j].strip() == "---":
                i = j + 1
                break
    for k in range(i, len(lines)):
        line, s = lines[k], lines[k].strip()
        if s.startswith(("```", "~~~")):
            fence = not fence
            continue
        if fence or not s:
            continue
        if s.startswith("#"):
            if s.startswith("## "):
                sec = s[3:].strip()
            continue
        if STRUCTURE.match(line):
            continue
        last = out[-1] if out and out[-1]["sec"] == sec else None
        if last and (line[:1] in (" ", "\t") or not is_item(line)):
            last["kids"].append(k)
        elif is_item(line):
            out.append({"ln": k, "sec": sec, "hist": is_history(sec), "kids": []})
    return out


def topic_of(rel, exists):
    """页（wiki 相对路径）所属主题：在 <d>/<X>/ 里、且有 <d>/<X>/<X>.md 总览的，主题是 <d>/<X>（按节拆出的兄弟页同一主题）；
    否则就是这页自己（去掉 .md）。exists(相对路径) → 有没有这个文件。"""
    parts = rel.split("/")
    if len(parts) >= 2:
        d = "/".join(parts[:-1])
        if exists(f"{d}/{parts[-2]}.md"):
            return d
    return rel[:-3] if rel.endswith(".md") else rel


# ---- 粒度 ----
MIN_FLOORS = 3  # 每帖至少几条非历史楼（Fable 设计，用户 11-30 放行）
SPLIT_FLOORS = 40  # 非历史楼超过这么多，夜里提议拆帖（Fable 设计「超约 30–40 楼夜里提拆」取上限）

# ---- 标题 ----
TITLE_MAX = 24  # 标题最多几个字：对象名，不是句子（例「Inkling 2 Mini 本机提速」17 字）
_BRACKET = re.compile(r"^\s*[\[【［〔]")  # 旧的「[版块] 对象」前缀：版块现在按页路径算，不进标题
_QUESTION = re.compile(r"[？?]|是否|怎么|为什么|为何|能不能|有没有|要不要|吗$|呢$")
_TIMEWORD = re.compile(r"现在|目前|当前|最新|今天|昨天|已经|还没|不能|没法|失败|成功")  # 状态词 = 结论，会变
_DATE = re.compile(r"(?<![0-9A-Za-z.])(?:20\d\d-)?(?:1[0-2]|0?[1-9])-[0-3]\d(?![0-9A-Za-z])")  # 「Qwen3-30B」不算日期
_END = re.compile(r"[。；;，,：:！!]$")


def title_problems(title):
    """标题合规检查：名词式对象名，不带 [版块] 前缀，不是问句、不带结论和日期。返回问题列表，合规为空。"""
    t = (title or "").strip()
    if not t:
        return ["没有标题"]
    bad = []
    if _BRACKET.match(t):
        bad.append("带了 [版块] 前缀（版块按页路径算，标题只写对象名）")
    if _QUESTION.search(t):
        bad.append("是问句（标题写对象名，问题和答案在楼里）")
    if _TIMEWORD.search(t):
        bad.append(f"带状态词「{_TIMEWORD.search(t).group(0)}」（结论在 1 楼，会变；标题不变）")
    if _DATE.search(t):
        bad.append("带日期（日期是楼里的事）")
    if _END.search(t):
        bad.append("句末带标点（是句子不是名字）")
    if len(t) > TITLE_MAX:
        bad.append(f"{len(t)} 字，超过 {TITLE_MAX} 字（写对象名，不写描述）")
    return bad


# ---- 归帖提示词：ingest 新行、06:00 扫尾、夜里整理、回填都用这一份 ----
PROMPT = """记忆论坛照 NGA 集中帖：一帖讲一个有名字的对象（项目、功能、模块、版本、实验、论文），下面每楼是关于它的一条记录。
你要把下面这个主题里的行分到帖里。

规则：
1. 只在这个主题里分，不跨主题。同一个对象只开一帖，已有帖讲这个对象就跟那帖，哪怕说的角度不同。
2. 一页只讲一个对象，或这一主题的行不到 {min2} 条：全部进一帖。
3. 每帖至少 {min} 条非历史行。不够 {min} 条的对象、拿不准归哪的行，进总览帖「{overview}」（标题就是主题名）。
4. 新帖标题 = 对象名，名词，最多 {tmax} 字：不带 [版块] 前缀，不是问句，不写结论、状态（现在/不能/已经…）和日期。
   好：「H3 本机出视频」「InferRSI 仓库和 PR」「MindIE 插件 PR #83」「相关论文」。
   坏：「[H3] 出视频」「H3 现在能出片吗」「11-29 重下 H3」「H3 不能出片的原因」。
5. 每帖挑一行当结论（conclusion）：这个对象现在是什么状态、怎么用——多半是「现状」节讲它的那一行；没有现状行就挑最新、最能概括的一行。
   「历史」节的行不能当结论。已有帖的结论行被新行推翻时（行后标了「推翻」），新行接任结论。
6. 每一行都要出现在且只出现在一帖里。只分帖，不改写任何一行。

主题：{topic}
已有帖（序号、标题、结论、楼数）：
{threads}

要分的行（序号、所在页和节、原文）：
{items}

只输出 JSON：{{"threads":[{{"thread":<已有帖序号，新帖填 null>,"title":"<新帖标题；已有帖可不填>","desc":"<新帖一句话：这帖管什么，不写结论>",
"items":[<行序号>…],"conclusion":<当结论的行序号；已有帖结论不变填 null>}}]}}"""


def prompt(topic, overview, threads, items):
    """threads = [{title, conclusion: 结论行原文, floors: 楼数}]；items = [{page, sec, text, overturns: 推翻了哪条已有结论（可无）}]。
    序号都从 0 起，模型按序号交回。"""
    th = "\n".join(f"[{i}] {t['title']} ｜结论：{bare(t.get('conclusion') or '')[:120]} ｜{t.get('floors', 0)} 楼"
                   for i, t in enumerate(threads)) or "（无）"
    it = "\n".join(f"[{i}] {x['page']} §{x.get('sec') or '-'}：{bare(x['text'])}" + ("（推翻）" if x.get("overturns") else "")
                   for i, x in enumerate(items))
    return PROMPT.format(min=MIN_FLOORS, min2=2 * MIN_FLOORS, tmax=TITLE_MAX, overview=overview, topic=topic,
                         threads=th, items=it)


def _llmjson():
    """问模型要 JSON 的共用模块（#2288），在本文件旁边。用到时才导入：lint、block_contract 只拿 FLOOR_TAG，抄走这一个文件也能用。"""
    import os, sys
    sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
    import llmjson
    return llmjson


def parse_reply(text):
    """模型回答 → threads 列表。llmjson.loads 先本地修常见坏法（字符串里没转义的引号、尾逗号、截断），修不了抛 ValueError，
    消息写明坏在第几行第几列（#2288）。"""
    llmjson = _llmjson()
    got = llmjson.loads(text or "").get("threads")
    if not isinstance(got, list):
        raise ValueError("JSON 里没有 threads 列表")
    return got


# ---- 落帖：把分好的帖写成行尾标注 ----
def place(pages, plan):
    """pages = {页: [行]}（不带换行符）；plan = [{tid?, title, desc, floors: [(页, 行下标)…], conclusion: (页, 行下标)}]。
    → {页: [新行]}：只换行尾标注，行文一字不动。楼号：结论 1 楼，其余按页序、行序 2、3…；题、述写在 1 楼。
    没在 plan 里的楼保留原标注。tid 不给时用 new_tid(标题 + 结论行哈希) 生成。"""
    out = {p: list(ls) for p, ls in pages.items()}
    order = {p: i for i, p in enumerate(pages)}
    used = set()
    for th in plan:
        fl = sorted({tuple(x) for x in th["floors"]}, key=lambda x: (order[x[0]], x[1]))
        con = tuple(th["conclusion"])
        if con not in fl:
            raise ValueError(f"帖「{th.get('title')}」的结论行不在它的楼里")
        fl.remove(con)
        tid = th.get("tid") or new_tid(f"{th.get('title', '')}#{line_hash(pages[con[0]][con[1]])}")
        if tid in used:
            raise ValueError(f"帖编号重复：{tid}")
        used.add(tid)
        for n, (p, k) in enumerate([con] + fl, 1):
            tag = render(tid, n, conclusion=n == 1, title=th.get("title", "") if n == 1 else "",
                         desc=th.get("desc", "") if n == 1 else "")
            out[p][k] = with_tag(pages[p][k], tag)
    return out


# ---- 机器验：回填、夜里整理写回前都过这一关 ----
def check(old, new, topic_pages=None, tids=None, sizes=True, untagged=False, legacy_titles=False):
    """old/new = {页: [行]}。返回问题列表（空 = 通过）：
    1 原文逐行不变（只许改行尾标注）；2 每楼恰在一帖（顶格楼都有合法标注，跟随行不带标注）；
    3 每帖恰一个结论楼、结论不在历史节、楼号 1..N 不重不缺、题只在一行；4 每帖非历史楼 ≥ MIN_FLOORS
   （主题非历史楼总数不够时只许一帖）；5 标题合规；6 帖不跨主题（topic_pages = {页: 主题}，不给就不查）。
    增量落帖（ingest、06:00 扫尾）只验这次动过的帖：tids = 这些帖编号（其余帖的旧问题归夜里整理修）；
    sizes=False 不查 4（新行进小帖、总览帖还不够条数时交夜里 restate_pass 并帖）；untagged=True 不查没标注的楼（留给扫尾）；
    legacy_titles=True 不查 5 里已有帖原样沿用的旧标题（增量落帖不改题，旧坏题挡住新行就永远落不上，交夜里 repair 重分）。"""
    errs, by = [], {}
    old_title = {}
    if legacy_titles:
        for ls in old.values():
            for ln in ls:
                t = parse(ln)
                if t and t.title:
                    old_title[t.tid] = t.title
    for p, ls in new.items():
        ol = old.get(p, [])
        if len(ol) != len(ls):
            errs.append(f"{p}: 行数变了 {len(ol)} → {len(ls)}")
            continue
        for k, (a, b) in enumerate(zip(ol, ls)):
            if body(a).rstrip() != body(b).rstrip():
                errs.append(f"{p}:{k + 1}: 行文变了")
        for f in floors(ls):
            k = f["ln"]
            t = parse(ls[k])
            if not t:
                if f["hist"] and _MARK.search(ls[k]) and not FLOOR_TAG.search(ls[k]):
                    continue  # 历史节里原样留存的残缺旧行：冻结，不当毛病
                if not untagged or FLOOR_TAG.search(ls[k]):
                    errs.append(f"{p}:{k + 1}: 楼没有合法标注：{bare(ls[k])[:40]}")
            else:
                by.setdefault(t.tid, []).append((p, k, f["hist"], t))
            for c in f["kids"]:
                if FLOOR_TAG.search(ls[c]):
                    errs.append(f"{p}:{c + 1}: 跟随行（缩进续行/证据）不该带标注")
    topic_total = {}
    for tid, fl in by.items():
        for p, k, h, t in fl:
            if not h:
                topic_total[(topic_pages or {}).get(p, "")] = topic_total.get((topic_pages or {}).get(p, ""), 0) + 1
    per_topic = {}
    for tid, fl in by.items():
        if tids is not None and tid not in tids:
            continue
        name = next((t.title for _, _, _, t in fl if t.title), "")
        cons = [(p, k, h) for p, k, h, t in fl if t.conclusion]
        if len(cons) != 1:
            errs.append(f"帖 {tid}「{name}」结论楼 {len(cons)} 个（要恰 1 个）")
        elif cons[0][2]:
            errs.append(f"帖 {tid}「{name}」结论楼在历史节")
        nums = sorted(t.floor for _, _, _, t in fl)
        if nums != list(range(1, len(fl) + 1)):
            errs.append(f"帖 {tid}「{name}」楼号不是 1..{len(fl)}：{nums[:12]}")
        if sum(1 for *_, t in fl if t.title) != 1:
            errs.append(f"帖 {tid} 题写在 {sum(1 for *_, t in fl if t.title)} 行（要恰 1 行）")
        for b in ([] if legacy_titles and old_title.get(tid) == name else title_problems(name)):
            errs.append(f"帖 {tid}「{name}」坏标题：{b}")
        if topic_pages is not None:
            ts = {topic_pages.get(p, "") for p, *_ in fl}
            if len(ts) > 1:
                errs.append(f"帖 {tid}「{name}」跨主题：{sorted(ts)}")
            per_topic.setdefault(next(iter(ts)), []).append(tid)
        live = sum(1 for _, _, h, _ in fl if not h)
        topic = (topic_pages or {}).get(fl[0][0], "")
        if sizes and live < MIN_FLOORS and topic_total.get(topic, 0) >= MIN_FLOORS:
            errs.append(f"帖 {tid}「{name}」非历史楼 {live} 条，少于 {MIN_FLOORS}（并回总览帖）")
    for topic, ts in per_topic.items():
        if sizes and topic_total.get(topic, 0) < MIN_FLOORS and len(ts) > 1:
            errs.append(f"主题 {topic} 非历史楼只有 {topic_total.get(topic, 0)} 条，只能一帖，现在 {len(ts)} 帖")
    return errs


# ---- 辅助模型：由显式配置提供（FORUM_THREADS_* 或 BOTHOUSE_AUX_*），未配时不静默连本机代理或第三方 ----
FREE_BASE = os.environ.get("BOTHOUSE_AUX_BASE_URL", "").strip()
FREE_MODEL = os.environ.get("BOTHOUSE_AUX_MODEL", "").strip()
FREE_EFFORT = os.environ.get("BOTHOUSE_AUX_REASONING_EFFORT", "").strip()


def free_ask(text, timeout=600, tries=3, deadline=None):
    """问辅助模型一次，返回模型回答原文。路由取 FORUM_THREADS_BASE / FORUM_THREADS_MODEL / FORUM_THREADS_API_KEY
    或 BOTHOUSE_AUX_BASE_URL / BOTHOUSE_AUX_MODEL / BOTHOUSE_AUX_API_KEY；未配置时直接抛 RuntimeError。
    429、5xx、超时重试 tries 次；都失败抛最后的错。本机地址不走系统代理。
    deadline（时间戳，夜里整理的期限）：到了就不再发、不再重试，每次等待不超过剩余时间，到点抛 TimeoutError。"""
    import os, time, urllib.error, urllib.request
    base = (os.environ.get("FORUM_THREADS_BASE") or FREE_BASE or os.environ.get("BOTHOUSE_AUX_BASE_URL", "")).strip()
    model = (os.environ.get("FORUM_THREADS_MODEL") or FREE_MODEL or os.environ.get("BOTHOUSE_AUX_MODEL", "")).strip()
    api_key = (os.environ.get("FORUM_THREADS_API_KEY") or os.environ.get("BOTHOUSE_AUX_API_KEY", "")).strip()
    if not base or not model or not api_key:
        try:
            import llmjson
            tb, tm, tk, _ = llmjson.resolve_aux("forum_rules")
            base = base or tb
            model = model or tm
            api_key = api_key or tk
        except ImportError:
            pass
    if not base or not model:
        raise RuntimeError("auxiliary model not configured; set [aux_models], FORUM_THREADS_BASE/FORUM_THREADS_MODEL, or BOTHOUSE_AUX_BASE_URL/BOTHOUSE_AUX_MODEL")
    body = {"model": model,
            "response_format": {"type": "json_object"},
            "messages": [{"role": "system", "content": "你只输出 JSON。"}, {"role": "user", "content": text}]}
    effort = os.environ.get("FORUM_THREADS_EFFORT", FREE_EFFORT)
    if effort:
        body["reasoning_effort"] = effort
    headers = {"Content-Type": "application/json"}
    if api_key:
        headers["Authorization"] = f"Bearer {api_key}"
    req = urllib.request.Request(base.rstrip("/") + "/chat/completions", headers=headers,
                                 data=json.dumps(body).encode())
    local = re.match(r"https?://(127\.0\.0\.1|localhost)[:/]", base)
    opener = urllib.request.build_opener(*([urllib.request.ProxyHandler({})] if local else []))
    for n in range(tries):
        wait = timeout if deadline is None else min(timeout, deadline - time.time())
        if wait <= 0:
            raise TimeoutError("deadline reached; not asking the pool")
        try:
            with opener.open(req, timeout=wait) as r:
                return json.load(r)["choices"][0]["message"]["content"]
        except urllib.error.HTTPError as e:
            if e.code not in (429, 500, 502, 503, 504) or n == tries - 1:
                raise
            time.sleep(30 if e.code == 429 else 5)
        except (TimeoutError, OSError, KeyError, ValueError):
            if n == tries - 1:
                raise
            time.sleep(3)


# ---- 哪些页、哪个主题 ----
NOT_FACT = {"README.md", "MEMORY.md", "log.md", "CLAUDE.md", "STANDING.md"}  # 目录、索引、日志、规则页：不是事实页，不分帖


def is_fact_page(rel):
    """要分帖的事实页：子目录里的 .md（同 lossless.wanted：不在 bin/、不在点目录），不是 README/MEMORY/log 这类目录和日志页。"""
    parts = rel.split("/")
    return (rel.endswith(".md") and len(parts) >= 2 and parts[0] != "bin" and not any(x.startswith(".") for x in parts)
            and parts[-1] not in NOT_FACT)


def group_topics(rels, exists):
    """[页] → {主题: [页…]}（按 topic_of；页序照给的顺序）。"""
    out = {}
    for r in rels:
        if is_fact_page(r):
            out.setdefault(topic_of(r, exists), []).append(r)
    return out


def topic_pages(root, topic):
    """主题的全部页（wiki 相对路径）：<d>/<X>/ 目录主题 = 目录下直接的事实页；否则就是 <topic>.md 一页。root 是 wiki 根（Path）。"""
    from pathlib import Path
    root = Path(root)
    d, name = root / topic, topic.rsplit("/", 1)[-1]
    if d.is_dir() and (d / f"{name}.md").is_file():
        return sorted(p.relative_to(root).as_posix() for p in d.glob("*.md")
                      if p.is_file() and is_fact_page(p.relative_to(root).as_posix()))
    return [topic + ".md"] if (root / (topic + ".md")).is_file() else []


def overview_title(topic, pages):
    """总览帖标题 = 主题主页的「# 」标题，去掉括号说明和冒号后的说明（同回填 backfill.overview_title）。pages = {页: [行]}。"""
    name = topic.rsplit("/", 1)[-1]
    main = next((p for p in (topic + ".md", f"{topic}/{name}.md") if p in pages), None)
    head = next((x[2:].strip() for x in pages.get(main, []) if x.startswith("# ")), name)
    t = re.sub(r"（[^）]*）|\([^)]*\)", "", head)
    t = re.split(r"[：:—]", t)[0].strip() or name
    if not title_problems(t):
        return t
    w = t.split()  # 太长：依次试去掉第一个词、去掉最后一个词，最后用文件名（主题目录名）
    for c in (" ".join(w[1:]), " ".join(w[:-1]), name):
        if len(c) >= 8 and not title_problems(c):
            return c
    seg = name.split("-")  # 目录名也超长（如 paper-trade-px-quickprice 25 字）：去掉前面的限定词，留后面具体的部分
    for i in range(1, len(seg)):
        c = "-".join(seg[i:])
        if len(c) >= 8 and not title_problems(c):
            return c
    return name if not title_problems(name) else name[:TITLE_MAX]


# ---- 读现有的帖、查毛病 ----
def threads(pages):
    """{tid: {tid, title, desc, floors: [(页, 行下标, 是否历史)], cons: [(页, 行下标)], nums: [楼号], titled: 带题的行数}}。"""
    out = {}
    for p, ls in pages.items():
        for f in floors(ls):
            t = parse(ls[f["ln"]])
            if not t:
                continue
            d = out.setdefault(t.tid, {"tid": t.tid, "title": "", "desc": "", "floors": [], "cons": [], "nums": [],
                                       "titled": 0})
            d["floors"].append((p, f["ln"], f["hist"]))
            d["nums"].append(t.floor)
            if t.conclusion:
                d["cons"].append((p, f["ln"]))
            if t.title:
                d["titled"] += 1
                if not d["title"]:
                    d["title"], d["desc"] = t.title, t.desc
    return out


def has_live(pages):
    """主题里有没有非历史楼。没有（整页都在「## 历史」节）就没有楼能当结论，分不出合格的帖：不进夜间分帖。"""
    return any(not f["hist"] for ls in pages.values() for f in floors(ls))


_MARK = re.compile(r"<!-- 帖 t[0-9a-f]{10}·")


def broken_tags(pages, cells):
    """cells = [(页, 行下标)]：行里有「<!-- 帖 t…·」却不是合法的行尾标注（被截断缺 -->、或标注后面还跟着正文）的行。
    place 会在这种行尾再追加一个标注，去标注比对时 FLOOR_TAG 从第一个残片吃到行尾，原文被吃掉 → 必报「行文变了」。"""
    return [(p, k) for p, k in cells if _MARK.search(pages[p][k]) and not FLOOR_TAG.search(pages[p][k])]


def untagged(pages):
    """没标注（或标注写坏）的楼：[(页, 行下标)]。"""
    return [(p, f["ln"]) for p, ls in pages.items() for f in floors(ls) if not parse(ls[f["ln"]])]


SIZE = ("太小", "太大", "坏标题", "只能一帖")  # 这些毛病要重新分帖；其余（结论、楼号、题）机器就能修


def problems(pages):
    """一个主题的页 → {tid: [毛病]}。毛病开头是 SIZE 里的词或「结论」「楼号」「题」。lint 周检、夜里 restate_pass 修帖共用。"""
    th = threads(pages)
    live_total = sum(1 for ls in pages.values() for f in floors(ls) if not f["hist"])
    out = {}
    for tid, t in th.items():
        bad = []
        live = sum(1 for *_, h in t["floors"] if not h)
        if len(t["cons"]) != 1:
            bad.append(f"结论楼 {len(t['cons'])} 个（要恰 1 个）")
        elif next(h for p, k, h in t["floors"] if (p, k) == t["cons"][0]):
            bad.append("结论楼在历史节")
        if sorted(t["nums"]) != list(range(1, len(t["nums"]) + 1)):
            bad.append("楼号不是 1..N")
        if t["titled"] != 1:
            bad.append(f"题写在 {t['titled']} 行（要恰 1 行）")
        if live < MIN_FLOORS and live_total >= MIN_FLOORS:
            bad.append(f"太小：非历史楼 {live} 条，少于 {MIN_FLOORS}")
        if live > SPLIT_FLOORS:
            bad.append(f"太大：非历史楼 {live} 条，超过 {SPLIT_FLOORS}")
        for b in title_problems(t["title"]):
            bad.append(f"坏标题「{t['title']}」：{b}")
        if bad:
            out[tid] = bad
    if live_total < MIN_FLOORS and len(th) > 1:
        keep = max(th, key=lambda x: len(th[x]["floors"]))
        for tid in th:
            if tid != keep:
                out.setdefault(tid, []).append(f"只能一帖：主题非历史楼只有 {live_total} 条")
    return out


# ---- 增量落帖：ingest 写完新行、06:00 扫尾、夜里修帖都用这一个 ----
def plan(topic, pages, ask, links=(), mode="sweep", log=None):
    """一个主题的页 {页: [行]} → (新页 {页: [行]} 或 None, 报告 {touched, fixes, errors, calls, placed})。只换行尾标注。
    1 links = [(页, 行下标, 旧行的 Tag)]：新行推翻了旧行就接旧行的帖号；旧行是结论楼，新行接任结论（旧行已挪进历史节，
      落帖时重编楼号，旧行的「结论」标去掉）。
    2 其余没标注的楼交模型（prompt，已有帖列出来）：跟已有帖、拿不准进总览帖（标题 = 主题名）、新名字的对象才开新帖。
      主题还没有帖时整个主题一起分（同回填）。
    3 mode="repair"（夜里）：problems() 里太小、太大、坏标题、只能一帖的帖拆散重分；结论、楼号、题的毛病机器修。
    4 机器修补（同回填 plan_topic）：漏分的进总览帖；新帖不够 MIN_FLOORS 条非历史楼并进总览帖；主题不够只许一帖；
      结论落在历史节或没给，换成该帖第一条「现状」楼（没有就第一条非历史楼）；跟随行上的旧标注去掉。
    5 只重写动过的帖（已有帖保留编号、题、述），check(tids=动过的帖) 过了才返回新页。
    ask(提示词) → 回答原文；模型出错时只落 links（有的话），其余留给 06:00 扫尾。"""
    say = log or (lambda m: None)
    lines = {p: list(ls) for p, ls in pages.items()}
    info = {(p, f["ln"]): f for p, ls in lines.items() for f in floors(ls)}
    order = list(info)
    th = threads(lines)
    over = overview_title(topic, lines)
    rep = {"touched": [], "fixes": [], "errors": [], "calls": 0, "placed": 0}
    fixes = rep["fixes"]
    T = {tid: {"tid": tid, "title": t["title"], "desc": t["desc"], "floors": [(p, k) for p, k, _ in t["floors"]],
               "con": t["cons"][0] if t["cons"] else None} for tid, t in th.items()}
    touched = set()
    hint = ""
    if mode != "links" and not any(not f["hist"] for f in info.values()):
        return None, rep  # 整个主题都在历史节：没有楼能当结论，每帖必败机器验（结论楼在历史节），不问模型
    if mode == "repair":
        for tid, bad in problems(lines).items():
            if any(b.startswith(SIZE) for b in bad):
                t = T.pop(tid)
                fixes.append(f"帖「{t['title']}」拆散重分：{'；'.join(bad)}")
                if any(b.startswith("太大") for b in bad):
                    hint += f"\n\n其中 {len(t['floors'])} 行原来都在一帖「{t['title']}」，超过 {SPLIT_FLOORS} 楼：按子对象拆成几帖，每帖至少 {MIN_FLOORS} 条。"
                elif t["title"] == over:
                    hint += f"\n\n其中原来在总览帖「{over}」的行，总览帖不够 {MIN_FLOORS} 条：尽量放进已有帖。"
            else:
                touched.add(tid)
                fixes.append(f"帖「{T[tid]['title']}」机器修：{'；'.join(bad)}")
    for p, k, old in links:  # 1 推翻旧行的新行接旧行的帖
        if (p, k) not in info or parse(lines[p][k]) or old is None or old.tid not in T:
            continue
        t = T[old.tid]
        t["floors"].append((p, k))
        touched.add(old.tid)
        if old.conclusion and not info[(p, k)]["hist"]:
            t["con"] = (p, k)
            fixes.append(f"{p}:{k + 1} 推翻了帖「{t['title']}」的结论楼，接任结论")
    placed = {x for t in T.values() for x in t["floors"]}
    items = [x for x in order if x not in placed]
    new = {}  # 新帖：key → {title, desc, floors, con}
    if items and mode != "links":
        bt = broken_tags(lines, items)
        if any(info[x]["hist"] for x in bt):  # 历史节里原样留存的残缺旧行：冻结不动，不分帖、不拦整个主题
            frozen = {x for x in bt if info[x]["hist"]}
            items = [x for x in items if x not in frozen]
            bt = [x for x in bt if x not in frozen]
        if bt:  # 行尾标注残缺的行：落了必报「行文变了」，不白问模型；这行要人先修
            p, k = bt[0]
            rep["errors"].append(f"{p}:{k + 1} 行尾标注残缺（被截断或后面还有正文），先修这行再分帖（共 {len(bt)} 行）")
            say(f"forum {topic}: {rep['errors'][-1]}"[:300])
            return None, rep
        ex = [x for x in T if any(not info[c]["hist"] for c in T[x]["floors"])]  # 楼全在历史节的旧帖不接新楼（它当不了结论楼）
        xs = [{"page": p, "sec": info[(p, k)]["sec"], "text": lines[p][k]} for p, k in items]
        feedback, got, llmjson = "", None, _llmjson()
        try:
            for attempt in range(llmjson.TRIES):
                rep["calls"] += 1
                text = ask(prompt(topic, over, [
                    {"title": T[x]["title"], "floors": len(T[x]["floors"]),
                     "conclusion": lines[T[x]["con"][0]][T[x]["con"][1]] if T[x]["con"] else ""} for x in ex], xs)
                    + hint + feedback)
                try:
                    got = parse_reply(text)
                except ValueError as e:  # #2288：回坏了把坏在哪和那次回答告诉模型让它改，不原样重发；三次都坏才算模型出错
                    if attempt == llmjson.TRIES - 1:
                        raise
                    feedback = (f"\n\n你上一次的回答不能用：{e}\n上一次的回答：\n{llmjson.clip(text)}\n"
                                "只改这个问题，重新只输出那个 JSON。")
                    continue
                bad = [(g.get("title"), title_problems(g.get("title") or "")) for g in got
                       if not isinstance(g.get("thread"), int) and (g.get("title") or "") != over]
                bad = [(a, b) for a, b in bad if b]
                if not bad:
                    break
                feedback = "\n\n上一次这些新帖标题不合规，请改成对象名重出：" + "；".join(f"「{a}」{'、'.join(b)}" for a, b in bad)
        except Exception as e:  # noqa: BLE001 — 模型不通、回答坏：只落 links，其余等 06:00 扫尾
            say(f"forum {topic}: 落帖模型出错 {type(e).__name__}: {e}"[:300])
            rep["errors"].append(f"模型出错：{type(e).__name__}")
            got = None
        if got is not None:
            seen = set()

            def over_key():
                k = next((x for x in T if T[x]["title"] == over), None) or next(
                    (x for x in new if new[x]["title"] == over), None)
                if k is None:
                    k = ("new", len(new))
                    new[k] = {"title": over, "desc": f"{over}：没单独成帖的记录", "floors": [], "con": None}
                return k

            for g in got:
                idx = [i for i in (g.get("items") or []) if isinstance(i, int) and 0 <= i < len(items) and i not in seen]
                seen.update(idx)
                if not idx:
                    continue
                k = g.get("thread")
                if isinstance(k, int) and not isinstance(k, bool) and 0 <= k < len(ex) and ex[k] in T:
                    key = ex[k]
                    T[key]["floors"] += [items[i] for i in idx]
                    touched.add(key)
                    continue
                title = (g.get("title") or "").strip()
                if title == over or title in {T[x]["title"] for x in T}:
                    key = next((x for x in T if T[x]["title"] == title), None) or over_key()
                    if key in T:
                        T[key]["floors"] += [items[i] for i in idx]
                        touched.add(key)
                    else:
                        new[key]["floors"] += [items[i] for i in idx]
                    continue
                c = g.get("conclusion")
                key = ("new", len(new))
                new[key] = {"title": title, "desc": (g.get("desc") or "").strip(), "floors": [items[i] for i in idx],
                            "con": items[c] if isinstance(c, int) and c in idx else None}
            miss = [items[i] for i in range(len(items)) if i not in seen]
            if miss:
                fixes.append(f"模型漏分 {len(miss)} 行，进总览帖「{over}」")
                k = over_key()
                (T[k] if k in T else new[k])["floors"] += miss
                touched.add(k) if k in T else None
            rep["placed"] = len(items)
            live_total = sum(1 for f in info.values() if not f["hist"])
            live = lambda fl: sum(1 for x in fl if not info[x]["hist"])
            if live_total < MIN_FLOORS and len(T) + len(new) > 1:  # 主题不够：只许一帖
                keep = max(list(T) + list(new), key=lambda x: (live((T.get(x) or new[x])["floors"]) > 0, x in T,
                                                               len((T.get(x) or new[x])["floors"])))
                pool = T if keep in T else new
                for x in [x for x in list(T) + list(new) if x != keep]:
                    pool[keep]["floors"] += (T.pop(x) if x in T else new.pop(x))["floors"]
                fixes.append(f"主题只有 {live_total} 条非历史行，并成一帖")
                (touched.add(keep) if keep in T else None)
                if keep in new:
                    new[keep]["title"] = over if title_problems(new[keep]["title"]) else new[keep]["title"]
            elif live_total >= MIN_FLOORS:
                for x in [x for x in new if new[x]["title"] != over and live(new[x]["floors"]) < MIN_FLOORS]:
                    fixes.append(f"新帖「{new[x]['title']}」非历史楼 {live(new[x]['floors'])} 条，并进总览帖「{over}」")
                    fl = new.pop(x)["floors"]
                    k = over_key()
                    (T[k] if k in T else new[k])["floors"] += fl
                    touched.add(k) if k in T else None
                if mode == "repair":  # 夜里：新总览帖还不够条数、又有别的帖，分给楼最多的帖（不再多问一次）
                    o = next((x for x in new if new[x]["title"] == over), None)
                    others = [x for x in list(T) + list(new) if x != o]
                    if o and others and live(new[o]["floors"]) < MIN_FLOORS:
                        big = max(others, key=lambda x: len((T.get(x) or new.get(x))["floors"]))
                        (T.get(big) or new.get(big))["floors"] += new.pop(o)["floors"]
                        touched.add(big) if big in T else None
                        fixes.append(f"总览帖「{over}」不够 {MIN_FLOORS} 条，并进楼最多的帖")
            # 楼全在历史节的帖（新帖，或接了新楼的旧帖）当不了结论楼：这次新分来的楼并进有非历史楼的帖（旧楼不动）
            fresh = set(items)
            for x in [y for y in list(T) + list(new) if not live((T.get(y) or new[y])["floors"])]:
                cur = T.get(x) or new[x]
                mv = [f for f in cur["floors"] if f in fresh]
                sinks = [y for y in list(T) + list(new) if y != x and live((T.get(y) or new[y])["floors"])]
                if not mv or not sinks:
                    continue
                k = next((y for y in sinks if (T.get(y) or new[y])["title"] == over), None) or max(
                    sinks, key=lambda y: live((T.get(y) or new[y])["floors"]))
                cur["floors"] = [f for f in cur["floors"] if f not in fresh]
                if x in new:
                    new.pop(x)
                else:
                    touched.discard(x)
                (T.get(k) or new[k])["floors"] += mv
                touched.add(k) if k in T else None
                fixes.append(f"帖「{cur['title']}」楼全在历史节，新楼并进「{(T.get(k) or new[k])['title']}」")
    if not touched and not new:
        return None, rep
    plan_ = []
    for key, t in [(x, T[x]) for x in T if x in touched] + list(new.items()):
        fl = list(dict.fromkeys(t["floors"]))
        c = t["con"]
        if c not in fl or info[c]["hist"]:
            liv = [x for x in fl if not info[x]["hist"]]
            cur = [x for x in liv if info[x]["sec"].startswith(CURRENT)]
            nc = (cur or liv or fl)[0]
            if c is not None or key in T:
                fixes.append(f"帖「{t['title']}」结论换成 {nc[0]}:{nc[1] + 1}")
            c = nc
        plan_.append({"tid": t.get("tid"), "title": t["title"], "desc": t["desc"], "floors": fl, "conclusion": c})
    try:
        out = place(lines, plan_)
    except ValueError as e:
        rep["errors"].append(f"落帖失败：{e}")
        return None, rep
    for p in out:  # 跟随行上的旧标注去掉
        for f in floors(out[p]):
            for k in f["kids"]:
                if FLOOR_TAG.search(out[p][k]):
                    out[p][k] = with_tag(out[p][k], "")
                    fixes.append(f"{p}:{k + 1} 跟随行的旧标注去掉")
    tids = {parse(out[c[0]][c[1]]).tid for c in (x["conclusion"] for x in plan_)}
    errs = check(lines, out, {p: topic for p in lines}, tids=tids, sizes=mode == "repair",
                 untagged=bool(rep["errors"]) or mode == "links", legacy_titles=mode != "repair")
    legacy = sorted({f"「{x['title']}」" for x in plan_ if x.get("tid") and title_problems(x["title"])})
    if legacy and not errs:
        say(f"forum {topic}: 旧帖坏标题 {'、'.join(legacy[:3])} 只警告、新行照落（夜里 repair 重分时改题）")
    rep["touched"] = [x["title"] for x in plan_]
    if errs:
        rep["errors"] += errs
        say(f"forum {topic}: 落帖没过机器验，不写：{'；'.join(errs[:5])}")
        return None, rep
    say(f"forum {topic}: {len(plan_)} 帖动过（{'、'.join(rep['touched'][:6])}），{rep['placed']} 行新落帖"
        + (f"；修补：{'；'.join(fixes[:4])}" if fixes else ""))
    return out, rep


def adopt(topic, pages, links, log=None):
    """只落 links（不问模型）：夜里 restate 合并出的新行接旧行的帖号和结论。"""
    return plan(topic, pages, ask=None, links=links, mode="links", log=log)
