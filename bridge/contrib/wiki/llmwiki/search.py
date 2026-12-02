#!/usr/bin/env python3 -I
"""One-shot fact search over every topic page of ~/wiki, line by line (BM25, lexical only, no model).

  python3 ~/wiki/bin/search.py <query>
  python3 ~/wiki/bin/search.py --root DIR <query>   search the wiki at DIR (a teammate's bin/search.py does this)

Prints the top pages as `path:line  text` (the page's best line) plus its description, how many of its lines hit,
and the other pages of its family it folded in (SOP v2: a page shows once, a prefix family X.md/X-*.md once, so the
first hits are different things, not slices of one page). Hits come from any domain or subdomain in one call, so
finding a fact does not walk MEMORY.md → README → page.
Indexed: every page under a directory that has README.md (domains, subdomains at any depth).
Skipped: MEMORY.md / log.md / CLAUDE.md at the root, README.md, hidden dirs, bin/, frontmatter, and data
dirs without README.md (e.g. refs/media/, written by a script).
Tokenizer and scoring are the same as /tmp/wiki-retrieval-eval/bm25.py (report.md, 2026-10-18).
"""
import collections, hashlib, importlib.util, math, os, re, sys
from pathlib import Path

_FLOOR_TAG = re.compile(r"\s*<!-- 帖 t[0-9a-f]{10}·\d+楼.*?-->\s*$")  # 楼层帖标注（#1177，同 forum_scores.TAG）：算编号、显示时去掉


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


def _pages(root):
    for p in sorted(root.rglob("*.md")):
        rel = p.relative_to(root)
        if len(rel.parts) < 2 or p.name == "README.md" or rel.parts[0] == "bin" \
                or any(x.startswith(".") for x in rel.parts):
            continue
        # 每一级目录都要有 README.md：没有的是脚本写的数据目录（如 refs/media/），不是子域
        if all((root.joinpath(*rel.parts[:i]) / "README.md").exists() for i in range(1, len(rel.parts))):
            yield rel.as_posix(), p.read_text(errors="ignore").split("\n")


class Index:
    def __init__(self, root=WIKI, scored=False):
        self.root = Path(root)
        self.scored = bool(scored and forum_scores)
        self.lines, self.desc = [], {}
        for rel, txt in _pages(self.root):
            start = 0
            if txt and txt[0] == "---":
                for j in range(1, len(txt)):
                    if txt[j] == "---":
                        start = j + 1
                        break
            m = re.search(r"^description:\s*(.+)$", "\n".join(txt[:start]), re.M)
            self.desc[rel] = m.group(1).strip().strip('"') if m else ""
            for k in range(start, len(txt)):
                if len(txt[k].strip()) >= MIN_LINE:
                    self.lines.append((rel, k + 1, txt[k], toks(txt[k])))
        n = max(len(self.lines), 1)
        self.avg = sum(len(l[3]) for l in self.lines) / n or 1
        df = collections.Counter(t for l in self.lines for t in set(l[3]))
        self.idf = {t: math.log(1 + (n - c + .5) / (c + .5)) for t, c in df.items()}
        self.inv = collections.defaultdict(list)
        for i, l in enumerate(self.lines):
            for t, c in collections.Counter(l[3]).items():
                self.inv[t].append((i, c))

    def search(self, query, k=TOP):
        """Top k lines as (path relative to the wiki, 1-based line number, line text)."""
        sc = collections.defaultdict(float)
        for t in set(toks(query)):
            for i, c in self.inv.get(t, ()):
                dl = len(self.lines[i][3])
                sc[i] += self.idf[t] * c * (K1 + 1) / (c + K1 * (1 - B + B * dl / self.avg))
        top = sorted(sc.items(), key=lambda x: -x[1])[:k]
        return [self.lines[i][:3] for i, _ in top]

    def search_pages(self, query, k=TOP):
        """Show the best line per page family, with its count and other matching pages."""
        hits = self.search(query, k=len(self.lines))
        per_page = collections.Counter(rel for rel, _, _ in hits)
        out, where = [], {}
        for rel, ln, text in hits:
            family = self.family(rel)
            if family not in where:
                if len(out) == k:
                    continue
                where[family] = len(out)
                out.append([rel, ln, text, per_page[rel], []])
            elif rel != out[where[family]][0] and rel not in out[where[family]][4]:
                out[where[family]][4].append(rel)
        if self.scored:
            out = forum_scores.rerank(out, self.root)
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
    if not hits and not posts:
        print("(no hits)")
    shown = "~/" + str(root.relative_to(Path.home())) if root.is_relative_to(Path.home()) else str(root)
    rows = [(1 / (RRF_K + i + 1), 0, i, h) for i, h in enumerate(hits)] + [(1 / (RRF_K + j + 1), 1, j, h) for j, h in enumerate(posts)]
    for _, forum, i, h in sorted(rows, key=lambda r: (-r[0], r[1]))[:TOP]:  # 同名次 wiki 在前
        if forum:
            print(f"【论坛】{h.get('title')}  {h.get('url')}\n    — {h.get('snippet') or ''}")
            continue
        rel, ln, text, count, family = h
        tag = forum_scores.label(forum_scores.entry_id(rel, text, root)) if idx.scored else ""
        more = f"；同族另有 {', '.join(Path(page).name for page in family)}" if family else ""
        print(f"{shown}/{rel}:{ln}  {tag}{_bare(text)}\n    — {idx.desc[rel]}（本页命中 {count} 行{more}）")
        if i < SECTION_HITS:
            print(show_section(root / rel, f"{shown}/{rel}", ln))

if __name__ == "__main__":
    main()
