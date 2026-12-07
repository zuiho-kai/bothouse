#!/usr/bin/env python3 -I
"""One-shot fact search over every topic page of ~/wiki, line by line (BM25, lexical only, no model).

  python3 ~/wiki/bin/search.py <query>
  python3 ~/wiki/bin/search.py --root DIR <query>   search the wiki at DIR (a teammate's bin/search.py does this)

Prints the top pages as `path:line  text` (the page's best line), one line each, so `| head` still shows every hit;
then, under `▼ path:line`, each page's description, how many of its lines hit, and the other pages of its family it
folded in (SOP v2: a page shows once, a prefix family X.md/X-*.md once, so the first hits are different things, not slices of one page). Hits come from any domain or subdomain in one call, so
finding a fact does not walk MEMORY.md → README → page.
Indexed: every page under a directory that has README.md (domains, subdomains at any depth).
Skipped: MEMORY.md / log.md / CLAUDE.md at the root, README.md, hidden dirs, bin/, frontmatter, and data
dirs without README.md (e.g. refs/media/, written by a script).
Tokenizer and scoring are the same as /tmp/wiki-retrieval-eval/bm25.py (report.md, 2026-10-18).
"""
import collections, datetime, hashlib, importlib.util, math, os, re, sys
from pathlib import Path

_FLOOR_TAG = re.compile(r"\s*<!-- 帖 t[0-9a-f]{10}·\d+楼.*?-->\s*$")  # 楼层帖标注（#1177，同 forum_scores.TAG）：算编号、显示时去掉


_FLOOR_ID = re.compile(r"<!-- 帖 (t[0-9a-f]{10})·(\d+)楼")


def _floor(s):
    """(帖号, 楼数) of a line's floor tag, or None. Same 帖号 = same topic; bigger 楼数 = written later."""
    m = _FLOOR_ID.search(s)
    return (m.group(1), int(m.group(2))) if m else None


def _bare(s):
    return _FLOOR_TAG.sub("", s).strip()



def _load_scores(name="forum_scores"):
    """Load a shared module (the gate forum ranker; forum_engine = the new forum's switch and search, #2224, lives right here): WIKI_GATE_DIR, else one
    next to this file (a wiki that keeps its own ranker in bin/), else the source checkout's gate/, else a bothouse data
    directory's gate/."""
    configured = os.environ.get("WIKI_GATE_DIR")
    here = Path(__file__).resolve()
    paths = [Path(configured).expanduser() / f"{name}.py"] if configured else [
        here.parent / f"{name}.py", here.parents[2] / "gate" / f"{name}.py",
        Path.home() / ".bothouse" / "gate" / f"{name}.py"]
    path = next((p for p in paths if p.exists()), None)
    if path is None:
        return None
    spec = importlib.util.spec_from_file_location(name, path)
    module = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(module)
    return module


forum_scores = _load_scores()
forum_engine = _load_scores("forum_engine")
wiki_search = _load_scores("wiki_search")  # the gate's date decay (decay/age_days): the push already ranks by it, search.py now does too (12-08)

