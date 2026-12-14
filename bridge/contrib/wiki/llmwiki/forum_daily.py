#!/usr/bin/env python3
"""知识论坛每日增量发帖：只给「新写进 wiki 的事」发帖，写完核事实，拦拒答，进 Answer 库，刷新 9090 引擎。

增量规则（每一条都能在 candidates() 里找到）：
  1. 基线 = 状态里的 last_commit；第一次 = 12-03 12:00 换库前的最后一个 wiki 提交。
  2. 看基线到现在（含工作区）改过的 wiki 页（九个域，不含 README）。
  3. 事 = 页里顶层「- 」条目连缩进续行。事的指纹 = 去掉注释（含 <!-- 帖 tN·M楼 -->）和开头「【旧】」、压空白后的 sha1。
  4. 候选 = 指纹在现在有、基线没有、没处理过（seen）。没有 2 个以上关键词、太短、标【旧】的跳过。
  5. 论坛已有帖盖住它（同一帖含它 60% 以上关键词）的跳过。跳过的也进 seen，不重复判。
  6. 候选取完了才把 last_commit 推到 HEAD；每晚最多 FORUM_DAILY_MAX 件，剩下的明晚接着做。
不删帖、不改已有帖正文，只新增。可续跑：每件事的结果落 ~/.bothouse/forum-daily/ev_<id>.json，发帖后记下 qid，重跑不会重发。
python3 forum_daily.py [--limit N] [--dry] [--no-post]
"""
import argparse
import concurrent.futures as cf
import fcntl
import glob
import hashlib
import json
import os
import random
import re
import sqlite3
import subprocess
import sys
import threading
import time
import urllib.error
import urllib.request

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import forum_llm  # noqa: E402

HOME = os.path.expanduser("~")
WIKI = os.environ.get("FORUM_WIKI", HOME + "/wiki")
FORUM_DIR = os.environ.get("FORUM_DIR", HOME + "/work/forum-modern-1201/answer")
BASE = os.environ.get("ANSWER_URL", "http://127.0.0.1:9081")
ENGINE = os.environ.get("FORUM_ENGINE_URL", "http://127.0.0.1:9090")
STATE_DIR = os.environ.get("FORUM_DAILY_STATE", HOME + "/.bothouse/forum-daily")
LOG = os.environ.get("FORUM_DAILY_LOG", HOME + "/.bothouse/logs/forum-daily.log")
# 每晚上限 150 件：每件约 3-5 次模型（写 + 核 + 重写），先走免费池；
# 即使全落到付费 relay 也只是几美元；150 件按 6 路约 40 分钟，06:30 起跑 08:00 前跑完。实测后可用环境变量调。
CAP = int(os.environ.get("FORUM_DAILY_MAX", "150"))
THREADS = int(os.environ.get("FORUM_DAILY_THREADS", "6"))
BUDGET_MIN = int(os.environ.get("FORUM_DAILY_MINUTES", "150"))  # 超时不再开新件
BASELINE_BEFORE = "2026-12-03 12:00"
DOMAINS = ("infra", "mac", "projects", "ai", "bots", "tooling", "hopover", "refs", "misc")
MAX_TRIES = 3  # 一件事失败 3 晚就转 pending.tsv 等人看
TAGS = dict(infra="基础设施", mac="Mac设备", projects="项目", ai="AI", bots="机器人", tooling="工具", hopover="Hopover", refs="参考资料", misc="其他")
ASKERS = ("橘", "龙娘", "鲸鱼娘", "彩虹猫")
LIMIT_CHARS = 60000

KEY = re.compile(r"#\d{3,5}|`[^`\n]{2,60}`|20\d\d-\d\d-\d\d|\d\d-\d\d|「[^」\n]{2,40}」|[A-Za-z][\w.-]{3,}")

