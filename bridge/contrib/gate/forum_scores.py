#!/usr/bin/env python3
"""记忆论坛的排序：所有读入口共用一份（gate 推送 ctxsvc、search.py、终端 wiki-context hook、角色 wiki 的 search.py --root）。
低分条沉底、折叠，不隐藏；手动搜一定搜得到。写票不在这里，在同目录 memvote.py。

照抄的来源（不自创；2026-11-01 从 github.com/reddit-archive/reddit master 下载核对行号）：
- 排序 = Reddit 评论默认的 confidence（best）排序：r2/r2/lib/db/_sorts.pyx:70-85 `_confidence(ups, downs)`，
  Wilson 下界，80% 置信，n 为零返回零。
- 新条自带 1 个赞：r2/r2/models/link.py:1374 `Comment(_ups=1, …)`（作者自投）。
- 折叠 = r2/r2/models/link.py:1808 `elif item.score < min_score: item.collapsed = True`（「comment score below
  threshold」），score 为赞减踩（来源 r2/r2/lib/db/thing.py:681 `_score`），默认阈值来源 r2/r2/models/account.py:87
  pref_min_comment_score。折叠只收起正文，条目照样在列表里（沉底），点开（读原页那一行）就能看。
- 改票、撤票照 Stack Overflow，由 memvote.py 实现；这里只读它的记录。

票从哪来（赞、踩分开数，Wilson 要两个数）：
- 只认外部信号：votes.jsonl 里 by=outcome 的行（score_night.py 写：被引用那轮用户下一句不是纠正 +1、是纠正 -1，
  照 MemOS mem_feedback），逐行累加成赞、踩，交给下面同一个 Wilson 排序和折叠阈值。
- 角色自报的 by=self 只是「引用」记录（照 ACE Generator 自报 bullet_ids），不算赞；模型代投（night、legacy_votes.json
  等）不再算票。
votes.jsonl 和 scores.json 在同一目录：默认本文件所在目录（bothouse 装的 gate 目录），FORUM_SCORES 指向别的 scores.json 时取它旁边的。
条目编号同 ctxsvc.exp_id：页 + 这行内容的 sha1 前 10 位；主 wiki 的页用相对路径，别的库（角色 wiki）用 ~/ 开头的全路径。
分数所有角色、所有频道共用一份。"""
import hashlib, json, math, os, re, sys, threading, time
from pathlib import Path

HOME = Path.home()
WIKI = Path(os.environ.get("GATE_WIKI") or "~/wiki").expanduser()  # 主 wiki，同 ctxsvc.WIKI
SELF_UPS = 1  # 来源 reddit link.py:1374 _ups=1
MIN_SCORE = -4  # 来源 reddit account.py:87 pref_min_comment_score
Z = 1.281551565545  # 来源 reddit _sorts.pyx:78（80% confidence）
_cache = {}


def path():
    """分数表：gate 目录的 scores.json（memvote 写在那）。终端 hook 装的这份在 <数据目录>/hooks，读旁边 gate/ 的同一份。"""
    if os.environ.get("FORUM_SCORES"):
        return Path(os.environ["FORUM_SCORES"]).expanduser()
    here = Path(__file__).resolve().parent
    return (here.parent / "gate" if here.name == "hooks" else here) / "scores.json"


def _mtime(p):
    try:
        return p.stat().st_mtime
    except OSError:
        return None


def tally():
    """{编号: [赞, 踩]}（真投的票，不含自带的那个赞）。两份文件按修改时间重读。"""
    d = path().parent
    votes = d / "votes.jsonl"
    stamp = (votes, _mtime(votes))
    if _cache.get("stamp") == stamp:
        return _cache["data"]
    out = {}  # 只认外部信号（by=outcome）；角色自报（by=self）是引用，模型代投（night、legacy）不算票
    try:
        for ln in votes.read_text(encoding="utf-8").splitlines():
            try:
                r = json.loads(ln)
            except ValueError:
                continue
            if r.get("by") == "outcome" and r.get("vote") in (1, -1):  # 一行一次成功/失败，累加
                out.setdefault(r.get("id"), [0, 0])[0 if r["vote"] == 1 else 1] += 1
    except OSError:
        pass
    _cache.update(stamp=stamp, data=out)
    return out


def confidence(ups, downs):
    """来源 reddit r2/r2/lib/db/_sorts.pyx:70-85，原样照抄。"""
    n = ups + downs
    if n == 0:
        return 0
    z = Z
    p = float(ups) / n
    left = p + 1 / (2 * n) * z * z
    right = z * math.sqrt(p * (1 - p) / n + z * z / (4 * n * n))
    under = 1 + 1 / n * z * z
    return (left - right) / under


def counts(cid):
    """(赞, 踩)，赞里含新条自带的那个（reddit link.py:1374）。"""
    u, d = tally().get(cid, (0, 0))
    return u + SELF_UPS, d


def collapsed(cid):
    u, d = counts(cid)
    return u - d < MIN_SCORE  # 来源 reddit link.py:1808