WIKI = Path.home() / "wiki"
SHARED_TOOL = 1  # marker: this search.py takes --root; teammate/ shims refuse a tool without it
TOP = 10  # 来源：report.md 测的是「前 10 行含目标页」（46%），所以输出前 10 行（按页折叠后为前 10 页/族）
MIN_LINE = 6  # 沿用 report 的 bm25.py：短于 6 字的行（空行、标题碎片）不进索引
K1, B = 1.2, 0.75  # 沿用 report 的 bm25.py（BM25 常用默认值）
FORUM_WAIT = 5  # 秒：引擎冷查询实测约 1 秒（精排 128 条），首查要加载模型；超了只出 wiki 行
# 搜一次就给正文（#2243，用户 12-02「模型自己搜他搜到怎么出来」）：前几条命中把所在整节（命中行上面最近的标题到下一个
# 同级或更高的标题）原样跟在后面，不用再 sed / bothouse ctx 取第二次。12-01 实测整节中位 42 行、3323 字，
# 同页差行的 18 轮里整节救回 11 轮、±12 行只救 7 轮（forum-modern-1201 rethink-4lines-1202 第 3 路）。
SECTION_HITS = 3  # 带整节的命中条数，其余照旧一行
SECTION_CHARS = 3000  # 一节超过这么多字就截在行尾，给出剩下的行号区间
# 论坛帖和 wiki 行混排（#2247，12-02 实测搜「老鼠仓」：论坛里没有这件事，引擎照样按向量凑满 10 条、精排分全是负的，
# 却固定排在 wiki 前面，真正那行掉到第 11）。照每轮推送的门槛（#2224「精排分 >0 才推」）先去掉不相关的论坛帖，
# 再和 wiki 行按名次做 RRF 合并（ES/OpenSearch 混合检索的默认做法，k=60 同引擎 RRF_K）。真实轮次回放 64 轮
# 「目标进前 3」：改前 27、只看 wiki 40、这样合并 41；用 bge 把两边统一重打分只有 34（角色查询多是关键词堆）。
FORUM_MIN_CE = 0
RRF_K = 60


def toks(text):
    """中文按二字切分；英文取 >=2 字符的词；数字取 >=3 位（端口、IP 段、编号）。同 bm25.py。"""
    text = text.lower()
    out = []
    for s in re.findall(r"[一-鿿]+", text):
        out += [s[i:i + 2] for i in range(len(s) - 1)]
    out += re.findall(r"[a-z][a-z0-9_.\-]{1,}|\d{3,}", text)
    return out


# ---- 模糊搜索（#2250，用户 12-02「模糊搜索应该是论坛的标准啊」「做吧」）：照 ES/Lucene 的几层做，不自创 ----
# ① 单字：ES cjk_bigram 过滤器「不和别的汉字相连的单字按单字输出」（output_unigrams 关着时的默认行为）。
#    toks 只切二字，「号上 12 粉」里的「粉」进不了索引，搜「粉」一条都出不来。toks 本身不动（论坛引擎、lessons 也用它）。
# ② 纠错：查询里索引中根本没有的英文词才纠（ES term suggester 默认 suggest_mode=missing；12-02 回放实测对已有的词也扩，
#    smb、nas 这种短词被扩成一堆近似词，第一条中少 2 轮）。纠法照 ES match 的 fuzziness=AUTO（Lucene FuzzyQuery）：3–5 个字母容 1 处错、6 个以上容 2 处，
#    换位算 1 处（fuzzy_transpositions 默认开），每个词最多扩 50 个（max_expansions 默认 50）；
#    扩出来的词按 Lucene FuzzyTermsEnum 打折：1 - 错几处 / 两词较短的长度。「cloab」能搜到「colab」。
# ③ 同义词：ES synonym 过滤器的 Solr 格式词表，一行一组「a, b, c」，组内互相当同一个词（等权）。
#    词表放 <wiki>/bin/synonyms.txt（同 ES 放 config 目录、由维护的人改）；没有这个文件就没有同义词。
# ④ 纯跳转行降权：只写「→ [[某页]]」「见 [[某页]]」的行照 ES boosting 查询的 negative_boost 乘 0.5，
#    搜「老鼠仓」时它们排在讲事实的行后面（12-02 实测第二、三名是跳转行）；一页最好的那行也只是跳转行的，整页排到最后
#    （它指的页本来就会自己出现，同 Google「已省略相似结果」把重复的放到后面）。
# 没上的两层：向量按意思找（gate embed_svc，Qwen3-Embedding）和关键词按名次合并，64 轮回放 RRF 救 5 丢 8、
#    Typesense 默认 0.7/0.3 加权救 2 丢 4，各种权重都是净亏（角色自己搜打的是关键词堆，字面命中的对行被按意思挤下去）；
#    拼音（ES pinyin 插件）：23 轮没进前 3 的里没有一轮是同音错字，且要装 pypinyin，本脚本只用标准库。
FUZZY_MAX_EXPANSIONS = 50
MORE_LINES = 3  # 同页另露几行：同 ES highlight number_of_fragments 默认 5 的量级，这里一行一条、留 3 条不挤占别的页
JUMP_BOOST = 0.5
# ⑤ 先后（只调排序，行都还在）：现状、关键事实节里的行是现行说法，乘 NOW_BOOST；【旧】行（历史节、写着「曾以为…→」的）和
#    手册目录行（「- 手册 X（…夜里起草）」、手册目录/下架页）乘 OLD_BOOST，排到现状行后面。12-08 回放 8 个口语问题，
#    前 5 条有答案的只有 4 个：目录行和旧行挤在答案前面（NAS 地址的 nas.md:22 排第 6）。
NOW_BOOST, OLD_BOOST = 1.3, 0.5
NOW_HEADS = ("现状", "关键事实")
_CATALOG = re.compile(r"^[\s>*-]*(?:【旧】)?[\s>*-]*手册\s+[\w.-]+（")
SYNONYMS = "synonyms.txt"
_CJK = re.compile(r"[一-鿿]+")
_LATIN = re.compile(r"[a-z][a-z0-9_.\-]{1,}")
_JUMP = re.compile(r"→\s*\[\[|^[\s>*-]*(?:详见|参见|见)\s*\[\[")  # 「标题 → [[页]]」或整行「见 [[页]]」；事实行末尾的「见 [[页]]」是出处，不算