PROMPT = """你在中文技术问答论坛把一条团队记录改写成「一问一答」帖子。stdin 先是旧帖（标题、一楼），再是原始记录（每段以「=== 页面: 路径 ===」开头，每行前有「L行号:」）。
这个帖子是给以后的人和 AI 搜索用的：他们会拿用户当时的叫法、任务号、日期、命令名、原话里的词去搜。所以这些词必须原样出现在帖子里。

标题（最重要）：
- 用记录里用户自己的叫法写（「」里用户原话中的说法、用户起的外号、项目名、命令名、模型名、版本号），别换成书面同义词，别翻译。
- 有任务号（#1234 这种）就带上；像论坛真人问句。
一楼：
- 写提问人遇到的情况和想问的事，几段短话。
- 必须带这件事的日期（照记录写）和任务号（有就写），并原样引一句记录里用户的原话（用「」括起来，照抄不改字）。
回答：
- 第一段「先说结论：……」；然后用 **1. 小标题** 分步，命令/参数放 `代码`；再「**容易踩的坑**」几条；最后一句收尾。
- 事实、数字、命令、路径、版本、日期、任务号、英文名都来自记录原文，并且照原样写，不改写、不翻译、不省略；记录里用户的原话照抄进「」。记录没有的不编。
- 不写「根据笔记」「wiki 里」。
补充回答：只在记录同一件事里写明「旧做法/后来改了」时写一条楼下补充，只用上面整段原文，不写「原文没写/没给数」这类话；没有就省略整段。
引用：列出回答用到的记录行号（只列真用到的）。
额外硬规矩：每个数字、日期、任务号、人名、文件名都必须在原始记录里找得到；记录里标了更正/作废的旧说法不当现状写；不同记录条目的事不合并成一条。

输出格式严格如下，不要多余解释：
===TITLE===
标题
===BODY===
一楼
===MAIN DATE=YYYY-MM-DD===
主回答 markdown
===EXTRA DATE=YYYY-MM-DD===
补充回答（没有就整段省略，包括这行标记）
===LINES===
页面路径: 行号,行号,起-止
"""
PE = PROMPT + "\n\n【这一帖只写一件事】只写原始记录 {page} 第 L{a}–L{b} 行记的这一件事；整页原文给你是为了看懂上下文和后来的更正，别的条目里的事不写进这帖。标题要带上这件事的任务号、关键词，让人搜得到。"

JB = """你是严格的事实核对员。【帖子】是根据【来源原文】（团队 wiki 页，里面「用户原话」是从原会话照录的）写的问答帖。逐句核对：
- 数字、日期、任务号、人名/角色名、文件名、结论是否和来源一致；
- 有没有来源里没有的编造；有没有把来源里 A 事的内容安到 B 事上（张冠李戴）；
- 帖子里标成用户原话或用「」引起来的话，来源里能不能找到一字不差的原文（标点、空格差异不算）。
措辞改写、合理概括不算错。只输出一个 JSON 对象，不要别的文字，例如：{{"claims":12,"errors":[{{"type":"冲突","post":"跑了 3 轮","src":"跑了 5 轮"}}],"quotes":2,"quotes_bad":[]}}
格式：
{{"claims":帖子里可核的事实条数,"errors":[{{"type":"冲突|编造|张冠李戴","post":"帖子原句","src":"来源原文片段或「来源无」"}}],"quotes":引语总数,"quotes_bad":["来源里找不到的引语"]}}

【来源原文】
{src}

【帖子】
{post}"""

# 拒答和空壳的拦截（同 12-08 forum-fix 的 build.py）：标题只看开头，回答只看第一条且短于 300 字。
BAD_TITLE = re.compile(r"^(来源无|请提供|缺少原始|缺失|没有提供|未提供|原始记录|原始资料|无法)")
BAD_ANS = re.compile(r"^(先说结论：)?来源无|(请提供|缺少|缺失|没有|没提供|未提供|不提供).{0,6}(原始记录|原始资料|原始笔记|来源)|(原始记录|原始资料|原始笔记).{0,4}(缺失|未提供|没提供|缺少)|(无法|不能)(生成|改写|作答|回答|还原)")


