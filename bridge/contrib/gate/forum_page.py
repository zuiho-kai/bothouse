#!/usr/bin/env python3
"""记忆论坛页的数据（bothouse 管理页「记忆论坛」读 gate 的 GET /forum，就是这里的 data()）。

一条记忆 = 一楼回答：一句话标题、赞踩、分数、被推 / 引用次数、来源页、[#编号]。问同一件事的几楼归成一个帖子
（#1177，用户 11-07「一个帖子…下面的回答你可能是错，也可能是对，但是每一个回答他都可以有个权重」）：
归帖记在 wiki 行尾的楼层帖标注（forum_scores.TAG：所属帖子、楼层，一楼那行带标题和描述），编号按去掉标注的行算、旧票不变；
没有归帖表、或某楼不在表里时，这一楼自成一帖。帖子里的楼按同一个 forum_scores 排序，帖子按它最好那楼排。排序、折叠直接用同目录
forum_scores.py（Reddit best / Wilson 下界），不另写算法。推送与投票记录不全量列（用户 11-06 嫌推太多，
forum-decisions 定案），只按条汇总。

照搬自隔壁 vps-arm:/opt/overflow-site/forum.py（#1142 的静态页，用户 11-06 看截图说「这个做成产品」），
数字都沿用那份；路径改成产品的：
- 推送、票：gate 目录（同 memvote.EXP：MEMVOTE_DIR 或本文件所在目录）的 push.jsonl、votes.jsonl
- 页：主 wiki = GATE_WIKI（同 forum_scores.WIKI），「~/」开头的是 HOME 下别的库（角色 wiki）
- 推送时存的原文：<数据目录>/ctx/<哈希>.md（同 ctxsvc.store_dir），页改过也找得回当时那行
"""
import collections, hashlib, json, os, re, sys, threading, time
from pathlib import Path

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE))
import forum_scores as fs  # noqa: E402

EXP = Path(os.environ.get("MEMVOTE_DIR") or HERE)


def _ctx_dir():
    try:
        import datadir
        return Path(getattr(datadir, "guard", lambda p: p)(datadir.data_dir())) / "ctx"
    except ImportError:
        return None


def _jl(path):
    out = []
    try:
        for ln in path.read_text(encoding="utf-8").splitlines():
            try:
                out.append(json.loads(ln))
            except ValueError:
                pass
    except OSError:
        pass
    return out


def epoch(t):
    """记录里的时间是 gate 写的本机时间（ctxsvc.exp_log / memvote 用 time.strftime）→ 秒，网页按看的人的时区显示。"""
    try:
        return int(time.mktime(time.strptime(t, "%Y-%m-%d %H:%M:%S")))
    except (TypeError, ValueError):
        return 0


def _wiki_file(page):
    if page.startswith("~/"):
        return Path.home() / page[2:]
    if os.path.isabs(page):
        return Path(page)
    return fs.WIKI / page


class _Pages:
    """页的行和页头，一次请求内缓存。"""

    def __init__(self):
        self.lines, self.heads, self.hmap = {}, {}, {}

    def by_hash(self, page):
        """{行哈希: 原文}，一页算一次（原来每个编号逐行重算 sha1，上万条推送时几秒）。"""
        if page not in self.hmap:
            self.hmap[page] = {}
            for ln in self.get(page):
                if ln.strip():
                    self.hmap[page].setdefault(_hid(ln), ln.strip())
        return self.hmap[page]

    def get(self, page):
        if page not in self.lines:
            try:
                self.lines[page] = _wiki_file(page).read_text(encoding="utf-8", errors="ignore").splitlines()
            except OSError:
                self.lines[page] = []
        return self.lines[page]

    def head(self, page):
        """(页面标题, 页面描述)：标题取第一个「# 」行，描述取 frontmatter description（沿用 forum.py page_head 的前 40 行）。"""
        if page not in self.heads:
            ls = self.get(page)
            m = re.search(r"^description:\s*(.+)$", "\n".join(ls[:40]), re.M)  # 40 沿用 forum.py page_head
            t = next((x[2:].strip() for x in ls if x.startswith("# ")), "") or Path(page).stem
            self.heads[page] = (t, m.group(1).strip().strip('"') if m else "")
        return self.heads[page]


