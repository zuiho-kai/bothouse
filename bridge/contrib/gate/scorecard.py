#!/usr/bin/env python3
"""每件活一张成绩单 + 长活一次做成率（#2339，照 #2337 方案第一步「①③」；用户 12-04 16:41「做吧」）。

为什么有它：任务板只认队友退回，按它算长活九成多一次做成；把用户在来源频道里的纠正算进去只剩一半左右
（#2337 baseline.py）。差的那块记忆看不见，所以每件活收口后出一张成绩单，记下用户纠正和返工落在哪一步。

成绩单（scorecards.jsonl，每件活一行，按任务号只写一次）：
  id/short/chat/ws/bound/accepted  任务板 board-done.jsonl 原样抄
  rework                            队友退回次数（任务板 rework）
  rework_why                        退回原因（reject_reasons，没有就 rework_why）
  corrections                       来源频道里「交接 → 收口后 2 小时」内、夜间打分（tags.jsonl corrected）判成纠正的用户原话，
                                    便宜模型再判一次是不是冲着这件活（同频道别的话题不算），只留是的
  steps                             每条退回原因、每条算进来的纠正归到哪一步（STEPS 五类之一）
  kind                              活的类型（KINDS 之一，按任务原文归）
  first_try                         没被退回、也没被纠正
一次做成率 = first_try 的件数 ÷ 全部件数（只算交过工作区、已完成的长活）。

便宜模型走 wiki 程序的 llmjson（默认本机 magpie 号池免费 DS；SCORECARD_BASE / SCORECARD_MODEL 可改）。
号池不通时这件活不出成绩单、下次再算，不拿没判过的数充数。

  scorecard.py [--dry] [--since 2026-11-20]   给还没出成绩单的活出成绩单（--dry 只打印），打印一次做成率
  scorecard.py --week                          打一行周报：上周、再前一周的一次做成率，上周哪类活在哪一步栽得最多
"""
import collections, json, os, sys, time
from datetime import datetime, timedelta
from pathlib import Path

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE))

DATA = Path(os.environ.get("MEMVOTE_DIR") or HERE)  # 同 score_night.DATA：隔离测试指到副本
TAGS = DATA / "tags.jsonl"
CARDS = DATA / "scorecards.jsonl"
AFTER = timedelta(hours=2)  # 来源：#2337 方案「交接到收口后 2 小时内」
WEEK = timedelta(days=7)  # 来源：#2337 方案③「每周报一个数」
STEPS = ["没听懂要什么", "做法选错", "成品质量", "漏项", "汇报看不懂"]  # 方案①五类；画面问题归成品质量
WORKERS = int(os.environ.get("SCORECARD_WORKERS") or 4)  # 同 wiki 程序 relabel.WORKERS：号池实测 8 路会撞 429，4 路不撞
KINDS = ["视频画图", "改代码", "模拟盘", "方案", "找资料", "文案", "部署运维", "其他"]  # 方案①「视频、改代码、模拟盘、方案、找资料……」

PROMPT = """下面是团队里交给工作区的一件活，和这件活进行期间、用户在派活频道里被判成「纠正助手」的几句话，以及队友退回这件活的原因。
同一个频道里可能同时有别的活，用户的话不一定是冲着这件活说的。

请判断：
1. kind：这件活属于哪类，只能从 {kinds} 里选一个。
2. corrections：每句用户的话（按编号），related = 是不是在纠正这件活本身（说的是这件活的要求、做法、成品或汇报）；
   是的话 step = 栽在哪一步，只能从 {steps} 里选一个（画面、视频、文字质量差都算「成品质量」）。
3. reworks：每条退回原因（按编号）栽在哪一步，同样从上面五类选。

只输出 JSON：{{"kind":"…","corrections":[{{"i":0,"related":true,"step":"…"}}],"reworks":[{{"i":0,"step":"…"}}]}}

【这件活】
{what}

【用户的话】
{corr}

【队友退回原因】
{rew}"""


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
    """问便宜模型要 JSON（wiki 程序的 llmjson：本地修 + 带错重问）。默认本机号池免费 DS（用户 11-25「用ds去做，不要钱」）。"""
    import forum_scores as fs
    llmjson = fs.wiki_module("llmjson")
    base = os.environ.get("SCORECARD_BASE") or fs.rules.FREE_BASE
    model = os.environ.get("SCORECARD_MODEL") or fs.rules.FREE_MODEL
    effort = os.environ.get("SCORECARD_EFFORT", fs.rules.FREE_EFFORT)  # 同落帖：DS 默认想很久，压低
    return llmjson.ask(prompt, label=label, base=base, model=model, extra={"reasoning_effort": effort} if effort else None)