def refusal(title, answers):
    """返回不进库的原因，能进库返回 None。"""
    if BAD_TITLE.match((title or "").strip()):
        return "标题是拒答句式"
    if not answers or not answers[0].strip():
        return "回答为空"
    a = answers[0].strip()
    if len(a) < 300 and BAD_ANS.search(a):
        return "主回答是拒答句式"
    if not (title or "").strip() or len(title.strip()) < 6:
        return "标题太短"
    return None


# ---------- 读 wiki、切事 ----------
def clean(text):
    text = re.sub(r"<!--.*?-->", "", text, flags=re.S)
    m = re.match(r"---\n(.*?)\n---\n", text, re.S)
    if m:
        d = re.search(r"^description:\s*(.*)$", m.group(1), re.M)
        text = (f"（页说明：{d.group(1)}）\n" if d else "") + text[m.end():]
    text = re.sub(r"\bsk-[A-Za-z0-9_\-]{12,}", "<已隐去>", text)
    text = re.sub(r"\b[A-Za-z0-9+/_\-]{40,}\b", "<长串已隐去>", text)
    return re.sub(r"[ \t]+\n", "\n", text)


def events(text):
    """text（已 clean）→ [(a, b, 事文本)]，行号从 1 起。顶层「- 」条目连缩进续行。"""
    L = text.splitlines()
    ev, cur = [], None
    for n, x in enumerate(L, 1):
        if x.startswith("- "):
            cur = [n, n]
            ev.append(cur)
        elif cur and x.strip() and (x.startswith("  ") or not re.match(r"#|\S", x)):
            cur[1] = n
        else:
            cur = None
    return [(a, b, "\n".join(L[a - 1:b])) for a, b in ev]


def norm(t):
    t = re.sub(r"<!--.*?-->", "", t, flags=re.S)
    t = re.sub(r"^(- )?【旧】", r"\1", t.strip())
    return re.sub(r"\s+", " ", t).strip()


def fp(t):
    return hashlib.sha1(norm(t).encode()).hexdigest()[:16]


def keys(t):
    return sorted({k.lower() for k in KEY.findall(t)})


def date_of(t):
    today = time.strftime("%F")
    m = [d for d in re.findall(r"20\d\d-\d\d-\d\d", t) if d <= today]  # 未来日期（预告、计划）不当「最新」
    return max(m) if m else ""


def git(*a):
    r = subprocess.run(["git", "-C", WIKI, "-c", "core.quotepath=off", *a], capture_output=True, text=True)
    return r.stdout


def clean_page_at(rev, path):
    return clean(git("show", f"{rev}:{path}"))


def live_index(db_path):
    """论坛在线帖的关键词倒排：token → {qid}。只读打开库。"""
    c = sqlite3.connect(f"file:{db_path}?mode=ro", uri=True)
    texts = {}
    inv = {}
    for qid, t, b in c.execute("select id,title,original_text from question where status not in (10,11) and show=1"):
        texts[qid] = (t or "") + "\n" + (b or "")
        for i in re.findall(r"#\d{3,5}", t or ""):  # 标题里带的任务号：同一任务号已有帖就不再为它的别的条目发帖
            inv.setdefault("__t:" + i, set()).add(qid)
    for qid, b in c.execute("select question_id,original_text from answer where status not in (10,11)"):
        if qid in texts:
            texts[qid] += "\n" + (b or "")
    for qid, t in texts.items():
        for k in keys(t):
            inv.setdefault(k, set()).add(qid)
    c.close()
    return inv


def covered(ks, inv):
    cnt = {}
    for k in ks:
        for q in inv.get(k, ()):
            cnt[q] = cnt.get(q, 0) + 1
    return bool(cnt) and max(cnt.values()) / max(1, len(ks)) >= 0.6


