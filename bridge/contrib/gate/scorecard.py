#!/usr/bin/env python3
"""每件活一张成绩单 + 长活一次做成率（#2339，照 #2337 方案第一步「①③」；用户 12-04 16:41「做吧」）。

为什么有它：任务板只认队友退回，按它算长活九成多一次做成；把用户在来源频道里的纠正算进去只剩一半左右
（#2337 baseline.py）。差的那块记忆看不见，所以每件活收口后出一张成绩单，记下用户纠正和返工落在哪一步。

成绩单（scorecards.jsonl，每件活一行，按任务号只写一次）：
  id/short/chat/ws/bound/accepted  任务板 board-done.jsonl 原样抄
  rework                            队友退回次数（任务板 rework）
  rework_why                        退回原因（reject_reasons，没有就 rework_why）
  corrections                       来源频道里「交接 → 收口后 2 小时」内、夜间打分（tags.jsonl corrected）判成纠正的用户原话（已去掉被引用的 bot 话）。
                                    同频道时间重叠的活一起给便宜模型，一句话最多归一件（最像的那件，或都不是）；
                                    纯催进度、嫌慢的 step 为空，只计纠正不计步骤
  steps                             每条退回原因、每条算进来的纠正归到哪一步（STEPS 五类之一）
  kind                              活的类型（KINDS 之一，按任务原文归）
  first_try                         没被退回、也没被纠正
一次做成率 = first_try 的件数 ÷ 全部件数（只算交过工作区、已完成的长活）。

成绩单喂回记忆（#2339，#2337 方案「② 喂回记忆」第 1、2 条；用户 12-04 16:41「做吧」）：
  feed_votes   投票：一件活被用户纠正，这件活期间引用过的记忆各记一次失败（原来只认队友退回）；一次做成的不另记，
               那几轮本来就按「下一句不是纠正」各记了成功
  lessons      教训：同一类活（kind）同一步（steps）两周内栽了两次以上，在教训表起一条「- 经验：」，带那几件活的编号和用户原话；
               排序走现有论坛投票（ctxsvc.lessons 按页#指纹编号取分），不另造；经验正文由便宜模型把原话压成一条做法

便宜模型走 wiki 程序的 llmjson（默认本机 magpie 号池免费 DS；SCORECARD_BASE / SCORECARD_MODEL 可改）。
号池不通时这件活不出成绩单、下次再算，不拿没判过的数充数。

  scorecard.py [--dry] [--since 2026-11-20]   给还没出成绩单的活出成绩单（--dry 只打印），打印一次做成率
  scorecard.py --week                          打一行周报：上周、再前一周的一次做成率，上周哪类活在哪一步栽得最多
"""
import collections, json, os, subprocess, sys, time
from datetime import datetime, timedelta
from pathlib import Path

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE))

DATA = Path(os.environ.get("MEMVOTE_DIR") or HERE)  # 同 score_night.DATA：隔离测试指到副本
TAGS = DATA / "tags.jsonl"
CARDS = DATA / "scorecards.jsonl"
AFTER = timedelta(hours=2)  # 来源：#2337 方案「交接到收口后 2 小时内」
LESSON_DAYS = timedelta(days=14)  # 来源：#2337 方案② 2「两周内」
LESSON_TIMES = 2  # 来源：#2337 方案② 2「两次以上」（同类同步栽了 2 次就起经验）
LESSON_MAX = 80  # 教训表一条的字数上限，同 wiki ingest.LESSON_MAX
LESSON_HEAD = "- 经验："  # 同 ctxsvc.LESSON_HEAD
LESSONS = DATA / "lessons-made.jsonl"  # 起过经验的（类型, 步）和已算进去的任务号，下次只给新栽的加证据
WIKI = Path(os.environ.get("GATE_WIKI") or "~/wiki").expanduser()  # 同 score_night.WIKI；隔离测试指到 wiki 副本
WEEK = timedelta(days=7)  # 来源：#2337 方案③「每周报一个数」
STEPS = ["没听懂要什么", "做法选错", "成品质量", "漏项", "汇报看不懂"]  # 方案①五类；画面问题归成品质量
WORKERS = int(os.environ.get("SCORECARD_WORKERS") or 4)  # 同 wiki 程序 relabel.WORKERS：号池实测 8 路会撞 429，4 路不撞
KINDS = ["视频画图", "改代码", "模拟盘", "方案", "找资料", "文案", "部署运维", "其他"]  # 方案①「视频、改代码、模拟盘、方案、找资料……」