def rank_key(cid):
    """排序键：没折叠的在前，再按 confidence 从高到低（reddit 评论 best 排序）。sorted 是稳定的，同分保持相关度原序。"""
    return (collapsed(cid), -confidence(*counts(cid)))


def label(cid):
    """折叠条的标注（推送、搜索结果里显示）；没折叠的返回空串。"""
    u, d = counts(cid)
    return f"【低分·已折叠 赞{u} 踩{d}】" if collapsed(cid) else ""


def page_key(rel, root=None):
    """页在分数表里的写法：主 wiki 下的写相对路径，其他库写 ~/…"""
    full = Path(os.path.realpath((Path(root) if root else WIKI) / rel))
    main = Path(os.path.realpath(WIKI))
    if full.is_relative_to(main):
        return full.relative_to(main).as_posix()
    h = Path(os.path.realpath(HOME))
    return "~/" + full.relative_to(h).as_posix() if full.is_relative_to(h) else full.as_posix()


# 楼层帖标注（#1177，用户 11-07 定「存储仍用 wiki 页，只给行标帖子和楼层」）：语法、正则、去标注都在 wiki 程序的
# forum_rules.py（llmwiki/，写标注的 ingest/整理和读标注的 lint/lossless 共用一份）。编号、票按去掉标注后的行算。
WIKI_FIRST = {"llmjson"}  # 这些模块的唯一源在 bridge/contrib/wiki/llmwiki/，gate 目录不带副本


_wiki_lock = threading.RLock()


def wiki_module(name):
    """载入 wiki 程序目录里和 gate 共用的模块（forum_rules；forum_engine = 新论坛开关和查询，#2224）：
    本目录 → 仓库检出/装好的数据目录旁的 wiki/llmwiki → wiki-programs/llmwiki → 主 wiki 的 bin。
    都没有就报错，不各自再抄一份（以前 forum_rules 四份各写各的）。"""
    # 成绩单的多条线程会同时第一次取 llmjson。等模块执行完再让其他线程读它。
    with _wiki_lock:
        return _load_wiki_module(name)


def _load_wiki_module(name):
    import importlib.util
    if name in sys.modules:
        return sys.modules[name]
    here = Path(__file__).resolve().parent
    dirs = [here, here.parent / "wiki" / "llmwiki", here.parent / "wiki-programs" / "llmwiki", WIKI / "bin"]
    if name in WIKI_FIRST:  # llmjson 只认 wiki 程序目录那份（A）；本目录里若有旧副本（gate-exp 12-03 手抄的）排到最后，不遮住 A
        dirs = dirs[1:] + dirs[:1]
    for d in dirs:
        f = d / f"{name}.py"
        if f.is_file():
            spec = importlib.util.spec_from_file_location(name, f)
            mod = importlib.util.module_from_spec(spec)
            sys.modules[name] = mod
            try:
                spec.loader.exec_module(mod)
            except BaseException:
                sys.modules.pop(name, None)  # 导入失败不能留下半个模块，让下一组可以重试
                raise
            return mod
    raise ImportError(f"找不到 {name}.py（找过 {here}、{here.parent}/wiki/llmwiki、{here.parent}/wiki-programs/llmwiki、"
                      f"{WIKI}/bin）：桥装 wiki 程序时会放到 <数据目录>/wiki/llmwiki/")


rules = wiki_module("forum_rules")
TAG = rules.TAG  # 严格：编号、楼号、结论、题、述
bare = rules.bare


def entry_id(rel, line, root=None):
    return f"{page_key(rel, root)}#{hashlib.sha1(bare(line).encode()).hexdigest()[:10]}"


def rerank(hits, root=None):
    """hits = 按相关度排好的 [(页, 行号, 原文, …)]：踩比赞多的往后、低分折叠的沉到最后，其余保持相关度原序，一条不删。
    Wilson 分只在同一帖里排各楼（floors_ranked）。拿它排搜索结果，只有被用过的行才有票，踩一次就排到没人用过的行后面：
    241 题里 52 题对的行因此掉出前 5，50 题是被踩过的，其中 44 题赞踩持平或赞更多（#2497）。"""
    def key(h):
        cid = entry_id(h[0], h[2], root)
        u, d = tally().get(cid, (0, 0))  # 真投的票，不含自带的那个赞
        return collapsed(cid), d > u
    return sorted(hits, key=key)


# ---- 楼层帖（#1177，用户 11-07「一个帖子…下面的回答你可能是错，也可能是对，但是每一个回答他都可以有个权重」）----
# 归帖就记在 wiki 行尾（TAG）：主 wiki 和各角色 wiki 的 .md 里带标注的行就是楼，同一个 t编号 的是同一帖。
# 不在帖里的条自成一帖。
_tcache = {}
RESCAN = 30  # 秒：推送每轮都查帖子，30 秒内不重扫文件（wiki 一天改几十次，晚 30 秒无妨）