def candidates(st, inv):
    """返回 (候选列表, 统计)。候选按事里最新日期倒序（新的先做）。"""
    base = st.get("last_commit") or git("rev-list", "-1", "--before=" + BASELINE_BEFORE, "HEAD").strip()
    head = git("rev-parse", "HEAD").strip()
    seen = set(st.get("seen", []))
    files = [f for f in git("diff", "--name-only", base).splitlines()
             if f.endswith(".md") and f.split("/")[0] in DOMAINS and os.path.basename(f).lower() != "readme.md"]
    stat = dict(base=base[:10], head=head[:10], files=len(files), events=0, old=0, seen=0, weak=0, covered=0)
    out = []
    for f in files:
        p = os.path.join(WIKI, f)
        if not os.path.exists(p):
            continue
        now = clean(open(p, encoding="utf-8").read())
        before = {fp(t) for _, _, t in events(clean_page_at(base, f))}
        for a, b, t in events(now):
            h = fp(t)
            stat["events"] += 1
            if h in before:
                stat["old"] += 1
            elif h in seen:
                stat["seen"] += 1
            elif norm(t).startswith("【旧】") or t.lstrip("- ").startswith("【旧】") or len(norm(t)) < 40 or len(keys(t)) < 2:
                stat["weak"] += 1
                seen.add(h)
            elif covered(keys(t), inv) or (re.findall(r"#\d{3,5}", t) and all("__t:" + i in inv for i in re.findall(r"#\d{3,5}", t))):
                stat["covered"] += 1
                seen.add(h)
            else:
                out.append(dict(eid=h, page=f, a=a, b=b, date=date_of(t), text=t))
    out.sort(key=lambda e: e["date"], reverse=True)
    # 同一任务号一晚只发一帖（任务板条目一件事常有 3-4 行状态更新，各发一帖是重复）
    taken, uniq = set(), []
    for e in out:
        ids = set(re.findall(r"#\d{3,5}", e["text"]))
        if ids and ids <= taken:
            seen.add(e["eid"])
            continue
        taken |= ids
        uniq.append(e)
    out = uniq
    st["seen"] = sorted(seen)
    st["_head"] = head
    return out, stat


# ---------- 写帖、核事实 ----------
def parse(out):
    t = re.search(r"===TITLE===\n(.*?)\n===BODY===\n(.*?)\n===MAIN DATE=([^=]*)===\n(.*?)(?=\n===EXTRA|\n===LINES|\Z)", out, re.S)
    if not t or not t.group(1).strip() or not t.group(4).strip():
        raise ValueError("没照 ===TITLE=== / ===BODY=== / ===MAIN DATE=日期=== 的分段写，或标题、主回答是空的")
    e = re.search(r"===EXTRA DATE=([^=]*)===\n(.*?)(?=\n===LINES|\Z)", out, re.S)
    return dict(title=t.group(1).strip(), body=t.group(2).strip(), main=t.group(4).strip(),
                extra=e.group(2).strip() if e and e.group(2).strip() else None)


def post_text(r):
    return "【问】" + r["body"] + "\n\n【答1】" + r["main"] + ("\n\n【答2】" + r["extra"] if r["extra"] else "")


def window(text, a, b):
    if len(text) <= LIMIT_CHARS:
        return text, 1
    L = text.splitlines()
    lo = max(0, a - 1 - 250)
    return "\n".join(L[lo:b + 250]), lo + 1


