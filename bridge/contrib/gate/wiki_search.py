"""wiki 的逐行 BM25 检索（纯词法，不用模型）：给 ctxsvc.py 找每轮相关的 wiki 页。

照搬 llm-wiki 作者本机 ~/wiki/bin/search.py 的分词和打分（公开的 zuiho-kai/llm-wiki 里还没有这个脚本），
只把 wiki 路径改成参数。适用 llm-wiki 的分层：每一级目录都有 README.md 的 *.md 才算 wiki 页。

    python3 wiki_search.py <wiki 目录> <查询>
"""
import collections, datetime, math, os, re, sys
from pathlib import Path

TOP = 10  # 来源：原 search.py，作者回放评测测的是「前 10 行含目标页」
MIN_LINE = 6  # 来源：原 search.py，短于 6 字的行（空行、标题碎片）不进索引
K1, B = 1.2, 0.75  # 来源：原 search.py（BM25 常用默认值）
# 帖分加在帖里每一楼上，正文一个词没中的楼也拿到同样的分：一个 50 楼的兜底帖（页标题带「能不能」）就能占满候选，
# 对题的行进不来（11-30 eval-b「能不能搞搞rsi和开销降低」前 20 条全是家规盘点页）。推送同一帖只推一楼，
# 只靠帖标题进来的楼留前 3 楼就够重排判；正文命中的楼不限。
HEAD_ONLY_PER_THREAD = 3
# 旧行降分：行里写的日期越旧分越低（用户 2026-10-28 定「给记忆推送按日期和重要度降权」；推送前 10 行 22% 早于 7 天）
GRACE, HALF, FLOOR = 7, 14, 0.3  # 7 天内不降；之后每 14 天减半；最低留 3 成，旧事实仍搜得到
_DATE = re.compile(r"(?<![\d-])(?:(20\d\d)-)?(1[0-2]|0?[1-9])-([0-2]?\d|3[01])(?![\d-])")
_PIN = re.compile(r"用户[^。\n]{0,12}(?:定|原话)|定案|常驻")  # 用户定的、定案：不降（相当于置顶）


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