def singles(text):
    """单独成字的汉字（①）。"""
    return [s for s in _CJK.findall(text) if len(s) == 1]


def analyze(text):
    """检索入口和查询用的词 = toks + 单独成字的汉字。"""
    return toks(text) + singles(text)


def fuzziness(term):
    """ES fuzziness AUTO：0–2 个字母不容错，3–5 容 1，6 以上容 2。"""
    return 0 if len(term) < 3 else 1 if len(term) < 6 else 2


def edits(a, b, cap):
    """Damerau（相邻换位算 1）编辑距离，超过 cap 提前返回 cap+1。"""
    if abs(len(a) - len(b)) > cap:
        return cap + 1
    prev2, prev = None, list(range(len(b) + 1))
    for i in range(1, len(a) + 1):
        cur = [i] + [0] * len(b)
        for j in range(1, len(b) + 1):
            cur[j] = min(prev[j] + 1, cur[j - 1] + 1, prev[j - 1] + (a[i - 1] != b[j - 1]))
            if i > 1 and j > 1 and a[i - 1] == b[j - 2] and a[i - 2] == b[j - 1]:
                cur[j] = min(cur[j], prev2[j - 2] + 1)
        if min(cur) > cap:
            return cap + 1
        prev2, prev = prev, cur
    return prev[-1]


def load_synonyms(root):
    """<wiki>/bin/synonyms.txt → [[词, 词, …], …]（小写）。"""
    try:
        text = (Path(root) / "bin" / SYNONYMS).read_text(encoding="utf-8")
    except OSError:
        return []
    groups = []
    for line in text.splitlines():
        words = [w.strip().lower() for w in line.split("#", 1)[0].split(",") if w.strip()]
        if len(words) > 1:
            groups.append(words)
    return groups