def _hid(s):
    # 同 forum_scores.entry_id 的行哈希；不走 entry_id，那条每次都解析一遍页路径，几千条推送下逐行调用要几十秒
    return hashlib.sha1(fs.bare(s).encode()).hexdigest()[:10]


def clean(line):
    """wiki 一行 → 读得懂的一句话：去掉列表符、「经验：」等前缀、粗体/代码记号、[[链接]] 方括号（同 ctxsvc._title）。"""
    t = re.sub(r"^[-*\s]+", "", fs.bare(line))
    t = re.sub(r"^(?:经验|用户定|助手定)[：:]\s*", "", t).replace("**", "").replace("`", "")
    return re.sub(r"\[\[([^\]|]+)(?:\|[^\]]*)?\]\]", r"\1", t)


_ctxsvc = []


def is_item(line):
    """同 ctxsvc.is_item：标题行、太短的行不算一条记忆。ctxsvc 只导入一次（全量 8 万行逐行 import 很慢）。"""
    if not _ctxsvc:
        try:
            import ctxsvc
            _ctxsvc.append(ctxsvc.is_item)
        except Exception:  # noqa: BLE001  ctxsvc 依赖没装全时退回同一条规则
            _ctxsvc.append(lambda x: bool(x.strip()) and not x.strip().startswith("#"))
    return _ctxsvc[0](line)


PAIRS = ("（）", "()", "「」", "『』", "“”", "【】", "《》", "[]")  # 括号、引号都算（用户 11-07「引号这一类也一起修掉」）
_OPEN = {a: b for a, b in PAIRS}
_CLOSE = {b for _, b in PAIRS}


def _paired(t):
    """括号、引号都配对。"""
    return all(t.count(a) == t.count(b) for a, b in PAIRS)


def _glued(t, i):
    """t[i] 是网址、时间、数字里的 : , （https://、09:30、1,000），不是断句符。"""
    a, b = t[i - 1:i], t[i + 1:i + 2]
    return t[i] in ":," and (b == "/" or (a.isdigit() and b.isdigit()))


def _break_at(t, marks, lo=0, hi=None):
    """t 里第一个落在括号、引号外的断句符位置；lo..hi 限定断点下标。找不到给 -1。
    开了没关的括号、引号之后都算在里面（不在半句引号里断开，宁可整句当标题）。"""
    want = []
    for i, ch in enumerate(t):
        if ch in _OPEN:
            want.append(_OPEN[ch])
        elif ch in _CLOSE:
            if ch in want:
                while want and want.pop() != ch:
                    pass
        elif not want and ch in marks and i >= lo and (hi is None or i <= hi) and not _glued(t, i):
            return i
    return -1


def title_of(line):
    """帖子标题：第一句（到句号、分号为止），去掉句尾的（日期）括注；第一句太长在冒号、逗号处断开，其余进正文。
    断点只取括号、引号外的；括号、引号里的标点不断，找不到括号外的断点整句当标题（用户定「标题不要截断」）。
    长度 60 / 50 / 4 沿用 forum.py title_of（用户 11-06 看过这版标题）。"""
    t = clean(line)
    i = _break_at(t, "。；;！!？?")
    head = t[:i + 1] if 0 <= i < len(t) - 1 else t
    if len(head) > 60:  # 60 沿用 forum.py title_of
        j = _break_at(head, "：:，,", 4, 50)  # 4、50 沿用 forum.py title_of
        if j >= 0:
            head = head[:j]
    rest = t[len(head):].lstrip("。；;：:，, ")
    head = re.sub(r"\s*[（(][^（）()]*\d{4}-\d\d-\d\d[^（）()]*[）)]\s*$", "", head.rstrip("。；;"))
    return head, rest