def _roles_dir():
    """各角色 wiki 的上级目录：桥数据目录下的 roles/（datadir.data_dir，默认 ~/.bothouse，结果同原来写死的
    ~/.bothouse/roles）。另起数据目录的实例（例如打包进别的应用里的 BotHouse）只收它自己的角色 wiki：原来写死 HOME 下的，
    应用的记忆论坛混进了本机主实例各角色的几千条记忆。"""
    try:
        here = str(Path(__file__).resolve().parent)
        if here not in sys.path:
            sys.path.insert(0, here)
        import datadir
        return Path(datadir.data_dir()) / "roles"
    except Exception:  # 单独拷走本文件用（wiki/bin 里的 search.py 载入它）时没有 datadir：照原来
        return HOME / ".bothouse" / "roles"


def roots():
    """有楼的库：主 wiki + 各角色 wiki（<数据目录>/roles/*/wiki，同 forum_page 里出现过的 ~/ 页）。"""
    return [WIKI] + sorted(_roles_dir().glob("*/wiki"))


def md_files():
    # 隐藏目录（.git、.ingest-archives 等）在走目录时就剪掉：rglob 会先走完再过滤，
    # 11-30 .ingest-archives 堆到 36 万个 .md，一次扫 3 秒多，首次 /forum 超过桥的 10 秒超时。
    for r in roots():
        found = []
        for d, dirs, files in os.walk(r):
            dirs[:] = [x for x in dirs if not x.startswith(".")]
            found += [Path(d) / x for x in files if x.endswith(".md") and not x.startswith(".")]
        for f in sorted(found):
            yield r, f


def date_of(text):
    """楼的日期：行里第一个 年-月-日；只写月日的按今年（同 notes/forum-threads-1177/cluster.py date_of）。"""
    m = re.search(r"20\d\d-\d\d-\d\d", text)
    if m:
        return m.group(0)
    m = re.search(r"(?<![\d#/.-])(1[0-2]|0[1-9])-([0-3]\d)(?![\d-])", text)
    return f"2026-{m.group(1)}-{m.group(2)}" if m else ""  # 年份：wiki 记录全在 2026 年（cluster.py 数据实测）


def scan():
    """读各库 wiki 行尾的标注 → [帖子 {tid, title, desc, conclusion, floors: [{floor, id: 页#哈希, date, conclusion}], pages}]，楼按楼号排。
    帖的 conclusion = 标了「结论」那楼的原文（去标注、去列表符）；没标结论楼的帖是空串。"""
    by = {}
    for r, f in md_files():
        try:
            text = f.read_text(encoding="utf-8", errors="ignore")
        except OSError:
            continue
        if "<!-- 帖 " not in text:
            continue
        page = None
        for line in text.split("\n"):
            m = rules.parse(line)
            if not m:
                continue
            page = page or page_key(f.relative_to(r).as_posix(), r)
            cid = f"{page}#{rules.line_hash(line)}"
            th = by.setdefault(m.tid, {"tid": m.tid, "title": "", "desc": "", "conclusion": "", "floors": []})
            if m.title:
                th["title"], th["desc"] = m.title, m.desc
            if m.conclusion:
                th["conclusion"] = re.sub(r"^\s*(?:[-*+]|\d+[.)])\s+", "", bare(line))
            if all(x["id"] != cid for x in th["floors"]):
                th["floors"].append({"floor": m.floor, "id": cid, "date": date_of(bare(line)), "conclusion": m.conclusion})
    for th in by.values():
        th["floors"].sort(key=lambda x: x["floor"])
        th["pages"] = sorted({x["id"].partition("#")[0] for x in th["floors"]})
    return list(by.values())


_tlock = threading.Lock()


def _rescan():
    try:
        data = {x["id"]: th for th in scan() for x in th["floors"]}
        _tcache.update(at=time.time(), data=data)
    finally:
        _tlock.release()


def thread_table():
    """{楼编号: 帖子}。过了 RESCAN 先回旧表、后台换新，同 ctxsvc._index：扫一遍要 1 秒多，推送隔几分钟一次，
    当场扫就每次都等，拖过整轮时限把搜好的行丢掉（#2476）。没有旧表才当场扫。"""
    if "data" not in _tcache:
        _tlock.acquire()
        if "data" in _tcache:  # 等锁时别的线程扫好了
            _tlock.release()
        else:
            _rescan()
    elif time.time() - _tcache.get("at", 0) > RESCAN and _tlock.acquire(blocking=False):
        threading.Thread(target=_rescan, daemon=True).start()
    return _tcache["data"]


def thread_of(cid):
    """这条所在的帖子（只有一楼的也返回）；没标注返回 None。"""
    return thread_table().get(cid)


def floors_ranked(th):
    """帖内各楼按票排：同 rank_key（折叠的沉底，Wilson 下界高的在前）；同分时新楼在前（旧说法可能已过时）。"""
    return sorted(th.get("floors", []), key=lambda f: (rank_key(f["id"]), -f.get("floor", 0)))