def _pages(root):
    # 走目录时就剪掉不搜的：点开头的、bin、没有 README.md 的目录整棵不进。原先 rglob 全量再筛，
    # 要把 .ingest-archives 的 4.5 万份存档逐个走一遍，一次搜索 5 秒里 4 秒花在这（#2464 实测）。
    found = []
    for dirpath, dirs, files in os.walk(root):
        d = Path(dirpath)
        rel_dir = d.relative_to(root).parts
        keep = []
        for name in dirs:
            if name.startswith(".") or (not rel_dir and name == "bin"):
                continue
            # 每一级目录都要有 README.md：没有的是脚本写的数据目录（如 refs/media/），不是子域
            # episodes/：存来龙去脉（episodes.py，#2428）写的数据，没有 README 也搜（只搜它下面一层）
            if (d / name / "README.md").exists() or (not rel_dir and name == "episodes"):
                keep.append(name)
        dirs[:] = keep
        if not rel_dir:
            continue
        if rel_dir[0] == "episodes" and not (d / "README.md").exists():
            dirs[:] = []
            if len(rel_dir) > 1:
                continue
        for name in files:
            if name.endswith(".md") and name != "README.md" and not name.startswith("."):
                found.append(d / name)
    for p in sorted(found):
        yield p.relative_to(root).as_posix(), p.read_text(errors="ignore").split("\n")