def _pages(root, followlinks=True):
    """wiki 页：每一级目录都有 README.md 的 *.md（没有的是脚本写的数据目录，不是子域）。
    边走边剪：点开头的目录、顶层 bin、没 README.md 的目录整棵不进。12-03 实测 ~/wiki 的 .ingest-archives 有 5.7 万个 .md，
    原先 rglob 全走一遍再筛，建索引 2.2 秒里 1.4 秒花在这（#2556）。"""
    root = Path(root)
    found = []
    if not followlinks:
        root = root.resolve()
    for d, dirs, files in os.walk(root, followlinks=followlinks):
        top = Path(d) == root
        if not followlinks:
            # resolve() also detects Windows junctions, which are not always symlinks.
            dirs[:] = [x for x in dirs if (Path(d) / x).resolve() == Path(d) / x]
        # 顶层 episodes/：存来龙去脉写的数据（wiki 程序 episodes.py，#2428，默认关），没有 README 也搜
        dirs[:] = [x for x in dirs if not x.startswith(".") and not (top and x == "bin")
                   and ((Path(d) / x / "README.md").exists() or (top and x == "episodes"))]
        if top:
            continue
        found += [Path(d) / f for f in files if f.endswith(".md") and f != "README.md" and not f.startswith(".")]
    for p in sorted(found):
        if followlinks or p.resolve() == p:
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

    def __init__(self, root, followlinks=True):
        self.lines, self.desc = [], {}
        heads, raw = {}, []
        for rel, txt in _pages(Path(root), followlinks):
            start = 0
            if txt and txt[0] == "---":
                for j in range(1, len(txt)):
                    if txt[j] == "---":
                        start = j + 1
                        break
            m = re.search(r"^description:\s*(.+)$", "\n".join(txt[:start]), re.M)
            self.desc[rel] = m.group(1).strip().strip('"') if m else ""
            heads[rel] = next((x[2:].strip() for x in txt[start:] if x.startswith("# ")), "")
            for k in range(start, len(txt)):
                if len(txt[k].strip()) >= MIN_LINE:
                    raw.append((rel, k + 1, txt[k]))
        th_text, self.thread = {}, []  # 帖 → 帖标题 + 帖说明；每行所在的帖
        for rel, ln, line in raw:
            m = _TAG.search(line)
            if m:
                th = m.group(1)
                if m.group(2) or m.group(3):
                    th_text[th] = f"{m.group(2) or ''} {m.group(3) or ''}".strip()
                body = line[:m.start()]
            else:
                th, body = "page:" + rel, line
                th_text.setdefault(th, heads.get(rel, ""))
            self.thread.append(th)
            self.lines.append((rel, ln, line, toks(body)))
        self._stats(th_text)

    def _stats(self, th_text):
        """self.lines、self.thread 定好后算打分表（行的 BM25 + 帖字段 BM25）。"""
        self.thread_title = th_text
        today = datetime.date.today()
        self.decay = [decay(l[2], today) for l in self.lines]
        n = max(len(self.lines), 1)
        self.avg = sum(len(l[3]) for l in self.lines) / n or 1
        df = collections.Counter(t for l in self.lines for t in set(l[3]))
        self.idf = {t: math.log(1 + (n - c + .5) / (c + .5)) for t, c in df.items()}
        self.inv = collections.defaultdict(list)
        for i, l in enumerate(self.lines):
            for t, c in collections.Counter(l[3]).items():
                self.inv[t].append((i, c))
        # 帖字段：同一套 BM25（K1、B），文档 = 帖标题 + 帖说明
        self.floors = collections.defaultdict(list)
        for i, th in enumerate(self.thread):
            self.floors[th].append(i)
        tt = {th: toks(th_text.get(th, "")) for th in self.floors}
        tn = max(len(tt), 1)
        self.tavg = sum(len(v) for v in tt.values()) / tn or 1
        self.tlen = {th: len(v) for th, v in tt.items()}
        tdf = collections.Counter(t for v in tt.values() for t in set(v))
        self.tidf = {t: math.log(1 + (tn - c + .5) / (c + .5)) for t, c in tdf.items()}
        self.tinv = collections.defaultdict(list)
        for th, v in tt.items():
            for t, c in collections.Counter(v).items():
                self.tinv[t].append((th, c))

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

    def rank(self, query, k=TOP):
        """前 k 行在 self.lines 里的下标（向量合并要按行对上两路名单，vector_search.py）。"""
        sc = collections.defaultdict(float)
        qt = set(toks(query))
        for t in qt:
            for i, c in self.inv.get(t, ()):
                dl = len(self.lines[i][3])
                sc[i] += self.idf[t] * c * (K1 + 1) / (c + K1 * (1 - B + B * dl / self.avg))
        ts = collections.defaultdict(float)
        for t in qt:
            for th, c in self.tinv.get(t, ()):
                dl = self.tlen[th]
                ts[th] += self.tidf[t] * c * (K1 + 1) / (c + K1 * (1 - B + B * dl / self.tavg))
        body = set(sc)  # 正文命中的楼
        for th, s in ts.items():
            for i in self.floors[th]:
                sc[i] += s
        for i in sc:
            sc[i] *= self.decay[i]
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
    if sys.argv[1] == "--desktop":
        if len(sys.argv) != 4:
            sys.exit("usage: python3 wiki_search.py --desktop <wiki directory> <query>")
        idx = Index(Path(sys.argv[2]), followlinks=False)
        pages = set()
        for rel, ln, text in idx.search(sys.argv[3]):
            if rel in pages:
                continue
            excerpt = _TAG.sub("", text).strip()
            if len(excerpt) > 110:
                excerpt = excerpt[:110].rstrip() + "…"
            print(f"{rel}:{ln}\n{excerpt}")
            pages.add(rel)
            if len(pages) == 2:
                break
    else:
        idx = Index(Path(sys.argv[1]).expanduser())
        for rel, ln, text in idx.search(" ".join(sys.argv[2:])) or []:
            print(f"{rel}:{ln}  {text.strip()}\n    — {idx.desc[rel]}")
