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
import hashlib, json, re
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


def parse_reply(text):
    """模型回答 → threads 列表；取第一个 { 到最后一个 } 之间的 JSON。解析不了抛 ValueError。"""
    a, b = text.find("{"), text.rfind("}")
    if a < 0 or b < a:
        raise ValueError("回答里没有 JSON")
    got = json.loads(text[a:b + 1]).get("threads")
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
def check(old, new, topic_pages=None):
    """old/new = {页: [行]}。返回问题列表（空 = 通过）：
    1 原文逐行不变（只许改行尾标注）；2 每楼恰在一帖（顶格楼都有合法标注，跟随行不带标注）；
    3 每帖恰一个结论楼、结论不在历史节、楼号 1..N 不重不缺、题只在一行；4 每帖非历史楼 ≥ MIN_FLOORS
   （主题非历史楼总数不够时只许一帖）；5 标题合规；6 帖不跨主题（topic_pages = {页: 主题}，不给就不查）。"""
    errs, by = [], {}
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
        for b in title_problems(name):
            errs.append(f"帖 {tid}「{name}」坏标题：{b}")
        if topic_pages is not None:
            ts = {topic_pages.get(p, "") for p, *_ in fl}
            if len(ts) > 1:
                errs.append(f"帖 {tid}「{name}」跨主题：{sorted(ts)}")
            per_topic.setdefault(next(iter(ts)), []).append(tid)
        live = sum(1 for _, _, h, _ in fl if not h)
        topic = (topic_pages or {}).get(fl[0][0], "")
        if live < MIN_FLOORS and topic_total.get(topic, 0) >= MIN_FLOORS:
            errs.append(f"帖 {tid}「{name}」非历史楼 {live} 条，少于 {MIN_FLOORS}（并回总览帖）")
    for topic, tids in per_topic.items():
        if topic_total.get(topic, 0) < MIN_FLOORS and len(tids) > 1:
            errs.append(f"主题 {topic} 非历史楼只有 {topic_total.get(topic, 0)} 条，只能一帖，现在 {len(tids)} 帖")
    return errs
