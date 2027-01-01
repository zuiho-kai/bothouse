"""每轮上下文的长层：bothouse 每轮开头 POST /context 来取「可能相关的 wiki 页」。

用 wiki_search.py 的逐行 BM25（纯词法，不用模型）查这条消息，把命中行折成页，列出前几页和命中行。
同一页同一会话只推一次由 cc-connect 管（core/gate.go turnContext）。

wiki 在哪：环境变量 GATE_WIKI（默认 ~/wiki，即 llm-wiki 装在 ~/wiki）；设成空或 off = 不推 wiki 页（主 wiki 和角色 wiki 都不查）。
目录不存在也不推（不报错）。wiki 的分层和安装见 zuiho-kai/llm-wiki 和 docs/ccm-and-wiki.md。
bothouse 起的 gate 由 core/gate_proc.go 传 GATE_WIKI（FindWiki 的主 wiki）和 GATE_WIKI_BOTS（向导写的 bots.json）。

角色 wiki（req 的 bot = gate_url 的 ?bot=<project> = bots.json 的键）：主 wiki 和她自己的角色 wiki 各查前 3 页，
两个索引分开查，去重后逐条轮流分配总额度，别的角色的不查。
相关度下限：和这轮的话不相关的行占着它轮到的名额但不推（weak_lines）；GATE_RERANK 给了重排服务地址就先问它，没给只按词法判。
lead 也带 ?bot=，也查她自己的；bot 为空或不在 bots.json 里只查主 wiki。

POST /context {key, text, bot}  → {wiki: [{path, desc}]}，desc = 页描述 | 行号: 原文 | …（cc-connect 原样拼成「- path — desc」）
"""
import collections, copy, hashlib, json, math, os, re, sqlite3, sys, threading, time, urllib.parse, urllib.request
from pathlib import Path

try:
    import datadir
except ImportError:
    datadir = None
try:
    import lead  # 主角色切换（gate 目录里有）；hooks/wiki-context.py 只装了 ctxsvc + wiki_search，没有就不附身份段
except ImportError:
    lead = None
try:
    import board  # 任务板（gate 目录里有）；同上，没装就不附
except ImportError:
    board = None
import wiki_search as search
try:
    import vector_search as vector  # 可选的向量一路（GATE_VECTOR，默认关）；hooks/wiki-context.py 没装它，只走关键词
except ImportError:
    vector = None
try:
    import sources  # 推送行附原对话（GATE_SOURCES，默认开）；没装它就只推一句
except ImportError:
    sources = None

_FLOOR_TAG = re.compile(r"\s*<!-- 帖 t[0-9a-f]{10}·\d+楼.*?-->\s*$")  # 楼层帖标注（#1177，同 forum_scores.TAG）：算编号、显示时去掉


def _bare(s):
    return _FLOOR_TAG.sub("", s).strip()



_env = os.environ.get("GATE_WIKI", "~/wiki").strip()
WIKI = None if _env.lower() in ("", "off") else Path(_env).expanduser()
TTL = 300  # 来源：作者本机 ctxsvc.py 沿用的 300 秒重建索引（wiki 改了最迟这么久后查得到）
TOP_PAGES = 3  # 来源：作者本机 ctxsvc.py，每轮推前 3 页（回放评测按前 3 页口径）
DESC_CHARS = 40  # 页描述只当标题用（作者 11-02：推送只给标题和编号，细节 agent 自己按行号读），原 120
TITLE_CHARS = 0  # 已停用：每条给整行 + [#编号]（11-03 起不截断）
# 每轮推的 wiki 命中条数上限（主 wiki + 角色 wiki + 经验合计，去重之后算）。来源：用户 11-06 看论坛页
# 「说推几条而已嘛」：隔壁工作区每次新会话第一轮推 15~26 条（主 wiki 前 10 行 + 角色 wiki 前 10 行 + 定案 8 行）。
TURN_ROWS = 5
ITEM_MIN = 6  # 去掉前缀后短于这么多字的行不当一条推（「## 现状」「- 见上」这类）


# 缩进的原话证据行（夜间复盘写在一条下面的「- 10-31 17:46 #频道「…」」「- 11-09 8f75cea9「…」」）是上一条的正文
#（同 _entry_body），不单独当一条推（11-11 抽查：这类行占索引 2.2%、却占推送 9%）。
_EVIDENCE = re.compile(r"^\s+[-*]\s+(?:\d\d-\d\d \d\d:\d\d #|\d\d-\d\d [0-9a-f]{8}「|\d\d-\d\d #\S+「)")


def is_item(line):
    """这行能不能当一条记忆推：标题行（# 开头）、缩进的原话证据行和去掉前缀后太短的不算。"""
    s = line.strip()
    return bool(s) and not s.startswith("#") and not _EVIDENCE.match(line) and len(_title(s)) >= ITEM_MIN


def _title(line):
    """一行 wiki 原文 → 短标题：去掉「- 」「经验：」等前缀，不截断。"""
    t = re.sub(r"^[-*\s]+", "", _bare(line))
    t = re.sub(r"^(?:经验|用户定|助手定)[：:]\s*", "", t).replace("**", "").replace("`", "")
    return t  # 不截断：推送标题整行照原文（用户 11-03「标题不要截断」；截了定案正文会被截没）


# ---- 推送里的「一句」（用户 11-30 批准：推送改成「帖标题 + 命中那一楼的一句」，推翻 11-23「只推标题」）----
# 一句 = 这行按句末标点（。！？；!?;）切开后、和这轮的话共享词最多的那句，整句照原文不截断；
# 去掉内部记号：文件路径、7 位以上十六进制哈希、[#编号]、反引号、楼层标注。网址保留。
_URL = re.compile(r"https?://\S+")
_PATH = re.compile(r"(?<![\w.])(?:~/|/)?(?:[\w.\-]+/)+[\w.\-]*(?::\d+(?:-\d+)?)?"
                   r"|(?<![\w/])[\w\-]+\.(?:py|go|md|ts|tsx|js|mjs|json|jsonl|sh|toml|yml|yaml|txt|log)(?::\d+(?:-\d+)?)?(?![\w])")
_HASH = re.compile(r"(?<![0-9A-Za-z])(?=[0-9a-f]*\d)(?=[0-9a-f]*[a-f])[0-9a-f]{7,40}(?![0-9A-Za-z])")
_IDREF = re.compile(r"\[#[0-9a-f]+\]")
_EMPTY = re.compile(r"[（(【\[「][\s，,、:：;；]*[）)】\]」]")
_GONE = re.compile(r"(?:参见|详见|出处|来源|提交|位于|文件|路径|见|在|于|commit)?\s*\x01(?:\s*[，,、和及]?\s*\x01)*\s*")
_OPEN, _CLOSE = "（(【[「『“\"", "）)】]」』”\""
_ENDS = "。！？；!?;"


def _path_mark(m):
    """像路径才去掉：~/ 或 / 开头、两段以上目录、或带文件后缀；「a/b 测试」「1/2 仓」这类留着。"""
    p = m.group(0)
    if p.startswith(("~/", "/")) or p.count("/") >= 2 or re.search(r"\.[A-Za-z]{1,5}(?::\d+(?:-\d+)?)?$", p):
        return "\x01"
    return p


def scrub(text, keep_path=False):
    """去掉推送里的内部记号（路径、哈希、编号、反引号），网址原样留着。
    keep_path：第一个路径留着（帖标题、楼标题允许带一个入口路径，用户 11-30 放行），后面的照样去掉。"""
    urls = []
    t = _URL.sub(lambda m: urls.append(m.group(0)) or f"\0{len(urls) - 1}\0", _bare(text))
    t = _IDREF.sub("", t.replace("`", "").replace("**", ""))
    if keep_path:  # 留下的路径和网址一样先换成占位，不让后面去哈希、去「见」把它吃掉
        m = next((m for m in _PATH.finditer(t) if _path_mark(m) == "\x01"), None)
        if m:
            urls.append(m.group(0))
            t = f"{t[:m.start()]}\0{len(urls) - 1}\0{t[m.end():]}"
    t = _GONE.sub(lambda m: " " if re.match(r"[A-Za-z0-9]", m.string[m.end():m.end() + 1])
                  and re.search(r"[A-Za-z0-9]$", m.string[:m.start()]) else "", _HASH.sub("\x01", _PATH.sub(_path_mark, t)))  # 记号连同前面的「见」「提交」一起去掉
    for _ in range(2):
        t = _EMPTY.sub("", t)
    t = re.sub(r"\s+([，。；：！？、,;:])", r"\1", re.sub(r"[ \t]{2,}", " ", t))
    t = re.sub(r"[，,、:：\s]+([。！？；!?;])", r"\1", t)  # 「修好了，详见 路径。」去掉路径后剩的「，。」
    t = re.sub(r"(^|[。！？；!?;]\s*)的\s*", r"\1", t)  # 「见 路径 的 X」去掉路径后句首剩的「的」
    t = re.sub(r"\0(\d+)\0", lambda m: urls[int(m.group(1))], t)
    return t.strip(" ，,、:：-—")


def sentences(text):
    """按句末标点切句，括号和引号里的标点不切；每句带着它的句末标点。"""
    out, cur, depth = [], "", 0
    for ch in text:
        cur += ch
        if ch in _OPEN and not (ch == '"' and depth):
            depth += 1
        elif ch in _CLOSE and depth:
            depth -= 1
        elif ch in _ENDS and depth == 0:
            out.append(cur.strip())
            cur = ""
    if cur.strip():
        out.append(cur.strip())
    return [x for x in out if x.strip(_ENDS + " ")]


# 附在事实后面的出处：「（用户原话「…」）」「用户原话「…」（日期）」「｜源：…」。单独一段不是一句，挑句时不参加比，跟着前面那句走（#2509：
# 记的就是这句话的那行，出处里的原话和这轮的话字字相同，挑出来推的只有「（用户原话「哪些可以删，快一点」）」，事实被切掉了）
_CITE = re.compile(r"^(?:[（(｜]|[^「」]{0,8}原话)")


def one_sentence(line, need=""):
    """这行里和 need 共享词最多的那一整句（同分取前面的），连同它后面的出处；没给 need 取第一句。"""
    ss = []  # [句, 后面跟着的出处]
    for x in sentences(scrub(_title(line))):
        if ss and _CITE.match(x):
            ss[-1][1] += x
        else:
            ss.append([x, ""])
    if not ss:
        return ""
    nt = set(search.toks(need)) if need else set()
    best = max(range(len(ss)), key=lambda i: (len(nt & set(search.toks(ss[i][0]))), -i))
    return "".join(ss[best])


_bots_env = os.environ.get("GATE_WIKI_BOTS", "").strip()
BOTS = Path(_bots_env).expanduser() if _bots_env else None  # bots.json（core/rolewiki.go addRole 写）；没有 = 只查主 wiki

_idx, _idx_at = {}, {}  # 每个根各自缓存：两个 bot 交替来问不互相冲掉索引
_idx_lock = threading.Lock()
_idx_busy = set()
_idx_cold = {}  # 冷建按根串行，避免启动瞬间同根并发建两次


def _build_index(root):
    """建主索引，定案子索引（_decisions）在同一处建好挂在上面、一起换新：请求线程不再为它读盘重建（#2556）。"""
    idx = search.Index(root)
    try:
        idx.dec = _build_decisions(root, idx)
    except Exception:
        idx.dec = None
    return idx


def _refresh_index(root, target_idx, target_at):
    idx = None
    try:
        idx = _build_index(root)
    except Exception:
        idx = None
    finally:
        with _idx_lock:
            if _idx is target_idx and _idx_at is target_at:
                if idx is not None:
                    _idx[root] = idx
                _idx_at[root] = time.time()
            _idx_busy.discard(root)


def _index(root=None):
    """TTL 到期先回旧索引、后台换新；同一根同时只建一次（12-03 线上：同步重建 + 几个 bot 同时到期各建一次，
    /context 超过桥当时等的 2 秒占 38%，#2556）。"""
    root = root or WIKI
    now = time.time()
    with _idx_lock:
        idx = _idx.get(root)
        if idx is not None:
            if now - _idx_at.get(root, 0.0) >= TTL and root not in _idx_busy:
                _idx_busy.add(root)
                threading.Thread(target=_refresh_index, args=(root, _idx, _idx_at), daemon=True).start()
            return idx
        cold_lock = _idx_cold.setdefault(root, threading.Lock())
    with cold_lock:
        with _idx_lock:
            idx = _idx.get(root)
            if idx is not None:
                return idx
        idx = _build_index(root)
        with _idx_lock:
            _idx[root], _idx_at[root] = idx, time.time()
            return _idx[root]


def prewarm():
    """服务启动时在后台预热主 wiki、各角色 wiki 与频道画像，消除首轮冷建等待；精排 / 向量模型也先加载（warm_models）。"""
    warm_models()
    try:
        if WIKI is not None and WIKI.is_dir():
            _index(WIKI)
            _profiles()
            if FORUM and hasattr(FORUM, "thread_table"):
                FORUM.thread_table()
        if BOTS is not None and BOTS.is_file():
            bots = json.loads(BOTS.read_text(encoding="utf-8"))
            if isinstance(bots, dict):
                for b in bots:
                    rw = role_wiki(b)
                    if rw and rw.is_dir() and not _same(rw, WIKI):
                        _index(rw)
    except Exception:
        pass


_bots, _bots_at, _bots_src = {}, 0.0, None


def role_wiki(bot):
    """bot 自己的角色 wiki 目录（bots.json 的 "wiki"，默认 <workdir>/wiki，同 contrib/wiki/setup_wiki.py），没有就 None。
    bots.json 随 TTL 重读：向导加了角色，不重启 gate 也查得到。"""
    global _bots, _bots_at, _bots_src
    if bot and bot.startswith("dsh:"):  # DSH 成员：/context 带 dsh:<id>，bots.json 键是裸 id（core/setup_dsh_wiki.go）
        bot = bot[4:]
    if not bot or BOTS is None:
        return None
    if _bots_src != BOTS or time.time() - _bots_at >= TTL:
        try:
            _bots = json.loads(BOTS.read_text(encoding="utf-8"))
        except (OSError, ValueError):  # 没有或读坏了：只查主 wiki
            _bots = {}
        _bots_at, _bots_src = time.time(), BOTS
    e = _bots.get(bot) if isinstance(_bots, dict) else None
    if not isinstance(e, dict):
        return None
    w, wd = e.get("wiki"), e.get("workdir")
    if not w and wd:
        w = Path(wd) / "wiki" if isinstance(wd, str) else None
    elif w and not isinstance(w, str):  # 手改坏了（数字、列表）：跳过角色 wiki，主 wiki 照查
        w = None
    return Path(w).expanduser() if w else None


# cc-connect 拼在用户原话前的块（各占一段，以空行结束；同 core/handoff.go staleBlocks）
_BLOCKS = re.compile(r"^（(?:队友状态|可能相关的 wiki 页|频道里你上次看到之后的消息)[^\n]*(?:\n.+)*\n*", re.M)


REPLY_PREFIX = "[replying to "  # 桥（platform/discord applyReferencedMessage）给回复加的引用块开头
SHORT_KEEP = 8  # 这句话短于八个字才并入引用：短回复「对」「继续」仍要上下文，长回复以这句话为主体


def split_reply(text):
    """(引用块, 自己说的话)；没有引用块时第一项是空串。
    块尾按桥的切法取最后一个「]\\n」（core/gate_local.go localGateText；引文里可以有「]」）。"""
    if not text.startswith(REPLY_PREFIX):
        return "", text
    i = text.rfind("]\n")
    if i < 0:
        return text, ""
    return text[:i + 2], text[i + 2:].strip()


# 骂词、语气词不参与检索：关键词打分里骂词罕见、分数高，会把旧的骂人原话顶上来。只删整词，不删单字「操」「屎」（操作、屎山）。
NOISE = re.compile(r"一坨屎|狗屎|屎一样|傻逼|傻b|煞笔|沙雕|操你妈|操他妈|我操|卧槽|他妈的|妈的|你妈|我日|放屁|个屁|吃屎|尼玛|狗东西|tmd|nmd|[啊呀嘛呢哦嗯]+", re.I)


def denoise(text):
    """去掉骂词、语气词后的查询；去完是空的（整句只有骂）就原样返回，免得这轮什么都不搜。"""
    out = NOISE.sub(" ", text)
    return out if out.strip() else text


_MENTION = re.compile(r"<@!?&?\d+>|@\S+\(你\)")


# 工作区开工提示（th give 叫醒语）的开头。它后面附的讨论原文里会带着聊天频道的「（最新，回这条）」，不能再按标记切：
# 切了就丢掉活本身，拿一段旧聊天去搜（12-07 17:26–19:13 工作区约一半开工轮这样，#2476）。
_KICK_HEAD = re.compile(r"(?:\A|^（(?:定时任务|最新)，回这条）\s*)(?=你是工作区频道里的主角色，)", re.M)


def _strip_blocks(text):
    m = _KICK_HEAD.search(text)
    if m:
        return _BLOCKS.sub("", text[m.end():]).strip()
    for mark in ("（最新，回这条）", "（最新）"):  # gate.go：补发块/缓冲消息之后的才是这条
        if mark in text:
            text = text.split(mark)[-1]
            break
    return _BLOCKS.sub("", text).strip()


def query(text):
    """只留最新那句话：去掉系统块、频道补发的旧消息；引用只在这句话短于八个字时并入；去掉骂词语气词。"""
    text = _strip_blocks(text)
    quote, own = split_reply(text)
    if quote and len(own) >= SHORT_KEEP:  # 这句是主体：引用块不参与检索
        return denoise(own)
    return denoise(text)


# 「这个」「继续」这类指着前文说的话，话题在这个频道用户最近 PREV_TURNS 句里（recent_topic）
PREV_TURNS = 2  # 来源：作者 11-03 用 17 条真实案例离线对照（取前 2 轮 10/17，只取 1 轮 6/17）
PREV_KEEP_CUES = ("再出一版", "照这个", "按这个", "这个", "那个", "刚才", "继续")
# 碎词：二字切分会切出跨词碎片（「么没」「为什」「你推」）和口头常用词（「问题」「然后」），idf 和实词差不多、
# 分不开（么没 5.9、美股 5.2），按字面滤：带虚字的二字词和下面的常用词不算实词。
FRAG_CH = re.compile(r"[的了是不吗呢吧啊呀嘛这那个就都也还么什你我他她们怎哪谁啥没只再又才很太把着过得它]")
COMMON = set("问题 然后 现在 一下 感觉 这样 怎么 为何 东西 可以 应该 时候 已经 自己 知道 觉得 一样 一个 之前 之后 以后 所以 但是 因为 如果 还是 直接 其实 一些 时间 情况".split())


def _content_toks(text, idf):
    return {t for t in search.toks(text) if t in idf and not FRAG_CH.search(t) and t not in COMMON}


def _refers_back(text):
    """指代、承接句。二字切分会把跨词碎片算进有效实词，单靠个数会误判成已自含话题。"""
    return any(cue in text for cue in PREV_KEEP_CUES)


# ---- 聊天轮长消息先抽话题再搜（#2410）----
# 根因：长消息整句拿去搜、整句拿去判相关。一条消息里夹着「端到端」「一个个来」「梳理」「流程」这类到处都能撞上的口头词，
# 重排按整段判，任何一行碰上其中一个就过线（4B 的线 0.5 是拿短问句标出来的）；整句里真正的话题只占一两句。
# 免费的做法：按子句切开，每句按「索引里的稀有词密度」打分（口头套话、指代、语气子句的词都常见，密度低），
# 只留密度最高的几句（原顺序）当这轮的话题；短消息不动。
LONG_CHARS = 60   # 超过这么长才抽（短消息本身就是话题；前两轮拼接逻辑照旧）
CORE_CHARS = 60   # 抽出来的话题最多这么多字
_CLAUSE = re.compile(r"[，,。！？!?；;：:\n]+|\s{2,}")


def core_topic(q, idf=None):
    """长消息 → 话题子句（按稀有词密度挑，保持原顺序）；短消息、拿不到索引、没有可挑的子句原样返回。"""
    if len(q) <= LONG_CHARS:
        return q
    if idf is None:
        try:
            idf = _index(WIKI).idf
        except Exception:
            return q
    scored = []
    for i, c in enumerate(_CLAUSE.split(q)):
        c = c.strip()
        ts = _content_toks(c, idf)
        if len(c) >= 4 and ts:
            scored.append((sum(idf[t] for t in ts) / len(c), i, c))
    if not scored:
        return q
    keep, n = [], 0
    for _, i, c in sorted(scored, reverse=True):
        if keep and n + len(c) > CORE_CHARS:
            continue
        keep.append((i, c))
        n += len(c)
    return " ".join(c for _, c in sorted(keep))


def turn_query(text):
    """这轮自己的检索词：作者的话抽话题子句（#2410），别的（派活、系统消息）整句。上文由 _context 接（said_before）。"""
    return core_topic(query(text)) if exp_is_user(text) else query(text)


# ---- 开工那一轮按活本身匹配（#1436，用户 11-11「不是说推过的不会再推了……为什么还有这问题」）----
# 开工提示（th give 叫醒语）大半是固定的工作区规矩，拿它整段去搜，每次开工都命中同一批规矩行（11-08 起 244 次开工，
# 最常见 5 条占全部推送 56%）。开工那一轮改用：提示里的任务那句 + 它点名的交接文件的标题、「用户原话」「总目标」两节；
# 交接没有这两节就用交接开头。提示里已经写着的规矩（行的词大半出现在提示的套话里）这一轮不占推送名额，票和分不动。
_KICK_TASK = re.compile(r"从主频道接手一整块大活[：:]\s*(.+?)(?:\n|$)")
# 认不出时开工轮整段（套话 + 任务文件全文）当查询，重排超过桥当时的 2 秒限时，整轮没推送（#1902；现在桥等 4 秒）
# th 的开工、续做提示写的是「任务文件全文在下面（<路径>）」（contrib/lead/th kickoff）
_KICK_FILE = re.compile(r"任务文件全文在下面（\s*((?:~|/)[^\s`'\"（）()「」]*?\.md)")
KICK_SECTIONS = ("用户原话", "总目标")
KICK_CHARS = 1500  # 交接里取的字数：用户原话 + 总目标一般 600–1200 字，再长就是转述了
KICK_DUP = 0.7  # 一行的词有这么多出现在开工套话里，就算「提示里已经带着」（离线 #1436 回放定，见 notes/memfix1436）