def data():
    pages = _Pages()
    ctx = _ctx_dir()

    def stored(h):
        """推送时存的原文：首行「页:行号」，第二行是那条。"""
        if ctx is None:
            return ""
        try:
            ls = (ctx / f"{h}.md").read_text(encoding="utf-8").splitlines()
            return ls[1].strip() if len(ls) > 1 else ""
        except OSError:
            return ""

    texts = {}

    def text_of(cid):
        """编号 页#哈希 → (原文, 页里还在不在)。页里找不到就用推送时存下的原文。"""
        if cid not in texts:
            page, _, h = cid.partition("#")
            now = pages.by_hash(page).get(h, "")
            texts[cid] = (now, True) if now else (stored(h), False)
        return texts[cid]

    def ref_id(r):
        """推送记录 refs 两种写法：新版 页:行#哈希；旧版 页:行（按现在那行算哈希）。"""
        m = re.match(r"^(.*?):(\d+)(?:#([0-9a-f]+))?$", r)
        if not m:
            return None
        page, n, h = m.group(1), int(m.group(2)), m.group(3)
        if not h:
            ls = pages.get(page)
            if not (0 < n <= len(ls)) or not ls[n - 1].strip():
                return None
            h = _hid(ls[n - 1])
        return f"{page}#{h}"

    moved = {}  # 哈希 → 现在带楼层标注的那条 页#哈希（只一处时）；页拆成子页后旧路径上的推送和票并到这里
    for c in _thread_table():
        moved[c.partition("#")[2]] = None if c.partition("#")[2] in moved else c

    def canon(cid):
        """旧页里已没有这行、但同一行（同哈希）带标注搬到了别页：算成那一条，免得一条记忆在帖子里出两楼、一楼显示已删。"""
        if not cid or text_of(cid)[1]:
            return cid
        return moved.get(cid.partition("#")[2]) or cid

    alias = collections.defaultdict(set)  # 并过来的 页#哈希 → 原编号们（算票用）
    pushes, votes = _jl(EXP / "push.jsonl"), _jl(EXP / "votes.jsonl")
    pushed, by_user, last = collections.Counter(), collections.Counter(), {}
    for p in pushes:
        for r in p.get("refs") or []:
            cid = canon(raw := ref_id(r))
            if cid:
                alias[cid].add(raw)
                pushed[cid] += 1
                by_user[cid] += bool(p.get("user"))  # 只有用户轮的推送进排序（用户 11-30 定：定时提示、工作区开工等不算）
                last[cid] = max(last.get(cid, ""), p.get("t", ""))
    cited = collections.Counter()
    voters = collections.defaultdict(collections.Counter)
    for v in votes:
        cid = canon(raw := v.get("id"))
        if not cid:
            continue
        alias[cid].add(raw)
        if v.get("by") == "self":
            cited[cid] += 1
        voters[cid]["outcome" if v.get("by") == "outcome" else f"self:{v.get('voter') or ''}"] += 1
        last[cid] = max(last.get(cid, ""), v.get("t", ""))

    tally = fs.tally()
    counts = {}
    for cid in set(pushed) | set(voters):
        ids = alias[cid] | {cid}
        counts[cid] = (sum(tally.get(a, (0, 0))[0] for a in ids) + fs.SELF_UPS,
                       sum(tally.get(a, (0, 0))[1] for a in ids))
    def folded(cid):
        u, d = counts[cid]
        return u - d < fs.MIN_SCORE

    ranked = sorted(counts, key=lambda c: (folded(c), -fs.confidence(*counts[c]), -by_user[c], c))
    posts = []
    for cid in ranked:
        raw, alive = text_of(cid)
        if raw and not is_item(raw):
            continue  # 标题行等：推送修好前推过的，不当帖子
        page, _, h = cid.partition("#")
        title, rest = title_of(raw) if raw else ("", "")
        u, d = counts[cid]
        pt, pd = pages.head(page)
        posts.append({"id": h, "title": title, "rest": rest, "page": page, "page_title": pt, "page_desc": pd,
                      "ups": u, "downs": d, "score": fs.confidence(u, d), "folded": folded(cid),
                      "alive": alive, "pushed": pushed[cid], "cited": cited[cid], "last": epoch(last.get(cid, "")),
                      "voters": [{"who": k, "n": n} for k, n in voters[cid].most_common()]})
    return {"threads": threads(posts), "on": (EXP / "push.jsonl").exists() or (EXP / "votes.jsonl").exists(),
            "rounds": len(pushes), "ups": sum(x[0] for x in tally.values()), "downs": sum(x[1] for x in tally.values()),
            "cited": sum(cited.values()), "last_vote": epoch(votes[-1].get("t", "")) if votes else 0,
            "posts": posts}