def write_post(e, llm):
    """写 → 核 → 错因带回重写（≤3 次）。返回 dict(ok, title, post, errors, tries, hist)。模型全断抛异常（调用方记 fail）。"""
    text = clean(open(os.path.join(WIKI, e["page"]), encoding="utf-8").read())
    seg, first = window(text, e["a"], e["b"])
    mat = f"=== 页面: {e['page']} ===\n" + "\n".join(f"L{i}: {x}" for i, x in enumerate(seg.splitlines(), first))
    base = PE.format(page=e["page"], a=e["a"], b=e["b"])
    prompt, hist = base, []
    for t in range(3):
        r = llm.ask_text(prompt + "\n\n旧帖标题：（新帖）\n旧帖一楼：（新帖）\n\n" + mat, label=f"写 {e['eid']}", parse=parse)
        post = post_text(r)
        chk = llm.ask_json(JB.format(src=f"=== {e['page']} ===\n" + seg, post=post), label=f"核 {e['eid']}")
        errs = [x for x in (chk.get("errors") or []) if isinstance(x, dict)]
        hist.append(dict(title=r["title"], post=post, errors=errs))
        if not errs:
            break
        prompt = base + "\n\n【打回重写：上一版这些地方和原文不符，改掉】\n" + "\n".join(
            f"- {x.get('type')}：帖「{x.get('post')}」原文「{x.get('src')}」" for x in errs)
    best = min(hist, key=lambda h: len(h["errors"]))
    return dict(ok=not best["errors"], title=best["title"], post=best["post"], errors=best["errors"], tries=len(hist), hist=hist)


def split_post(post):
    q, _, rest = post.partition("\n\n【答1】")
    a1, _, a2 = rest.partition("\n\n【答2】")
    return q.removeprefix("【问】"), [x for x in (a1, a2) if x.strip()]


# ---------- 论坛接口 ----------
class Forum:
    def __init__(self, sleep=time.sleep):
        self.sleep, self.tokens, self.lock = sleep, {}, threading.Lock()
        self.acc = json.load(open(os.path.join(FORUM_DIR, "accounts.json")))  # 运行时读，不拷进仓库

    def call(self, method, path, body=None, token=None, retry5xx=True):
        for n in range(6):
            req = urllib.request.Request(BASE + path, method=method, data=json.dumps(body).encode() if body is not None else None)
            req.add_header("Content-Type", "application/json")
            req.add_header("Accept-Language", "zh_CN")
            if token:
                req.add_header("Authorization", token)
            try:
                with urllib.request.urlopen(req, timeout=60) as r:
                    return json.loads(r.read() or b"{}").get("data")
            except urllib.error.HTTPError as ex:
                # 发问题遇 5xx 不重试：12-01 教训，Answer 先插问题后建标签，500 时问题已入库，重试会发出重复帖
                if ex.code not in (429, 500, 502, 503, 504) or n == 5 or (ex.code >= 500 and not retry5xx):
                    raise RuntimeError(f"{method} {path} HTTP {ex.code}: {ex.read()[:200]!r}")
            except (urllib.error.URLError, TimeoutError, OSError):
                if n == 5:
                    raise
            self.sleep(2 ** (n + 1))

    def tok(self, role):
        with self.lock:
            if role not in self.tokens:
                a = self.acc[role]
                self.tokens[role] = self.call("POST", "/answer/api/v1/user/login/email", {"e_mail": a["email"], "pass": a["password"]})["access_token"]
            return self.tokens[role]

    def find(self, title):
        """库里已有同标题在线帖就返回它的 id（500 后问题已入库的情况，避免重发）。"""
        c = sqlite3.connect(f"file:{os.path.join(FORUM_DIR, 'data/answer.db')}?mode=ro", uri=True)
        try:
            r = c.execute("select id from question where title=? and status not in (10,11) order by id desc limit 1", (title,)).fetchone()
        finally:
            c.close()
        return r[0] if r else None

    def ensure_tags(self, domains):
        """发帖前一次性串行建好域标签（并发新建同名标签会撞唯一约束）。"""
        c = sqlite3.connect(f"file:{os.path.join(FORUM_DIR, 'data/answer.db')}?mode=ro", uri=True)
        try:
            for d in domains:
                name = TAGS[d]
                if not c.execute("select 1 from tag where slug_name=? and status=1", (name.lower(),)).fetchone():
                    try:
                        self.call("POST", "/answer/api/v1/tag", {"slug_name": name.lower(), "display_name": name, "original_text": name}, self.tok("橘"), retry5xx=False)
                    except RuntimeError:
                        pass
        finally:
            c.close()

    def ask(self, role, title, body, domain="misc"):
        name = TAGS[domain]
        d = self.call("POST", "/answer/api/v1/question",
                      {"title": title, "content": body, "tags": [{"slug_name": name.lower(), "display_name": name}]},
                      self.tok(role), retry5xx=False)
        return d["id"]

    def answer(self, role, qid, body):
        d = self.call("POST", "/answer/api/v1/answer", {"question_id": qid, "content": body}, self.tok(role))
        return d.get("id") or (d.get("info") or {}).get("id")