PROMPT = """下面是同一个派活频道里、时间上重叠的几件交给工作区的活，和这段时间用户被判成「纠正助手」的几句话，以及队友退回各件活的原因。
同一个频道里同时有好几件活，用户的一句话最多是冲着其中一件说的，也可能都不是。

请判断：
1. 每件活（按编号）：kind = 属于哪类，只能从 {kinds} 里选一个；reworks = 每条退回原因（按编号）栽在哪一步，
   step 只能从 {steps} 里选一个（画面、视频、文字质量差都算「成品质量」）。
2. 每句用户的话（按编号）：task = 它是在纠正哪一件活本身（说的是那件活的要求、做法、成品或汇报）：只能从句后列的「可能是」里选一件最像的，
   不是冲着任何一件就写 null（别的话题、闲聊都是 null）；step = 栽在哪一步，同样从五类选；
   只是催进度、嫌慢（例如「好了没」「什么进度了」）这类不属于五类，step 写 null，task 照样写它催的那件活。

只输出 JSON：{{"tasks":[{{"i":0,"kind":"…","reworks":[{{"i":0,"step":"…"}}]}}],"corrections":[{{"i":0,"task":0,"step":"…"}}]}}

【活】
{tasks}

【用户的话】
{said}"""


def _recs(path):
    try:
        lines = Path(path).read_text(encoding="utf-8").splitlines()
    except OSError:
        return
    for ln in lines:
        try:
            yield json.loads(ln)
        except ValueError:
            pass


def _board_done():
    if os.environ.get("SCORE_BOARD_DONE"):  # 同 score_night._board_done
        return Path(os.environ["SCORE_BOARD_DONE"])
    import board
    return board.DIR / "board-done.jsonl"


def _local(iso):
    """任务板的 ISO 时间（UTC）→ 本机时间，和 tags.jsonl 的 t 同一口径（score_night 按本机时间写）。"""
    try:
        return datetime.fromisoformat(iso.replace("Z", "+00:00")).astimezone().replace(tzinfo=None)
    except (ValueError, AttributeError, TypeError):
        return None


def _t(s):
    return datetime.strptime(s[:19], "%Y-%m-%d %H:%M:%S")


def long_tasks(since=None):
    """交过工作区、已完成、有交接和收口时刻的活（同 #2337 baseline.py 的口径）。"""
    for r in _recs(_board_done()):
        if r.get("status") != "已完成" or not r.get("ws_was"):
            continue
        b, e = _local(r.get("bound") or ""), _local(r.get("review_accepted_at") or "")
        if not b or not e or (since and b < since):
            continue
        yield r, b, e


def _reasons(r):
    rs = r.get("reject_reasons")
    if isinstance(rs, list) and rs:
        return [str(x) for x in rs]
    return [str(r["rework_why"])] if r.get("rework_why") else []


def _int(x):
    try:
        return int(x or 0)
    except (TypeError, ValueError):
        return 0


def ask(prompt, label):
    """问辅助模型要 JSON（wiki 程序的 llmjson：本地修 + 带错重问）。路由取 SCORECARD_*、[aux_models] 或 BOTHOUSE_AUX_* 显式配置。"""
    import forum_scores as fs
    llmjson = fs.wiki_module("llmjson")
    base = (os.environ.get("SCORECARD_BASE") or fs.rules.FREE_BASE or os.environ.get("BOTHOUSE_AUX_BASE_URL", "")).strip() or None
    model = (os.environ.get("SCORECARD_MODEL") or fs.rules.FREE_MODEL or os.environ.get("BOTHOUSE_AUX_MODEL", "")).strip() or None
    api_key = (os.environ.get("SCORECARD_API_KEY") or os.environ.get("BOTHOUSE_AUX_API_KEY", "")).strip() or None
    base, model, api_key, _ = llmjson.resolve_aux("scorecard", base=base, model=model, api_key=api_key)
    effort = os.environ.get("SCORECARD_EFFORT", fs.rules.FREE_EFFORT)
    return llmjson.ask(prompt, label=label, base=base, model=model, api_key=api_key,
                       extra={"reasoning_effort": effort} if effort else None)