class Index:
    def __init__(self, root=WIKI, scored=False, today=None):
        self.root = Path(root)
        self.scored = bool(scored and forum_scores)
        self.lines, self.desc, self.weight = [], {}, []
        for rel, txt in _pages(self.root):
            start = 0
            if txt and txt[0] == "---":
                for j in range(1, len(txt)):
                    if txt[j] == "---":
                        start = j + 1
                        break
            m = re.search(r"^description:\s*(.+)$", "\n".join(txt[:start]), re.M)
            self.desc[rel] = m.group(1).strip().strip('"') if m else ""
            sec, fence = "", False
            ref = None
            if wiki_search is not None:
                ages = [a for a in (wiki_search.age_days(t, today) for t in txt[start:]) if a is not None]
                ref = (today or datetime.date.today()) - datetime.timedelta(days=min(ages)) if ages else today
            catalog_page = "manuals-catalog" in rel or rel.endswith("archived-manuals.md")
            for k in range(start, len(txt)):
                if txt[k].lstrip().startswith("```"):
                    fence = not fence
                elif not fence and (m := re.match(r"##\s+(.*)", txt[k])):
                    sec = re.sub(r"[（(].*", "", m.group(1)).strip()
                if len(txt[k].strip()) >= MIN_LINE:
                    self.lines.append((rel, k + 1, txt[k], toks(txt[k])))
                    old = sec in OLD_HEADS or OLD_LINE.search(txt[k]) or catalog_page or _CATALOG.match(txt[k])
                    w = OLD_BOOST if old else NOW_BOOST if sec in NOW_HEADS else 1.0
                    # ⑥ 日期新的在前（12-08，用户「记忆推送测试…一直推1126的」）：同一件事新旧多条时，行里写的日期越旧乘得越小，
                    #    用门闸推送同一套 wiki_search.decay（7 天内不降、每 14 天减半、最低 0.3、「用户定/原话」「定案」行不降）。
                    #    「今天」换成「这页最新那行的日期」：只在同一页里比新旧，页内最新的不降、旧的降；整页都是旧的不降（对照全局按今天算，
                    #    13 题回放从 9 掉到 7：答案本来就是旧页上的稳定事实，按今天算会让它们输给近几天写的无关行）。
                    #    行里没日期的不受影响；只是乘数，行都还在。
                    if wiki_search is not None:
                        w *= wiki_search.decay(txt[k], ref)
                    self.weight.append(w)
        n = max(len(self.lines), 1)
        self.avg = sum(len(l[3]) for l in self.lines) / n or 1
        self.inv = collections.defaultdict(list)
        for i, l in enumerate(self.lines):
            for t, c in collections.Counter(l[3] + singles(l[2])).items():  # 单字只加检索入口，不算进行长（BM25 的 dl 仍按 toks）
                self.inv[t].append((i, c))
        self.idf = {t: math.log(1 + (n - len(p) + .5) / (len(p) + .5)) for t, p in self.inv.items()}
        self.latin = [t for t in self.inv if _LATIN.fullmatch(t)]
        self.synonyms = load_synonyms(self.root)

    def clauses(self, query):
        """查询拆成子句，每句是几个说法 [(打折, [词…]), …]，一行在这句上的分取说法里最高的（同 ES 同义词、fuzzy 的 dis_max）。
        同义词组（③）在查询里出现就整组成一句；其余每个词一句，英文词带上容错扩出来的词（②）。"""
        q, out, used = query.lower(), [], set()
        for group in getattr(self, "synonyms", ()):
            hit = [w for w in group if (re.search(rf"(?<![a-z0-9]){re.escape(w)}(?![a-z0-9])", q) if _LATIN.fullmatch(w) else w in q)]
            if hit:
                out.append([(1.0, analyze(w)) for w in group])
                used.update(t for w in hit for t in analyze(w))
        for t in dict.fromkeys(analyze(q)):
            if t in used:
                continue
            alts = [(1.0, [t])]
            cap = fuzziness(t) if _LATIN.fullmatch(t) and t not in self.inv else 0  # 只纠索引里没有的词（ES term suggester suggest_mode=missing）
            if cap:
                near = []
                for v in self.latin:
                    if v != t and abs(len(v) - len(t)) <= cap and (e := edits(t, v, cap)) <= cap:
                        near.append((1 - e / min(len(t), len(v)), len(self.inv[v]), v))
                near.sort(reverse=True)
                alts += [(b, [v]) for b, _, v in near[:FUZZY_MAX_EXPANSIONS]]
            out.append(alts)
        return out

    def scores(self, query):
        """每行的 BM25 分 {行下标: 分}：各子句取最高的说法相加；纯跳转行乘 JUMP_BOOST（④）。"""
        sc = collections.defaultdict(float)
        for alts in self.clauses(query):
            best = collections.defaultdict(float)
            # 容错扩出来的词按其中最常见那个词的 idf 算（Lucene top_terms_blended_freqs，ES match fuzziness 的默认改写）：
            # 罕见的错拼（followup、keyw）不会因为 idf 高反压原词
            blend = min((self.idf[w[0]] for _, w in alts if len(w) == 1 and w[0] in self.idf), default=None) if len(alts) > 1 and all(len(w) == 1 for _, w in alts) else None
            for boost, words in alts:
                got = collections.defaultdict(float)
                for t in words:
                    idf = blend if blend is not None else self.idf.get(t, 0)
                    for i, c in self.inv.get(t, ()):
                        dl = len(self.lines[i][3])
                        got[i] += idf * c * (K1 + 1) / (c + K1 * (1 - B + B * dl / self.avg))
                for i, v in got.items():
                    best[i] = max(best[i], boost * v)
            for i, v in best.items():
                sc[i] += v
        for i in sc:
            if _JUMP.search(self.lines[i][2]):
                sc[i] *= JUMP_BOOST
            sc[i] *= self.weight[i]
        return sc

    def rank(self, query, k=TOP):
        """前 k 行在 self.lines 里的下标。"""
        sc = self.scores(query)
        return sorted(sc, key=lambda i: -sc[i])[:k]

    def search(self, query, k=TOP):
        """Top k lines as (path relative to the wiki, 1-based line number, line text)."""
        return [self.lines[i][:3] for i in self.rank(query, k)]

    def search_pages(self, query, k=TOP):
        """Show the best line per page family, with its count and other matching pages.
        每页再带最多 MORE_LINES 条同页命中行 (行号, 原文)（第 6 项），同 ES highlight number_of_fragments：
        一页命中好几行时讲事实的行也露出来，不只露分最高的那行（12-02「老鼠仓」只露 55 行，38、40 行被合进「命中 4 行」）。"""
        hits = self.search(query, k=len(self.lines))
        per_page = collections.Counter(rel for rel, _, _ in hits)
        out, where = [], {}
        for rel, ln, text in hits:
            family = self.family(rel)
            if family not in where:
                if len(out) == k:
                    continue
                where[family] = len(out)
                out.append([rel, ln, text, per_page[rel], [], []])
            else:
                row = out[where[family]]
                if rel != row[0]:
                    if rel not in row[4]:
                        row[4].append(rel)
                elif _bare(text) != _bare(row[2]):
                    row[5].append((ln, text))
        # 同帖新楼先露（12-08）：和最好那行同一个帖号、楼数更大（= 更新）的命中行排到同页另露行的最前（其余仍按分数），
        # 新数那行常缺查询里那个词、分低，不靠分数就挤不进 MORE_LINES。只在已命中的行里挪，没命中的行不会进来。
        for row in out:
            b = _floor(row[2])
            if b:
                row[5].sort(key=lambda x: 0 if (f := _floor(x[1])) and f[0] == b[0] and f[1] > b[1] else 1)
            del row[5][MORE_LINES:]
        if self.scored:
            out = forum_scores.rerank(out, self.root)
        out.sort(key=lambda row: bool(_JUMP.search(row[2])))  # 稳定排序：最好一行只是跳转的页挪到最后（④）
        return [tuple(row) for row in out]

    def family(self, rel):
        """Return the shortest same-directory page stem that owns this prefix family."""
        if not hasattr(self, "_fam"):
            stems = collections.defaultdict(set)
            for path in self.desc:
                directory, _, name = path.rpartition("/")
                stems[directory].add(name[:-3])
            self._fam = {}
            for path in self.desc:
                directory, _, name = path.rpartition("/")
                stem = name[:-3]
                roots = [candidate for candidate in stems[directory]
                         if stem == candidate or stem.startswith(candidate + "-")]
                base = min(roots, key=len)
                self._fam[path] = f"{directory}/{base}.md" if directory else f"{base}.md"
        return self._fam[rel]

    def candidates(self, text, k=TOP):
        """Return the page families most likely related to a transcript block."""
        return [self.family(rel) for rel, *_ in self.search_pages(text, k)]