def _thread_table():
    """wiki 行尾的楼层帖标注（forum_scores.thread_table）→ {楼编号 页#哈希: (帖子编号, 标题, 描述, 楼号)}。"""
    return {f["id"]: (th["tid"], th.get("title", ""), th.get("desc", ""), f.get("floor", 0))
            for th in {id(t): t for t in fs.thread_table().values()}.values() for f in th.get("floors", [])}


def _conclusions():
    """标了「结论」的楼（forum_rules.TAG）的 页#哈希 集合。"""
    return {f["id"] for th in {id(t): t for t in fs.thread_table().values()}.values()
            for f in th.get("floors", []) if f.get("conclusion")}


def threads(posts):
    """帖子列表：每帖 {tid, title, desc, floors: [楼的 页#哈希…按票排], top, latest, …汇总}；posts 已按 forum_scores 排好，
    帖内保持这个顺序，帖子之间按最好那楼排（posts 里先出现的帖子在前）。每楼（posts 里那条）补上 tid 和楼号 floor
    （按时间的第几楼，一楼最早）。"""
    table = _thread_table()
    out, by = [], {}
    for p in posts:
        cid = f"{p['page']}#{p['id']}"
        tid, title, desc, floor = table.get(cid) or ("p" + _hid(cid), p["title"], "", 1)
        p["tid"], p["floor"] = tid, floor
        if tid not in by:
            by[tid] = {"tid": tid, "title": title or p["title"], "desc": desc, "floors": [], "_p": []}
            out.append(by[tid])
        by[tid]["floors"].append(cid)
        by[tid]["_p"].append(p)
    for th in out:
        fl = th.pop("_p")
        th["top"] = th["floors"][0]  # 最高分那楼
        th["latest"] = f"{(lt := max(fl, key=lambda f: f['floor']))['page']}#{lt['id']}"  # 楼号最大 = 最新一楼
        th["ups"], th["downs"] = sum(f["ups"] for f in fl), sum(f["downs"] for f in fl)
        th["pushed"], th["last"] = sum(f["pushed"] for f in fl), max(f["last"] for f in fl)
        th["alive"] = any(f["alive"] for f in fl)
    return out


# ---- 全量论坛（用户 11-30 定「论坛收 wiki 全量」，没归帖的行「一页一帖」兜底）+ 服务端搜索、分页 ----
# data() 只收被推过或投过票的行（forum_threads 归帖用它，语义不动）；page() 收 wiki 每一条（is_item 的行），
# 管理页带参数请求 /forum?q=&offset=&limit=&t= 时走这里。全量 8 万多行一次回不了（光原文 15MB），所以按帖分页。
# 搜索（用户 11-30 定）：整词匹配，英文按驼峰、连字符切词（InferRSI 命中 rsi，version 不命中）；页路径、页描述不算；
# 标题 / 页名命中排在正文命中前，票只在同分时排先后；列表只给命中的楼。
LIMIT, LIMIT_MAX = 50, 200  # 一页 50 帖（管理页「加载更多」），最多 200
HITS_SHOWN = 5  # 列表里每帖带几楼命中楼的正文；整帖点进去用 t= 取全部
_LATIN = re.compile(r"[A-Za-z0-9]+")
_CAMEL = re.compile(r"[A-Z]+(?![a-z])|[A-Z]?[a-z]+|\d+")
_QTOK = re.compile(r"#[0-9a-fA-F]+|[A-Za-z0-9]+|[^\W_A-Za-z0-9]+")  # 中文按连续字成段，标点、空格断开
_PUNCT = re.compile(r"^[\W_]+$")


def words(text):
    """英文、数字块的整词集合：整块小写 + 驼峰、字母数字边界拆出的部分（InferRSI → inferrsi、infer、rsi）。"""
    out = set()
    for w in _LATIN.findall(text or ""):
        out.add(w.lower())
        out.update(x.lower() for x in _CAMEL.findall(w))
    return out


def query_toks(q):
    """查询 → [(种类, 词)]：latin 整词、cjk 子串、id 编号前缀。标点丢掉。"""
    out = []
    for t in _QTOK.findall(q or ""):
        if t.startswith("#") and len(t) > 1:
            out.append(("id", t[1:].lower()))
        elif _LATIN.fullmatch(t):
            out.append(("w", t.lower()))
        elif not _PUNCT.match(t):
            out.append(("s", t.lower()))
    return out