def judge(group, sents, log=print):
    """一组时间重叠的活（同频道）一次问一次：每件活的类型、退回落在哪一步；每句纠正归给哪一件活（最多一件，或都不是）。
    group = [(r, b, e)]，sents = [(t, said, [可能的活下标])]。返回 ([(kind, 退回步骤们)], {句下标: (活下标, 步 或 None)})。
    漏判一句或一件活抛 ValueError（这一组下次再算）。"""
    tasks = "\n".join(
        f"[{i}] {r.get('what') or r.get('short') or ''}\n  退回原因：" +
        ("；".join(f"({j}) {x}" for j, x in enumerate(_reasons(r))) or "（没有）") for i, (r, _, _) in enumerate(group))
    said = "\n".join(f"{i}. {x}（可能是：{'、'.join(str(k) for k in ks)}）" for i, (_, x, ks) in enumerate(sents)) or "（没有）"
    o = ask(PROMPT.format(kinds="、".join(KINDS), steps="、".join(STEPS), tasks=tasks, said=said),
            "#" + ",".join(str(r.get("id")) for r, _, _ in group))
    tj = {x.get("i"): x for x in o.get("tasks") or [] if isinstance(x, dict)}
    cj = {x.get("i"): x for x in o.get("corrections") or [] if isinstance(x, dict)}
    per = []
    for i, (r, _, _) in enumerate(group):
        t = tj.get(i)
        if t is None or t.get("kind") not in KINDS:
            raise ValueError(f"第 {i} 件活没判类型")
        rj = {x.get("i"): x for x in t.get("reworks") or [] if isinstance(x, dict)}
        steps = []
        for j, _ in enumerate(_reasons(r)):
            step = rj.get(j, {}).get("step")
            if step not in STEPS:
                raise ValueError(f"第 {i} 件活第 {j} 次退回没判步骤")
            steps.append(step)
        per.append((t["kind"], steps))
    own = {}
    for i, (_, _, ks) in enumerate(sents):
        v = cj.get(i)
        if v is None:
            raise ValueError(f"第 {i} 句纠正没判")
        k = v.get("task")
        if k in ks:  # 一句话最多归一件活；选了不在候选里的当作都不是
            own[i] = (k, v.get("step") if v.get("step") in STEPS else None)  # 纯催进度、嫌慢：step 为空，只计纠正不计步骤
    return per, own


def components(todo, corr, claimed):
    """把活按「共享同一句纠正」连成组（同频道）。返回 [(活们, 句们)]，句 = (时刻, 原话, [组内可能的活下标])。"""
    by_chat = collections.defaultdict(list)
    for x in todo:
        by_chat[x[0].get("chat") or x[0].get("sk")].append(x)
    out = []
    for chat, xs in by_chat.items():
        sents = sorted({(t, said) for t, said in corr.get(chat, []) if (chat, t, said) not in claimed})
        cand = {sn: [i for i, (_, b, e) in enumerate(xs) if b <= sn[0] <= e + AFTER] for sn in sents}
        par = list(range(len(xs)))

        def find(i):
            while par[i] != i:
                par[i] = par[par[i]]
                i = par[i]
            return i
        for ks in cand.values():
            for k in ks[1:]:
                par[find(k)] = find(ks[0])
        groups = collections.defaultdict(list)
        for i in range(len(xs)):
            groups[find(i)].append(i)
        for ids in groups.values():
            pos = {k: n for n, k in enumerate(ids)}
            ss = [(t, said, [pos[k] for k in cand[(t, said)]]) for (t, said) in sents if cand[(t, said)] and cand[(t, said)][0] in pos]
            out.append(([xs[k] for k in ids], ss))
    return out