def roles_for(eid):
    r = random.Random(eid)
    asker = r.choice(ASKERS)
    others = [x for x in ASKERS if x != asker]
    r.shuffle(others)
    return asker, others[0], others[1]


# ---------- 单件事的流程 ----------
def efile(eid):
    return os.path.join(STATE_DIR, f"ev_{eid}.json")


def save(rec):
    tmp = efile(rec["eid"]) + ".tmp"
    json.dump(rec, open(tmp, "w"), ensure_ascii=False, indent=1)
    os.replace(tmp, efile(rec["eid"]))


def hold(eid, title, why):
    with open(os.path.join(STATE_DIR, "pending.tsv"), "a", encoding="utf-8") as f:
        f.write(f"{time.strftime('%F %T')}\t{eid}\t{(title or '').replace(chr(9), ' ')}\t{why}\n")


def process(e, llm, forum, post=True):
    """返回 'posted' | 'blocked' | 'failed' | 'unposted'（--no-post 或核不过）。"""
    rec = json.load(open(efile(e["eid"]))) if os.path.exists(efile(e["eid"])) else dict(e)
    rec.update(e)
    if rec.get("qid") and rec.get("answers_done", 0) >= rec.get("n_answers", 0):
        return "posted"
    try:
        if "post" not in rec:  # 续跑：写好的帖不重写
            rec.update(write_post(e, llm))
            rec["status"] = "written"
            save(rec)
        if not rec["ok"]:
            rec["status"] = "unverified"  # 3 次重写仍有事实错：不发，留档
            save(rec)
            hold(rec["eid"], rec["title"], "3 次重写仍核出事实错")
            return "blocked"
        body, answers = split_post(rec["post"])
        why = refusal(rec["title"], answers)
        if why:
            rec["status"] = "blocked: " + why
            save(rec)
            hold(rec["eid"], rec["title"], why)
            return "blocked"
        if not post:
            return "unposted"
        asker, a1, a2 = roles_for(rec["eid"])
        rec["n_answers"] = len(answers)
        if not rec.get("qid"):
            old = forum.find(rec["title"]) if hasattr(forum, "find") else None
            rec["qid"] = int(old or forum.ask(asker, rec["title"], body, e["page"].split("/")[0]))
            rec["answers_done"] = 0
            save(rec)  # 问题发出就记 qid：重跑只补回答，不重发
        for i in range(rec["answers_done"], len(answers)):
            forum.answer((a1, a2)[i], str(rec["qid"]), answers[i])
            rec["answers_done"] = i + 1
            save(rec)
        rec["status"] = "posted"
        save(rec)
        return "posted"
    except Exception as ex:  # 模型/论坛不通：记一次失败，明晚再来；3 次转 pending
        rec["fails"] = rec.get("fails", 0) + 1
        rec["last_error"] = repr(ex)[:300]
        save(rec)
        if rec["fails"] >= MAX_TRIES:
            hold(rec["eid"], rec.get("title", ""), f"连续 {rec['fails']} 晚失败：{rec['last_error'][:120]}")
        return "failed"


def load_state():
    p = os.path.join(STATE_DIR, "state.json")
    return json.load(open(p)) if os.path.exists(p) else {}


def save_state(st):
    tmp = os.path.join(STATE_DIR, "state.json.tmp")
    json.dump({k: v for k, v in st.items() if not k.startswith("_")}, open(tmp, "w"), ensure_ascii=False)
    os.replace(tmp, os.path.join(STATE_DIR, "state.json"))