def _kick_file(q):
    m = _KICK_FILE.search(q)
    f = Path(m.group(1)).expanduser() if m else None
    return f if f and f.is_file() else None


def kickoff_query(text):
    """开工那一轮（提示点名了存在的交接文件）→ 检索用的查询：任务那句 + 交接的标题、用户原话、总目标；不是开工返回 None。"""
    q = query(text)
    f = _kick_file(q)
    if f is None:
        return None
    m = _KICK_TASK.search(q)
    parts = [m.group(1).strip()] if m else []
    try:
        body = f.read_text(encoding="utf-8", errors="ignore")
    except OSError:
        body = ""
    t = re.search(r"^# (.+)$", body, re.M)
    if t:
        parts.append(t.group(1).strip())
    # 二级以下标题都认（到下一个二级以下标题止）：11-25 起「总目标」挂在「## 主角色的话」下面成了 ###，
    # 只认 ## 时一周 114 份三级标题的交接全读不到（#2243、#2245）。不看级别
    secs = [s.group(1).strip() for h in KICK_SECTIONS
            for s in [re.search(rf"^#{{2,}} {h}[^\n]*\n(.*?)(?=^#{{2,}} |\Z)", body, re.S | re.M)] if s]
    parts += secs or [body[:KICK_CHARS]]
    return "\n".join(parts)[:KICK_CHARS * 2]


def kickoff_boiler(text):
    """开工提示里的套话：提示去掉任务那句。用来认「提示里已经带着的规矩」。"""
    q = query(text)
    m = _KICK_TASK.search(q)
    return q.replace(m.group(1), " ") if m else q


def in_prompt(line, boiler_toks):
    """这行的词大半已经出现在开工套话里 → 提示里已经带着，这一轮不推。"""
    t = set(search.toks(_title(line)))
    return bool(t) and len(t & boiler_toks) / len(t) >= KICK_DUP


def _same(a, b):
    """两个目录是不是同一个库（按真实路径：bots.json 里主角色的 wiki 可以直接指向主 wiki，或经软链接）。"""
    return b is not None and os.path.realpath(a) == os.path.realpath(b)


def _shown(rel, root=None):
    """推给 agent 的路径：家目录写成 ~，agent 直接能读。"""
    p = ((root or WIKI) / rel).as_posix()
    home = Path.home().as_posix()
    return "~" + p[len(home):] if p.startswith(home + "/") else p


# ---- 可信度标记 + 按频道项目排序 ----
# 已被推翻的旧说法降到最后，没核过的推测标出来；同一频道主要在做的项目页往前，通用规矩页在非规则话题时往后。
# 不新建存储和打分：频道→项目从推送日志现算（进程内缓存），标记只看 wiki 的「## 历史」节和行里的反转写法。
OLD_HEADS = ("历史",)  # 页模板里被推翻的旧行原样挪进的节
# 行里自己写着「曾以为/曾选 X → 因 Y 改为 Z」，或标了「过时」：都是已被推翻的旧说法
OLD_LINE = re.compile(r"曾(?:以为|选|用|定|提)|→\s*因(?!此)|^\s*[-*]\s*过时[：:]")
UNVER_LINE = re.compile(r"未核|没核|未验证|推测")  # 推测、没核过的：推出去时标【未核】，排序不动
# 推论（四类里的第三类）：助手或队友的判断、推断，既不是用户原话也不是核过的事实。只认行首「推论：」或行尾/括号里的
# （推论）（推断）（判断）——单看「判断」二字会和「判断器」「E 判断」这类正常词撞上。
INFER_LINE = re.compile(r"^\s*[-*]?\s*(?:推论|推断|判断)[：:]|[（(](?:推论|推断|判断)[）)]")
_SECS = {}  # (根, 页) → (mtime, [(行号, 节名)])：每页扫一遍分节，页改了重扫


def _sections(rel, root=None):
    """页里每行的所属节（「## 历史」这类二级标题），按行号排。"""
    f = (root or WIKI) / rel
    try:
        at = f.stat().st_mtime
    except OSError:
        return []
    k = (str(root or WIKI), rel)
    c = _SECS.get(k)
    if c and c[0] == at:
        return c[1]
    out, cur = [], ""
    try:
        for n, x in enumerate(f.read_text(encoding="utf-8", errors="ignore").split("\n"), 1):
            if x.startswith("## "):
                cur = re.sub(r"[（(].*", "", x[3:]).strip()
            out.append((n, cur))
    except OSError:
        return []
    _SECS[k] = (at, out)
    return out


def in_history(rel, ln, root=None):
    """这行在「## 历史」节里：已被新说法取代、原样挪进历史的旧行。不推送，原文留在页里、手动搜得到
    （用户 11-24「旧的直接把它给它踩一脚，它就滚下去了…再也不存在了」；照 Discourse 的 Unlisted：列表不出、原文还在）。"""
    sec = ""
    for n, s in _sections(rel, root):
        if n > int(ln):
            break
        sec = s
    return sec in OLD_HEADS


def cred(rel, ln, line, root=None):
    """这行的可信度标记：【旧】= 历史节里的、或写着「曾以为…→」/「过时」的旧说法；【未核】= 自己标了推测没核的；
    【推论】= 写着推论/推断/判断的。旧说法推的时候排到最后（别的不够五条时才轮得到），未核、推论只加标记、排序不动。"""
    sec = ""
    for n, s in _sections(rel, root):
        if n > int(ln):
            break
        sec = s
    old = sec in OLD_HEADS or bool(OLD_LINE.search(line))
    if old:  # 旧说法优先：已经推翻的行不再标未核/推论
        return "【旧】"
    if UNVER_LINE.search(line):
        return "【未核】"
    return "【推论】" if INFER_LINE.search(line) else ""


GEN_PREFIXES = ("tooling/workflow/rules", "tooling/workflow/workflow/preferences")  # 通用规矩页（规则、做法、偏好）：哪个频道都推，代表不了项目
PROF_TOP = 3  # 11-12 在 295 轮真实推送重放上实测：每频道取差异最大的 3 个目录，再往后只剩零星页
PROF_MIN = 4  # 同上的重放实测：少于 4 次推送的目录不算频道项目，试 2/3 会随个案抖动
_prof, _prof_at, _prof_src = {}, 0.0, None
_prof_lock = threading.Lock()
_prof_busy = False


def _compute_profiles(log):
    if not log.exists():
        return {}
    by, glob, nch = {}, collections.Counter(), 0
    iso = datadir.isolator() if datadir else None
    try:
        with open(log, encoding="utf-8", errors="ignore") as fh:
            for ln in fh:
                if not ln.strip():
                    continue
                r = json.loads(ln)
                if not isinstance(r, dict) or not r.get("user") or str(r.get("key", "")).startswith("test:"):
                    continue
                if iso and iso.isolated_chat_of(r.get("key") or "", ts=r.get("t")):
                    continue
                seen = set()
                for ref in r.get("refs") or []:
                    d = ref.rsplit(":", 1)[0].rsplit("/", 1)[0]
                    if d not in seen:
                        seen.add(d)
                        glob[d] += 1
                if r.get("key") not in by:
                    by[r["key"]] = collections.Counter()
                    nch += 1
                by[r["key"]].update(seen)
    except (OSError, ValueError):  # 日志读坏了不挡推页
        return {}
    out = {}
    for key, c in by.items():
        ex = sorted(((n - glob[d] / max(nch, 1), d) for d, n in c.items() if n >= PROF_MIN and not _generic(d)),
                    reverse=True)
        out[key] = tuple(d for e, d in ex[:PROF_TOP] if e > 0)
    return out


def _refresh_profiles(log):
    global _prof, _prof_at, _prof_src, _prof_busy
    out = None
    try:
        out = _compute_profiles(log)
    except Exception:
        out = None
    finally:
        with _prof_lock:
            if _prof_src == log:
                if out is not None:
                    _prof = out
                _prof_at = time.time()
            _prof_busy = False


def _profiles():
    """每个频道主要在做的页目录：从推送日志各频道的 refs 里算「这个频道比别的频道平均多推的目录」。
    通用规矩页不算（每个频道都推）。冷建同步算，TTL 到期后后台异步重算、不阻塞当前请求。"""
    global _prof, _prof_at, _prof_src, _prof_busy
    log = EXP / "push.jsonl"
    now = time.time()
    with _prof_lock:
        if _prof_at > 0.0 and _prof_src == log:
            if now - _prof_at >= TTL and not _prof_busy:
                _prof_busy = True
                threading.Thread(target=_refresh_profiles, args=(log,), daemon=True).start()
            return _prof
    out = _compute_profiles(log)
    with _prof_lock:
        _prof, _prof_at, _prof_src = out, time.time(), log
        return _prof


def _generic(rel):
    """通用规矩页：目录等于 GEN_PREFIXES 或在它下面。"""
    return any(rel == p or rel.startswith(p + "/") for p in GEN_PREFIXES)


def _project(rel, prof):
    """这一行所在的页目录是不是这个频道主要在做的项目（含子目录和上级目录）。"""
    d = rel.rsplit("/", 1)[0]
    return bool(prof) and any(d == p or d.startswith(p + "/") or p.startswith(d + "/") for p in prof)


RULE_HINTS = ("规矩", "规则", "制度", "流程", "交接", "手册", "做法", "工作法", "汇报", "验收", "模板", "步骤", "教程")


def _by_project(hits, prof, rule=False, focus=""):
    """按项目重排：本频道项目的页在前；通用规矩页在非规则话题时排最后；同一档保持原来的（论坛分）顺序。"""
    if not prof and rule:
        return hits

    ft = set(search.toks(focus)) if focus else set()

    def rank(rel, line):
        hit = bool(ft & set(search.toks(line)))  # 和这一句有没有共同词
        gen = not rule and _generic(rel)
        if prof and _project(rel, prof):
            return 0  # 本项目页最前
        if hit:
            return 1  # 和这一句对得上的其次（规矩页也对得上就不压）
        if gen:
            return 3  # 既不对题又是通用规矩页的最后
        return 2
    return [h for _, h in sorted(enumerate(hits), key=lambda t: (rank(t[1][0], t[1][2]), t[0]))]


# ---- 相关度下限：不相关的记忆不硬推，宁可少推（作者 11-13 定）----
# 查询带着上文（said_before），排在前面的行可能只和旧话题沾边、和这一句一个词都不共享。这类行照样占它排到的名额，
# 但不推、不从后面补位：试过先筛候选再补位，补上来的多是凑数的规矩页。
# #2031 起改为先筛再补位：判法换成「这句+前两轮」问重排、线提到 RERANK_MIN，补上来的也得过这条线，不再是凑数的；
# 原来那条 0.005 的线几乎不拦，才会补上凑数行。
# GATE_RERANK = 重排服务地址（可选，本机自己起）：POST {"q": 这轮的话, "docs": [行…]} → {"p": [每行相关的概率…]}。
# 没设、连不上、超时或答的条数不对，都退回词法判法：和这轮的话一个词都不共享才算不相关（同 Elasticsearch minimum_should_match=1）。
RERANK_URL = os.environ.get("GATE_RERANK", "").strip()
RERANK_URL = "" if RERANK_URL.lower() == "off" else RERANK_URL
RERANK_MIN = 0.2  # #2031：拿「这句+前两轮」问重排（Qwen3-Reranker-0.6B 的 P(yes)），241 题公平标签回放定的线，见 gen-memory/logs/rr-thresh-2031.txt
# 原 0.005 只拿这一句问：口语短问（「为什么要训」「颗粒度那么粗吗」）本身没话题，对的行只得 0.01、字面撞词的壁纸行反倒 0.03，门槛等于没有
RERANK_Q = 1500  # 问重排时这句+前两轮最多取这么多字
# 门槛跟模型走：重排服务答话里带 model（rerank_svc.py），表里有的用表里的线，没有（旧服务不带 model）用 RERANK_MIN。
# 4B 的 0.5 同样来自 241 题回放：前 5 命中 97.1%、推出行里无关的 6%（0.6B 在 0.2 是 15%），见 gen-memory/logs/rr-thresh-2031.txt
RERANK_MIN_OF = {"Qwen3-Reranker-4B": 0.5}
# 用户自己说的话线放低（#2515）：口语短句对的行多只得 0.3–0.5。53 句真人话、DS 判过对错的行：0.5 → 0.3 有对的 31→37 句，
# 推出的行里对的占比不变（82%）。定时、派活这些消息不放：同一份 241 题里放到 0.3，无关行 6%→13%。
RERANK_MIN_CHAT = {"Qwen3-Reranker-4B": 0.3}
_rr_slack = 0.0  # 现在这个模型，用户的话比别的低多少


def _slack():
    """这轮是用户自己说的话（_context 的 wiki_search 设）就把线放低这么多。"""
    return _rr_slack if getattr(_deadline, "chat", False) else 0.0


# 4B 一行约 35 毫秒、服务一次只判一批，整轮预算 CONTEXT_BUDGET（3.5 秒）：按排好的顺序一批 RERANK_CHUNK 行地判，够 RERANK_ENOUGH 行就停；
# 同一句、同一行判过的分记住（几个角色回同一条消息、经验和推页撞同一行时不重算）
RERANK_CHUNK = 8
RERANK_ENOUGH = 8  # 推页最多 5 行，多留几行给帖去重、历史节、页名额挤掉的
_rr_memo = collections.OrderedDict()
RR_MEMO_KEEP = 4096
_rr_lock = threading.Lock()  # gate 每个请求一个线程
RERANK_WAIT = 2  # 秒；单次重排请求的限时，超了按词法判；整轮还受下面 CONTEXT_BUDGET（3.5 秒）管，取两者小的（_rerank_wait）
# 整轮 /context 的总预算。桥（core/gate.go turnContext）等 4 秒，超了整块不推、连 VOTE_ITEM 也没有，
# 但 gate 照样记一条推送（push.jsonl）。11-26 换 4B 重排后一轮要判好几批、每批最多等 RERANK_WAIT，
# 桥日志「context fetch failed … deadline exceeded」从 11-23 的 14% 涨到 11-28 的 90%，角色自报引用跟着掉。
# 留 0.5 秒给建索引外的其余步骤；预算用完的批次：这轮重排答过就算不相关，没答过（服务没起）才按词法判。
# 12-04：搜索块实测要 1.2–2.2 秒以上（每句重排 3–5 次、14–29 行），旧值 1.5 秒（桥等 2 秒）下 12-03 全天 55% 的搜索块被丢；
# 现在预算 3.5 秒、桥等 4 秒（core/gate.go turnContext）。这两个数要一起改。只有开场轮和开工轮跑搜索块，其余轮约 100 毫秒就回。
CONTEXT_BUDGET = 3.5
BARE_RETRY = os.environ.get("GATE_BARE_RETRY", "0") == "1"  # 整轮推空才补一次（#2657），默认关
_deadline = threading.local()


def _rerank_wait():
    """这次重排最多等几秒：整轮预算剩下的和 RERANK_WAIT 取小；不在 context() 里调（离线回放）只按 RERANK_WAIT。"""
    at = getattr(_deadline, "at", None)
    return RERANK_WAIT if at is None else min(RERANK_WAIT, at - time.time())


def weak_lines(need, lines, topic=""):
    """每行是不是和 need（这轮的话）不相关。need 空 = 不判（终端 hook 等不给 need 的调用方）。
    topic = 这句+上文（_context 拼的 tq）：重排按它判——口语追问自己不带话题，话题在前两轮（#2031）；词法退路仍只看这句。"""
    global _rr_slack
    if not need or not lines:
        return [False] * len(lines)
    docs = [_bare(l) for l in lines]
    if RERANK_URL:
        q = (topic or need)[:RERANK_Q]
        with _rr_lock:
            todo = [d for d in dict.fromkeys(docs) if (q, d) not in _rr_memo]
        try:
            wait = _rerank_wait()
            if todo and wait < 0.05:
                raise TimeoutError("整轮重排预算用完")
            if todo:
                req = urllib.request.Request(RERANK_URL, json.dumps({"q": q, "docs": todo}).encode(),
                                             {"Content-Type": "application/json"})
                with urllib.request.urlopen(req, timeout=wait) as r:
                    got = json.loads(r.read())
                if len(got["p"]) != len(todo):
                    raise ValueError("条数不对")
                lo = RERANK_MIN_OF.get(str(got.get("model") or ""), RERANK_MIN)
                _rr_slack = lo - RERANK_MIN_CHAT.get(str(got.get("model") or ""), lo)
                with _rr_lock:
                    for d, p in zip(todo, got["p"]):
                        _rr_memo[(q, d)] = p - lo  # 高出门槛多少：<0 不相关；relevant 按它给留下的行排先后
                    while len(_rr_memo) > RR_MEMO_KEEP:
                        _rr_memo.popitem(last=False)
            _deadline.rr_ok = True  # 这轮重排答过（含整批都记住了分）
            with _rr_lock:
                return [_rr_memo[(q, d)] < -_slack() for d in docs]
        except Exception:  # 服务没起是立刻连接被拒，不等；卡住的最多等 RERANK_WAIT
            # 这一轮重排已经答过（服务在、只是预算用完或这批超时）：判过的照记住的分，没判的算不相关，不走词法退路。
            # 词法退路「一个共同词就算相关」会把预算外的行全放进来，推送还随重排快慢变（11-30 查 eval-b：
            # 「我现在需要 h3 生视频」两次推送不同、「能不能搞搞rsi和开销降低」推出整页家规盘点）。
            if getattr(_deadline, "rr_ok", False):
                with _rr_lock:
                    return [_rr_memo.get((q, d), -1) < -_slack() for d in docs]
    nt = set(search.toks(need))
    return [bool(nt) and not (nt & set(search.toks(d))) for d in docs]


# ---- 精排（可选，默认关）：[gate] rerank = true 时桥传 GATE_CE = embed_svc.py 的 /rerank 地址 ----
# #2423 LoCoMo 1540 题实测：关键词+向量合并前 30 → bge-reranker-v2-m3 重排，严格 50.1%→64.4%（~/work/locomo-2409/plan-2423.md）。
# 开着时候选从 search.TOP 放到 CE_POOL 行，按精排分排好再交给 relevant() 判相关、排页；服务没起、没答、超时：照关键词顺序，不报错。
CE_URL = os.environ.get("GATE_CE", "").strip()
CE_URL = "" if CE_URL.lower() == "off" else CE_URL
CE_POOL = 30  # 来源：同上实验的候选数（PowerContext --top-k 30、#2322 上线清单「对 RRF 前 30 重排」）
CE_WAIT = 1.5  # 秒：bge 30 行实测约 0.2 秒（Mac MPS 热模型）；冷加载约 3 秒，超了这轮照关键词顺序，下一轮模型已热


CE_LEAD = 3  # 搜到（关键词+向量）名单的前几名精排后不管排第几都交 4B 判（#3046）：241 题里 51 题答案在搜到前 5、
# 精排排到 12 名外轮不到 4B 判，多数排第 1（定时外出那类问句，精排给日程行打低分）。只是加进判的行，判不过照样不推。
CE_KEEP_TOP = 1  # 搜到名单第 1 名被 4B 判掉时仍占一个空位（#3050）：对话段 12 道未中里 10 道答案在搜到前 4、精排挤下去又被 4B 判掉，
# 5 道排搜到第 1。只在 4B 留下的不够五条时补在最后，不挤判相关的行。
CE_JUDGE = 12  # 开精排时按话搜的 4B 判精排分最高的 12 行（经验、定案两块仍只判 enough 行）。#2449 定 8 行是因为 4B 逐行判太慢；
# #2515 起本机 4B 服务一批一起算，12 行和原来逐行 8 行差不多快。小题库「被 4B 砍掉」的 6 题有 5 题其实排第 9、10，没轮到判。
_ce_memo = collections.OrderedDict()  # (问句, 行) → 精排分：排序和判相关共用，同一轮不重算


def _ce_scores(q, docs):
    """docs 每行的精排分；没开、模型冷、没答、超时、条数不对都回 None。同一句同一行判过的记住。"""
    if not CE_URL or not docs or _cold("rerank"):
        return None
    q = q[:RERANK_Q]
    with _rr_lock:
        todo = [d for d in dict.fromkeys(docs) if (q, d) not in _ce_memo]
    if todo:
        wait = min(CE_WAIT, _rerank_wait())
        if wait < 0.05 or getattr(_deadline, "ce_dead", False):
            return None
        try:
            req = urllib.request.Request(CE_URL, json.dumps({"q": q, "docs": todo}, ensure_ascii=False).encode(),
                                         {"Content-Type": "application/json"})
            with urllib.request.urlopen(req, timeout=wait) as r:
                sc = json.loads(r.read())["s"]
        except Exception:
            # 本轮精排超时（或没起）过一次，这一线程本轮后面的精排都不再问，照关键词顺序（#2662）：
            # 12-10 量 60 轮，首次超时后同一线程还有 108 次精排调用，只有 10 次（9%）真答了，每次答也要约 0.95 秒。
            # 只在 context() 的轮里记（_deadline.at 有值）；context() 和搜索线程开头、收尾清零，离线回放不受影响。
            if getattr(_deadline, "at", None) is not None:
                _deadline.ce_dead = True
            return None
        if len(sc) != len(todo):
            return None
        with _rr_lock:
            for d, x in zip(todo, sc):
                _ce_memo[(q, d)] = x
            while len(_ce_memo) > RR_MEMO_KEEP:
                _ce_memo.popitem(last=False)
    with _rr_lock:
        out = [_ce_memo.get((q, d)) for d in docs]
    return None if None in out else out


# 按日期降分（wiki_search.decay）原来只管关键词那步，精排和 4B 一重排就没了，旧内容又排回前面（#2476，用户 12-07「2做」）。
# 只影响推送里的先后，不删、不改 wiki。关掉：GATE_DATE_RANK=off。
DATE_RANK = os.environ.get("GATE_DATE_RANK", "").strip().lower() not in ("off", "0", "false")