def cards_of(group, sents, per, own):
    out = []
    for i, (r, b, e) in enumerate(group):
        kind, rsteps = per[i]
        keep = [{"t": t.strftime("%Y-%m-%d %H:%M:%S"), "said": said, "step": own[n][1]}
                for n, (t, said, _) in enumerate(sents) if n in own and own[n][0] == i]
        steps = [c["step"] for c in keep if c["step"]] + rsteps
        n_rew = _int(r.get("rework"))
        out.append({"id": r.get("id"), "short": r.get("short") or "", "chat": r.get("chat") or r.get("sk"), "ws": r.get("ws_was"),
                    "bound": b.strftime("%Y-%m-%d %H:%M:%S"), "accepted": e.strftime("%Y-%m-%d %H:%M:%S"), "kind": kind,
                    "rework": n_rew, "rework_why": _reasons(r), "corrections": keep,
                    "corrections_seen": sum(1 for _, _, ks in sents if i in ks), "steps": dict(collections.Counter(steps)),
                    "first_try": n_rew == 0 and not keep, "at": time.strftime("%Y-%m-%d %H:%M")})
    return out


def _cut(text):
    """开头 [replying to …] 引用块没收尾（后面没有「]\\n」）：被截断，用户自己的话在引用块之后，没存下来。"""
    return text.startswith("[replying to ") and "]\n" not in text


NEAR = 30  # 秒。来源：推送记录和 Discord 给同一条用户消息记的时刻只差网络和落盘的几秒，取 30 秒窗口里最近的一条


def recover(cut, log=print):
    """老行的 next 截在 200 字，引用的 bot 长文占满了，用户自己的话没存下来。按（频道, 时刻）找回原文，两处：
    ① 推送记录 push.jsonl：score_night.turns 配出的「下一句」，存 600 字，引用块不超 600 字的在这里有用户的话；
    ② 引用块还是超长的，按「下一句」的时刻（turns 的 end）到 Discord 频道里取那条用户消息（discord_said.said，
       本来就是用户自己打的字，没有引用）。找不到、读不了的才算没法判。
    cut = [(频道, 轮时刻 'YYYY-MM-DD HH:MM:SS')]。返回 ({(频道, 轮时刻): 用户原话}, {"push": 个数, "discord": 个数, "lost": 个数})。"""
    import forum_scores as fs
    from score_night import own_words, turns
    ts = {(t["key"], t["t"]): t for t in turns(0)}
    got, n = {}, {"push": 0, "discord": 0, "lost": 0}
    ds, dead = None, False
    for key, t in cut:
        r = ts.get((key, t))
        if r is None:
            n["lost"] += 1
            continue
        said = own_words(r["next"]).strip()
        if said and not _cut(said):
            got[(key, t)], n["push"] = said, n["push"] + 1
            continue
        said = None
        if key.startswith("discord:") and r.get("end") and not dead:
            try:
                ds = ds or fs.wiki_module("discord_said")
                ms = ds.said(r["end"] - NEAR, r["end"] + NEAR, "橘", True, only=[key.split(":", 1)[1]], cloud=lambda *a: [])
                m = min(ms, key=lambda m: abs(m.ts - r["end"]), default=None)
                said = m.text.strip() if m else None
            except Exception as ex:  # 没配 Discord、读不了：后面的不再试，这批算没法判
                log(f"Discord 读不了，引用截断的没找回的不判：{type(ex).__name__} {ex}")
                dead = True
        if said:
            got[(key, t)], n["discord"] = said, n["discord"] + 1
        else:
            n["lost"] += 1
    return got, n


def corrections(log=print):
    """tags.jsonl 里判成纠正的用户原话，按频道：{会话: [(时刻, 原话)]}；以及打分已经覆盖到的最晚时刻。
    原话去掉开头 [replying to …] 引用的 bot 长文（复用 score_night.own_words）；老行的 next 截在 200 字、引用块没截完的，
    用 recover 按频道和时刻找回原文再判；真找不回的才不算（新行 score_night 写之前已去引用）。"""
    from score_night import own_words
    out, last, cut = collections.defaultdict(list), None, []
    for t in _recs(TAGS):
        try:
            ts = _t(t["t"])
        except (KeyError, ValueError):
            continue
        last = max(last, ts) if last else ts
        if t.get("corrected"):
            nxt = (t.get("next") or "").strip()
            if _cut(nxt):
                cut.append((t.get("key"), t["t"]))
                continue
            said = own_words(nxt).strip()
            if said:
                out[t.get("key")].append((ts, said))
    if cut:
        got, n = recover(cut, log)
        log(f"引用截断的纠正句 {len(cut)} 句：从推送记录找回 {n['push']}、从 Discord 找回 {n['discord']}、没找回 {n['lost']}")
        for (key, t), said in got.items():
            out[key].append((_t(t), said))
        for v in out.values():
            v.sort()
    return out, last