class _Field:
    __slots__ = ("text", "words")

    def __init__(self, text):
        self.text, self.words = (text or "").lower(), words(text)

    def has(self, kind, tok):
        return tok in self.words if kind == "w" else tok in self.text


_files = {}  # 文件 → (mtime, size, 页信息)；改过的页才重读


def _wiki_pages():
    """全量收哪些页：同推送、搜索用的 wiki_search._pages（顶层的 log.md / index.md、README.md、bin/、
    没有 README 的数据目录都不是记忆页；log.md 一页就三万多行操作记录）。"""
    has = {}

    def readme(d):
        if d not in has:
            has[d] = (d / "README.md").exists()
        return has[d]

    for r, f in fs.md_files():
        rel = f.relative_to(r)
        if len(rel.parts) < 2 or f.name == "README.md" or rel.parts[0] == "bin":
            continue
        if all(readme(r.joinpath(*rel.parts[:i])) for i in range(1, len(rel.parts))):
            yield r, f


def _board(rel, root):
    """版块 = forum_rules.board_of：页所属主题的上一级目录，顶层主题就是它自己。只按页路径算（11-30 放行的设计），
    ingest、06:00 扫尾、回填补版块表用的同一个函数。"""
    return fs.rules.board_of(rel, lambda p: (root / p).is_file())


def _split_key(page):
    """页键（fs.page_key）→ (库根, 库内相对路径)：页删了、只剩推送记录时按路径算版块用。"""
    best, n = (fs.WIKI, page), 0
    for r in fs.roots()[1:]:
        pre = fs.page_key(".", r).rstrip("/.") + "/"
        if page.startswith(pre) and len(pre) > n:
            best, n = (r, page[len(pre):]), len(pre)
    return best


_btitles = {}


def _board_title(root, board, table=None):
    """版块显示名：先查全局版块表（forum_rules.board_name，12-01「先定全局版块表」，名字由 name_boards 起）；
    表里还没有（新目录等扫尾补名）才用那个目录 README.md 的第一个「# 」标题，再没有用目录名。"""
    if not board:
        return ""
    name = fs.rules.board_name(board, table)
    if name:
        return name
    key = (root, board)
    if key not in _btitles:
        t = ""
        try:
            for x in (root / board / "README.md").read_text(encoding="utf-8", errors="ignore").splitlines()[:40]:
                if x.startswith("# "):
                    t = x[2:].strip()
                    break
        except OSError:
            pass
        name = t.split(" — ")[0].strip()
        if not name or name == board:  # 目录 README 标题常写成「路径 — 说明」：只剩路径时用目录名
            name = board.rpartition("/")[2] or board
        _btitles[key] = name
    return _btitles[key]


def _read_file(root, f):
    try:
        st = f.stat()
    except OSError:
        return None
    hit = _files.get(f)
    if hit and hit[0] == (st.st_mtime, st.st_size):
        return hit[1]
    try:
        text = f.read_text(encoding="utf-8", errors="ignore")
    except OSError:
        return None
    page = fs.page_key(f.relative_to(root).as_posix(), root)
    ls = text.split("\n")
    m = re.search(r"^description:\s*(.+)$", "\n".join(ls[:40]), re.M)  # 同 _Pages.head
    ptitle = next((x[2:].strip() for x in ls if x.startswith("# ")), "") or f.stem
    rows, fence, front, sec = [], False, bool(ls and ls[0].strip() == "---"), ""
    for n, ln in enumerate(ls, 1):
        st_ = ln.strip()
        if front:
            front = not (n > 1 and st_ == "---")
            continue
        if st_.startswith("```"):
            fence = not fence
            continue
        if not fence and ln.startswith("## "):  # 分节同 forum_rules.floors：只有「## 」换节
            sec = ln[3:].strip()
        if fence or not is_item(ln):
            continue
        line = fs.bare(ln)
        title, rest = title_of(line)
        # 标题、搜索字段随文件缓存，推送变了不重算；历史节的行 = 旧说法（帖里折叠在最后、搜索排最后）
        rows.append((n, _hid(ln), title, rest, _Field(title), _Field(rest), fs.rules.is_history(sec), fs.date_of(line)))
    rel = f.relative_to(root).as_posix()
    board = _board(rel, root)
    info = {"page": page, "title": ptitle, "desc": m.group(1).strip().strip('"') if m else "",
            "stem": f.stem, "rows": rows, "board": board, "root": root}  # 版块显示名建索引时查表（表会变，不随文件缓存）
    _files[f] = ((st.st_mtime, st.st_size), info)
    return info