def _sigmoid(x):
    return 1 / (1 + math.exp(-max(-50.0, min(50.0, x))))


def _dated(p, line):
    """相关分（0–1）乘这行的日期系数。"""
    return p * search.decay(line) if DATE_RANK else p


def ce_sort(q, hits, line_of):
    """按精排服务的分给 hits 重排；没开、没答、条数不对都原样返回。这轮精排答没答记进 push.jsonl 的 blk（ce / ce_miss，毫秒）。"""
    if not CE_URL or len(hits) < 2:
        return hits
    b = getattr(_deadline, "blocks", None)
    if _cold("rerank"):  # 模型没加载好：这轮不等，照关键词顺序（后台在加载，下一轮用上）
        if b is not None:
            b["ce_miss"] = "cold"
        return hits
    t0 = time.time()
    sc = _ce_scores(q, [_bare(line_of(h)) for h in hits])
    if b is not None:
        b["ce" if sc is not None else "ce_miss"] = int((time.time() - t0) * 1000)
    if sc is None:
        return hits
    return [h for _, h in sorted(zip(sc, hits), key=lambda x: -_dated(_sigmoid(x[0]), x[1][2]))]


# ---- 先把模型加载好（#2442）：embed_svc 空闲 EMBED_IDLE 秒卸模型，记忆推送又只在会话开场那轮搜，
# 开场那轮回回撞上冷加载（精排 0.6–2.9 秒，#2442 实测），超了 CE_WAIT 就照关键词顺序推，精排等于没开。
# 所以 gate 启动时、每轮 /context 一进来，就叫服务把模型加载好（POST /warm，后台跑不等）；同一个服务正在热着的不重复叫。
_warming, _warm_lock = set(), threading.Lock()


def _svc_base(url):
    u = urllib.parse.urlsplit(url)
    return f"{u.scheme}://{u.netloc}"


def warm_models():
    """开了精排 / 向量一路时，让 embed_svc 把要用的模型加载好。立刻返回。"""
    want = {}
    if CE_URL:
        want.setdefault(_svc_base(CE_URL), {})["rerank"] = True
    if vector is not None and getattr(vector, "URL", ""):
        want.setdefault(_svc_base(vector.URL), {})["embed"] = True
    for base, body in want.items():
        with _warm_lock:
            if base in _warming:
                continue
            _warming.add(base)
        threading.Thread(target=_warm_one, args=(base, body), daemon=True).start()


def _warm_one(base, body):
    try:
        req = urllib.request.Request(base + "/warm", json.dumps(body).encode(), {"Content-Type": "application/json"})
        urllib.request.urlopen(req, timeout=WARM_WAIT).read()
    except Exception:  # 服务没起、旧服务没有 /warm：这轮照旧，精排自己会加载
        pass
    finally:
        with _warm_lock:
            _warming.discard(base)


WARM_WAIT = 60  # 秒：后台等加载，不占这轮预算；来源：#2442 隔离实测两模型从盘上冷读共 4 秒，留足余量
WARM_ASK = 0.2  # 秒：每轮问「模型加载着没有」最多等这么久；服务只读两个变量就回，本机几毫秒，没答就当冷的


def models_ready():
    """每轮开场问 embed_svc 要用的模型加载着没有（POST /warm wait=false：没加载的它在后台开始加载，立刻回）。
    #2442 打回：空闲卸载后的首轮在这轮里等加载（两个模型约 2 秒）+ 推理，整块推送超了时限被丢，一条记忆都没推出去。
    冷的那路这轮直接不用（向量不查、精排不排），照关键词顺序在时限内推，下一轮模型已热。回没加载好的那几路（"embed" / "rerank"）。"""
    want = {}
    if CE_URL:
        want.setdefault(_svc_base(CE_URL), {})["rerank"] = True
    if vector is not None and getattr(vector, "URL", ""):
        want.setdefault(_svc_base(vector.URL), {})["embed"] = True
    cold = set()
    for base, body in want.items():
        try:
            req = urllib.request.Request(base + "/warm", json.dumps(dict(body, wait=False)).encode(),
                                         {"Content-Type": "application/json"})
            with urllib.request.urlopen(req, timeout=WARM_ASK) as r:
                got = json.loads(r.read())
        except Exception:  # 服务没起、没答：当冷的，这轮只走关键词
            got = {}
        cold |= {k for k in body if got.get(k) is not True}
    return cold


def _cold(name):
    """这轮 models_ready() 说 name 那路模型没加载好。不在 context() 里调（离线回放、终端 hook）= 不管冷热，照旧调服务。"""
    return name in (getattr(_deadline, "cold", None) or ())


def relevant(need, hits, topic, line_of, enough, judge=0, ensure=(), lead=()):
    """按 hits 的顺序一批 RERANK_CHUNK 行地判相关，留下相关的；攒够 enough 行就不再往下判。
    开了精排：先按精排分排，4B 只判前 judge（不给 = enough）行，一次问完（#2449：4B 一次只判一批，几个角色同时取同一条消息
    就排队撞整轮时限、整块被丢；少判行数让并发不撞线）。精排冷、没答照旧按原顺序全判。"""
    chunk = RERANK_CHUNK
    full_hits = hits
    # 开了精排：4B 只判精排分最高的几行（#2449）。只有主库按话搜（传 judge）问精排；经验、定案（不传 judge）不问，照原顺序判 enough 行（#2662）
    if judge and need and CE_URL and RERANK_URL:
        sc = _ce_scores(topic or need, [_bare(line_of(h)) for h in hits])
        if sc is not None:
            hits = full = [h for _, h in sorted(zip(sc, hits), key=lambda t: -_dated(_sigmoid(t[0]), t[1][2]))]
            if judge and ensure:  # 页→段召回的代表行必判：整页在讲这件事、但这一行没有题面词，精排分可能排到 12 名外（#2542）
                ens = [h for h in hits if (h[0], h[1]) in ensure]
                ids = {(h[0], h[1]) for h in ens}
                pick = ens + [h for h in hits[:judge] if (h[0], h[1]) not in ids]
                hits = pick
                chunk = max(chunk, len(pick))  # 代表行和精排前几名同一批判完，不能判够 8 行就停（#2542）
            else:
                hits = hits[:judge or enough]
            if lead:  # 搜到名单前几名（CE_LEAD）补进同一批判（#3046）
                ids = {(h[0], h[1]) for h in hits}
                hits = hits + [h for h in full if (h[0], h[1]) in lead and (h[0], h[1]) not in ids]
                chunk = max(chunk, len(hits))
            chunk = max(chunk, judge)  # 一次问完再按分挑：分两批问，前 8 行够数就轮不到后面更对题的
    keep, rejected = [], []
    seen = set()
    for i in range(0, len(hits), chunk):
        part = hits[i:i + chunk]
        for h, weak in zip(part, weak_lines(need, [line_of(h) for h in part], topic)):
            if not weak or (h[0], h[1]) in ensure:  # 页级召回的代表行不因这一行没有题面词被 4B 判掉（#2542）
                keep.append(h); seen.add((h[0], h[1]))
            elif (h[0], h[1]) not in seen:
                rejected.append(h)
        if len(keep) >= enough:
            break
    if not keep and rejected and getattr(_deadline, "bare_retry", False):  # 整轮推空才补（#2657）：判掉的行只拿这一行重判
        keep = [h for h, w in zip(rejected, weak_lines(need, [h[2] for h in rejected], topic)) if not w][:min(enough, TURN_ROWS)]
    if lead and len(keep) < TURN_ROWS:  # 搜到名单第 1 名判掉了也补在最后（#3050，CE_KEEP_TOP）；lead 按搜到名次排
        ids = {(h[0], h[1]) for h in keep}
        top = [h for h in full_hits if (h[0], h[1]) in lead[:CE_KEEP_TOP] and (h[0], h[1]) not in ids]
        keep = keep + top[:TURN_ROWS - len(keep)]
    # #2564：判相关的行不够五条就少推，不拿判掉的行补满。12-08 同一批真人 11 轮盲判：补满时无关 22/54，
    # 不补 6/45，每轮有用的条数 2.73 → 3.45；241 题 228 → 222（6 题答案行被判官误杀后推空，另行修判官）。
    # #2547 的旧写法：if len(keep) < TURN_ROWS: keep += [判掉的行里不重复的][:TURN_ROWS - len(keep)]
    # 留下的行按重排分排先后（同分照原顺序）：关键词排第 13 的行重排判得最对题，也该排第一（11-30 查「h3 生视频」：
    # 最对题的 h3-video-sana.md:47 重排 0.969，按关键词顺序推不到第一）。只有词法判的（重排没答）照原顺序。
    q = (topic or need)[:RERANK_Q]
    with _rr_lock:
        sc = [_rr_memo.get((q, _bare(line_of(h)))) for h in keep]
    if keep and None not in sc:
        keep = [h for _, h in sorted(zip(sc, keep), key=lambda x: -_dated(x[0] + _slack(), x[1][2]))]  # 加上放低的量：过线的都不为负，乘日期系数才不反
    return keep


def _attach_sources(items, line_of):
    """前 sources.ROWS 条要推的行（weak 的不推，不算）：原行带出处引文就把那几条原对话接在这行后面（sources.py）。
    整轮预算用完就不找了。"""
    if sources is None or not sources.ON:
        return
    n = 0
    for _, it in items:
        for r in it["rows"]:
            if n >= sources.ROWS or _rerank_wait() <= 0:
                return
            if r.get("weak"):
                continue
            n += 1
            got = sources.for_line(line_of.get(r["id"], ""))
            if got:
                r["text"] += " " + got


def _step(name, hits, root):
    """这轮主 wiki 每一步的名单（搜到 found、精排后 ce、4B 留下 kept），记进 push.jsonl 的 blk.steps：推错了看坏在哪步（#2480）。"""
    b = getattr(_deadline, "blocks", None)
    if b is not None and _same(root, WIKI):
        b.setdefault("steps", {})[name] = [f"{h[0]}:{h[1]}" for h in hits[:TURN_ROWS * 2]]


def match_wiki(text, k=TOP_PAGES, root=None, skip=None, prepared=False, key="", focus="", need="", part=None):
    """root 不给 = 主 wiki（hooks/wiki-context.py 终端会话就这样调）。skip = 开工套话的词：提示里已经带着的行不占名额。
    prepared=True：text 已经是 query() 清过的（context() 的 tq 带前两轮，再清一次会把前几轮里的引用块当块尾切掉）。
    key = 会话 key：按这个频道主要在做的项目给页排序（通用规矩页靠后）。
    need = 这轮的话（开工轮是活本身）：和它不相关的行标 weak，占名额不推（weak_lines、_cap_pages）；不给 = 不设下限。"""
    root = root or WIKI
    if root is None or not root.is_dir():
        return []
    idx = _index(root)
    q = text if prepared else query(text)
    pages, defer = {}, []
    sfx = "" if _same(root, WIKI) else "_own"  # 各步毫秒记进 push.jsonl 的 blk（≥BLOCK_LOG_MS 才记）；角色库那趟加 _own，不盖主库的

    def find(n):  # 关键词名单；开了向量一路（GATE_VECTOR）就是关键词+向量 RRF 合并的名单，向量按这轮的话查（同离线实验）
        if vector is None or _cold("embed"):  # 向量模型没加载好：这轮只走关键词（#2442）
            got = idx.search(q, k=n)
        else:
            wait = None if getattr(_deadline, "at", None) is None else _rerank_wait()
            got = [idx.lines[i][:3] for i in _timed("vec" + sfx, vector.rank, idx, root, q, need or q, n, wait)]
        try:  # 把这页今天/昨天的结果行插到页首行后面，给后面的必判/换页首用（#2542）
            got = _timed("rep" + sfx, idx.add_reps, q, got)
        except Exception:
            pass
        return got[:n]
    top = CE_POOL if CE_URL else search.TOP  # 开了精排：多拿候选给它重排
    if skip:  # 多取一些，跳掉的行由后面的补上（名额不放宽）
        hits = [h for h in _timed("recall" + sfx, find, top * 3) if is_item(h[2]) and not in_prompt(h[2], skip)][:top]
    else:
        hits = [h for h in _timed("recall" + sfx, find, top * (1 if CE_URL else 2 if key else 1)) if is_item(h[2])]  # 有频道时多取一倍候选：旧说法沉底后要有新的补位
    heads = idx.heads() if hasattr(idx, "heads") else {}
    sc0, _ = idx.scores(q) if hasattr(idx, "scores") else ({}, set())
    fresh = {}
    if hasattr(idx, "fresh_rep"):
        for rel in {h[0] for h in hits}:
            i = idx.fresh_rep(rel, sc0)
            if i is not None:
                fresh[rel] = i
    fresh_line = {rel: idx.lines[i][:2] for rel, i in fresh.items()}
    recent_pages = set()  # 这页有 7 天内的行：行自己/帖标题够看；全是旧行的页才靠页说明带话题（#2546）
    if hasattr(idx, "_by_page"):
        for rel in {h[0] for h in hits}:
            if any((search.lead_age(idx.lines[i][2]) or 10**9) <= search.GRACE for i in idx._by_page.get(rel, ())):
                recent_pages.add(rel)

    def ctx_line(h):  # 有 7 天内行：只有今天/昨天结果行看页说明，别的行看帖标题，别让页说明把同页原命中行判掉（#2546）；全是旧行的页照旧看页说明
        desc = idx.desc.get(h[0], "")
        if not desc:
            return _with_head(heads.get((h[0], h[1]), ""), h[2])
        if h[0] not in recent_pages or fresh_line.get(h[0]) == (h[0], h[1]):
            return _with_head(desc, h[2])
        return _with_head(heads.get((h[0], h[1]), ""), h[2])

    _step("found", hits, root)
    # 精排一轮只问主库一次（判相关用同一批分，_ce_memo 共用）；角色库、经验、定案不问，走关键词顺序 + 4B（#2662：
    # 12-10 241 题逐块关，这三块各关一块对话都还是 40/51、全套 176–178，命中不降；一轮少问 2–3 次精排，不再和主库抢 9931 的锁）
    main = _same(root, WIKI)
    lead = [(h[0], h[1]) for h in hits[:CE_LEAD]] if main and CE_URL else []  # 精排前的前几名（#3046），按搜到名次排（#3050 用第 1 名）
    if main:
        hits = ce_sort(q, hits, ctx_line)
    _step("ce", hits, root)
    if FORUM:  # 记忆论坛：低分折叠沉底不隐藏，按 reddit confidence 稳定重排（forum_scores.py）；角色 wiki 同一份
        hits = FORUM.rerank(hits, None if _same(root, WIKI) else root)
    if key and _same(root, WIKI):  # 按项目排序只对主 wiki（角色 wiki 是各角色自己的经验，不分项目）
        # 要判相关时就不再按「和这句有没有共同字」往前提：那正是字面撞词（「颗粒度」→ 壁纸行）的来路（#2031）
        hits = _by_project(hits, _profiles().get(key, ()), any(x in q for x in RULE_HINTS), "" if need else focus)
    # 被取代挪进历史的、被踩到折叠的不推（#1978）；论坛页和手动搜照样看得到。在判相关之前去掉：
    # 不然它们占着 RERANK_ENOUGH 的名额，判够了数后面对题的行就没机会判（11-30 查「h3 生视频」：前两名是历史节的旧行）
    hits = [h for h in hits if not (in_history(h[0], h[1], root) or (FORUM and FORUM.collapsed(
        FORUM.entry_id(h[0], h[2], None if _same(root, WIKI) else root))))]
    if need:  # 先判相关、不相关的直接去掉，再排名额（#2031：不相关的行占着前三页，对题的行排在后面挤不进来）
        # 重排模型看「帖标题：这一楼」：帖标题和帖说明参加检索后，有的楼是靠帖标题进来的，单看这楼判不出它讲的是什么（用户 11-30）
        ensure = {(idx.lines[i][0], idx.lines[i][1]) for i in fresh.values()}
        for rel, i in fresh.items():  # 这页还有 7 天前的旧行在名单里：新结果行也得判，不然换不到页首
            if any(h[0] == rel and (search.lead_age(h[2]) or 0) > search.GRACE for h in hits):
                ensure.add((idx.lines[i][0], idx.lines[i][1]))
        if lead:  # 开了精排的主库才传（#3046）；没开精排的调用方（和测试里的假 relevant）签名不变
            hits = _timed("judge" + sfx, relevant, need, hits, q, ctx_line, RERANK_ENOUGH, CE_JUDGE, ensure, lead)
        elif ensure:  # 有页代表行才多传一个参数：没这一路的调用方（和测试里的假 relevant）签名不变
            hits = _timed("judge" + sfx, relevant, need, hits, q, ctx_line, RERANK_ENOUGH, CE_JUDGE if main else 0, ensure)
        else:
            hits = _timed("judge" + sfx, relevant, need, hits, q, ctx_line, RERANK_ENOUGH, CE_JUDGE if main else 0)
        _step("kept", hits, root)
    rep_of = {rel: (idx.lines[i][0], idx.lines[i][1]) for rel, i in fresh.items()}
    if rep_of:  # 每页的新结果行换到这页第一次出现的位置（不改候选、不改页序，只换页内第一行）
        ordered, placed = [], set()
        for h in hits:
            rel, rk = h[0], rep_of.get(h[0])
            if rk and rel not in placed:
                placed.add(rel)
                if (h[0], h[1]) == rk:
                    ordered.append(h)
                    continue
                rep = next((x for x in hits if (x[0], x[1]) == rk), None)
                if rep is not None:
                    ordered.append(rep)
            if rk and (h[0], h[1]) == rk:
                continue
            ordered.append(h)
        hits = ordered
    if rep_of:  # 名单里已经出现的新结果行：把它所在页提到最前（fresh 行是这轮最该露的，#2546）
        first = next((h for h in hits if (h[0], h[1]) == rep_of.get(h[0])), None)
        if first is not None and hits[0] != first:
            hits = [first] + [h for h in hits if h is not first]
    rank_of = {(h[0], h[1]): i for i, h in enumerate(hits)}  # 行在判相关后名单里的名次：五条名额按它取，不按页（#3046，_cap_pages）
    shown_th, more = set(), []  # more：同一帖里也判了相关的别的楼
    line_of = {}  # 推送行 id → wiki 原行：附原对话按原行里的引文找
    weak_of = [False] * len(hits)
    for (rel, ln, line), weak in zip(hits, weak_of):  # 按首次出现排页
        th = _thread(rel, line, root)
        if th and th["tid"] in shown_th:
            more.append((rel, ln, line, th))  # 这帖已经推了一楼：这楼排到最后，五条没满才补上（_cap_pages）
            continue
        if rel not in pages:
            if len(pages) == k + 1:  # 多留一页：只有旧说法被沉底、前五条不够时才用它补位
                continue
            pages[rel] = {"head": idx.desc.get(rel, "")[:DESC_CHARS], "sep": " | ", "rows": []}
        mark = cred(rel, ln, line, root)  # 【旧】/【未核】
        if rel in rep_of and (rel, ln) != rep_of[rel]:
            a = search.lead_age(line)
            if a is not None and a > search.GRACE:  # 这页已有 7 天内新结果，更旧的旧行带【旧】排最后
                mark = "【旧】"
        if th:
            shown_th.add(th["tid"])
            rows = [dict(r, weak=True, rk=rank_of.get((rel, ln))) if weak else dict(r, rk=rank_of.get((rel, ln)))
                    for r in _thread_rows(th, rel, root, line, mark, need)]
            if rows:
                line_of.setdefault(rows[0]["id"], line)
            for r in rows:  # 旧楼逐条排到最后，新的照常
                if "【旧】" in r["text"]:
                    defer.append((rel, r))
                else:
                    pages[rel]["rows"].append(r)
            continue  # 帖里的楼全在历史节或已折叠：整帖不推（#1978）
        fold = FORUM.label(FORUM.entry_id(rel, line, None if _same(root, WIKI) else root)) if FORUM else ""
        row = _row(rel, line, f"{ln}: {fold}{mark}{one_sentence(line, need) or _title(line)}{exp_tag(rel, line)}", root=root, ln=ln)  # 命中那一句+编号（11-30），整行原文在正文库；角色 wiki 的条也能投（编号只看这行内容）
        line_of.setdefault(row["id"], line)
        row["rk"] = rank_of.get((rel, ln))
        if weak:
            row["weak"] = True
        if "【旧】" in mark:
            defer.append((rel, row))
        else:
            pages[rel]["rows"].append(row)
    pages = {rel: it for rel, it in pages.items() if it["rows"]}  # 命中全是旧说法的页，内容挪到最后那块去
    if defer:  # 旧说法排在最后：接在最后一页后面；前五条被别的行占满时自然把它们挤掉
        if not pages:
            rel = defer[0][0]
            pages[rel] = {"head": idx.desc.get(rel, "")[:DESC_CHARS], "sep": " | ", "rows": []}
        lastrel, last = next(reversed(pages.items()))
        for rel, r in defer:
            if rel != lastrel:  # 别的页的行写全路径，否则行号对不上那页
                r = dict(r, text=f"{_shown(rel, root)}:{r['text']}")
            last["rows"].append(dict(r, rk=10**6))  # 旧说法不按名次往前提，仍排在最后
    items = list(pages.items())
    if len(items) > k and not defer:  # 没有旧说法要沉底：多留的那页不推
        items = items[:k]
    # 帖是按模块归的，一帖几十上百楼讲很多件事（#2509：446 楼的也有），只推一楼会丢掉同帖里对题的另一楼
    for rel, ln, line, th in more if need else ():
        it = next((it for r, it in items if r == rel), None)
        mark = cred(rel, ln, line, root)
        if it is None or "【旧】" in mark or _plain_row(th.get("conclusion") or "") == _plain_row(line):
            continue
        fold = FORUM.label(FORUM.entry_id(rel, line, None if _same(root, WIKI) else root))
        row = _row(rel, line, f"{ln}: {fold}{mark}{one_sentence(line, need) or _title(line)}{exp_tag(rel, line)}", root=root, ln=ln)
        it["rows"].append(dict(row, more=True))
    if part is not None:  # 附原对话要翻会话文件，常拖过整轮时限：翻之前先存一份，到点送没附的（#2476）
        part["found"] = [_render(dict(copy.deepcopy(it), path=_shown(rel, root))) for rel, it in items]
    _attach_sources(items, line_of)
    # 旧话题行占名额只由 need 的相关度判定（weak_lines）一处管，这里不再按本句稀有词另筛一道：
    # #1972 的稀有词筛法多是二字碎片、比对的又只有标题，#2031 用 241 题公平标签回放，前 5 命中从 85% 掉到 28%。
    return [_render(dict(it, path=_shown(rel, root))) for rel, it in items]