def claimed_by(cards):
    """已出成绩单的活认下的纠正句：{(频道, 时刻, 原话)}，新活不再抢。"""
    return {(c.get("chat"), _t(x["t"]), x["said"]) for c in cards for x in c.get("corrections") or []}


def run(dry=False, since=None, limit=None, log=print):
    """给还没出成绩单的长活出成绩单。收口后 2 小时窗口还没被夜间打分覆盖完的活留到下次（不拿半截的数）。
    同频道时间重叠的活一起问（一句纠正最多归一件）。返回 (这次新出的成绩单, 失败的任务号)。"""
    old = list(_recs(CARDS))
    done = {c.get("id") for c in old}
    corr, last = corrections(log)
    todo = [(r, b, e) for r, b, e in long_tasks(since) if r.get("id") not in done and last and e + AFTER <= last]
    if limit is not None:
        todo = todo[:limit]
    new, failed = [], []

    def one(x):
        group, sents = x
        try:
            per, own = judge(group, sents)
            return group, cards_of(group, sents, per, own), None
        except Exception as ex:  # 号池不通、答不合格：这一组下次再算
            return group, None, ex

    from concurrent.futures import ThreadPoolExecutor
    with ThreadPoolExecutor(WORKERS) as pool:
        for group, cs, ex in pool.map(one, components(todo, corr, claimed_by(old))):  # 按组顺序收，边收边写，中途停了已写的不丢
            if ex is not None:
                failed += [r.get("id") for r, _, _ in group]
                log(f"#{','.join(str(r.get('id')) for r, _, _ in group)} 成绩单没出：{ex}")
                continue
            new += cs
            if not dry:
                with open(CARDS, "a", encoding="utf-8") as fh:
                    for c in cs:
                        fh.write(json.dumps(c, ensure_ascii=False) + "\n")
    return new, failed


def feed_votes(cards, dry=False):
    """投票（方案② 1）：有用户纠正的活，这件活期间（交接到收口，工作区那几轮）引用过的记忆各记一次失败。
    那几轮里已经因纠正、返工、被拦记过失败的记忆不再记（一件活每条记忆最多一次失败）。
    返回 [(任务号, [记忆编号])]；dry 只算不写 votes.jsonl。"""
    import memvote
    rows, out = list(_recs(TAGS)), []
    for c in cards:
        if not c.get("corrections"):
            continue
        a, b = _t(c["bound"]), _t(c["accepted"])
        used, failed = [], set()  # 这件活期间引用过的（没记过失败的）、已经记过失败的
        for r in rows:
            try:
                inside = r.get("key") == c.get("ws") and a <= _t(r["t"]) <= b
            except (KeyError, ValueError):
                continue
            if inside:
                bad = bool(r.get("corrected") or r.get("signals"))
                for cid in r.get("cited") or []:
                    if bad:
                        failed.add(cid)
                    else:
                        used.append(cid)
        ids = [x for x in dict.fromkeys(used) if x not in failed]
        if ids:
            out.append((c.get("id"), ids))
            if not dry:
                memvote.outcome([(cid, -1) for cid in ids], key=c.get("ws") or "", turn=c["accepted"], corrected=True)
    return out


LESSON_PROMPT = """下面是团队里同一类活（{kind}）在同一步（{step}）上，两周内被用户纠正或被队友退回的几次原话。
把它们压成一条下次能直接照做的经验，一句祈使句，≤{n} 字，写成跨任务通用的做法（不写文件名、型号、编号），要具体到能照做
（「先看详情页图片和规格书，再下结论」比「要仔细」好）。再写一句场景：什么时候该想起这条，≤30 字。
只输出 JSON：{{"内容":"先…，再…；不…","场景":"…"}}

{said}"""


