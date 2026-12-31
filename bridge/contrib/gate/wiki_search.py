"""wiki 的逐行 BM25 检索（纯词法，不用模型）：给 ctxsvc.py 找每轮相关的 wiki 页。

照搬 llm-wiki 作者本机 ~/wiki/bin/search.py 的分词和打分（公开的 zuiho-kai/llm-wiki 里还没有这个脚本），
只把 wiki 路径改成参数。适用 llm-wiki 的分层：每一级目录都有 README.md 的 *.md 才算 wiki 页。

    python3 wiki_search.py <wiki 目录> <查询>
"""
import array, collections, datetime, math, os, re, sys
from pathlib import Path

TOP = 10  # 来源：原 search.py，作者回放评测测的是「前 10 行含目标页」
MIN_LINE = 6  # 来源：原 search.py，短于 6 字的行（空行、标题碎片）不进索引
K1, B = 1.2, 0.75  # 来源：原 search.py（BM25 常用默认值）
# 帖分加在帖里每一楼上，正文一个词没中的楼也拿到同样的分：一个 50 楼的兜底帖（页标题带「能不能」）就能占满候选，
# 对题的行进不来（11-30 eval-b「能不能搞搞rsi和开销降低」前 20 条全是家规盘点页）。推送同一帖只推一楼，
# 只靠帖标题进来的楼留前 3 楼就够重排判；正文命中的楼不限。
HEAD_ONLY_PER_THREAD = 3
# 页→段两级召回（#2542，用户 12-07「我们记忆推送测试，今天才测，结果一直推 1126 的」）：逐行 BM25 只认字面，
# 12-07 才测出的结果行里没有「记忆推送测试」几个字，整页被检索到了、代表行却还是旧口径行。改成页先召回
# （原来的逐行分），页里再取「现状/关键事实」节里最新、最相关的一行当代表行（同 search.py 的 NOW_HEADS 约定）。
NOW_HEADS = ("现状", "关键事实")  # 来源：同 search.py NOW_HEADS（现行说法节）
W_META, W_DOC = 2.0, 1.5  # 来源：同 search.py 的 W_META/W_DOC（ES multi_match 字段加权 / 页→段第一级）
SYNONYMS = "synonyms.txt"  # 来源：~/wiki/bin/synonyms.txt，和 search.py 同一份（ES/Solr 词表格式）
# 旧行降分：行里写的日期越旧分越低（用户 2026-10-28 定「给记忆推送按日期和重要度降权」；推送前 10 行 22% 早于 7 天）
GRACE, HALF, FLOOR = 7, 14, 0.3  # 7 天内不降；之后每 14 天减半；最低留 3 成，旧事实仍搜得到
_DATE = re.compile(r"(?<![\d-])(?:(20\d\d)-)?(1[0-2]|0?[1-9])-([0-2]?\d|3[01])(?![\d-])")
_PIN = re.compile(r"用户[^。\n]{0,12}(?:定|原话)|定案|常驻")  # 用户定的、定案：不降（相当于置顶）
_JUMP = re.compile(r"^\s*(?:[-*]\s*)?(?:→|详见|参见|见)\s*\[\[|^\s*[-*]?\s*\[\[")  # 纯跳转行不当代表行
_RESULT = re.compile(r"\d+\s*(?:题|秒|%|次|轮|条)|命中|答对|上线|合入|改前|改后|PR\s*#?\d+")  # 实测/结果行
_CORRECT = re.compile(r"^\s*[-*]?\s*(?:更正|纠正|修正)")  # 更正行（常引用户原话，仍算新结果）


def age_days(line, today=None):
    """行里最新日期离今天几天；没日期返回 None。只写月-日的，按今年算，晚于今天就算去年。"""
    today = today or datetime.date.today()
    best = None
    for y, m, d in _DATE.findall(line):
        try:
            t = datetime.date(int(y) if y else today.year, int(m), int(d))
        except ValueError:
            continue
        if not y and t > today:
            t = t.replace(year=t.year - 1)
        a = (today - t).days
        if a >= 0 and (best is None or a < best):
            best = a
    return best


def load_synonyms(root):
    """<wiki>/bin/synonyms.txt → [[词, 词, …], …]（小写）。格式、读法同 search.py（ES/Solr synonyms.txt）。"""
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