# ---- 新论坛（#2224 切线上，用户 12-01 20:25「切」；方案 13:57「角色搜索和每轮推送改成查这个论坛」）----
# 开了开关（<wiki>/bin/forum-engine.url）在 wiki 推送后面附一块论坛帖（「【」开头的块，不占 TURN_ROWS 名额，不挤掉 wiki 行）。
# 12-01 先试过主 wiki 那一路整个换成论坛：213 题盲判第一条对题 58.7%→29.6%（论坛帖只覆盖部分 wiki 事实），退回附加。
FORUM_POOL = 32  # 实测：精排 32 条一次约 0.4 秒、对题结果同 128 条；128 条要 1 秒，挤爆本轮预算（CONTEXT_BUDGET；定 32 时是 1.5 秒，现 3.5 秒）
FORUM_ROWS = 5  # 沿用：推页最多 5 行（RERANK_ENOUGH 注释）
FORUM_CE_MIN = 0.7  # 12-01 213 题盲判按精排分分段：>0.7 的论坛条对题 41.6%，首个不低于旧推送行的 39.4%（push-hit-1201.md）；用这条线整轮 59.2%/75.1% 不低于切换前 58.7%/73.7%


_forum_pool = None


def forum_start(tq):
    """和 wiki 推送同时查论坛（整轮预算 CONTEXT_BUDGET，现 3.5 秒；排在 match_wiki 后面常超时）：返回 Future，forum_items 收结果。"""
    global _forum_pool
    if _forum_pool is None:
        import concurrent.futures
        _forum_pool = concurrent.futures.ThreadPoolExecutor(thread_name_prefix="forum")  # 默认线程数：gate 每个请求一个线程，同时最多几个角色
    left = (_deadline.at - time.time()) if getattr(_deadline, "at", None) else CONTEXT_BUDGET
    # 2 倍：同帖多条回答去重后要补位；0.3 秒留给拼装等其余步骤
    return _forum_pool.submit(forum_engine.search, WIKI, tq, FORUM_ROWS * 2, "answer", max(0.1, left - 0.3), FORUM_POOL)


def forum_items(tq, fut):
    """论坛命中折成一块附在推送最后：「问题标题：命中回答里和这轮最相关的一句 链接」。引擎没答（挂了、超时）这轮不附。"""
    left = (_deadline.at - time.time()) if getattr(_deadline, "at", None) else CONTEXT_BUDGET
    try:
        hits = fut.result(timeout=max(0.0, left - 0.05))  # 0.05 秒留给返回
    except Exception:
        hits = None
    seen, rows = set(), []
    for h in hits or []:
        if h.get("ce") is None or h["ce"] <= FORUM_CE_MIN or h.get("qid") in seen:
            continue
        seen.add(h.get("qid"))
        cid = hashlib.sha1(str(h.get("url")).encode()).hexdigest()[:10]
        said = one_sentence(h.get("snippet") or "", tq) or (h.get("snippet") or "")
        # 不带 [#编号]：论坛帖的权重靠论坛自己的赞踩（用户 14:02「权重是你做梦的时候整理，或者说你异步的时候去做投票」），
        # 不进 memvote；id 只给推过不重推（only_new）用。全文点链接看。
        rows.append({"id": "#" + cid, "text": f"{h.get('title')}：{said.strip()} {h.get('url')}", "group": ""})
        if len(rows) == FORUM_ROWS:
            break
    if not rows:
        return []
    return [_render({"path": "【论坛】", "head": "【论坛】问答帖，点链接看全文", "sep": " | ", "rows": rows})]


def _with_head(head, line):
    """重排模型判相关用的文本：帖标题（没归帖的是页标题）+ 这一楼；没有帖标题就是这一楼。"""
    return f"{head}：{line}" if head else line


def _thread(rel, line, root):
    """命中行所在的楼层帖（#1177）；只有一楼、或没装归帖表（forum_scores 旧版）时 None，照旧推这一行。"""
    if not FORUM or not hasattr(FORUM, "thread_of"):
        return None
    th = FORUM.thread_of(FORUM.entry_id(rel, line, None if _same(root, WIKI) else root))
    if not th:
        return None
    # 按模块起的帖（标题「[版块] 对象」，#1978）只有一楼也推帖标题；旧问句标题的单楼帖照旧推这一行
    return th if len(th.get("floors", [])) > 1 or (th.get("title") or "").startswith("[") else None


def _floor_line(cid):
    """楼编号 页#哈希 → (页文件, 行号, 原文)；页里已没有这行返回 None（挪进历史、改写过的楼不推）。"""
    page, _, h = cid.partition("#")
    f = Path.home() / page[2:] if page.startswith("~/") else Path(page) if os.path.isabs(page) else WIKI / page
    try:
        lines = f.read_text(encoding="utf-8", errors="ignore").split("\n")
    except OSError:
        return None
    for n, x in enumerate(lines, 1):
        if x.strip() and hashlib.sha1(_bare(x).encode()).hexdigest()[:10] == h:
            return f, n, x
    return None


def _plain_row(line):
    """去掉列表符、帖标注的原文：帖的 conclusion（forum_scores.scan 去过列表符）和 wiki 行对得上。"""
    return re.sub(r"^\s*(?:[-*+]|\d+[.)])\s+", "", _bare(line)).strip()


def _thread_rows(th, rel, root, hit=None, mark="", need=""):
    """楼层帖推一行「帖标题：结论楼 [#编号]」（命中的不是结论楼就推「帖标题：命中那楼的一句；另：结论」），没结论楼推「帖标题：那一楼的一句 [#编号]」，编号是命中那楼（不在帖里就取最高分楼）的，投票记到那一楼；
    一句 = 那楼里和这轮的话最相关的整句（one_sentence，11-30 用户批准，推翻 11-23 只推标题）。别的页上的楼写出页路径。
    命中那句在前、结论在后（#2509：帖按模块归，结论多半讲的是另一件事，排前面会盖住对的那句）。"""
    floors = {f["id"]: f for f in th["floors"]}
    found = [(f, _floor_line(f["id"])) for f in FORUM.floors_ranked(th)]
    found = [(f, x) for f, x in found if x and is_item(x[2]) and not FORUM.collapsed(f["id"])
             and not in_history(x[0].as_posix(), x[1], Path("/"))]  # 历史节、折叠的楼不推（#1978）
    if not found:
        return []
    top = found[0]
    # 命中的那一楼在帖里（没折叠、不在历史节）就推它的编号：这轮查到的是它。票更高的别的楼换上来时，
    # 推的编号取出来不是这轮要的那条（#2031 回放：241 题里 27 题因此没中）；帖标题照旧，票照样能投到这一楼。
    if hit is not None:
        mine = [t for t in found if _bare(t[1][2]) == _bare(hit)]
        if mine:
            top = mine[0]
    f, (file, n, line) = top
    here = ((root or WIKI) / rel).resolve()
    where = f"{n}" if file.resolve() == here else f"{_shown(file.as_posix(), Path('/'))}:{n}"
    fm = cred(file, n, line, root)  # 逐楼判：楼本身在历史节或写着「曾以为…→」也算旧
    if "【旧】" in mark and "【旧】" not in fm:
        fm = "【旧】" + fm
    # 帖标题整行，不截（11-07 括号内断开的坏标题清过 619 个）；哈希去掉，入口路径留第一个（用户 11-30 放行「楼标题允许带一个入口路径」）
    title = scrub(th.get("title") or _title(line), keep_path=True)
    # 帖标题 + 那楼的一句 + [#编号]（用户 11-30 批准「帖标题 + 命中那一楼的一句」）；整楼原文按编号存进正文库
    # 帖有结论楼就推「帖标题：结论」（结论楼整行，入口路径留第一个）；命中的不是结论楼时再带命中那楼的一句（11-30 放行的推送改法）。
    # 没有结论楼的帖照旧推命中那楼的一句。
    said = one_sentence(line, need)
    conc = scrub(_title(th["conclusion"]), keep_path=True).strip() if th.get("conclusion") else ""
    if conc:
        said = conc if f.get("conclusion") or not said or said.rstrip(_ENDS) in conc else f"{said.rstrip(_ENDS)}；另：{conc}"
    body = title if not said or scrub(said).rstrip(_ENDS) == title.rstrip(_ENDS) else f"{title}：{said}"
    return [_row(file.as_posix(), line, f"{where}: {fm}{FORUM.label(f['id'])}【帖·{len(floors)}楼】{body}{exp_tag(rel, line)}",
                 root=Path("/"), ln=n)]


# ---- 预算感知按需 4B 转写（复用 scorer_remote 的 jev 配置与保活连接池） ----
REWRITE_MIN_BUDGET = 0.85  # 来源：实测改写 p90 约 0.63s，剩余预算不足 0.85s 退回纯 BM25 防撞桥的死线（桥等 4 秒，预算 CONTEXT_BUDGET）
REWRITE_MAX_WAIT = 1.1  # 来源：context() 总预算（CONTEXT_BUDGET，定值时是 1.5s）减去至少 0.3s 留给检索组装，避免长输入偶发误超时
REWRITE_MAX_TOKENS = 28  # 来源：实测 3-6 个关键词输出上限
REWRITE_MIN_TOKS = 3  # 来源：离线实测，有效实词 <=3 的短口语/口令轮才触发转写
REWRITE_OOV_CHARS = 4  # 来源：离线实测，长度 >=4 的未登录英文词触发拼写纠偏
REWRITE_PREV_CHARS = 40  # 来源：离线实测，前 1 轮极短摘要上限 40 字
_REWRITE_OOV = re.compile(r"[a-z][a-z0-9_.\-]{3,}")
_REWRITE_SYS = (  # 固定指令放 system、在前，变的消息放后面：推理端能复用前缀缓存（12-03 本机 4B 实测 p50 139→90ms，召回不变）
    "把用户给的「当前消息」改写为3-6个Wiki检索关键词（空格分隔）。"
    "保留原中文实词和英文技术名，禁把英文名译成中文或把中文译成英文；"
    "纠正错别字与英文拼写错词（如hybrud→hybrid）；"
    "若当前句无完整话题可结合前轮参考补全；"
    "只输出关键词，禁止复述指令。"
)


def shared_context_prefix(msg, prev_hint=""):
    """检索改写的上下文（前轮参考 + 当前消息）；改写独立调用，不进门闸判定链路。"""
    if prev_hint:
        return f"对话上下文：\n前轮参考：{prev_hint[:REWRITE_PREV_CHARS]}\n当前消息：{msg}"
    return f"对话上下文：\n当前消息：{msg}"


def _rewrite_cfg():
    """读取改写服务端点（GATE_REWRITE 或 scorer_remote.load_jev）；关闭或测试隔离未配置时返回 None。"""
    env = os.environ.get("GATE_REWRITE", "").strip()
    if env.lower() == "off":
        return None
    import datadir
    if not env and datadir._in_test() and not os.environ.get("GATE_JEV") and not os.environ.get("GATE_SETUP_DIR"):
        return None
    try:
        import scorer_remote
    except ImportError:
        return None
    jev_path = Path(os.environ.get("GATE_JEV") or datadir.setup_dir() / "jev.json")
    jev = scorer_remote.load_jev(jev_path, require_logprobs=False) or {}
    url = env or str(jev.get("url") or "").strip()
    if not url:
        return None
    if not url.endswith("/chat/completions"):
        url = url.rstrip("/") + "/chat/completions"
    return {
        "url": url,
        "model": os.environ.get("GATE_REWRITE_MODEL") or str(jev.get("model") or ""),
        "api_key": os.environ.get("GATE_REWRITE_KEY") or str(jev.get("api_key") or ""),
        "no_thinking": bool(jev.get("no_thinking", True)),
    }


def _rewrite_call(cfg, q_clean, prev_hint="", timeout=REWRITE_MAX_WAIT):
    import scorer_remote
    body = {
        "model": cfg["model"],
        "max_tokens": REWRITE_MAX_TOKENS,
        "temperature": 0,
        "messages": [
            {"role": "system", "content": _REWRITE_SYS},
            {"role": "user", "content": shared_context_prefix(q_clean, prev_hint) + "\n检索词："},
        ],
    }
    with scorer_remote.open_chat_completions(
        cfg["url"],
        body,
        api_key=cfg.get("api_key", ""),
        no_thinking=cfg.get("no_thinking", True),
        timeout=timeout,
    ) as r:
        res = json.loads(r.read())
    return (res["choices"][0]["message"].get("content") or "").strip()


def _maybe_rewrite(text, key, tq, need):
    """按需调常驻门闸模型做口语转写与英文拼写纠偏。返回 (tq, need, focus)。"""
    focus = query(text)
    at = getattr(_deadline, "at", None)
    if at is not None and at - time.time() < REWRITE_MIN_BUDGET:
        return tq, need, focus
    cfg = _rewrite_cfg()
    if not cfg:
        return tq, need, focus
    try:
        idf = _index(WIKI).idf
    except Exception:
        return tq, need, focus
    stripped = _strip_blocks(text)
    quote, own = split_reply(stripped)
    own_clean = _MENTION.sub(" ", denoise(own)).strip() if quote else ""
    q_clean = own_clean or _MENTION.sub(" ", focus).strip()
    if not q_clean:
        return tq, need, focus
    n_tok = len(_content_toks(q_clean, idf))
    no_url = _URL.sub(" ", q_clean).lower()
    has_oov = any(len(w) >= REWRITE_OOV_CHARS and w not in idf for w in _REWRITE_OOV.findall(no_url))
    if n_tok > REWRITE_MIN_TOKS and not has_oov:
        return tq, need, focus
    # 仅当前句缺少实词时才带最近 1 轮极短线索，已有足够实词（仅纠错词）时不带前文防止串话题
    prev_hint = ""
    if n_tok <= REWRITE_MIN_TOKS:
        if quote and own_clean:
            q_body = re.sub(r"^\[replying to [^:\]]*:\s*", "", quote).rstrip("]\n ").strip()
            prev_hint = q_body[:REWRITE_PREV_CHARS]
        elif key:
            hist = _said(key, text)
            if hist:
                prev_hint = hist[0][:REWRITE_PREV_CHARS]
    wait = REWRITE_MAX_WAIT if at is None else max(0.05, min(REWRITE_MAX_WAIT, at - time.time() - 0.3))
    try:
        rw = _rewrite_call(cfg, q_clean, prev_hint, timeout=wait)
    except Exception:
        return tq, need, focus
    if not rw or rw.strip(" .。!！?？").upper() == "NONE":
        return tq, need, focus
    merged_need = f"{need} {rw}".strip()
    # 改写词追加在原查询后，不替换：原查询带着前两轮的话题词，替换掉会丢（12-03 真实提问回放：替换丢 4 条、追加 0 条）
    return f"{tq} {rw}".strip(), merged_need, merged_need


def context(req):
    _deadline.board_snapshot = {}
    _deadline.at = time.time() + CONTEXT_BUDGET
    _deadline.rr_ok = False  # 这一轮重排答过没有（weak_lines 预算用完时据此决定没判的行怎么算）
    _deadline.blocks = {}  # 这轮各块耗时（毫秒），记进 push.jsonl 的 blk，查哪块拖慢（#2255）
    _deadline.cold = None  # 这轮哪路模型没加载好（_context 里 models_ready 填）
    _deadline.ce_dead = False  # 这轮精排超时过没有（_ce_scores 置，置了本线程本轮后面不再问精排，#2662）
    try:
        return _context(req)
    finally:
        _deadline.board_snapshot = None
        _deadline.at = None
        _deadline.rr_ok = False
        _deadline.blocks = None
        _deadline.cold = None
        _deadline.ce_dead = False


BLOCK_LOG_MS = 50  # 耗时到这个数的块才记进 blk，不刷屏
SEARCH_MARGIN = 0.15  # 搜索那块最晚在截止前这么多秒收：留给论坛收尾、去重、写日志（桥等 4 秒，core/gate.go turnContext）
_search_pool = None


def _timed(name, fn, *a):
    t = time.time()
    try:
        return fn(*a)
    finally:
        ms = int((time.time() - t) * 1000)
        b = getattr(_deadline, "blocks", None)
        if b is not None and ms >= BLOCK_LOG_MS:
            b[name] = ms


def _search_start(fn):
    """按话搜 wiki 那块放到别的线程跑，带上这轮的截止时间（_deadline 是每线程一份）。
    12-02 查到：11-30 起 /context 有四成超过桥当时等的 2 秒，桥整包丢掉，连方案清单、任务板这些几毫秒就好的块一起没送到；
    最慢的是这块（wiki 改动后重建索引一次 3 秒）。现在它超时只丢它自己（#2255）。"""
    global _search_pool
    if _search_pool is None:
        import concurrent.futures
        _search_pool = concurrent.futures.ThreadPoolExecutor(thread_name_prefix="wikisearch")
    at = getattr(_deadline, "at", None)
    # 搜索自己按「收它的时刻」收尾（重排等多久看 _deadline.at）：给它整轮截止的话，它总比收它的那一刻晚一点，回回被丢（12-02 线上实测 3 次全丢）
    stop = at - SEARCH_MARGIN - 0.05 if at else None
    blocks = getattr(_deadline, "blocks", None)  # 精排答没答（ce_sort 记的 ce / ce_miss）也记进这轮的 blk（#2442）
    cold = getattr(_deadline, "cold", None)  # 这轮哪路模型没加载好（models_ready）

    def run():
        _deadline.at, _deadline.rr_ok, _deadline.blocks, _deadline.cold = stop, False, blocks, cold
        _deadline.ce_dead = False  # 线程池的线程会复用：上一轮精排超时的标记不带进这一轮（#2662）
        t = time.time()
        try:
            return fn(), int((time.time() - t) * 1000)
        finally:
            _deadline.at, _deadline.cold, _deadline.ce_dead = None, None, False
    return _search_pool.submit(run)


def _search_wait(fut, part):
    """等搜索那块到截止前 SEARCH_MARGIN 秒；没好就推已经搜好的那部分（part），一段都没好才整块不推（线程自己跑完作废，没推的不记「推过」）。"""
    at = getattr(_deadline, "at", None)
    left = (at - time.time() - SEARCH_MARGIN) if at else CONTEXT_BUDGET
    b = getattr(_deadline, "blocks", None)
    try:
        res, ms = fut.result(timeout=max(0.0, left))
    except Exception as e:
        if b is not None:
            b["wiki"] = "part" if part.get("found") else "drop" if type(e).__name__ in ("TimeoutError", "CancelledError") else "err"
        return part.get("found") or [], part.get("mine") or []
    if b is not None and ms >= BLOCK_LOG_MS:
        b["wiki"] = ms
    return res