def _quote(c):
    """一件活拿来当证据的一句话：这一步上的用户纠正原话优先，没有就取退回原因。"""
    for x in c.get("corrections") or []:
        if x.get("step") == c["_step"]:
            return x["t"][5:10], x["said"]
    return c["accepted"][5:10], (c.get("rework_why") or [""])[0]


def _evidence(c):
    d, said = _quote(c)
    return f"  - {d} 任务#{c['id']}「{' '.join(said.split())[:80]}」"


def _put_lesson(page, lines):
    """加到教训表主页「## 关键事实」末尾（同 ingest.put 的写法）；没有这一节就建在页尾。"""
    t = page.read_text(encoding="utf-8").rstrip("\n").split("\n")
    i = next((k for k, x in enumerate(t) if x.strip() == "## 关键事实"), None)
    if i is None:
        t += ["## 关键事实"]
        i = len(t) - 1
    j = next((k for k in range(i + 1, len(t)) if t[k].startswith("## ")), len(t))
    while j > i + 1 and not t[j - 1].strip():
        j -= 1
    page.write_text("\n".join(t[:j] + lines + t[j:]) + "\n", encoding="utf-8")


def lessons(cards, now=None, dry=False, log=print):
    """教训（方案② 2）：同类同步两周内栽了 LESSON_TIMES 次以上就起一条经验；起过的（类型, 步）只给新栽的那几件加证据行。
    正文问便宜模型（号池不通这组下次再来）。返回 [(类型, 步, 经验行, 任务号们)]。"""
    now = now or datetime.now()
    made = list(_recs(LESSONS))
    seen = collections.defaultdict(set)
    for m in made:
        seen[(m["kind"], m["step"])] |= set(m["ids"])
    grp = collections.defaultdict(list)
    for c in cards:
        if c.get("first_try"):
            continue
        try:
            if not now - LESSON_DAYS <= _t(c["accepted"]) <= now:
                continue
        except (KeyError, ValueError):
            continue
        for s in c.get("steps") or {}:
            grp[(c.get("kind") or "其他", s)].append({**c, "_step": s})
    out = []
    import ctxsvc
    pages = ctxsvc.lesson_pages(WIKI)
    if not pages:
        log("教训表页找不到，经验没写")
        return out
    page, changed = WIKI / pages[0], False
    for (kind, step), cs in sorted(grp.items()):
        new = [c for c in cs if c["id"] not in seen[(kind, step)]]
        old = next((m for m in reversed(made) if (m["kind"], m["step"]) == (kind, step)), None)
        if not new or (old is None and len(cs) < LESSON_TIMES):
            continue
        if old is None:
            try:
                o = ask(LESSON_PROMPT.format(kind=kind, step=step, n=60, said="\n".join(f"- {_quote(c)[1][:200]}" for c in cs)),
                        f"lesson {kind}/{step}")
                what = str(o.get("内容") or "").strip().rstrip("。")
                when = str(o.get("场景") or "").strip().rstrip("。")
            except Exception as ex:
                log(f"经验没起（{kind}/{step}）：{ex}")
                continue
            if not what or len(what) > LESSON_MAX:
                log(f"经验没起（{kind}/{step}）：正文空或超 {LESSON_MAX} 字")
                continue
            head = LESSON_HEAD + what + (f"（场景：{when}）" if when else "")
            lines = [head] + [_evidence(c) for c in cs]
            done = cs
        else:
            head, lines, done = old["head"], [_evidence(c) for c in new], new
        row = {"kind": kind, "step": step, "head": head, "ids": [c["id"] for c in done], "at": now.strftime("%Y-%m-%d %H:%M")}
        out.append((kind, step, head, row["ids"]))
        if dry:
            continue
        if old is None:
            _put_lesson(page, lines)
        else:  # 再踩：证据行加在那条经验下面
            t = page.read_text(encoding="utf-8").rstrip("\n").split("\n")
            k = next((k for k, x in enumerate(t) if x == head), None)
            if k is None:  # 那条已被改字或挪走：只记下任务号，不乱写
                _record(row)
                continue
            j = k + 1
            while j < len(t) and t[j].startswith("  "):
                j += 1
            page.write_text("\n".join(t[:j] + lines + t[j:]) + "\n", encoding="utf-8")
        _record(row)
        changed = True
    if changed:
        try:  # 同 score_night：只提交这一页
            subprocess.run(["git", "add", "--", str(page)], cwd=WIKI, check=True, capture_output=True)
            subprocess.run(["git", "commit", "-qm", "记忆论坛：同类活同一步两周内栽两次，自动起经验（scorecard）", "--", str(page)],
                           cwd=WIKI, check=True, capture_output=True)
        except (OSError, subprocess.CalledProcessError) as ex:
            log(f"教训表已写，提交没成：{ex}")
    return out