def _bm25_index(docs):
    """页级 BM25 打分表（docs = {页: [词]}），同 search.py 的 _bm25_index。"""
    pages = [sys.intern(k) for k in docs]
    n = max(len(pages), 1)
    lens = array.array("I", (len(docs[k]) for k in pages))
    avg = sum(lens) / n or 1
    inv = {}
    for pid, k in enumerate(pages):
        for t, c in collections.Counter(docs[k]).items():
            it = sys.intern(t)
            p = inv.get(it)
            if p is None:
                p = array.array("I")
                inv[it] = p
            p.append(pid)
            p.append(c)
    idf = {t: math.log(1 + (n - (len(p) >> 1) + 0.5) / ((len(p) >> 1) + 0.5)) for t, p in inv.items()}
    return pages, lens, avg, inv, idf


def _bm25_scores(bdata, tokens):
    """用页级 BM25 打分表给每页打分 {页: 分}（同 search.py 的 _bm25_scores）。"""
    pages, lens, avg, inv, idf = bdata
    sc = collections.defaultdict(float)
    for t in tokens:
        p = inv.get(t)
        if not p:
            continue
        ti = idf[t]
        for j in range(0, len(p), 2):
            pid = p[j]
            c = p[j + 1]
            dl = lens[pid]
            sc[pid] += ti * c * (K1 + 1) / (c + K1 * (1 - B + B * dl / avg))
    return {pages[pid]: s for pid, s in sc.items()}


def lead_age(line, today=None):
    """行里第一个日期离今天几天（代表行看「这行是哪天写的」，不取行里提到的最晚日期：老行常带一句「12-07 已开」）。"""
    today = today or datetime.date.today()
    for y, m, d in _DATE.findall(line):
        try:
            t = datetime.date(int(y) if y else today.year, int(m), int(d))
        except ValueError:
            continue
        if not y and t > today:
            t = t.replace(year=t.year - 1)
        a = (today - t).days
        if a >= 0:
            return a
    return None


def decay(line, today=None):
    if _PIN.search(line):
        return 1.0
    a = age_days(line, today)
    if a is None or a <= GRACE:
        return 1.0
    return max(FLOOR, 0.5 ** ((a - GRACE) / HALF))


def toks(text):
    """中文按二字切分；英文取 >=2 字符的词；数字取 >=3 位（端口、编号）。"""
    text = text.lower()
    out = []
    for s in re.findall(r"[一-鿿]+", text):
        out += [s[i:i + 2] for i in range(len(s) - 1)]
    out += re.findall(r"[a-z][a-z0-9_.\-]{1,}|\d{3,}", text)
    return out


def _pages(root):
    """wiki 页：每一级目录都有 README.md 的 *.md（没有的是脚本写的数据目录，不是子域）。
    边走边剪：点开头的目录、顶层 bin、没 README.md 的目录整棵不进。12-03 实测 ~/wiki 的 .ingest-archives 有 5.7 万个 .md，
    原先 rglob 全走一遍再筛，建索引 2.2 秒里 1.4 秒花在这（#2556）。"""
    root = Path(root)
    found = []
    for d, dirs, files in os.walk(root, followlinks=True):
        top = Path(d) == root
        # 顶层 episodes/：存来龙去脉写的数据（wiki 程序 episodes.py，#2428，默认关），没有 README 也搜
        dirs[:] = [x for x in dirs if not x.startswith(".") and not (top and x == "bin")
                   and ((Path(d) / x / "README.md").exists() or (top and x == "episodes"))]
        if top:
            continue
        found += [Path(d) / f for f in files if f.endswith(".md") and f != "README.md" and not f.startswith(".")]
    for p in sorted(found):
        yield p.relative_to(root).as_posix(), p.read_text(encoding="utf-8-sig", errors="ignore").split("\n")


# 楼层帖标注（语法同 wiki 程序 forum_rules.TAG，这里只取帖编号和一楼带的题、述；本文件要能单独装，不 import forum_rules，
# test_thread_search 核对两边对同一批标注取出的东西一样）
_TAG = re.compile(r"\s*<!-- 帖 (t[0-9a-f]{10})·\d+楼(?: 结论)?(?: 题「(.*?)」(?= 述「| -->))?(?: 述「(.*?)」(?= -->))?.*?-->\s*$")