_built = {}


_lock = threading.Lock()


def _stamp():
    """全量要不要重建：各 wiki 文件和推送、票记录的 (修改时间, 大小)。"""
    out = []
    for _, f in _wiki_pages():
        try:
            st = f.stat()
            out.append((f, st.st_mtime, st.st_size))
        except OSError:
            pass
    return tuple(out) + tuple(fs._mtime(EXP / n) for n in ("push.jsonl", "votes.jsonl")) + (fs._mtime(fs.rules.boards_path()),)


STAMP_EVERY = 5  # 秒：这么久内的请求直接用现有索引，不重查页和记录有没有变（翻页、打字搜索连着来）


def _index():
    """全量索引，旧的先用（stale-while-revalidate）：有缓存就直接回，记录或页变了在后台线程重建，下一次请求拿新的；
    只有 gate 刚起、还没建过时同步建（gate 启动时 warm() 已在后台先建一份）。推送每轮都写 push.jsonl，
    不看论坛就不重建，免得和 /context 抢 CPU。"""
    if "idx" in _built and time.time() - _built.get("checked", 0) < STAMP_EVERY:
        return _built["idx"]  # 刚查过没变：不每次请求都走一遍全库（.ingest-archives 堆满时一次 2.6 s，11-30 实测）
    stamp = _stamp()
    _built["checked"] = time.time()
    if "idx" in _built:
        if _built.get("idx_stamp") != stamp and not _built.get("busy"):
            _built["busy"] = True
            threading.Thread(target=_rebuild, args=(stamp,), daemon=True).start()
        return _built["idx"]
    with _lock:
        if "idx" not in _built:
            _build(stamp)
    return _built["idx"]


def _rebuild(stamp):
    try:
        with _lock:
            _build(stamp)
    finally:
        _built["busy"] = False


def warm():
    """gate 启动时在后台先建一份全量，管理页第一次打开论坛不用等。"""
    try:
        _index()
    except Exception:  # noqa: BLE001  建不出来等请求时再试，报错照常回给页面
        pass