def _context(req):
    # 主角色切换过就附上主/次身份段（lead.py）。cc-connect 按 path 每个会话只推一次，path 里带切换时间，
    # 所以每次切换后每个角色的下一轮各收到一次（only_new 按 path+desc 整块去重）（用户 2026-10-21「这个我预期可以一句话去换」）
    bot = req.get("bot") or ""
    key = req.get("key") or ""
    if datadir and datadir.is_chat_denied(bot, key):
        return {"wiki": []}
    if req.get("comparison_only") == "1":
        if not key or req.get("trigger") != "user" or WIKI is None or ws_task(key) is not None:
            return {}
        try:
            own = role_wiki(bot)
            roots = [WIKI] + ([own] if own else [])
            if not any((root / "bin" / "search.py").is_file() for root in roots):
                return {}
            progress = EXISTING.comparison_progress(req["text"], bot, key) if EXISTING and datadir else []
            return {"memory_comparison": {
                "source": "memory_runtime_v1", "every_turn": bool(PUSH_EVERY_TURN),
                "profiles": _has_profiles(WIKI), "votes": MEMVOTE.is_file(),
                "night": bool(FORUM_NIGHT), "ranking": bool(FORUM), "progress": progress,
            }}
        except Exception:
            return {}
    who = lead.identity(bot) if lead else None
    pb = lead.playbook(bot) if lead else None  # 团队工作手册，谁回话都附（lead.playbook，#2255）
    dm = lead.dept_manager(bot, ws_task(key)) if lead else None  # 工作区里有活才有：部门经理做法
    text = req.get("text") or ""
    kq = kickoff_query(text)  # 开工那一轮：拿活本身（任务那句 + 交接的用户原话、总目标）去搜，不拿开工套话
    skip = set(search.toks(kickoff_boiler(text))) if kq else None  # 提示里已经带着的规矩这一轮不占名额
    tq = kq or turn_query(text)  # 推页和经验用（定案块仍只看这轮，它要判开工）
    own = role_wiki(bot) if WIKI is not None else None  # GATE_WIKI=off/空 = 什么 wiki 都不推，角色 wiki 也不查
    need = tq  # 相关度下限按这句话判（开工轮按活本身；聊天轮长消息按话题子句，#2410）
    focus = query(text)
    hits = PUSH_EVERY_TURN or kq is not None or opening_turn(req)  # 按这轮话搜出的 wiki/经验/论坛只在会话开场轮、开工轮、用户换话题那轮推（#2243，12-08 改，见 topic_shifted）
    chat = kq is None and exp_is_user(text) and req.get("sender") != ""
    if not hits and chat:
        hits = topic_shifted(req, text)  # 同一会话里用户换了话题：补搜一次
    # 定时任务（桥的 cron / timer / heartbeat 触发，没人说话、不是开工、这个频道也没有在做的活）不搜：每次都是新会话，
    # 占掉开场名额、推一批和用户无关的行；开场名额留给这个会话里下一句有话的轮（wait）。固定块不受影响
    sched = not PUSH_EVERY_TURN and kq is None and req.get("trigger") in SCHED_TRIGGERS and not exp_task(key)
    cont = bool(hits and kq is None and req.get("continued"))
    vague = bool(hits and chat and (no_topic(text) or cont and not own_topic(text)))
    recent = recent_topic(key, text) if hits and chat and (points_back(text) or vague) and not (cont and vague) else ""
    if hits and chat and not recent and not vague:
        recent = said_before(key, text)
    # 接着聊时换了上下文（continued，#2488）：用户这句自己有话题才推；没话题的话、定时任务都不推，留给下一句有话题的
    wait = vague and not recent or cont and not chat or sched and hits
    hits = hits and not wait
    if recent:  # 新会话第一句没说清话题：拿频道最近聊的一起搜、一起判相关，不拿「go」「你看看」撞字（#2488）
        tq = need = focus = recent if vague else f"{need} {recent}"
    # 每轮都叫一声（#2442）：模型热着时只是把服务的空闲计时清零，频道里有人说话模型就一直在，开新会话那轮不用等冷加载；
    # 全家安静过 EMBED_IDLE 才卸，之后第一条消息就开始加载（只开场轮叫的话，两次开场隔 5 分钟就冷，12-01–07 开场轮四成四是这样）。
    # 要搜的轮当场问冷热：冷的那路这轮不用，照关键词顺序推（models_ready）；不搜的轮后台叫一声就行
    if hits:
        _deadline.cold = models_ready()
    else:
        _deadline.cold = None
        warm_models()
    if WIKI is None:
        return only_new({"wiki": [x for x in (who, pb, dm) if x] + board_items(key, bot)}, req)
    if hits and chat and not recent:
        tq, need, focus = _timed("rewrite", _maybe_rewrite, text, key, tq, need)
    if hits and chat:
        extra = ctx_terms(key, text, tq)  # 前文实词只接在检索句后面，判相关仍按这句话（#3069）
        if extra:
            tq = f"{tq} {extra}"
    roots = [WIKI] + ([own] if own and not _same(own, WIKI) else [])
    ffut = forum_start(tq) if hits and forum_engine and forum_engine.url(WIKI) else None  # 论坛和下面的 wiki 推送同时查（#2224）

    part = {}  # 搜索那块做完一段存一段：到点还没全做完，先送已经搜好的（#2476）
    decided = threading.Event()  # 定案块算完（推空才补要等它判空，#2658）

    def wiki_search():
        _deadline.chat = chat
        try:
            return wiki_hits()
        finally:
            _deadline.chat = False

    def wiki_hits():  # 主 wiki 在前；经验并进 wiki 推荐，按话题命中才出
        found = match_wiki(tq, skip=skip, prepared=True, key=key, focus=focus, need=need, part=part)
        part["found"] = copy.deepcopy(found)  # with_lessons 会就地改 found
        # 经验先于角色库并（#3046）：原来排在这个线程最后，整块到点只送已做完的段时经验整块没了
        # （12-11–12-14 线上 471 轮搜索块里 90 轮只送了一部分、31 轮整块丢）。先并经验再存一份，到点送出的主库段带着经验。
        found = _timed("lesson", lambda: with_lessons(found, tq, skip, prepared=True, need=need))
        part["found"] = copy.deepcopy(found)
        mine = match_wiki(tq, root=own, skip=skip, prepared=True, key=key, focus=focus, need=need) if own and not _same(own, WIKI) else []  # 同一个库（真实路径）只查一次
        part["mine"] = mine
        # 主库、角色库、经验、定案块全都推不出才补（#2657/#2658）：主库判掉的行只拿这一行重判一次；定案块同时在算，最多等到这块截止
        if BARE_RETRY and need and not any(not r.get("weak") for w in found + mine if _hit_page(w) for r in w["rows"]) \
                and not (decided.wait(max(0.0, (_deadline.at or time.time() + CONTEXT_BUDGET) - time.time())) and part["dec"]):
            _deadline.bare_retry = True
            try:
                found = part["found"] = match_wiki(tq, skip=skip, prepared=True, key=key, focus=focus, need=need, part=part)
            finally:
                _deadline.bare_retry = False
        return found, mine
    sfut = _search_start(wiki_search) if hits else None
    notices = []
    # 几毫秒就好的块先算（方案清单、任务板、身份段），按话搜的那块超时只丢它自己（#2255）
    caps = _timed("caps", memory_caps, roots, own)
    head = ([x for x in (who, pb, dm) if x] + caps + _timed("standing", standing_items, roots)
            + _timed("profile", profile_items, roots, req.get("sender"), bot) + _timed("corrected", corrected_items, bot, key)
            + _timed("board", board_items, key, bot) + _timed("proposal", proposal_items, text, bot, key, caps))
    dec = part["dec"] = _timed("decision", decision_items, text, key, notices)
    decided.set()
    found, mine = _search_wait(sfut, part) if sfut else ([], [])
    posts = _timed("forum", forum_items, tq, ffut) if ffut else []
    out = {"wiki": head + found + mine + dec + posts}  # 论坛帖附在最后、不占 wiki 名额（#2224：只查论坛命中率掉一半，见 forum_items）
    if MEMVOTE.exists() and any(EXP_TAG.search(w.get("desc", "")) for w in out["wiki"]):
        out["wiki"].append(VOTE_ITEM)  # 固定 path：每个会话只推一次（gate.go turnContext 按 path 去重）
    task = None
    if hits and not chat and not bot:  # 叫醒/开工轮（不是用户这句）：同一件活窗口内推过的不再推；用户消息轮不受影响
        it = exp_task(key)
        task = it.get("id") if it else None
    out = only_new(out, req, own_paths={w["path"] for w in mine}, task=task)  # 去重后再在两库间分配额度
    if hits or wait:
        opening_wait(req, wait, topic=_topic_toks(text) if hits and chat else None)
    if notices:
        out["notice"] = notices  # 给人看的提醒，gate.go turnContext 发到这个聊天（静音群转主人私聊）
    try:
        exp_log(key, bot, text, out["wiki"], tq, ep=str(req.get("epoch") or ""), sender=req.get("sender"),
                ms=int((time.time() - _deadline.at + CONTEXT_BUDGET) * 1000) if getattr(_deadline, "at", None) else None,
                blocks=getattr(_deadline, "blocks", None), wait=wait)
    except Exception:
        pass
    if hits and not wait and not sched and not (found or mine or posts):
        gap_log(key, bot, tq, kickoff=kq is not None)
    return out


GAPS = Path(os.environ.get("WIKI_GAPS") or Path(os.environ.get("GATE_SETUP_DIR") or os.environ.get("CC_DATA_DIR")
                                                   or "~/.bothouse").expanduser() / "wiki" / "gaps.jsonl")


def gap_log(key, bot, tq, kickoff=False):
    """这轮搜了、wiki 和论坛一行都没推出来、而这个频道在干活（开工轮，或频道/工作区有在做的活）：记进缺口清单，
    夜里整理先读（格式同 wiki/llmwiki/gaps.py，#2467）。闲聊轮、定时任务、测试 key、隔离频道不记；永不抛错。"""
    try:
        if key.startswith("test:") or (datadir and datadir.isolated_chat_of(key)):
            return
        it = exp_task(key) or ws_task(key)
        if not (kickoff or it):
            return
        q = re.sub(r"\s+", " ", tq or "").strip()[:300]
        if not q:
            return
        t = time.strftime("%Y-%m-%d %H:%M:%S")
        rec = {"id": hashlib.sha1(f"{t}|gate|{q}".encode()).hexdigest()[:10], "type": "gap", "t": t, "src": "gate",
               "kind": "missing", "q": q, "role": bot, "session": key}
        task = it.get("id") if isinstance(it, dict) else it
        if task:
            rec["task"] = task
        GAPS.parent.mkdir(parents=True, exist_ok=True)
        with open(GAPS, "a", encoding="utf-8") as fh:
            fh.write(json.dumps(rec, ensure_ascii=False) + "\n")
    except Exception:
        pass


# ---- 记忆能力说明（这套系统开着哪些记忆功能）----
# 角色被问「llm wiki / 记忆论坛开了吗」时要答对、能现场演示（用户 11-05「记忆论坛口径要对齐，别人问别说没有」）。
# 按这台机器实际开着的功能现生成，不写进人设：升级后 gate 脚本随桥更新，老用户不用重跑向导也带上。
# path 带内容指纹：功能没变一个会话只推一次。
FORUM_NIGHT = os.environ.get("GATE_FORUM_NIGHT", "").strip() == "1"  # 桥看到「记忆论坛夜间结算」定时才设（core/gate_proc.go）


def _search_cmd(root):
    """同 core/rolewiki.go leadWikiSection：共用版 search.py（SHARED_TOOL）默认查 ~/wiki，要带 --root。"""
    cmd = f"python3 -X utf8 -I {_shown('bin/search.py', root)} "
    if "\nSHARED_TOOL = 1" in _read(root / "bin" / "search.py"):
        cmd += f"--root {_shown('.', root).removesuffix('/.')} "
    return cmd + "<关键词>"


_LOG_HEAD = re.compile(r"^## \[(\d{4}-\d{2}-\d{2})\] (ingest|dream)\b", re.M)
_last_runs = {}  # log.md 路径 → (mtime, {"ingest": 日期, "dream": 日期})


def last_runs(root):
    """wiki 的 log.md 里最近一次自动整理（ingest）和夜里反思（dream）的日期，没有就不出现。
    记忆能力说明照这个写实际状态，不写设计（#2065：鲸鱼娘照「定时整理、夜里反思」答人，她的 wiki 10-28 后就没整理过）。"""
    log = root / "log.md"
    try:
        mt = log.stat().st_mtime
    except OSError:
        return {}
    hit = _last_runs.get(log)
    if hit and hit[0] == mt:
        return hit[1]
    out = {}
    for d, kind in _LOG_HEAD.findall(_read(log)):
        if d > out.get(kind, ""):
            out[kind] = d
    _last_runs[log] = (mt, out)
    return out


def _has_profiles(root):
    return bool(PROFILE and any((root / PROFILE).glob(PROFILE_PAGE.format(key="*"))))


def memory_caps(roots, own):
    rows = []
    for root in roots:
        if not (root / "bin" / "search.py").exists():
            continue
        what = "你自己的记忆 wiki" if own and _same(root, own) else "主 wiki（团队共用）"
        last = last_runs(root)
        runs = "；".join(f"{name}最近一次 {last[k]}" for k, name in (("ingest", "自动整理"), ("dream", "夜里反思")) if k in last) \
            or "没有自动整理过"
        rows.append(f"- {what}（llm wiki）：{_shown('.', root).removesuffix('/.')}。{runs}（照 log.md 实写；离今天远的就是现在没在整理，别说成在跑）；"
                    f"查：`{_search_cmd(root)}`")
    if not rows:
        return []
    trigger = "每轮" if PUSH_EVERY_TURN else "只在会话开场或用户换话题时"
    rows.append(f"- 记忆推送：聊天中{trigger}，按当前话题给助手选资料。不能据此认定新内容发布时会实时分发给用户。"
                "操作提示：相关页、定案和经验只给标题和行尾 [#编号]，正文按页路径和行号读。缺少上文时由助手另行执行查询命令，前 3 条命中带整节正文")
    if _has_profiles(roots[0]):
        rows.append("- 懂你画像：每人一页，夜里从本人原话重写。按发言人选其已有画像给助手参考，同一会话同一版只推一次。"
                    f"操作提示：画像路径 {_shown(PROFILE, roots[0])}/{PROFILE_PAGE.format(key='<平台>-<账号 id>')}")
    if MEMVOTE.exists():
        night = "已配置每天 05:30 夜间结算" if FORUM_NIGHT else "夜间结算启用未核实"
        rows.append(f"- 记忆论坛反馈：按引用后用户下一句是否纠正，给被引用的记忆计分。角色自报只记引用，不算赞。{night}。"
                    f"操作提示：推送的定案、经验条行尾带 10 位编号，用到哪条就 `python3 {_shown(MEMVOTE, Path('/'))} +编号` 记引用（页面和卡片的 8 位编号是取正文用的，不投）")
    if FORUM:
        rows.append("- 记忆论坛排序：记忆得分影响后续排序（Reddit best），低分记忆折叠沉底、不删。")
    elif MEMVOTE.exists():
        rows.append("- 记忆论坛排序：当前进程未加载排序模块，其他环境的排序情况未知。")
    body = "\n".join(rows)
    tag = hashlib.sha1(body.encode()).hexdigest()[:6]
    return [{"path": f"【记忆能力 {tag}】", "desc": (
        "以下是本方当前能查到的记忆功能。按每项的实现、启用和实测证据回答，需要时现场查询。未列出的状态待核实。\n" + body)}]


# ---- 已定的方向和做法（llm-wiki 页的「关键事实」「决策与踩坑」两段）----
# 只推命中行时，开工那句话的字面常和旧定案对不上，agent 就重新探索、做出偏离定案的东西。
# 离线对比（作者 wiki，16 个「定过又重来」的真实案例）：现推 3 页命中行 5/16；前 3 页决策段各取最相关 8 行
# + 全库决策段前 10 行 11/16，约 2400 字。所以按话题再附一块定案。
DEC_HEADS = ("决策", "关键事实", "decision", "key fact")  # 页模板的段名（中英）
DEC_PER_PAGE = 8  # 来源：上面的离线对比，各页 8 行
DEC_TOP = 10  # 来源：同上，全库决策段前 10 行（= wiki_search.TOP）
DEC_LINE = 100  # 每行截断字数：整块压在 3000 字内（作者定的每轮增量上限）
DEC_ROWS = 3  # 只给标题+编号，最多这么多条；原 8，11-06 用户嫌一轮推太多（同 TURN_ROWS）
_MD = re.compile(r"(?:~|/)[^\s`'\"（）()「」]*?\.md")  # 交接文件（th give 叫醒语里写着它的路径）


def _build_decisions(root, idx):
    """root 的定案行：只含「关键事实」「决策与踩坑」段里的行的子索引（Index.subset，同一套构建）。"""
    keep = set()
    for rel in idx.desc:
        on = False
        try:
            lines = (root / rel).read_text(encoding="utf-8", errors="ignore").split("\n")
        except OSError:
            continue
        for n, x in enumerate(lines, 1):
            if x.startswith("## "):
                on = any(h in x.lower() for h in DEC_HEADS)
            elif on:
                keep.add((rel, n))
    d = idx.subset(keep)
    d.decay = [1.0] * len(d.lines)  # 定案行算重要，不按日期降分
    return d


def _decisions(root):
    """随主索引一起建好的定案子索引（_build_index）；主索引是测试或旧路径造的、没带上时现建一次挂上。"""
    idx = _index(root)
    d = getattr(idx, "dec", None)
    if d is None:
        d = idx.dec = _build_decisions(root, idx)
    return d


def _task_text(text):
    """查定案用的话：这条消息，加上它点名的交接文件。"""
    q = query(text)
    for m in dict.fromkeys(_MD.findall(q)):
        try:
            q += "\n" + Path(m).expanduser().read_text(encoding="utf-8", errors="ignore")[:4000]  # 交接文件前 4000 字够用
        except OSError:
            pass
    return q


def decisions(text, root=None):
    """(这次的话题页, 定案行 [(rel, 行号, 原文)])：前 3 页的定案段各取最相关 DEC_PER_PAGE 行，再并上全库定案段前 DEC_TOP 行。"""
    root = root or WIKI
    if root is None or not root.is_dir():
        return [], []
    kq = kickoff_query(text)  # 开工那一轮：活本身，不拿开工套话（#1436）；别的派活照旧读点名的交接
    q = kq or _task_text(text)
    skip = set(search.toks(kickoff_boiler(text))) if kq else None
    idx, d = _index(root), _decisions(root)
    pages = []
    for rel, _, _ in idx.search(q):
        if rel not in pages and len(pages) < TOP_PAGES:
            pages.append(rel)
    per = collections.Counter()
    out = []
    for rel, ln, line in d.search(q, k=len(d.lines)):  # 全排序后按页取，只取话题页的
        if rel in pages and per[rel] < DEC_PER_PAGE:
            per[rel] += 1
            out.append((rel, ln, line))
    for hit in d.search(q):
        if hit not in out:
            out.append(hit)
    out = [h for h in out if is_item(h[2]) and not (skip and in_prompt(h[2], skip))]  # 段内的 ### 小标题不当定案；提示里已经带着的规矩不占名额
    out = FORUM.rerank(out) if FORUM else out  # 低分折叠沉底，不移除（forum_scores.py）
    return pages, out


# 只在开工那一轮推：每轮都推的话，聊天里话题页轮轮不同，路径指纹去重不生效，10 轮真实消息累计约 2.1 万字。
# 开工 = 消息点名了存在的交接文件（th 的开工提示），或是派活（relay 的「[甲 → 乙] …」、
# 带派活/接手/开工/交接字样）。
_START = re.compile(r"^\[[^\]\n]+ → [^\]\n]+\]|派活|派给|接手|开工|交接")
DEC_BLOCK = 2600  # 单块上限：加上块头约 2.8k，守住作者定的单轮 3000 字
DEC_KEY_CHARS = 6000  # 每个会话 key 累计提醒线（不是上限，过了照发）：约两次开工的量；交接文件那轮算新活，清零重计
_dec_used = {}
_dec_noticed = set()  # 已在频道报过越线的 key


def _handoff_named(q):
    return any(Path(m).expanduser().is_file() for m in _MD.findall(q))


def is_start(text):
    """这条消息是不是开工、交活或派活的那一轮。"""
    q = query(text)
    return _handoff_named(q) or bool(_START.search(q))


def decision_items(text, key="", notices=None):
    """开工那一轮按话题附一块定案（is_start）；同一 key 累计过 DEC_KEY_CHARS 照发，往 notices 里放一条提醒（每次清零后只报一次）。
    path 带话题页的指纹：同一话题一个会话只推一次（gate.go turnContext）。"""
    try:
        if not is_start(text) and not (exp_is_user(text) and getattr(EXISTING, "needs_inventory", None)
                                       and EXISTING.needs_inventory(query(text)) and ws_task(key) is None):
            return []
        if _handoff_named(query(text)):
            _dec_used[key] = 0
            _dec_noticed.discard(key)
        pages, hits = decisions(text)
        # 和按话搜的行过同一道相关度判定（精排挑先后、4B 去掉不相关的），再取前 DEC_ROWS 行：原来只按关键词和票排、从不判，
        # 12-07 推出的行里这块占 46%，抽 82 行有 57 行低于 4B 门槛（外出轮推配音写法）（#2497）
        idx = _index(WIKI)
        heads = idx.heads() if hasattr(idx, "heads") else {}
        hits = relevant(kickoff_query(text) or query(text), hits, "", lambda h: _with_head(heads.get((h[0], h[1]), ""), h[2]), DEC_ROWS)  # 最多推 DEC_ROWS 行：判够就停，少占 4B，不拖慢同时在搜的那块
    except Exception as e:  # 读坏了不挡推页，但要看得见：11-30~12-03 这里每次报错被吞，定案块一次没推出去也没人发现（#2556）
        b = getattr(_deadline, "blocks", None)
        if b is not None:
            b["decision_err"] = type(e).__name__
        print(f"ctxsvc: decision_items failed: {type(e).__name__}: {e}", file=sys.stderr, flush=True)
        return []
    if not hits:
        return []
    tag = hashlib.sha1("\n".join(sorted(pages)).encode()).hexdigest()[:6]
    by, size, rows = {}, 0, {}
    for rel, ln, line in hits:  # 按页折叠：页路径只写一次（路径常有 80 字，逐行写占掉一半）
        fold = FORUM.label(FORUM.entry_id(rel, line)) if FORUM else ""
        row = f"  {ln}: {fold}{_title(line)}{exp_tag(rel, line)}"
        size += len(row) + 1 + (0 if rel in by else len(rel) + 1)
        if size > DEC_BLOCK or sum(map(len, by.values())) >= DEC_ROWS:  # hits 按相关度排，超了就丢后面的
            break
        by.setdefault(rel, []).append(row)
        rows.setdefault(rel, []).append(_row(rel, line, row, rel, ln=ln))
    # 同一 key 累计过 DEC_KEY_CHARS 也整份照发，不砍；第一次越线在频道里报一次（gate.go 读 notice 发出去）。
    # 用户 11-26「超限照发不砍并在频道里报警，不只写日志」；同 core/team_mode.go 本机守则（#2271），交接文件那轮清零后再越线再报。
    body = "\n".join(f"{rel}\n" + "\n".join(v) for rel, v in by.items())
    used = _dec_used.get(key, 0) + len(body)
    if used > DEC_KEY_CHARS and key not in _dec_noticed and notices is not None:
        _dec_noticed.add(key)
        notices.append(f"📏 这个会话推的「已定的方向和做法」累计 {used} 字，超过提醒线 {DEC_KEY_CHARS} 字。仍整份照发，"
                       f"但上下文会多占；定案页太多就合并几条。")
    _dec_used[key] = used
    return [_render({"path": f"【已定的方向和做法 {tag}】", "sep": "\n",
                     "head": f"定过的方向和坑，只列标题（路径相对 {_shown('.').removesuffix('/.')}，按行号读细节），照做别重新探索",
                     "rows": [r for rel in by for r in rows[rel]]})]


# ---- 常驻做法短块（<wiki>/STANDING.md）----
# 跨话题的固定做法（用什么工具、谁来做、怎么跑），按话题检索拉不到（离线对比漏的 5 条里 4 条是这类），
# 所以写成一个短块，每个会话都带。块由 agent 自己维护；每轮校验，坏了当场让它修。
STANDING = "STANDING.md"
# 最多几条、几字：短块要每会话常带，按约 1500 字封顶倒推（每条约 70 字）。数字只写在同目录 standing_limits.json，
# 桥的读频报告（core/read_frequency.go）读同一份（#2051 第 5 件）。
_LIMITS = json.loads(Path(__file__).with_name("standing_limits.json").read_text(encoding="utf-8"))
STANDING_LINES, STANDING_CHARS = int(_LIMITS["lines"]), int(_LIMITS["chars"])
STANDING_HOW = ("每个会话都带的跨话题固定做法（工具、谁来做、怎么跑），照做。这块由你维护：用户定了跨话题的做法就加一行，"
                f"过时就删；改 {{path}}，每条一行、以「- 」开头，最多 {STANDING_LINES} 条、{STANDING_CHARS} 字；话题内的定案写进话题页，不写这里")