def judge(r, corr, rew):
    """一件活问一次：类型、每句纠正是不是冲着它、每处返工落在哪一步。漏判抛 ValueError（这件下次再算）。"""
    prompt = PROMPT.format(kinds="、".join(KINDS), steps="、".join(STEPS), what=r.get("what") or r.get("short") or "",
                           corr="\n".join(f"{i}. {c['said']}" for i, c in enumerate(corr)) or "（没有）",
                           rew="\n".join(f"{i}. {x}" for i, x in enumerate(rew)) or "（没有）")
    o = ask(prompt, f"#{r.get('id')}")
    kind = o.get("kind") if o.get("kind") in KINDS else "其他"
    cj = {c.get("i"): c for c in o.get("corrections") or [] if isinstance(c, dict)}
    rj = {c.get("i"): c for c in o.get("reworks") or [] if isinstance(c, dict)}
    keep, steps = [], []
    for i, c in enumerate(corr):
        v = cj.get(i)
        if v is None:
            raise ValueError(f"#{r.get('id')} 第 {i} 句纠正没判")
        if v.get("related"):
            st = v.get("step") if v.get("step") in STEPS else "成品质量"
            keep.append({**c, "step": st})
            steps.append(st)
    for i in range(len(rew)):
        st = (rj.get(i) or {}).get("step")
        steps.append(st if st in STEPS else "成品质量")
    return kind, keep, steps


def card(r, b, e, corr_by_chat):
    rew = _reasons(r)
    corr = [{"t": t.strftime("%Y-%m-%d %H:%M:%S"), "said": said}
            for t, said in corr_by_chat.get(r.get("chat") or r.get("sk"), []) if b <= t <= e + AFTER]
    kind, keep, steps = judge(r, corr, rew)
    n_rew = _int(r.get("rework"))
    return {"id": r.get("id"), "short": r.get("short") or "", "chat": r.get("chat") or r.get("sk"), "ws": r.get("ws_was"),
            "bound": b.strftime("%Y-%m-%d %H:%M:%S"), "accepted": e.strftime("%Y-%m-%d %H:%M:%S"), "kind": kind,
            "rework": n_rew, "rework_why": rew, "corrections": keep,
            "corrections_seen": len(corr), "steps": dict(collections.Counter(steps)),
            "first_try": n_rew == 0 and not keep, "at": time.strftime("%Y-%m-%d %H:%M")}


def corrections():
    """tags.jsonl 里判成纠正的用户原话，按频道：{会话: [(时刻, 原话)]}；以及打分已经覆盖到的最晚时刻。"""
    out, last = collections.defaultdict(list), None
    for t in _recs(TAGS):
        try:
            ts = _t(t["t"])
        except (KeyError, ValueError):
            continue
        last = max(last, ts) if last else ts
        if t.get("corrected"):
            out[t.get("key")].append((ts, t.get("next") or ""))
    return out, last


def run(dry=False, since=None, limit=None, log=print):
    """给还没出成绩单的长活出成绩单。收口后 2 小时窗口还没被夜间打分覆盖完的活留到下次（不拿半截的数）。
    返回 (这次新出的成绩单, 失败的任务号)。"""
    done = {c.get("id") for c in _recs(CARDS)}
    corr, last = corrections()
    todo = [(r, b, e) for r, b, e in long_tasks(since) if r.get("id") not in done and last and e + AFTER <= last]
    if limit is not None:
        todo = todo[:limit]
    new, failed = [], []

    def one(x):
        r, b, e = x
        try:
            return r, card(r, b, e, corr), None
        except Exception as ex:  # 号池不通、答不合格：这件下次再算
            return r, None, ex

    from concurrent.futures import ThreadPoolExecutor
    with ThreadPoolExecutor(WORKERS) as pool:
        for r, c, ex in pool.map(one, todo):  # 按任务顺序收，边收边写，中途停了已写的不丢
            if ex is not None:
                failed.append(r.get("id"))
                log(f"#{r.get('id')} 成绩单没出：{ex}")
                continue
            new.append(c)
            if not dry:
                with open(CARDS, "a", encoding="utf-8") as fh:
                    fh.write(json.dumps(c, ensure_ascii=False) + "\n")
    return new, failed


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