def _build(stamp):
    """全量：帖 = {tid, title, desc, page, floors: [楼…按票排]}；楼 = data() posts 的同形字典 + 搜索字段。"""
    infos = [i for r, f in _wiki_pages() if (i := _read_file(r, f))]
    sig = data()
    table = _thread_table()
    concl = _conclusions()
    known = {f"{p['page']}#{p['id']}": p for p in sig["posts"]}
    heads = {i["page"]: i for i in infos}
    threads_, posts, names = {}, {}, {}
    btable = fs.rules.load_boards()

    def thread(tid, name, desc, page):
        if tid not in threads_:
            h = heads.get(page)
            if h:
                root, board = h["root"], h["board"]
            else:  # 页删了：版块照路径算
                root, rel = _split_key(page)
                board = fs.rules.board_of(rel, lambda p: False)
            bt = _board_title(root, board, btable)
            # 标题「[版块] 对象」（11-24「标题应该类似知乎nga论坛的样子」）：wiki 只存对象名，前缀这里拼；name 是对象名
            threads_[tid] = {"tid": tid, "title": fs.rules.display_title(bt, name), "name": name, "desc": desc, "page": page,
                             "board": board, "board_title": bt, "_f": []}
        return threads_[tid]

    def add(cid, post, ln):
        page = post["page"]
        h = heads.get(page, {})
        tid, ttitle, tdesc, floor = table.get(cid) or ("g" + _hid(page), "", "", 0)
        if not ttitle:  # 页还没分帖、题丢了：用页标题去掉说明和日期（forum_rules.fallback_title），不拿楼的第一句当题
            ttitle = fs.rules.fallback_title(h.get("title") or post["page_title"], h.get("stem") or Path(page).stem)
        th = thread(tid, ttitle, tdesc, page)
        post["tid"], post["floor"], post["ln"], post["_tf"] = tid, floor, ln, floor
        th["_f"].append(post)
        posts[cid] = post

    for i in infos:
        for n, h, title, rest, ft, fr, hist, date in i["rows"]:
            cid = f"{i['page']}#{h}"
            if cid in posts:
                continue
            p = known.get(cid)
            if p is None:
                p = {"id": h, "title": title, "rest": rest, "page": i["page"], "page_title": i["title"],
                     "page_desc": i["desc"], "ups": fs.SELF_UPS, "downs": 0, "score": fs.confidence(fs.SELF_UPS, 0),
                     "folded": False, "alive": True, "pushed": 0, "cited": 0, "last": 0, "voters": []}
            p = dict(p, _t=ft, _r=fr, _date=date, hist=hist, conclusion=cid in concl and not hist)
            add(cid, p, n)
    for cid, p in known.items():  # 页里已没有的行（推送时存的原文）：挂回它那页的帖
        if cid not in posts:
            add(cid, dict(p, _t=_Field(p["title"]), _r=_Field(p["rest"]), _date="", hist=False, conclusion=False), 10 ** 6)
    rank = {f"{p['page']}#{p['id']}": k for k, p in enumerate(sig["posts"])}  # data() 的排序（票、用户轮推送）
    base = len(rank)
    for th in threads_.values():
        fl = th.pop("_f")
        # 1 楼结论置顶，正文楼按票（data() 的排序），历史节的旧说法在最后（11-30 放行的显示）
        fl.sort(key=lambda p: (not p["conclusion"], p["hist"], rank.get(f"{p['page']}#{p['id']}", base), p["ln"]))
        for k, p in enumerate(fl, 1):  # 没归帖的行（一页一帖兜底、页里已没有的行）按帖内顺序编楼号，不拿行号/排序哨兵当楼号
            if not p["_tf"]:
                p["floor"] = k
        th["_posts"] = fl
        th["floors"] = [f"{p['page']}#{p['id']}" for p in fl]
        th["n"] = len(fl)
        th["old"] = sum(p["hist"] for p in fl)  # 旧说法 N 条
        c = next((p for p in fl if p["conclusion"]), None)
        th["conclusion"] = c["title"] if c else ""  # 列表里的「结论一句」= 结论楼的第一句（title_of）
        th["conclusion_id"] = f"{c['page']}#{c['id']}" if c else ""
        th["date"] = max((p["_date"] for p in fl), default="")  # 最近日期：各楼文字里最新的日期
        th["top"] = th["floors"][0]
        th["latest"] = max(fl, key=lambda f: f["floor"])
        th["latest"] = f"{th['latest']['page']}#{th['latest']['id']}"
        th["ups"], th["downs"] = sum(f["ups"] for f in fl), sum(f["downs"] for f in fl)
        th["pushed"], th["last"] = sum(f["pushed"] for f in fl), max(f["last"] for f in fl)
        th["alive"] = any(f["alive"] for f in fl)
        th["_rank"] = min((rank.get(c, base) for c in th["floors"]), default=base)  # 帖按它最好那楼排（一楼现在是结论楼）
        th["_title"], th["_desc"] = _Field(th["name"]), _Field(th["desc"])  # 搜帖名只看对象名，版块前缀不算
        for p in fl:
            if p["page"] not in names:  # 页名 = 页标题 + 文件名（目录、页描述不算，用户 11-30 定）
                info = heads.get(p["page"]) or {}
                names[p["page"]] = _Field(f"{info.get('title') or p['page_title']} {Path(p['page']).stem}")
            p["_n"] = names[p["page"]]
    order = sorted(threads_.values(), key=lambda t: (not t["alive"], t["_rank"], -t["pushed"], t["tid"]))
    _built.update(idx_stamp=stamp, idx=(order, threads_, sig), checked=time.time())