def section(path, ln):
    """命中第 ln 行所在的整节：(起行, 止行, 各行)。起 = 上面最近的 # 标题（没有就是 frontmatter 后第一行），
    止 = 下一个同级或更高的标题之前。代码块里的 # 不算标题。"""
    txt = Path(path).read_text(errors="ignore").split("\n")
    body = 0
    if txt and txt[0] == "---":
        body = next((j + 1 for j in range(1, len(txt)) if txt[j] == "---"), 0)
    heads, fence = {}, False
    for i in range(body, len(txt)):
        if txt[i].lstrip().startswith("```"):
            fence = not fence
        elif not fence and (m := re.match(r"(#{1,6})\s", txt[i])):
            heads[i] = len(m.group(1))
    top = max((i for i in heads if i <= ln - 1), default=body)
    level = heads.get(top, 0)
    end = next((i for i in sorted(heads) if i > top and (not level or heads[i] <= level)), len(txt))
    while end > top + 1 and not txt[end - 1].strip():
        end -= 1
    return top + 1, end, txt[top:end]


# 同每轮推送的【旧】标（gate/ctxsvc.py OLD_HEADS、OLD_LINE）：历史节里的、写着「曾以为…→」「过时」的是被推翻的旧说法。
# 角色自己搜时没有这个标，把旧待办、旧数字当现状报给用户（#2476）。只加标，排序不动。
OLD_HEADS = ("历史",)
OLD_LINE = re.compile(r"曾(?:以为|选|用|定|提)|→\s*因(?!此)|^\s*[-*]\s*过时[：:]")


def old_marks(path):
    """这页哪些行是旧说法：{行号}。只看 ## 节名；代码块里的 # 不算标题。"""
    out, sec, fence = set(), "", False
    for n, line in enumerate(Path(path).read_text(encoding="utf-8", errors="ignore").split("\n"), 1):
        if line.lstrip().startswith("```"):
            fence = not fence
        elif not fence and (m := re.match(r"##\s+(.*)", line)):
            sec = re.sub(r"[（(].*", "", m.group(1)).strip()
        elif sec in OLD_HEADS or OLD_LINE.search(line):
            out.add(n)
    return out