def standing_check(body):
    """短块哪里坏了（空串 = 没坏）。"""
    rows = [x for x in body.split("\n") if x.strip() and not x.startswith("#")]
    bad = [x for x in rows if not x.startswith("- ")]
    if bad:
        return f"有 {len(bad)} 行不是「- 」开头的一条做法（如「{bad[0][:30]}」）"
    if len(rows) > STANDING_LINES:
        return f"{len(rows)} 条，超过 {STANDING_LINES} 条"
    if len(body) > STANDING_CHARS:
        return f"{len(body)} 字，超过 {STANDING_CHARS} 字"
    return ""


def standing_items(roots):
    """各 wiki 根下的 STANDING.md（没有就不附）。path 带内容指纹：不变一个会话只推一次，改了下一轮重推；
    坏了就推一条「当场修」，修好后指纹变了照常推新块。"""
    out = []
    for root in roots:
        f = root / STANDING
        try:
            body = f.read_text(encoding="utf-8").strip()
        except OSError:
            continue
        shown = _shown(STANDING, root)
        tag = hashlib.sha1(body.encode()).hexdigest()[:6]
        bad = standing_check(body)
        if bad:
            out.append({"path": f"【常驻做法坏了 {tag}】",
                        "desc": f"{shown} {bad}。先当场修好它（{STANDING_HOW.format(path=shown)}），再做这轮的事"})
            continue
        if body:
            out.append({"path": f"【常驻做法 {tag}】", "desc": STANDING_HOW.format(path=shown) + "\n" + body})
    return out


# ---- 懂你画像：每人一页（#1160，用户 11-07「现在我们有对每个用户去做人物画像吗，例如还有zzzx，我想把这个做成一个产品能力」）----
# 页 = <主 wiki>/<GATE_PROFILE 目录>/profile-<平台>-<账号 id>.md（夜间 dream 从这个人自己的原话重写，llmwiki/ingest.py
# profiles_pass）；推「## 现状」一节。sender 是桥带来的这条消息的发送人（core/gate.go turnContext，personKey）：
# 只推他自己那页，没有就不推，不拿别人的顶上（cron、定时、队友 bot 的轮次没有 sender）。path 带人和内容指纹：
# 一个会话里同一个人的同一版只推一次，换人说话推那人的。
PROFILE_PAGE = "profile-{key}.md"
_SENDER = re.compile(r"[A-Za-z0-9._-]{1,120}")


def _in_role_file(bot, sender):
    """这个人那页已经在这个角色的说明文件里（夜间 llmwiki/profiles.py to_roles 写进去，带上了的角色记在 bots.json 旁的
    owner-profile.json，#1757）：说明文件每个会话本来就读，不再推。"""
    if BOTS is None:
        return False
    try:
        d = json.loads((BOTS.parent / "owner-profile.json").read_text(encoding="utf-8"))
    except (OSError, ValueError):
        return False
    return d.get("key") == sender and (bot[4:] if bot.startswith("dsh:") else bot) in d.get("roles", ())


def profile_items(roots, sender, bot=""):
    sender = (sender or "").strip()
    if not roots or not PROFILE or not _SENDER.fullmatch(sender) or _in_role_file(bot, sender):
        return []
    rel = f"{PROFILE}/{PROFILE_PAGE.format(key=sender)}"
    text = _read(roots[0] / rel)
    m = re.search(r"^## 现状\n(.*?)(?=^## |\Z)", text, re.S | re.M)
    if not m or not m.group(1).strip():
        return []
    body = m.group(1).strip()
    name = re.search(r"^# 懂你：(.+)$", text, re.M)
    who = name.group(1).strip() if name else sender
    return [{"path": f"【懂你 {who} {hashlib.sha1(body.encode()).hexdigest()[:6]}】",
             "desc": f"{who} 的画像（夜间从他自己的原话重写，{_shown(rel, roots[0])}）：这条消息是他发的，照这些懂他，"
                     "说话做事贴他的判断和口味\n" + body}]


# ---- 今天别的频道用户纠正过的（#1902，用户 11-23「都做吧」）----
# 桥封存旧会话时，把交接纪要「用户纠正过的」栏追加到 <数据目录>/session_memory/corrected.jsonl
# （core/session_seal.go appendSealCorrected，一行 {"at": 旧会话最后一条事件的 unix 秒, "bot", "key", "lines"}）。
# 这里取同一角色、别的频道、夜间入库之后的行推出去：纪要只传给本频道的下一个会话，知识库次日才入库，
# 当天在别的频道（和不走交接的工作区）就靠这一块。夜里入库后这些话进了 wiki，水位过了就不再带。
CORRECTED_HEAD = "【今天别的频道用户纠正过的】"
_mark = {}  # 入库水位：src =（库文件, mtime），at = 水位


def _ingest_mark():
    """夜间入库读到哪了：主 wiki 根下 .ingest.sqlite 表 dream_window 的 max(at)（unix 秒，~/wiki/bin/ingest.py --nightly 推进）。
    只读打开、最多等 0.2 秒；库文件没变用上次读的，读不到沿用上次值，从没读到过按最近 24 小时。"""
    f = WIKI / ".ingest.sqlite"
    try:
        src = (str(f), f.stat().st_mtime)
        if _mark.get("src") != src:
            db = sqlite3.connect(f.absolute().as_uri() + "?mode=ro", uri=True, timeout=0.2)
            try:
                at = db.execute("select max(at) from dream_window").fetchone()[0]
            finally:
                db.close()
            _mark["src"] = src
            if at is not None:
                _mark["at"] = float(at)
    except (OSError, sqlite3.Error):
        pass
    return _mark.get("at") or time.time() - 86400


def corrected_items(bot, key):
    d = store_dir()
    rows, iso = [], (datadir.isolator() if datadir else None)
    try:
        with open(d.parent / "session_memory" / "corrected.jsonl", encoding="utf-8") as fh:
            mark = _ingest_mark()
            for line in fh:
                try:
                    r = json.loads(line)
                except ValueError:
                    continue
                if r.get("bot", "") != bot or r.get("key") == key or not r.get("at", 0) > mark:
                    continue
                if iso and (iso.is_chat_denied(bot, r.get("key") or "", ts=r.get("at"))
                            or any(iso.is_text_isolated(x, bot) for x in (r.get("lines") or []))):
                    continue
                rows += ["- " + x for x in r.get("lines") or [] if not _EMPTY_LINE.match(x)]
    except OSError:  # 还没封存过
        return []
    if not rows:
        return []
    # #2407 推改取：别频道的纠正和这轮多半无关（12-05 第一段复盘问题 3：算子表、NO_REPLY 原样推进派活轮），
    # 不再整块推，交给 as_doc 折成「标题 — 一句话 [#编号]」，要看再 ctx 取。
    return [{"path": CORRECTED_HEAD, "desc": f"别的频道今天 {len(rows)} 条，和这轮有关再取\n" + "\n".join(dict.fromkeys(rows))}]


_EMPTY_LINE = re.compile(r"^\s*(?:[-–—]\s*)?(?:无|没有|NO_REPLY)?[。.]?\s*$", re.I)


def _read(f):
    try:
        return f.read_text(encoding="utf-8")
    except OSError:
        return ""


# ---- 经验（教训表里按本轮话题命中的条，并进 wiki 推荐）----
# 经验 = 教训表「关键事实」里「- 经验：」开头的行（缩进的「- MM-DD …」一条是踩一次坑）；没有教训表就不推。
# 排序：论坛票（forum_scores.rank_key，低分折叠沉底）→ 踩坑次数 → 最近一次。
# 懂你画像目录（相对主 wiki）；空 = 不推画像。旧值是一页 .md（#1160 前只有一页）就取它所在的目录
PROFILE = os.environ.get("GATE_PROFILE", "").strip().rstrip("/")
PROFILE = PROFILE.rsplit("/", 1)[0] if PROFILE.endswith(".md") else PROFILE
LESSON_NAME = "rule-candidates-recurrence.md"
LESSON_HEAD = "- 经验："
LESSON_TOP = 3
_lesson_rel = {}


def lesson_pages(root=None):
    """教训表主页 + 拆页拆出的子页的 rel，主页在前。拆页后主页挪进同名目录 <名>/<名>.md、子页在它旁边；
    没挪的老布局则看主页旁的 <名>/ 目录。主页 rel 缓存，主页没了再找；子页每次重列。"""
    root = root or WIKI
    if root is None:
        return []
    rel = _lesson_rel.get(root)
    if rel is None or (rel and not (root / rel).exists()):
        hits = sorted(p for p in root.glob("**/" + LESSON_NAME) if not any(x.startswith(".") for x in p.relative_to(root).parts))
        rel = _lesson_rel[root] = hits[0].relative_to(root).as_posix() if hits else ""
    if not rel:
        return []
    main = root / rel
    sub = main.parent if main.parent.name == main.stem else main.with_suffix("")
    subs = sorted(p.relative_to(root).as_posix() for p in sub.glob("**/*.md")
                  if p != main and not any(x.startswith(".") for x in p.relative_to(sub).parts)) if sub.is_dir() else []
    return [rel] + subs


def lessons(root=None):
    """[(rel, 行号, 原行, 踩坑次数, 最近 MM-DD)]，按推送顺序排好；rel 是这条真实所在的页（主页或子页）。"""
    root = root or WIKI
    if root is None:
        return []
    out = []
    for rel in lesson_pages(root):
        lines = _read(root / rel).split("\n")
        for n, ln in enumerate(lines, 1):
            if not ln.startswith(LESSON_HEAD):
                continue
            ev = []
            for x in lines[n:]:
                if not x.startswith("  "):
                    break
                if (d := re.match(r"\s+- (\d\d-\d\d) ", x)):
                    ev.append(d.group(1))
            out.append((rel, n, ln, len(ev), max(ev, default="")))
    out.sort(key=lambda x: x[4], reverse=True)  # 稳定排序：先按最近，再按次数，最后按论坛分（主键）
    out.sort(key=lambda x: -x[3])
    out.sort(key=lambda x: FORUM.rank_key(FORUM.entry_id(x[0], x[2])) if FORUM else (False, 0))
    return [x for x in out if exp_alive(x[0], x[2])]


LESSON_MIN_TOKENS = 2  # 命中门槛：和这句话至少共享 2 个词（离线试：闲聊 0 个，「嘉立创下单参数」2 个、「交板子前查什么」4 个）


def lesson_hits(text, skip=None, prepared=False, k=None):
    """按这轮话题挑经验：不固定取论坛分最高前三，
    和这句话共享词够多才算命中，命中的按共享词 idf 和排，再按论坛分（lessons() 的顺序）取前 LESSON_TOP。"""
    if WIKI is None:
        return []
    q = set(search.toks(text if prepared else query(text)))  # prepared=True：text 已清过，别再清（同 match_wiki）
    if not q:
        return []
    idf = _index(WIKI).idf
    hits = []
    for i, e in enumerate(lessons()):
        if skip and in_prompt(e[2], skip):
            continue
        sh = q & set(search.toks(e[2]))
        if len(sh) >= LESSON_MIN_TOKENS:
            hits.append((-sum(idf.get(t, 0) for t in sh), i, e))
    return [e for _, _, e in sorted(hits)[:k or LESSON_TOP]]


def with_lessons(pages, text, skip=None, prepared=False, need=""):
    """命中的经验并进 wiki 推荐：同一页就接在那页后面，否则作为一页附上（只给标题+编号，同推页格式 | 行号: 标题 [#编号]）。
    need = 这轮的话：经验行和推页行过同一道相关度判定（weak_lines），不相关的标 weak、占名额不推（#2031：经验原来绕开这道判定，
    靠前两轮的词或「什么」「怎么」这类虚词就能混进来）。"""
    try:
        hits = lesson_hits(text, skip, prepared, k=LESSON_TOP * 4 if need else None)
    except Exception:  # 教训表读坏了不挡推页
        return pages
    if need:  # 同 match_wiki：先去掉不相关的，再取前 LESSON_TOP（#2031：共享两个字就进前三，对题的经验反被挤掉）
        hits = relevant(need, hits, text if prepared else query(text), lambda h: h[2], LESSON_TOP)[:LESSON_TOP]
    for (rel, n, ln, k, d) in hits:
        weak = False
        path, row = _shown(rel), f"{n}: {_title(ln)}{exp_tag(rel, ln)}"
        page = next((p for p in pages if p["path"] == path), None)
        r = dict(_row(rel, ln, row, ln=n), **({"weak": True} if weak else {}))
        if page is None:
            pages.append(_render({"path": path, "head": "教训表（经验）", "sep": " | ", "rows": [r]}))
        elif f"| {n}: " not in page["desc"]:
            page["rows"].append(r)
            _render(page)
    return pages


def _existing_mod():
    """开工清单程序（<数据目录>/collaboration/runtime/lead/_existing.py）；没装就 None。"""
    import importlib.util
    here = Path(__file__).resolve().parent
    for f in (EXP.parent / "collaboration/runtime/lead/_existing.py", here.parent / "collaboration/runtime/lead/_existing.py",
              here.parent / "lead/_existing.py", Path.home() / ".bothouse/collaboration/runtime/lead/_existing.py"):
        if f.exists():
            try:
                spec = importlib.util.spec_from_file_location("_existing", f)
                mod = importlib.util.module_from_spec(spec)
                spec.loader.exec_module(mod)
                return mod if hasattr(mod, "proposal_listing") else None
            except Exception:  # 读坏了不挡推页
                return None
    return None


def proposal_items(text, bot="", key="", caps=()):
    """聊天中比较、提方案或派工时附现有能力和同类活。工作区只在正式开工时按交接目标匹配。
    每行一个编号，同一会话推过的行 PUSH_GAP 轮内不重推；不算 wiki 命中条数。"""
    if EXISTING is None:
        return []
    if datadir and datadir.is_chat_denied(bot, key):
        return []
    # 12-02 不再只给主角色：方案是谁回话谁写，lead.json 记了鲸鱼娘当主后橘从 11-22 起一直收不到这块（#2255 根因）
    try:
        if ws_task(key) is not None:
            handoff = _kick_file(query(text))
            if not handoff:
                return []
            goal = kickoff_query(text)
            if not goal:
                return []
            rows = EXISTING.listing("", goal, str(handoff), bot=bot, key=key)
        elif exp_is_user(text):
            runtime = (line[2:].partition("操作提示：")[0].strip() for block in caps for line in block["desc"].splitlines()
                       if line.startswith("- ") and "llm wiki" not in line)
            rows = EXISTING.proposal_listing(query(text), bot=bot, key=key, runtime=runtime)
        else:
            return []
    except Exception:  # 清单出错只少这一块
        return []
    if not rows:
        return []
    return [_render({"path": "【手里现成的（提方案前）】", "head": rows[0], "sep": "\n",
                     "rows": [{"id": "txt:" + hashlib.sha1(r.encode()).hexdigest()[:16], "text": r, "group": ""} for r in rows[1:]]})]


def _board_snapshot():
    cache = getattr(_deadline, 'board_snapshot', None)
    if cache is None:
        return board.items()
    if 'items' not in cache:
        cache['items'] = tuple(board.items())
    return cache['items']


def ws_task(key=""):
    """会话 key 所在频道是工作区、任务板上有绑在这里且没暂停的活 → 最早那件的编号，否则 None。"""
    chat = ":".join(str(key or "").split(":", 2)[:2])
    if board is None or ":" not in chat or not board._path("board.jsonl").exists():
        return None
    try:
        ids = [i["id"] for i in _board_snapshot() if i.get("ws") == chat and not i.get("paused") and not i.get("backlog")]
    except Exception:  # 板子读坏了不挡推页
        return None
    return min(ids) if ids else None


def board_items(key="", bot=""):
    """任务板附上（board.py）：只列本会话频道的条目（board.visible_here，同 board list，#836），别处的只计数（用户 2026-10-28「工作区的任务板
    又长又臭」，方案第 4 条）；全表用 board 命令看。path 带内容指纹：cc-connect 同一 path 每个会话只推一次
    （gate.go turnContext），所以板子不变不重复推，一变每个 bot 下一轮各收到一次新板（用户 2026-10-22「他应该能看到为什么从开始找」）。"""
    if board is None or not board._path("board.jsonl").exists():  # 没用过任务板就不附（板子清空后文件还在，照推「没有进行中的事」）
        return []
    try:
        iso = datadir.isolator() if datadir else None
        its = [i for i in _board_snapshot() if not (iso and iso.is_item_denied(i, bot))]
    except Exception:  # 板子读坏了不挡推页
        return []
    shown = [i for i in its if board.visible_here(i, key, bot=bot, iso=iso) and not i.get("backlog")]  # 同 board list（#836）
    rest = [i for i in its if i not in shown and not i.get("backlog")]
    full = "\n".join(board.fmt(i) for i in shown)
    ls = [board_row(i) for i in shown]
    run = sum(1 for i in rest if not i.get("paused"))
    if rest:
        ls.append(f"别的频道还有 {run} 件在做、{len(rest) - run} 件暂停，到派活的频道处理（board list --all 看全表）")
    back = sum(1 for i in its if i.get("backlog") and board.visible_here(i, key, bot=bot, iso=iso))
    if back:  # 待办不占每轮上下文，只报个数（用户 2026-11-05「任务板怎么还有一堆任务」）
        ls.append(f"另有 {back} 件待办（board backlog 看，不着急）")
    body = "\n".join(ls) or "现在没有进行中的事"
    tag = hashlib.sha1(body.encode()).hexdigest()[:6]
    head = "本频道的事和等用户的事（接手前先看这里；增改结束用 board 命令）"
    if full and full != "\n".join(ls[:len(shown)]):
        cid = hashlib.sha1(full.encode()).hexdigest()[:8]
        stash(cid, lambda: f"【任务板】\n{full}\n")
        head += f"；每件只列事由和进度，交接、帖子、全文 [#{cid}]"
    return [{"path": f"【任务板 {tag}】", "desc": head + "\n" + body}]


BOARD_WHAT = 40  # 事由只留这么多字（#2407：12-05 一条事由 300 多字，整板 3 千字）
BOARD_STATUS = 60  # 进度同上；#1372 要的「做到哪」留着，长的按编号取全文


def _cut(x, n):
    x = str(x or "-").strip()
    return x if len(x) <= n else x[:n] + "…"


def board_row(i):
    """任务板一件一行：编号、事由、进度、谁、暂停/待办；交接路径、帖子链接、模型这些进全文。"""
    why = i.get("pause_why") or (i["paused"] if isinstance(i.get("paused"), str) else "")  # paused 也可能是 True
    pz = (f"｜暂停：{_cut(why, BOARD_STATUS)}" if why else "｜暂停") if i.get("paused") else ""
    return f"#{i['id']} {_cut(i.get('what'), BOARD_WHAT)}｜{_cut(i.get('status'), BOARD_STATUS)}｜{i.get('who') or '-'}{pz}"


# ---- 记忆论坛（推送的条带编号，agent 用 memvote.py 投票；照 ExpeL §4.2 / ACE §3.1）----
# 推过的条目记 push.jsonl（页:行号#内容指纹），memvote 按它认短编号；重要度到 0 的经验条不再推。
MEMVOTE = Path(__file__).resolve().parent / "memvote.py"  # 投票命令；gate 目录里装了才提示投票
EXP = Path(os.environ.get("MEMVOTE_DIR") or MEMVOTE.parent)  # 推送记录、分数、票的目录（同 memvote.EXP）
SCORES = Path(os.environ.get("FORUM_SCORES") or EXP / "scores.json").expanduser()  # 隔离测试可换副本；同 forum_scores.path()
# 桥自动发的话（整点叫醒、续做、额度冷却交接等）也不是真人的话，否则会混进「前两轮」（11-11 抽查：user=true 里 35% 是这些）
_NOT_USER = re.compile(r"^(?:\[[^\]\n]+ → [^\]\n]+\]|【|\[(?:report|ask)\]|[⏰📬🔁✅❌⚠️]|你是工作区频道里的主角色"
                       r"|现在是(?:整点|半点)|你把活标成|接着做 |（桥重启打断|原主角色|回来看 |\S{1,8} 额度冷却)")
_sc, _sc_at = {}, 0.0


def exp_scores():
    global _sc, _sc_at
    try:
        m = SCORES.stat().st_mtime
    except OSError:
        return {}
    if m != _sc_at:
        try:
            _sc, _sc_at = json.loads(SCORES.read_text(encoding="utf-8")), m
        except (OSError, ValueError):
            return _sc
    return _sc


def _forum():
    """记忆论坛排序：同目录 forum_scores.py（gate 目录和终端 hook 目录都装了）；没有就不重排。"""
    try:
        import forum_scores
    except ImportError:
        return None
    return forum_scores


FORUM = _forum()
try:  # 新论坛开关和查询（#2224）：在 wiki 程序目录（同 forum_rules），gate 和角色搜索 search.py 共用一份；找不到就走旧路
    forum_engine = FORUM.wiki_module("forum_engine") if FORUM and hasattr(FORUM, "wiki_module") else None
except ImportError:
    forum_engine = None
EXISTING = _existing_mod()
EXP_INIT = 2  # ExpeL §4.2「initial importance count of two」


def exp_id(rel, line):
    """条目的稳定编号 = 页 + 这行内容的指纹（ACE §3.1 每条有 unique identifier）；页改了行号也不串分。"""
    return f"{rel}#{hashlib.sha1(_bare(line).encode()).hexdigest()[:10]}"


def _row(rel, line, text, group="", root=None, ln=0):
    """推送的一条：id 就是行尾 [#编号]（同 exp_tag），group 是定案块里它上面那行页路径。
    给了行号就把这条的原文（这行加它下面缩进的续行）按编号存进正文库，`bothouse ctx <编号>` 取得到。"""
    h = exp_id(rel, line).rpartition("#")[2]
    if ln:
        stash(h, lambda: _entry_body(rel, line, root, ln))
    return {"id": "#" + h, "text": text, "group": group}