def search(order, q):
    """[(帖, 分数, 命中楼)]，按 (已删在后, 分数高在前, 命中楼多在前, 票的原排序) 排。
    分数 3 = 帖标题 / 页名含全部词，2 = 有楼的标题（第一句）含词，1 = 只在正文。
    一楼算命中：每个词都在（本楼标题、正文 ∪ 帖标题、页名、帖描述）里，且至少一个词在本楼自己的标题或正文里。
    帖名命中但没有楼含词的帖也列出（分数 2，命中楼为空）。"""
    toks = query_toks(q)
    if not toks:
        return [(t, 0, []) for t in order]
    out = []
    for th in order:
        top = th["_posts"][0]
        name_all = all(th["_title"].has(*k) or top["_n"].has(*k) for k in toks if k[0] != "id")
        hits, best = [], 0
        for p in th["_posts"]:
            own = (p["_t"], p["_r"])
            ok, mine, strong = True, False, False
            for kind, tok in toks:
                if kind == "id":
                    if p["id"].startswith(tok):
                        mine = strong = True
                    else:
                        ok = False
                        break
                    continue
                in_t, in_r = p["_t"].has(kind, tok), p["_r"].has(kind, tok)
                in_n = th["_title"].has(kind, tok) or p["_n"].has(kind, tok)
                if not (in_t or in_r or in_n or th["_desc"].has(kind, tok)):
                    ok = False
                    break
                mine |= in_t or in_r
                strong |= in_t
            if ok and mine:
                sc = 2 if strong else 1
                hits.append((not p["alive"], p["hist"], -sc, p))  # 旧说法（历史节）排最后
                best = max(best, sc)
        if not hits and not (name_all and any(k[0] != "id" for k in toks)):
            continue
        hits.sort(key=lambda x: x[:3])
        out.append((th, 3 if name_all else best, [h[3] for h in hits]))
    out.sort(key=lambda x: (not x[0]["alive"], -x[1], -len(x[2]), x[0]["_rank"]))
    return out


def _post(p):
    return {k: v for k, v in p.items() if not k.startswith("_")}


def _thread_out(th, hits):
    o = {k: v for k, v in th.items() if not k.startswith("_")}
    o["hits"] = [f"{p['page']}#{p['id']}" for p in hits]
    return o


def page(params=None):
    """管理页论坛（带参数的 /forum）：q 搜索词，offset / limit 分页（按帖），t 一个帖子的全部楼。
    回 data() 的汇总字段 + threads（这一页的帖，各带 n 楼数、hits 命中楼）+ posts（只回这些帖要显示的楼）。"""
    params = params or {}
    one = lambda k, d="": (params.get(k) or [d])[0] if isinstance(params.get(k), list) else (params.get(k) or d)  # noqa: E731
    q, tid = one("q").strip(), one("t").strip()
    try:
        offset = max(0, int(one("offset", "0")))
        limit = min(LIMIT_MAX, max(1, int(one("limit", str(LIMIT)))))
    except ValueError:
        offset, limit = 0, LIMIT
    order, by, sig = _index()
    found = search(order, q)
    out = {k: sig[k] for k in ("on", "rounds", "ups", "downs", "cited", "last_vote")}
    out.update(q=q, offset=offset, limit=limit, total_threads=len(order), total_posts=sum(t["n"] for t in order),
               matched_threads=len(found), matched_floors=sum(len(h) for _, _, h in found) if q else sum(t["n"] for t in order))
    if tid:
        th = by.get(tid)
        hits = next((h for t, _, h in found if t is th), []) if th else []
        out.update(threads=[_thread_out(th, hits)] if th else [], posts=[_post(p) for p in th["_posts"]] if th else [],
                   has_more=False)
        return out
    win = found[offset:offset + limit]
    posts, seen = [], set()
    for th, _, hits in win:
        for p in [th["_posts"][0]] + hits[:HITS_SHOWN]:
            c = f"{p['page']}#{p['id']}"
            if c not in seen:
                seen.add(c)
                posts.append(_post(p))
    out.update(threads=[_thread_out(th, hits) for th, _, hits in win], posts=posts, has_more=offset + limit < len(found))
    return out


if __name__ == "__main__":
    if len(sys.argv) > 1:
        import urllib.parse
        json.dump(page(urllib.parse.parse_qs(sys.argv[1])), sys.stdout, ensure_ascii=False, indent=1)
    else:
        json.dump(data(), sys.stdout, ensure_ascii=False, indent=1)