def _record(row):
    with open(LESSONS, "a", encoding="utf-8") as fh:
        fh.write(json.dumps(row, ensure_ascii=False) + "\n")


def rate(cards):
    n = len(cards)
    return (sum(1 for c in cards if c.get("first_try")) / n if n else None), n


def window(cards, lo, hi):
    return [c for c in cards if lo <= _t(c["accepted"]) < hi]


def worst(cards):
    """哪类活在哪一步栽得最多（方案③）：栽的件数最多的那几组 [(类型, 步, 件数)]，一件活同一步只算一次。"""
    cnt = collections.Counter((c.get("kind") or "其他", s) for c in cards for s in (c.get("steps") or {}))
    top = max(cnt.values(), default=0)
    return [(k, s, n) for (k, s), n in cnt.most_common() if n == top and n]


def summary(cards, now=None):
    """夜间统计（nightly.jsonl 的 first_try 字段）：全部、近一周、再往前一周。"""
    now = now or datetime.now()
    out = {}
    for name, lo, hi in (("all", datetime.min, now), ("week", now - WEEK, now), ("prev_week", now - 2 * WEEK, now - WEEK)):
        r, n = rate(window(cards, lo, hi))
        out[name] = {"n": n, "rate": round(r, 3) if r is not None else None}
    return out


def week_line(cards, now=None):
    """周报一行（方案③「本周数、上周数、哪类活在哪一步栽得最多」）：周一报，报刚过完的那周和再前一周。"""
    now = now or datetime.now()
    mon = datetime(now.year, now.month, now.day) - timedelta(days=now.weekday())
    cur, prev = window(cards, mon - WEEK, mon), window(cards, mon - 2 * WEEK, mon - WEEK)
    (rc, nc), (rp, np_) = rate(cur), rate(prev)
    pct = lambda r: f"{r:.0%}" if r is not None else "无"
    w = "、".join(f"{k}栽在{s}（{n}件）" for k, s, n in worst(cur)) or "无"
    return f"长活一次做成率：上周 {pct(rc)}（{nc} 件），再前一周 {pct(rp)}（{np_} 件）。上周栽得最多：{w}。"


def main(argv):
    since = datetime.fromisoformat(argv[argv.index("--since") + 1]) if "--since" in argv else None
    if "--week" in argv:
        print(week_line(list(_recs(CARDS))))
        return
    limit = int(argv[argv.index("--limit") + 1]) if "--limit" in argv else None
    new, failed = run(dry="--dry" in argv, since=since, limit=limit)
    cards = new if "--dry" in argv else list(_recs(CARDS))
    if since:
        cards = [c for c in cards if _t(c["bound"]) >= since]
    r, n = rate(cards)
    cnt = collections.Counter((c.get("kind") or "其他", s) for c in cards for s in (c.get("steps") or {}))
    print(json.dumps({"new": len(new), "failed": failed, "n": n, "first_try_rate": round(r, 3) if r is not None else None,
                      "rework": sum(1 for c in cards if c.get("rework")),
                      "corrected": sum(1 for c in cards if c.get("corrections")),
                      "by_kind_step": cnt.most_common()}, ensure_ascii=False))


if __name__ == "__main__":
    main(sys.argv[1:])