def show_section(path, shown_path, ln):
    a, b, rows = section(path, ln)
    out, used = [], 0
    for i, r in enumerate(rows):
        r = _bare(r) if _FLOOR_TAG.search(r) else r
        if used + len(r) > SECTION_CHARS and out:
            out.append(f"    └ 本节后面还有 {b - a - i + 1} 行：sed -n '{a + i},{b}p' {shown_path}")
            break
        out.append("    | " + r)
        used += len(r) + 1
    else:
        out.append("    └")
    return f"    ┌ 整节 第 {a}-{b} 行\n" + "\n".join(out)


def main():
    args, root = sys.argv[1:], WIKI
    if "--root" in args[:-1]:
        i = args.index("--root")
        root, args = Path(args[i + 1]).resolve(), args[:i] + args[i + 2:]
    q = " ".join(args)
    if not q.strip():
        sys.exit("usage: python3 ~/wiki/bin/search.py [--root DIR] <query>")
    idx = Index(root, scored=True)
    m = re.fullmatch(r"\s*\[?#?([0-9a-f]{10})\]?\s*", q)  # 推送行尾的 [#编号]（gate ctxsvc.exp_id = 这行内容 sha1 前 10 位）
    if m:
        shown = "~/" + str(root.relative_to(Path.home())) if root.is_relative_to(Path.home()) else str(root)
        found = [(rel, ln, t) for rel, ln, t, _ in idx.lines if hashlib.sha1(_bare(t).encode()).hexdigest()[:10] == m.group(1)]
        for rel, ln, t in found:
            print(f"{shown}/{rel}:{ln}  {_bare(t)}")
        if not found:
            print("(no hits)")
        return
    posts = forum_engine.search(root, q, size=TOP, kind="all", timeout=FORUM_WAIT) if forum_engine else None
    posts = [h for h in posts or [] if (h.get("ce") or 0) > FORUM_MIN_CE]
    hits = idx.search_pages(q)
    names, bodies = [], []
    if not hits and not posts:
        print("(no hits)")
    shown = "~/" + str(root.relative_to(Path.home())) if root.is_relative_to(Path.home()) else str(root)
    rows = [(1 / (RRF_K + i + 1), 0, i, h) for i, h in enumerate(hits)] + [(1 / (RRF_K + j + 1), 1, j, h) for j, h in enumerate(posts)]
    for _, forum, i, h in sorted(rows, key=lambda r: (-r[0], r[1]))[:TOP]:  # 同名次 wiki 在前
        if forum:
            names.append(f"【论坛】{h.get('title')}  {h.get('url')}")
            bodies.append(f"▼ 【论坛】{h.get('title')}\n    — {h.get('snippet') or ''}")
            continue
        rel, ln, text, count, family, lines = h
        tag = forum_scores.label(forum_scores.entry_id(rel, text, root)) if idx.scored else ""
        more = f"；同族另有 {', '.join(Path(page).name for page in family)}" if family else ""
        old = old_marks(root / rel)
        tag = ("【旧】" if ln in old else "") + tag
        names.append(f"{shown}/{rel}:{ln}  {tag}{_bare(text)}")
        bodies.append(f"▼ {shown}/{rel}:{ln}\n    — {idx.desc[rel]}（本页命中 {count} 行{more}）")
        if i < SECTION_HITS:  # 同页另几条命中行和整节一样只给前几条，后面的照旧一行
            for n, t in lines:
                bodies.append(f"    · {n} 行  {'【旧】' if n in old else ''}{_bare(t)}")
            bodies.append(show_section(root / rel, f"{shown}/{rel}", ln))
    # 名单先出、正文在后（#2494）：12-05 到 12-07 角色真实搜了 97 次，次次接 head/grep 截断，第一条的整节就占满，
    # 后 9 名多半没看到，要的行其实在名单里。
    if names:
        print("\n".join(names + ["── 以上是全部命中，下面是各条的说明和前几条的整节 ──"] + bodies))

if __name__ == "__main__":
    main()