def _entry_body(rel, line, root, ln):
    """wiki 一条的正文：出处「页:行号」、这行、它下面缩进的续行（踩坑记录等），到下一条为止。"""
    out = [f"{_shown(rel, root)}:{ln}", line.rstrip()]
    try:
        rest = ((root or WIKI) / rel).read_text(encoding="utf-8", errors="ignore").split("\n")[int(ln):]
    except (OSError, ValueError, TypeError):
        rest = []
    for x in rest:
        if not x.startswith((" ", "\t")) or sum(map(len, out)) > ENTRY_CHARS:
            break
        out.append(x.rstrip())
    return "\n".join(out)


def _render(it):
    """desc 由 head + rows 拼出（桥按 id 滤掉塞过的 rows 后用同一规则重拼，core/turnctx_dedup.go renderRows）：
    head 非空打头；每行前若 group 变了先写 group；各段用 sep 连。"""
    parts, last = ([it["head"]] if it.get("head") else []), ""
    for r in it["rows"]:
        if r.get("group") and r["group"] != last:
            parts.append(r["group"])
            last = r["group"]
        parts.append(r["text"])
    it["desc"] = it["sep"].join(parts)
    return it


# ---- 推过的不再推：「推什么」和「推过没有」都在这里管（用户 11-03：两件事拆在两个程序里是根因）----
# 按（会话 key, 角色 bot, 会话代号 epoch）记推过的条目编号。epoch 由调用方给，/new、换会话、压缩后换一个新值
# （桥：core/gate.go turnEpoch；DSH：gate-context.mjs；终端 hook：session_id + 压缩次数）。不带 epoch 的旧调用方照旧全给。
# 同页的新编号照推，旧编号不重推；页下条目全推过就整页不推。没有编号的块（身份、手册、常驻做法、任务板、投票提示）
# 整块一个 id（path+desc 的哈希），内容变了才重推。只记在内存：推送服务重启后每个会话最多重推一轮。
PUSH_GAP = 20  # 推过的条隔 20 轮内不再推，超过就重推（作者 11-03 定）
PUSHED_KEEP = 4000  # 最多记这么多个（会话, 代号）；按最近使用淘汰
# 同一件活的叫醒/开工轮每次是新会话，会话内去重（上面按代号）从零开始，连着几轮推同一批（12-06–08 push.jsonl：有任务号的相邻叫醒轮 80 对，
# 16 对完全相同、37 对重合不低于一半，#2422 十二分钟叫醒四次三次同样四条）。所以这几轮另按「频道 + 任务号」记推过的行（同 _pushed，代号位放 task:<号>），
# 窗口内不再推。2 小时：重合的相邻叫醒轮间隔 p90 约 47 分钟、p99 约 115 分钟，取 2 小时盖住 99%；再久的叫醒当作隔了一阵，重推。
TASK_PUSH_WINDOW = 7200  # 秒
_pushed, _pushed_lock = collections.OrderedDict(), threading.Lock()


def _rows_of(w):
    if "rows" in w:
        return w
    h = hashlib.sha1((w.get("path", "") + "\0" + w.get("desc", "")).encode()).hexdigest()[:16]
    return dict(w, head="", sep="\n", rows=[{"id": "txt:" + h, "text": w.get("desc", ""), "group": ""}])


# ---- 目录 + 按需取正文（用户 11-04「做」：所有塞进去的材料只给「标题加一句话加编号」，正文 AI 要用时按编号取；
# 内容变了只补变的那几行，不整块重推。通用：不按任务、按角色裁，所有块走同一条路）----
# 整块正文的条（身份、手册、常驻做法、画像、任务板、投票提示……，没有 rows 的）一律折成一行目录：标题 — 一句话 [#编号]，
# 正文按编号存进 <数据目录>/ctx/<编号>.md，`bothouse ctx <编号>` 取（桥的旧会话交接也存这里，core/ctxstore.go）。
# wiki 命中行本来就是「一句话 + [#编号]」，照旧；原文同样存进正文库（_row）。
CTX_CMD = os.environ.get("BOTHOUSE_CTX_CMD") or "bothouse ctx"  # 取正文的命令；桥拉起 gate 时传它自己的可执行文件
INLINE_CHARS = 200  # 正文不超过这么多字就原样给（折成目录也省不了几个字）
BRIEF_CHARS = 120  # 一句话的上限
ENTRY_CHARS = 2000  # wiki 一条连续行存进正文库的上限
DIFF_SHARE = 0.5  # 变了的行超过这个比例就当整块重写：只给新目录行，不逐行补
STORE_KEEP_DAYS = 14  # 正文库里多久没再写的文件清掉
HOWTO = {"path": "【取正文】", "desc": f"下面的材料只给标题和 [#编号]；要正文跑 `{CTX_CMD} <编号>`（一次可写多个），用到再取"}


def store_dir():
    """正文库目录：<数据目录>/ctx（同 core/ctxstore.go ctxStoreDir）。datadir 和 ctxsvc 一起装（gate 目录、终端 hook 目录都有）。"""
    import datadir
    return Path(datadir.data_dir()) / "ctx"


_pruned = [0.0]


def stash(cid, body):
    """编号 cid 的正文写进正文库（body 可以是函数，库里已有就不调）。写坏了不挡推送。"""
    d = store_dir()
    f = d / f"{cid}.md"
    try:
        if f.exists():
            os.utime(f)
            return
        d.mkdir(parents=True, exist_ok=True)
        txt = body() if callable(body) else body
        chats = sorted({c for c in (datadir.matched_isolated_chats(txt) if datadir else []) if c and c != "isolated"})
        tmp = f.with_suffix(f".{os.getpid()}.tmp")
        tmp.write_text(txt, encoding="utf-8")
        os.replace(tmp, f)
        if chats:
            payload = {"chat": chats[0]} if len(chats) == 1 else {"chats": chats}
            f.with_suffix(".scope").write_text(json.dumps(payload, ensure_ascii=False), encoding="utf-8")
        if time.time() - _pruned[0] > 3600:
            _pruned[0] = time.time()
            old = time.time() - STORE_KEEP_DAYS * 86400
            for x in d.glob("*.md"):
                if x.stat().st_mtime < old:
                    x.unlink(missing_ok=True)
                    x.with_suffix(".scope").unlink(missing_ok=True)
    except OSError:
        pass


def _doc_name(path):
    """块的稳定名字：path 去掉末尾的内容指纹（「【任务板 4bb6e8】」→「【任务板】」），内容变了还认得是同一块。"""
    return re.sub(r"\s+[0-9a-f]{6}】$", "】", path)


def brief(desc):
    """一块正文的一句话：有两个以上小标题（## / ###）就列小标题，否则取第一行正文；超长截断（全文按编号取）。"""
    rows = [x.strip() for x in desc.split("\n") if x.strip()]
    heads = [re.sub(r"^#+\s*", "", x) for x in rows if re.match(r"^#{2,3}\s", x)]
    s = "；".join(heads) if len(heads) >= 2 else next((x for x in rows if not x.startswith("#")), "")
    s = s if len(s) <= BRIEF_CHARS else s[:BRIEF_CHARS] + "…"
    return f"{s}（全文 {len(rows)} 行）"


def _line_id(x):
    return "L" + hashlib.sha1(_bare(x).encode()).hexdigest()[:12]


# 懂你画像不折（#1318）：它要管这一轮怎么说话，折成标题角色不会去取（11-10 隔离实测：新手阿博问「什么是数据库索引」，
# 只收到「【懂你 阿博】— 全文 9 行」，回了一句话，和只要结论的阿丽一样）。一页约 20 行，同一版一个会话只推一次（only_new）。
PROFILE_HEAD = "【懂你 "
# 任务板也不折（#1372）：它是本频道在做什么、做到哪的现状，折成「本频道的事和等用户的事（全文 4 行）」角色不会去取。
# 11-10 agentm：用户问「性能分析完成了吗」「GPU 任务挂上去了吗」，板上 #41 写着「已启动 GPU3/6」，主角色看不到，
# 在频道里跑 4–8 步登服务器重查，答「还不能确认」。板子只列本频道和等用户的条目，别处只计数，本来就短。
NO_FOLD_HEADS = (PROFILE_HEAD, "【任务板 ")


def as_doc(w):
    """整块正文的条 → 目录条（带 doc/name/cid，only_new 用来逐行比对）；有 rows 的、短的原样返回。"""
    desc = w.get("desc", "")
    if "rows" in w or len(desc) <= INLINE_CHARS or str(w.get("path", "")).startswith(NO_FOLD_HEADS):
        return w
    cid = hashlib.sha1((w.get("path", "") + "\0" + desc).encode()).hexdigest()[:8]
    stash(cid, lambda: f"{w.get('path', '')}\n{desc}\n")
    # Also index the 6-hex content fingerprint at the end of a title (e.g. 「【Profile alice 8f29fc】」),
    # because roles often pass that short tag to ctx lookup; 6-hex tags do not collide with 8-hex cids.
    tag = re.search(r"\s([0-9a-f]{6})】$", w.get("path", ""))
    if tag:
        stash(tag.group(1), lambda: f"{w.get('path', '')}\n{desc}\n")
    return {"path": w.get("path", ""), "desc": f"{brief(desc)} [#{cid}]", "doc": desc,
            "name": _doc_name(w.get("path", "")), "cid": cid}


def _doc_diff(w, before):
    """块 w 比上次推的（before = 行编号列表）变了哪些行 → 一条「有变动」，只列新增/改了的行和删了的行；变太多给目录行。"""
    rows = [x for x in w["doc"].split("\n") if x.strip()]
    old = set(before)
    add = [x for x in rows if _line_id(x) not in old]
    now = {_line_id(x) for x in rows}
    gone = len(old - now)
    if not add and not gone:
        return None
    if len(add) + gone > DIFF_SHARE * max(len(rows), 1):
        return {"path": w["path"], "desc": "整块改过，" + w["desc"]}
    head = f"只列改了的 {len(add)} 行" + (f"、删了 {gone} 行" if gone else "") + f"，全文 [#{w['cid']}]"
    return {"path": w["name"][:-1] + " 有变动】", "desc": "\n".join([head] + add)}


def _hit_page(w):
    """wiki 命中页（主 wiki、角色 wiki、经验）：path 是页路径，不是「【…】」块；TURN_ROWS 只数这些。"""
    return "rows" in w and not str(w.get("path", "")).startswith("【")


def _cap_pages(items, own_paths):
    """两库的新条按各自已有排名轮流取；只有一个库时独占剩余额度。
    标了 weak 的行（match_wiki：和这轮的话不相关）照样占它轮到的名额，但不推、不记推过、不从后面补位。"""
    groups = [collections.deque(), collections.deque()]
    for late in (False, True):  # more：同一帖补的楼，排在别的行（含经验）后面，五条没满才轮到
        for i, w in enumerate(items):
            if _hit_page(w):
                groups[w["path"] in own_paths].extend((i, r) for r in w["rows"] if bool(r.get("more")) == late)
        if not late:  # 名额按判相关后的名次取，不按页先后（#3046）：页按首行排，排第一的页有 9 行对题的行时，
            # 排第二的答案行（另一页）原来轮不到五条名额（241 题 43 题这样掉）。没名次的行（经验）跟着前一行的位置，旧说法排最后。
            for g in groups:
                rk, keyed = -1, []
                for n, (i, r) in enumerate(g):
                    rk = r["rk"] if r.get("rk") is not None else rk  # 没名次：接在前一行后面（同名次按原先后）
                    keyed.append((rk, n, i, r))
                g.clear()
                g.extend((i, r) for _, _, i, r in sorted(keyed, key=lambda x: (x[0], x[1])))
    selected = collections.defaultdict(list)
    seen = set()
    left = TURN_ROWS
    while left and any(groups):
        for group in groups:
            if left and group:
                i, row = group.popleft()
                if row.get("id") in seen:  # 同一行（同页同内容）不重复推、不占名额（#2546）
                    continue
                seen.add(row.get("id"))
                if not row.get("weak"):
                    selected[i].append(row)
                left -= 1
    return [_render(dict(w, rows=selected[i])) if _hit_page(w) else w
            for i, w in enumerate(items) if not _hit_page(w) or selected[i]]


# ---- 按话搜只在开场轮、开工轮、用户换话题轮做（#2243 原定「只留开场一轮」；12-08 用户批准改：加上换话题补搜、去掉定时任务轮，见 topic_shifted / SCHED_TRIGGERS）----
# 用户 12-02「实在不行就先把它干掉，还是不推了」→「可以做吧」；12-07「还是记忆没推送……老给你旧的」「听你的…你自己搞，不要问我」
# 12-01 四路实测：每轮按消息猜的推送直接够用只 14%，角色自己第一下搜就中 56%（forum-modern-1201 rethink-4lines-1202）。
# 所以按这轮话搜出的 wiki 命中、经验、角色库、论坛帖，一个会话（key, bot, epoch）只在第一轮推（12-08 起另加用户换话题那轮）；其余轮要什么角色自己跑 search.py。
# 身份、手册、常驻做法、画像、任务板、定案、方案提示这些不是「按这轮话猜」的块，照旧（推过不重推）。
# 开回每轮推：启动环境设 GATE_PUSH_EVERY_TURN=1（本机 gate-exp 在 launchd plist 的环境变量里，改完 unload 再 load）。
PUSH_EVERY_TURN = os.environ.get("GATE_PUSH_EVERY_TURN", "").strip() == "1"


_pushed_loaded = False


def _load_pushed():
    """重启后从 push.jsonl 认回推过的会话（#2480）：_pushed 只在内存，gate 一重启，聊到一半的话又被当成开场
    （12-07 精排打开后用户的 30 次搜索里 10 次是这样）。只认回「开场过了」，逐条去重照旧从零开始。在 _pushed_lock 里调。"""
    global _pushed_loaded
    if _pushed_loaded:
        return
    _pushed_loaded = True
    try:
        for r in _jsonl_tail(EXP / "push.jsonl"):
            if r.get("task") and not r.get("bot") and not r.get("user") and r.get("ep"):  # 叫醒/开工轮推过的行，重启后窗口内照认（refs 尾巴 #指纹 = 行 id）
                try:
                    ts = time.mktime(time.strptime(r["t"], "%Y-%m-%d %H:%M:%S"))
                except (KeyError, ValueError):
                    ts = 0
                tk = (r.get("key") or "", "", f"task:{r['task']}")
                for ref in r.get("refs") or []:
                    if "#" in ref:
                        _pushed.setdefault(tk, {})["#" + ref.rpartition("#")[2]] = ts
                if tk in _pushed:
                    _pushed.move_to_end(tk)
            if r.get("ep"):
                k = (r.get("key") or "", r.get("bot") or "", r["ep"])
                if k not in _pushed:
                    _pushed[k] = {}
                _pushed[k].update({"#": 1, "wait": bool(r.get("wait"))})
                _pushed.move_to_end(k)
                while len(_pushed) > PUSHED_KEEP:
                    _pushed.popitem(last=False)
    except Exception:
        pass


def opening_turn(req):
    """这轮是不是这个会话的第一轮（only_new 还没记过它）。没带 epoch 的旧调用方分不出会话，当每轮都是第一轮，照旧推。"""
    epoch = str(req.get("epoch") or "")
    if not epoch:
        return True
    with _pushed_lock:
        _load_pushed()
        seen = _pushed.get((req.get("key") or "", req.get("bot") or "", epoch))
        return not seen or not seen.get("#") or bool(seen.get("wait"))


def opening_wait(req, wait, topic=None):
    """开场那句没有话题（no_topic）、没推：记下来，开场的推送留给下一句。topic：这轮搜了的话题（实词集合），下一句拿它判换没换话题。"""
    with _pushed_lock:
        seen = _pushed.get((req.get("key") or "", req.get("bot") or "", str(req.get("epoch") or "")))
        if seen is not None:
            seen["wait"] = wait
            if topic:
                seen["topic"] = topic


# ---- 用户换了话题就补搜一次（12-08 用户批准，改 #2243 的「只留开场一轮」）----
# 为什么改：12-05 至 12-07 用户发话 495 轮，只有 172 轮是会话开场、会搜；同一会话里用户转去聊别的，角色还拿着开场那轮的旧命中
# （用户 12-07「还是记忆没推送，这个也是致命的问题，老给你旧的」）。定时任务那几轮反倒占了推送的大头，见 SCHED_TRIGGERS。
# 判定（不调模型）：这句有话题（no_topic 否）、不是指着前文说（points_back 否），话题实词（_topic_toks，和搜索用同一套抽取）
# 至少 TOPIC_SHIFT_MIN 个；其中不在「上次搜的话题」里的占 TOPIC_SHIFT_COVER 以上 → 换了话题 → 这轮搜。
# 上次搜的话题存在 _pushed 的 "topic"；没有（重启后、开场那句没话题）就拿这句当基线、不搜。补搜出来的行照常过 only_new 去重。
# 阈值依据：12-05–07 回放（push.jsonl 用户轮，非开场共 323 轮）：重合比例集中在 0 和 1，阈值在 0.1–0.5 间只差 25 轮；
# 实词少的短话误判多（口头词凑出来的），所以设下限。
TOPIC_SHIFT_COVER = 0.3  # 来源：上面的回放，不是调出来的最优值；这句的实词有 70% 以上不在上次话题里才算换
TOPIC_SHIFT_MIN = 6  # 来源：回放里 4 / 6 / 8 个实词的下限，非开场用户轮分别 173 / 140 / 114 轮触发（共 323 轮）；取中间，别接近每轮都搜
SCHED_TRIGGERS = ("cron", "timer", "heartbeat")  # 桥 /context 请求的 trigger 字段（core/gate.go turnContext，turnTriggerOf）；工作区叫醒是 "workspace"，不在内


def _topic_toks(text):
    try:
        idf = _index(WIKI).idf
        return frozenset(_content_toks(core_topic(query(text), idf), idf))
    except Exception:
        return frozenset()


def topic_shifted(req, text):
    """非开场的用户轮：话题和上次搜的比，换了就返回 True。没有话题、指着前文说、实词太少都返回 False。"""
    if no_topic(text) or points_back(text):
        return False
    t = _topic_toks(text)
    if len(t) < TOPIC_SHIFT_MIN:
        return False
    with _pushed_lock:
        _load_pushed()
        seen = _pushed.get((req.get("key") or "", req.get("bot") or "", str(req.get("epoch") or "")))
        if seen is None:
            return False
        last = seen.get("topic")
        if not last:
            seen["topic"] = t  # 不知道上次搜的什么（重启后）：这句当基线
            return False
    return len(t - last) / len(t) >= TOPIC_SHIFT_COVER


# 没有话题的短话（「go」「预计还要多久」「你觉得下一步做啥」）：去掉这些词就不剩字。拿它去搜只会撞字
# （12-07 线上「go」推出「Go 版 @ 解析」），还把一个会话只有一次的开场推送用掉（#2476）。
_GENERIC = re.compile(r"okay|ok|go|yes|停|暂停|重试|放好了|继续|进度|情况|结果|怎么样|怎么说|怎么搞|怎么做|怎么办|怎么回事|怎么|为什么|什么|多久|预计|还要|大概|"
                      r"下一步|干啥|做啥|啥|思考|想想|想|快一点|快点|一下|看看|看|说|觉得|应该|该|好|行|可以|收到|返回|做|搞|弄|完|到哪|哪|了|吗|呢|吧|啊|的|"
                      r"我们|你|我|他|这|那|个|些|几|事情|事|现在|然后|到底|还|是|在|有|没|都|也|就|要|会|能|再|又|去|来|对|嗯", re.I)


def no_topic(text):
    quote, own = split_reply(_strip_blocks(text))
    if quote:  # 回复别人的话：话题在引用里
        return False
    left = re.sub(r"[\W_]+", "", _MENTION.sub(" ", denoise(own)))
    return bool(left) and not _GENERIC.sub("", left)


_BACKFILL = re.compile(r"（这条是桥停机时发来的[^）]*）|（用户 @ 了你[^）]*）")  # 桥附的说明，不是用户的话


def own_topic(text):
    """用户自己这句（不算引用的话、不算桥附的说明）有没有话题。"""
    own = split_reply(_BACKFILL.sub("", _strip_blocks(text)).strip())[1]
    return bool(_GENERIC.sub("", re.sub(r"[\W_]+", "", _MENTION.sub(" ", denoise(own)))))


def points_back(text):
    """这句指着前文说（「这个」「继续」，PREV_KEEP_CUES）；回复别人的话题在引用里，不算。"""
    return not split_reply(_strip_blocks(text))[0] and _refers_back(query(text))


def _said(key, text):
    """这个频道用户之前说过、有话题的话，新在前。从 push.jsonl 读：换会话、换角色、gate 重启都还在。"""
    clean = lambda x: _MENTION.sub(" ", x).strip()
    cur, out = clean(query(text)), []
    for r in reversed(_jsonl_tail(EXP / "push.jsonl", 1_000_000)):
        q = r.get("q") or ""
        if r.get("key") != key or not r.get("user") or not q or no_topic(q):
            continue
        q = clean(query(q))
        if q and q != cur and q not in out:
            out.append(q)
    return out


def recent_topic(key, text):
    """这个频道用户最近 PREV_TURNS 句有话题的话（新在前）。"""
    return " ".join(core_topic(q) for q in _said(key, text)[:PREV_TURNS])


def said_before(key, text):
    """这句接着哪句说的（#2514）：回复别人的 = 引用里的话题；不然 = 这个频道用户说过的话里，和这句共同实词最稀有的那句（同分取新的）。
    整句给，不拆成词：拆出来的二字碎片按稀有排，排前面的全是跨词碎片，关键词、精排、4B 都被带偏。长句自己有话题，不接。"""
    quote, _ = split_reply(_strip_blocks(text))
    q = query(text)
    if len(q) > LONG_CHARS:
        return ""
    if quote:
        body = re.sub(r"^\[replying to [^:\]]*:\s*", "", quote)
        body = re.sub(r"\n\*[^\n]*\*\]?\s*$", "", body).rstrip("]\n ")  # 末行是桥附的模型、额度
        return "" if quote in q or body in q else core_topic(body)
    try:
        idf = _index(WIKI).idf
    except Exception:
        return ""
    own = _content_toks(q, idf)
    best = max(((sum(idf[t] for t in own & _content_toks(p, idf)), -i, p) for i, p in enumerate(_said(key, text))), default=(0, 0, ""))
    if best[0] <= 0:
        return ""
    if len(best[2]) <= LONG_CHARS:
        return best[2]
    # 长话只接和这句有共同实词的子句
    return core_topic(" ".join(c.strip() for c in _CLAUSE.split(best[2]) if own & _content_toks(c, idf)), idf)