def refresh_engine():
    try:
        urllib.request.urlopen(ENGINE + "/refresh", timeout=300).read()
        return True
    except Exception as ex:
        print("刷新 9090 失败（搜索时引擎也会自己增量刷新）：", repr(ex)[:120])
        return False


def run(limit=None, dry=False, post=True, llm=None, forum=None, inv=None, sleep_note=None):
    os.makedirs(STATE_DIR, exist_ok=True)
    t0 = time.time()
    st = load_state()
    inv = inv if inv is not None else live_index(os.path.join(FORUM_DIR, "data/answer.db"))
    cands, stat = candidates(st, inv)
    # 上次失败没做完的先做（有 ev 文件、没发出、没转 pending 的）
    cap = min(limit or CAP, CAP)
    retry = [e for e in cands if os.path.exists(efile(e["eid"]))]
    todo = (retry + [e for e in cands if e not in retry])[:cap]
    # 问题已发、回答没发完的（论坛中途 500 等）：不占上限，先补完。它们现在会被「论坛已有帖」判成已覆盖，所以单独找。
    have = {e["eid"] for e in todo}
    for f in sorted(glob.glob(os.path.join(STATE_DIR, "ev_*.json"))):
        r = json.load(open(f))
        if r.get("qid") and r.get("answers_done", 0) < r.get("n_answers", 0) and r["eid"] not in have:
            todo.insert(0, {k: r[k] for k in ("eid", "page", "a", "b", "date")})
    if dry:
        print(json.dumps(dict(stat, candidates=len(cands), tonight=len(todo)), ensure_ascii=False))
        for e in todo[:10]:
            print(e["date"], e["page"], f"L{e['a']}-{e['b']}")
        return dict(candidates=len(cands), stat=stat)
    llm = llm or forum_llm.Llm()
    forum = forum or Forum()
    if post and hasattr(forum, "ensure_tags"):
        forum.ensure_tags(sorted({e["page"].split("/")[0] for e in todo}))
    res = dict(posted=0, blocked=0, failed=0, unposted=0)
    deadline = t0 + BUDGET_MIN * 60
    done_ids = []

    def work(e):
        if time.time() > deadline:
            return e, None  # 超时：不开新件，明晚接着
        return e, process(e, llm, forum, post)
    with cf.ThreadPoolExecutor(THREADS) as ex:
        for e, r in ex.map(work, todo):
            if r:
                res[r] += 1
                if r in ("posted", "blocked"):
                    done_ids.append(e["eid"])
    seen = set(st.get("seen", []))
    seen.update(done_ids)
    st["seen"] = sorted(seen)
    # 候选取完（本晚处理数 = 候选数）才推基线；否则基线不动，明晚由 seen 去重续做。
    if post and len(done_ids) == len(cands):
        st["last_commit"] = st["_head"]
    if post and res["posted"]:
        refresh_engine()
    save_state(st)
    n = len(todo)
    forum_llm.log_line(LOG, "知识论坛发帖", f"候选{len(cands)} 本晚{n} 处理{res['posted'] + res['blocked'] + res['failed'] + res['unposted']} 进库{res['posted']} 被拦{res['blocked']} 失败{res['failed']}",
                       f"耗时{int(time.time() - t0)}s", f"模型 免费{llm.stats['free']}次/relay{llm.stats['relay']}次 约{llm.tokens()}token", f"花费≈${llm.cost():.2f}（估计）")
    return res


def main(argv=None):
    ap = argparse.ArgumentParser()
    ap.add_argument("--limit", type=int)
    ap.add_argument("--dry", action="store_true")
    ap.add_argument("--no-post", action="store_true")
    a = ap.parse_args(argv)
    os.makedirs(STATE_DIR, exist_ok=True)
    lock = open(os.path.join(STATE_DIR, "lock"), "w")
    try:
        fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
    except OSError:
        print("另一轮在跑，退出")
        return 0
    run(limit=a.limit, dry=a.dry, post=not a.no_post)
    return 0


if __name__ == "__main__":
    sys.exit(main())