class Index:
    """逐行 BM25，外加一个「帖」字段：帖标题和帖说明也参加检索（用户 11-30「改检索：帖标题和帖说明也参加检索」）。
    行 = 楼；帖 = 行尾标注的 t编号（题、述写在一楼那行，同库别的页上的楼也认）；没归帖的行按「一页一帖」兜底，
    帖标题 = 页的第一个「# 」标题、没有说明（同 forum_page 全量论坛的兜底帖）。
    帖字段单独算 BM25（每帖一篇文档，自己的词频表），加到这帖每一楼的分上：命中帖标题/说明时帖里的楼都进候选，
    同帖的楼之间仍按正文分和日期降分排先后。行的正文分按去掉标注后的行算（一楼那行的题、述不再重复算一次）。"""

    def __init__(self, root):
        self.lines, self.desc = [], {}
        self._by_page = collections.defaultdict(list)  # 页 → 行下标（页→段两级召回用）
        self._secs = collections.defaultdict(lambda: collections.defaultdict(list))  # 页 → 节名 → 行下标
        heads, raw = {}, []
        page_meta, page_doc = {}, {}
        for rel, txt in _pages(Path(root)):
            rel = sys.intern(rel)
            start = 0
            if txt and txt[0] == "---":
                for j in range(1, len(txt)):
                    if txt[j] == "---":
                        start = j + 1
                        break
            m = re.search(r"^description:\s*(.+)$", "\n".join(txt[:start]), re.M)
            self.desc[rel] = m.group(1).strip().strip('"') if m else ""
            heads[rel] = next((x[2:].strip() for x in txt[start:] if x.startswith("# ")), "")
            page_meta[rel] = toks(heads[rel]) * 3 + toks(self.desc[rel]) * 2  # 页标题 + description，字段权重同 search.py
            page_doc[rel] = toks("\n".join(txt[start:]))
            sec = ""
            for k in range(start, len(txt)):
                mk = re.match(r"##\s+(.*)", txt[k])
                if mk:
                    sec = sys.intern(re.sub(r"[（(].*", "", mk.group(1)).strip())
                if len(txt[k].strip()) >= MIN_LINE:
                    i = len(raw)
                    raw.append((rel, k + 1, txt[k]))
                    self._by_page[rel].append(i)
                    self._secs[rel][sec].append(i)
        th_text, self.thread = {}, []  # 帖 → 帖标题 + 帖说明；每行所在的帖
        for rel, ln, line in raw:
            m = _TAG.search(line)
            if m:
                th = sys.intern(m.group(1))
                if m.group(2) or m.group(3):
                    th_text[th] = f"{m.group(2) or ''} {m.group(3) or ''}".strip()
            else:
                th = sys.intern("page:" + rel)
                th_text.setdefault(th, heads.get(rel, ""))
            self.thread.append(th)
            self.lines.append((rel, ln, line))
        self._meta_bm25 = _bm25_index(page_meta)
        self._doc_bm25 = _bm25_index(page_doc)
        self.synonyms = load_synonyms(root)
        self._stats(th_text)

    @staticmethod
    def _line_body_toks(line):
        m = _TAG.search(line)
        body = line[:m.start()] if m else line
        return toks(body)

    def _stats(self, th_text):
        """self.lines、self.thread 定好后算打分表（行的 BM25 + 帖字段 BM25）。"""
        self.thread_title = th_text
        today = datetime.date.today()
        self.decay = [decay(l[2], today) for l in self.lines]
        n = max(len(self.lines), 1)
        line_lens = array.array("I")
        inv = {}
        total_len = 0
        for i, l in enumerate(self.lines):
            tl = self._line_body_toks(l[2])
            dl = len(tl)
            line_lens.append(dl)
            total_len += dl
            for t, c in collections.Counter(tl).items():
                it = sys.intern(t)
                p = inv.get(it)
                if p is None:
                    p = array.array("I")
                    inv[it] = p
                p.append(i)
                p.append(c)
        self._line_lens = line_lens
        self.avg = total_len / n or 1
        self.idf = {t: math.log(1 + (n - (len(p) >> 1) + .5) / ((len(p) >> 1) + .5)) for t, p in inv.items()}
        self.inv = inv
        # 帖字段：同一套 BM25（K1、B），文档 = 帖标题 + 帖说明
        floors = collections.defaultdict(lambda: array.array("I"))
        for i, th in enumerate(self.thread):
            floors[th].append(i)
        self.floors = dict(floors)
        tids = list(self.floors.keys())
        self._tids = tids
        tn = max(len(tids), 1)
        tlen = array.array("I")
        tinv = {}
        t_total = 0
        for tid, th in enumerate(tids):
            v = toks(th_text.get(th, ""))
            dl = len(v)
            tlen.append(dl)
            t_total += dl
            for t, c in collections.Counter(v).items():
                it = sys.intern(t)
                p = tinv.get(it)
                if p is None:
                    p = array.array("I")
                    tinv[it] = p
                p.append(tid)
                p.append(c)
        self.tavg = t_total / tn or 1
        self.tlen = tlen
        self.tidf = {t: math.log(1 + (tn - (len(p) >> 1) + .5) / ((len(p) >> 1) + .5)) for t, p in tinv.items()}
        self.tinv = tinv

    def subset(self, keep):
        """只含 keep（{(页, 行号)}）这些行的子索引，帖归属和帖标题沿用本索引；同一套构建，字段不会漏（#2556：
        ctxsvc._decisions 原先手抄字段，11-30 加帖字段后漏了 tinv，定案块每次报错被吞，一次没推出去）。"""
        d = Index.__new__(Index)
        d.desc = self.desc
        pick = [i for i, l in enumerate(self.lines) if (l[0], l[1]) in keep]
        d.lines, d.thread = [self.lines[i] for i in pick], [self.thread[i] for i in pick]
        d._stats({th: self.thread_title.get(th, "") for th in set(d.thread)})
        return d

    def search(self, query, k=TOP):
        """前 k 行：(相对 wiki 的路径, 行号（从 1 起）, 原文)。"""
        return [self.lines[i][:3] for i in self.rank(query, k)]

    def heads(self):
        """{(页, 行号): 这行所在帖的标题 + 说明}（没归帖的是页标题）；重排模型判相关时和行一起看。"""
        if getattr(self, "_heads", None) is None:
            self._heads = {(l[0], l[1]): self.thread_title.get(th, "") for l, th in zip(self.lines, self.thread)}
        return self._heads

    def scores(self, query):
        """逐行 BM25 分 {行下标: 分}（正文 + 帖标题/说明，乘日期降分）。"""
        sc = collections.defaultdict(float)
        qt = self.expand(query) if hasattr(self, "synonyms") else set(toks(query))
        line_lens = self._line_lens
        avg = self.avg
        for t in qt:
            p = self.inv.get(t)
            if not p:
                continue
            ti = self.idf[t]
            for j in range(0, len(p), 2):
                i = p[j]
                c = p[j + 1]
                dl = line_lens[i]
                sc[i] += ti * c * (K1 + 1) / (c + K1 * (1 - B + B * dl / avg))
        body = set(sc)  # 正文命中的楼
        ts = collections.defaultdict(float)
        tlen = self.tlen
        tavg = self.tavg
        for t in qt:
            p = self.tinv.get(t)
            if not p:
                continue
            ti = self.tidf[t]
            for j in range(0, len(p), 2):
                tid = p[j]
                c = p[j + 1]
                dl = tlen[tid]
                ts[tid] += ti * c * (K1 + 1) / (c + K1 * (1 - B + B * dl / tavg))
        tids = self._tids
        for tid, s in ts.items():
            for i in self.floors[tids[tid]]:
                sc[i] += s
        for i in sc:
            sc[i] *= self.decay[i]
        return sc, body

    def expand(self, query):
        """查询词 + 同义词表里命中的整组词（ES synonym 过滤器：组内互相当同一个词，等权）。"""
        q, out = query.lower(), set(toks(query))
        for group in self.synonyms:
            if any(w in q for w in group):
                for w in group:
                    out.update(toks(w))
        return out

    def page_reps(self, query, sc=None):
        """页→段第一级：页级分（元信息 + 整页正文）比逐行最高分还高的页，各出一行代表行。
        页级分高过任何单行 = 整页在讲这件事（不是某一行字面撞上），这时页里最新的结果行才是该露的那行（#2542）。"""
        if getattr(self, "_meta_bm25", None) is None:
            return []
        qt = self.expand(query)
        sc = sc or self.scores(query)[0]
        best = max(sc.values(), default=0.0)
        msc = _bm25_scores(self._meta_bm25, qt)
        dsc = _bm25_scores(self._doc_bm25, qt)
        out = []
        for rel in self._by_page:
            p = W_META * msc.get(rel, 0.0) + W_DOC * dsc.get(rel, 0.0)
            if p > 0 and p >= best:
                i = self.representative(rel, sc)
                if i is not None:
                    out.append((p, i))
        return sorted(out, key=lambda x: -x[0])

    def fresh_rep(self, rel, sc=None):
        """页里 7 天内最新的结果/更正行（#2544）：有实测数字、命中/上线/合入字样，或开头是「更正」。
        「用户定/原话/定案」行不算结果行（同 _PIN）；同一天取分高、再取靠后。没有返回 None。"""
        if getattr(self, "_by_page", None) is None:
            return None
        best = None
        for i in self._by_page.get(rel, ()):
            line = self.lines[i][2]
            if line.lstrip().startswith("#") or _JUMP.search(line):
                continue
            a = lead_age(line)
            if a is None or a > GRACE:
                continue
            if _PIN.search(line) and not _CORRECT.search(line):
                continue
            if not (_CORRECT.search(line) or _RESULT.search(line)):
                continue
            key = (a, -(sc or {}).get(i, 0.0), -i)
            if best is None or key < best[0]:
                best = (key, i)
        return None if best is None else best[1]

    def representative(self, rel, sc):
        """页的代表行：「现状/关键事实」节里日期最新、且和这轮最相关的一行；没有这一节就取页内分最高的一行。
        「用户定/原话/定案」行不算结果行（同 decay 的 _PIN），最新那天里有实测数字的那一行才是今天的结果（#2542）。"""
        cand = []
        for head in NOW_HEADS:
            for i in self._secs.get(rel, {}).get(head, ()):
                line = self.lines[i][2]
                if line.lstrip().startswith("#") or _PIN.search(line) or _JUMP.search(line):
                    continue
                a = lead_age(line)
                if a is not None:
                    cand.append((a, i))
        if not cand:
            return None
        newest = min(a for a, _ in cand)
        return max((i for a, i in cand if a == newest), key=lambda i: sc.get(i, 0.0))

    def representatives(self, query, hits):
        """把每页第一次出现的那行换成这页的代表行（页→段两级召回的第二级）；页里没有现状/关键事实节就原样。
        只换代表行、不删同页别的命中行，也不往名单前面塞页：241 题回放里删行/塞页会把对题行挤出前 5（#2542 实测）。"""
        if getattr(self, "_by_page", None) is None:
            return hits
        sc, _ = self.scores(query)
        out, seen = [], set()
        for h in hits:
            rel = h[0]
            if rel not in seen:
                seen.add(rel)
                i = self.representative(rel, sc)
                if i is not None:
                    h = self.lines[i][:3]
            out.append(h)
        return out

    def add_reps(self, query, hits):
        """把每页今天/昨天才测出的代表行插在这页第一行后面（不删原行、不改页序）；只给 age<=1 的，241 题页序不动（#2542）。"""
        if getattr(self, "_by_page", None) is None:
            return hits
        sc, _ = self.scores(query)
        out, seen = [], set()
        for h in hits:
            out.append(h)
            rel = h[0]
            if rel in seen:
                continue
            seen.add(rel)
            i = self.representative(rel, sc)
            if i is None:
                continue
            r = self.lines[i][:3]
            if (r[0], r[1]) == (h[0], h[1]):
                continue
            age = lead_age(r[2])
            if age is not None and age <= 1:
                out.append(r)
        return out

    def rank(self, query, k=TOP):
        """前 k 行在 self.lines 里的下标（向量合并要按行对上两路名单，vector_search.py）。"""
        sc, body = self.scores(query)
        out, only_head = [], collections.Counter()
        for i, _ in sorted(sc.items(), key=lambda x: -x[1]):
            if i not in body:  # 只靠帖标题/说明进来的楼，每帖最多 HEAD_ONLY_PER_THREAD 楼（同 ES collapse、搜索引擎同站限条）
                th = self.thread[i]
                if only_head[th] >= HEAD_ONLY_PER_THREAD:
                    continue
                only_head[th] += 1
            out.append(i)
            if len(out) >= k:
                break
        return out

if __name__ == "__main__":
    if len(sys.argv) < 3:
        sys.exit("usage: python3 wiki_search.py <wiki 目录> <查询>")
    idx = Index(Path(sys.argv[1]).expanduser())
    for rel, ln, text in idx.search(" ".join(sys.argv[2:])) or []:
        print(f"{rel}:{ln}  {text.strip()}\n    — {idx.desc[rel]}")