# ---- 查询带上前文实词（#3069）----
# 用户说话常省略指代（「你看看过程里有什么问题没」），前文里的脚本名、项目名、路径、编号带不进查询。said_before 只接用户
# 自己上一句整话；这里再从这个频道最近 CTX_ROWS 条消息（用户、队友、定时任务原文，都在 push.jsonl）里取整词接在查询后面。
# 只取整词：路径、文件名、#编号、带 - _ 数字的英文名、CamelCase、索引里稀有的英文词；不拆二字碎片（#2514：碎片按稀有排全是跨词碎片）。
CTX_TERMS = int(os.environ.get("GATE_CTX_TERMS", "6"))  # 最多接几个词，0 = 关
CTX_ROWS = int(os.environ.get("GATE_CTX_ROWS", "6"))    # 往前看几条消息
CTX_IDF = float(os.environ.get("GATE_CTX_IDF", "4.0"))  # 纯英文词要这么稀有才取（结构化的词不看）
_CTX_TERM = re.compile(r"#\d{3,6}\b|~?/?(?:[\w.-]+/)+[\w.<>-]+|[\w-]+\.(?:py|sh|md|go|jsonl?|ts|js|toml|ya?ml|txt|plist|html)\b"
                       r"|[A-Za-z][A-Za-z0-9]*(?:[-_][A-Za-z0-9]+)+|[A-Za-z]+[0-9][A-Za-z0-9]*|[a-z]+[A-Z]\w*|[A-Z][a-z0-9]+[A-Z]\w*|[A-Za-z]{3,}")
_CTX_FOOT = re.compile(r"(?m)^\s*\*[^\n]*\*\]?\s*$|\s-{1,2}[a-z][\w-]*")  # 桥附的模型额度行、命令行参数
_CTX_STOP = {"https", "http", "www", "com", "the", "and", "for", "you", "not", "this", "that", "with", "replying", "bothouse", "claude", "discord"}


def ctx_terms(key, text, have=""):
    """这个频道最近几条消息里的整词（新的在前），去掉这句和 have 里已有的，最多 CTX_TERMS 个，空格连起来。"""
    if not key or CTX_TERMS <= 0:
        return ""
    try:
        idf = _index(WIKI).idf
    except Exception:
        return ""
    cur = query(text)
    seen = (cur + " " + have).lower()
    rows = [(r.get("q") or "", bool(r.get("user"))) for r in _jsonl_tail(EXP / "push.jsonl", 1_000_000) if r.get("key") == key]
    rows = [(q, u) for q, u in rows if q and query(q) != cur][-CTX_ROWS:]
    out = []
    for q, user in reversed(rows):
        q = _CTX_FOOT.sub(" ", _URL.sub(" ", _MENTION.sub(" ", q)))  # 桥附的模型、额度行（*claude-… · ctx …*）不是话
        for w in _CTX_TERM.findall(q):
            w = w.strip(".-/")
            lw = w.lower()
            if len(w) < 3 or lw in _CTX_STOP or lw in seen or any(lw in o.lower() for o in out):
                continue
            plain = w.isalpha() and not (w[0].islower() and any(c.isupper() for c in w[1:]))
            if plain and (not user or idf.get(lw, 0) < CTX_IDF):  # 普通英文词只取用户自己说的（队友长消息里的英文词多是顺手带的）
                continue
            out.append(w)
            if len(out) >= CTX_TERMS:
                return " ".join(out)
    return " ".join(out)


# ---- 每块用到率（#2410，用户批过「每块注入记被用到的比例，长期没人用的自动降成只给标题，不删」）----
# 推了记在 push.jsonl 的 cids（编号→块名），取了记在 <数据目录>/ctx-fetch.jsonl（桥 bothouse ctx，core/ctxfetchlog.go）。
# 一块被推 >= USAGE_MIN_PUSH 次、一次没被取过，就不再把改了的行贴进推送，只给「有变动，全文 [#编号]」。没数据照旧。
USAGE_MIN_PUSH = 30
USAGE_WINDOW_DAYS = 14
_usage_cache = [0.0, frozenset()]


def _jsonl_tail(path, nbytes=8_000_000):
    rows = []
    try:
        with open(path, "rb") as fh:
            fh.seek(0, 2)
            start = max(0, fh.tell() - nbytes)
            fh.seek(start)
            if start:
                fh.readline()  # 从中间读起时第一行是半截
            for raw in fh:
                try:
                    rows.append(json.loads(raw.decode("utf-8", "ignore")))
                except ValueError:
                    pass
    except OSError:
        return []
    return rows


def ctx_usage(now=None):
    """{块名: [推次数, 取次数]}，只看最近 USAGE_WINDOW_DAYS 天。"""
    since = time.strftime("%Y-%m-%d %H:%M:%S", time.localtime((now or time.time()) - USAGE_WINDOW_DAYS * 86400))
    names, pushes = {}, collections.Counter()
    for r in _jsonl_tail(EXP / "push.jsonl"):
        if r.get("t", "") >= since:
            for c, n in (r.get("cids") or {}).items():
                names[c] = n
                pushes[n] += 1
    fetches = collections.Counter()
    for r in _jsonl_tail(store_dir().parent / "ctx-fetch.jsonl"):
        if r.get("t", "") >= since and r.get("id") in names:
            fetches[names[r["id"]]] += 1
    return {n: [pushes[n], fetches[n]] for n in pushes}


def unused_blocks(now=None):
    """推了很多次从没被取的块名（10 分钟算一次）。"""
    t = time.time()
    if t - _usage_cache[0] > 600:
        try:
            use = ctx_usage(now)
            _usage_cache[1] = frozenset(n for n, (p, f) in use.items() if p >= USAGE_MIN_PUSH and f == 0)
        except Exception:
            _usage_cache[1] = frozenset()
        _usage_cache[0] = t
    return _usage_cache[1]


def _snapshot_kind(item):
    if 'rows' in item:
        return None
    for prefix, kind in (('【任务板 ', '任务板'), ('【主角色：', '主角色'), ('【主角色工作手册：', '主角色工作手册'),
                         ('【工作区做法（', '工作区做法'), ('【常驻做法', '常驻做法'), ('【记忆能力', '记忆能力')):
        if item['path'].startswith(prefix):
            return kind
    return None


def _changed_snapshots(items, seen):
    groups = collections.defaultdict(list)
    for item in items:
        kind = _snapshot_kind(item)
        if kind:
            groups[kind].append((item['path'], item.get('doc', item['desc'])))
    previous = seen.get('snapshots', {})
    current = {kind: hashlib.sha256(json.dumps(values, ensure_ascii=False).encode()).digest()
               for kind, values in groups.items()}
    seen['snapshots'] = current
    result = [item for item in items if not (kind := _snapshot_kind(item)) or current[kind] != previous.get(kind)]
    for kind in previous:
        if kind not in current:
            result.append({'path': f'【{kind}已失效】', 'desc': '本轮未取得该项，请勿沿用旧内容。'})
    return result


def only_new(out, req, own_paths=(), task=None):
    """task：叫醒/开工轮的任务号（context 传）；给了就再按「频道 + 任务号」去重：TASK_PUSH_WINDOW 内这件活推过的行不再推。"""
    items = [as_doc(w) for w in out.get("wiki", [])]
    if any("cid" in w for w in items):  # 有折成目录的块才说怎么取（wiki 命中行带页路径和行号，照旧能按行号读）
        items.insert(0, HOWTO)
    epoch = str(req.get("epoch") or "")
    if not epoch:
        plain = [_plain(w) for w in _cap_pages(items, own_paths)]
        return dict(out, wiki=plain)
    k = (req.get("key") or "", req.get("bot") or "", epoch)
    keep = []
    with _pushed_lock:
        seen = _pushed.get(k)
        managed = req.get('delivery') in ('full', 'delta')
        if seen is None or req.get('delivery') == 'full':
            seen = _pushed[k] = {}  # 条目编号 → 上次推的轮次；"#" 记本会话轮次；"doc:<名>" → 上次推的那块的行编号
            while len(_pushed) > PUSHED_KEEP:
                _pushed.popitem(last=False)
        _pushed.move_to_end(k)
        n = seen["#"] = seen.get("#", 0) + 1
        now = time.time()
        tk = (k[0], "", f"task:{task}") if task is not None and not managed else None
        tseen = _pushed.setdefault(tk, {}) if tk else {}
        pending = set()
        if managed:
            sender = req.get('sender') or ''
            profile = [item for item in items if item['path'].startswith(PROFILE_HEAD)]
            items = [item for item in items if not item['path'].startswith(PROFILE_HEAD)]
            identity = (sender, tuple(item['path'] for item in profile))
            if identity != seen.get('profile') or req.get('private_delivery') == 'full':
                if sender and profile:
                    keep.extend(_plain(item) for item in profile)
                elif seen.get('profile', ('', ()))[1]:
                    keep.append({'path': '【个人资料已失效】', 'desc': '当前发送人没有可用资料，不沿用前一人的资料。'})
                seen['profile'] = identity
            items = _changed_snapshots(items, seen)
        for w in items:
            if w.get('path') == '【手里现成的（提方案前）】' and w.get('rows'):
                inventory = hashlib.sha256(w['desc'].encode()).hexdigest()
                if inventory != seen.get('inventory'):
                    seen['inventory'] = inventory
                    keep.append(w)
                    continue
            if managed and (_snapshot_kind(w) or w['path'].endswith('已失效】')):
                keep.append(_plain(w))
                continue
            if "doc" in w:
                dk, ck = "doc:" + w["name"], "cat:" + w["name"]
                lines = [_line_id(x) for x in w["doc"].split("\n") if x.strip()]
                before = seen.get(dk)
                seen[dk] = lines
                if before is None or (not managed and n - seen.get(ck, n) >= PUSH_GAP):
                    seen[ck] = n
                    keep.append(_plain(w))
                elif (d := _doc_diff(w, before)) is not None:
                    seen[ck] = n
                    if _block_name(w["name"]) in unused_blocks():  # 长期没人取：只给标题行，不贴改了的行（正文照旧在库里）
                        d = {"path": d["path"], "desc": f"有变动，全文 [#{w['cid']}]"}
                    keep.append(d)
                continue
            w = _rows_of(w)
            rows = []
            for r in w["rows"]:
                if r["id"] not in pending and (seen.get(r["id"]) is None or not managed and n - seen[r["id"]] >= PUSH_GAP) \
                        and now - tseen.get(r["id"], 0) >= TASK_PUSH_WINDOW:
                    rows.append(r)
                    pending.add(r["id"])
            if rows:
                keep.append(_render(dict(w, rows=rows)) if rows != w["rows"] else w)
        keep = _cap_pages(keep, own_paths)
        for w in keep:
            for r in w.get("rows", []):
                seen[r["id"]] = n  # 超额的不记推过，下一轮还能推
                if tk:
                    tseen[r["id"]] = now
    if [w.get("path") for w in keep] == [HOWTO["path"]]:  # 只剩怎么取：这轮没有要推的
        keep = []
    return dict(out, wiki=keep)


def _plain(w):
    """目录条推出去只留 path/desc（doc 正文不出 gate）。"""
    return {"path": w["path"], "desc": w["desc"]} if "doc" in w else w


def opening_file(key, epoch, state_dir):
    """终端 hook 用：这个会话代号还没推过（only_new_file 的记录不在或是别的代号）= 开场那一轮。"""
    try:
        st = json.loads((Path(state_dir) / (str(key).replace("/", "_").replace("\\", "_") + ".json")).read_text())
    except (OSError, ValueError):
        return True
    return not isinstance(st, dict) or st.get("epoch") != str(epoch)


def only_new_file(items, key, epoch, state_dir):
    """终端 hook 用（每轮一个新进程，内存记不住）：同 only_new，推过的编号存 state_dir/<key>.json，代号变了清空。"""
    f = Path(state_dir) / (str(key).replace("/", "_").replace("\\", "_") + ".json")
    try:
        st = json.loads(f.read_text())
        if not isinstance(st, dict):
            st = {}
    except (OSError, ValueError):
        st = {}
    k = (str(key), "", str(epoch))
    with _pushed_lock:
        ids = st.get("ids", {}) if st.get("epoch") == str(epoch) else {}
        _pushed[k] = dict(ids) if isinstance(ids, dict) else {}  # 旧格式（编号列表）不认，重推一轮
    out = only_new({"wiki": items}, {"key": str(key), "bot": "", "epoch": str(epoch)})["wiki"]
    with _pushed_lock:
        ids = _pushed.pop(k, {})
    f.parent.mkdir(parents=True, exist_ok=True)
    f.write_text(json.dumps({"epoch": str(epoch), "ids": ids}))
    return out


def transcript_epoch(sid, transcript):
    """终端会话代号：session_id（/clear 会换）+ 会话记录里压缩摘要的条数（压缩后变）。"""
    n = 0
    try:
        with open(transcript, "rb") as fh:
            n = fh.read().count(b'"isCompactSummary":true')
    except (OSError, TypeError):
        pass
    return f"{sid}:{n}"


def exp_tag(rel, line):
    """推送行尾的条目编号（ACE §3.1 bullet id）：助手用到哪条就按它当场投票（memvote.py）。"""
    return f" [#{exp_id(rel, line).rpartition('#')[2]}]"


EXP_TAG = re.compile(r" \[#([0-9a-f]{10})\]")
# 照抄 ACE Generator（arXiv 2510.04618 附录提示词）：「Pay attention to common mistakes listed in the playbook and avoid
# them」，回答时报出「bullet_ids … relevant, helpful」。五家 CLI 都有 shell，所以报编号用命令，不改各家回复格式。
VOTE_ITEM = {"path": "【记忆投票（每轮必做）】", "desc": (
    f"回复前给真正用到的定案、经验条投票：做对了 `python3 {_shown(MEMVOTE, Path('/'))} +编号`，错了或过时 `-编号`（只投行尾 10 位 [#编号]；页面和卡片行尾的 8 位编号是取正文用的，不投）。\n"
    "推给你的记忆只给标题和行尾 [#编号]，正文用取正文的命令取，或按页路径和行号读。编号所有角色、所有频道共用一份分数。开工前照这些条做，特别是写着踩过的坑，避开它。"
    "投票是这一轮任务的一部分：回复发出前，先用 shell 给你真正用到的条投票，再回复——"
    f"照它做对了 `python3 {_shown(MEMVOTE, Path('/'))} +编号`；内容错了或过时、照它做会错 `… -编号`；"
    "投错了改投反向即可，撤回用 `… x编号`；没用到的不投。一次可写多个编号，每人每条只算一票。"
    "投票只是记账：命令报错或被拦就算了，不重试，也不在给用户的回话里提投票")}


# 「没管住」自动停推（#2311 ②，橘 02:29 三层设计第二层）：一条被推出去用了、那轮随后被用户纠正，score_night 记一行
# by="outcome"、corrected=true（= 一次「没管住」）。累计 MISS_LIMIT 次就不再推；页里原文不动，搜得到。
# 这算不算违反 [R-memory]「不降权」要主人点头，点头前默认关：GATE_MISS_STOP=1 才开。
MISS_STOP = os.environ.get("GATE_MISS_STOP", "").strip() == "1"
MISS_LIMIT = 2
VOTES = SCORES.with_name("votes.jsonl")  # 同 memvote.VOTES（同目录）
_miss, _miss_at = {}, 0.0


def exp_misses():
    """{编号: 被用后遭用户纠正的次数}，读 votes.jsonl（文件没变就用上次的）。"""
    global _miss, _miss_at
    try:
        m = VOTES.stat().st_mtime
    except OSError:
        return {}
    if m != _miss_at:
        out = {}
        try:
            with open(VOTES, encoding="utf-8") as fh:
                for ln in fh:
                    try:
                        r = json.loads(ln)
                    except ValueError:
                        continue
                    if r.get("by") == "outcome" and r.get("vote") == -1 and r.get("corrected"):
                        out[r.get("id")] = out.get(r.get("id"), 0) + 1
        except OSError:
            return _miss
        _miss, _miss_at = out, m
    return _miss


def exp_alive(rel, line, root=None):
    """root 是别的库（角色 wiki）时，编号里的页写成推送路径（~/…），同 _refs 记推送、forum_scores.page_key。"""
    if root is not None and WIKI is not None and not _same(root, WIKI):
        rel = _shown(rel, root)
    cid = exp_id(rel, line)
    if MISS_STOP and exp_misses().get(cid, 0) >= MISS_LIMIT:
        return False
    return exp_scores().get(cid, EXP_INIT) > 0


def exp_is_user(text):
    q = query(text)
    return bool(q) and not _NOT_USER.search(q) and "（定时任务" not in text


def exp_task(key):
    """这个频道当前在做的那件活：本频道的、没暂停、不是测试活，取最近交出/绑定的一件。"""
    if board is None or not key:
        return None
    its = [i for i in _board_snapshot() if board.in_chat(i, key) and not i.get("paused") and not i.get("backlog") and not i.get("probe")]
    return max(its, key=lambda i: (i.get("bound") or "", i.get("id") or 0), default=None)


def _refs(items):
    """推出去的条目 → ["相对主 wiki 的页:行号", …]（命中行和定案块里的行）。"""
    base = _shown(".").removesuffix("/.") + "/"
    out = []
    for w in items:
        p, d = w.get("path", ""), w.get("desc", "")
        if p.startswith("【"):
            if "定案" not in p and "已定的方向" not in p and "经验" not in p:
                continue
            rel = None
            for ln in d.split("\n")[1:]:
                m = re.match(r"\s+(\d+):", ln)
                if m and rel:
                    out.append(_ref_id(rel, m.group(1)))
                elif ln and not ln.startswith(" "):
                    rel = ln.strip()
        else:
            rel = p[len(base):] if p.startswith(base) else p
            # 行写成「| 行号: 」；别的页的楼、沉底到别页后面的旧说法写成「| 路径:行号: 」；页头为空时第一行没有「| 」（#2031：这两类原来漏记）
            for where, n in _ROW_REF.findall(d):
                out.append(_ref_id(_rel_of(where, base) if where else rel, n))
    return out


_ROW_REF = re.compile(r"(?:^|\| )(?:(\S+?\.md):)?(\d+): ")


def _rel_of(shown, base):
    """推送里写出的页路径（~/wiki/… 或绝对路径）→ 相对主 wiki 的路径；不在主 wiki 下的原样返回。"""
    full = str(Path(shown).expanduser())
    b = str(Path(base).expanduser()).rstrip("/") + "/"
    return full[len(b):] if full.startswith(b) else shown


def _ref_id(rel, n):
    """推送时就记下这行内容的指纹：「页:行号#指纹」，晚上打分按指纹认条，不怕白天改页挪了行。"""
    try:
        line = (WIKI / rel).read_text(encoding="utf-8", errors="ignore").split("\n")[int(n) - 1]
    except (OSError, ValueError, IndexError, TypeError):
        return f"{rel}:{n}"
    return f"{rel}:{n}#{exp_id(rel, line).rpartition('#')[2]}"


_CID_TAG = re.compile(r"\[#([0-9a-f]{6,16})\]")
_NAME_CHANGED = re.compile(r" 有变动】$")


def _block_name(path):
    """块名：去掉内容指纹和「有变动」，同一块不管整块推还是只推变的行都归一个名。"""
    return _NAME_CHANGED.sub("】", _doc_name(path))


def _cids_of(items):
    """推出去的「【…】」块里的 [#编号] → 块名（wiki 命中行的编号是投票用的，不算）。"""
    out = {}
    for w in items:
        p = w.get("path", "")
        if p.startswith("【") and p != HOWTO["path"]:
            for c in _CID_TAG.findall(w.get("desc", "")):
                out[c] = _block_name(p)
    return out


def exp_log(key, bot, text, items, tq="", ep="", sender=None, ms=None, blocks=None, wait=False):
    """sender = 桥给的这轮发话人（core/gate.go turnContext，personKey）：空串 = 没有人发话（定时任务、计时器、交接、
    机器人转发），这轮不算用户轮，即使文字不像套话（「先读 …brief.md」「看门：…」这类定时提示，11-30 查到占了 user 轮）。
    None = 调用方没给（DSH、终端 hook），照旧只按文字判。ms = 这轮 /context 用了多少毫秒（桥等 4 秒，超了这条推送其实没送到）。"""
    if datadir and datadir.isolated_chat_of(key):
        return
    it = exp_task(key) if not bot else None
    rec = {"t": time.strftime("%Y-%m-%d %H:%M:%S"), "key": key, "bot": bot, "user": exp_is_user(text) and sender != "",
           "task": it.get("id") if it else None, "q": query(text)[:600], "refs": _refs(items)}
    cids = _cids_of(items)
    if cids:
        rec["cids"] = cids  # 这轮推的块 {取正文编号: 块名}；桥 ctx-fetch.jsonl 按编号对上，算用到率（#2410）
    if wait:
        rec["wait"] = True  # 开场那句没话题，推送留给下一句（opening_wait）；重启后照样认得
    if ep:
        rec["ep"] = ep  # 会话代号（only_new）：同一代号内 refs 不重复
    if ms is not None:
        rec["ms"] = ms
    if blocks:
        rec["blk"] = blocks  # 慢块耗时（毫秒）；"drop" = 这块超时没推（#2255）
    if tq and tq != rec["q"]:
        rec["qx"] = tq[:1200]  # 实际检索用的查询（带了前两轮），夜间打分仍按 q 认这轮
    with open(EXP / "push.jsonl", "a", encoding="utf-8") as fh:
        fh.write(json.dumps(rec, ensure_ascii=False) + "\n")
