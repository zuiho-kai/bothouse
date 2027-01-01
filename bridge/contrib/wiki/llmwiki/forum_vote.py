#!/usr/bin/env python3
"""知识论坛每晚投票（vote_async.py 的修订版：每晚上限、模型线路退避、可续跑）。

和 12-01 的 vote_async.py 的差别：
  1. 模型走 forum_llm（先免费池退避重试，再 relay 的 DS）；不再逐条 `ask ds`。
  2. 模型不通时不退回规则乱投：这条留到明晚再判（规则判断只在 --rules 时用）。
  3. 每晚最多判 FORUM_VOTE_MAX 条（默认 6000），新帖优先；剩下的明晚接着做。
  4. 续跑：论坛 API 的 vote_status 是准的（已投的跳过）；vote_log.jsonl 里 ds 判过的「不投」也不重判。
  5. 一轮一行写进 ~/.bothouse/logs/forum-daily.log。
python3 forum_vote.py [--dry] [--rules] [--only QID] [--max-jobs N]
"""
import argparse
import concurrent.futures as cf
import fcntl
import json
import os
import re
import sys
import time

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
import forum_llm  # noqa: E402

HOME = os.path.expanduser("~")
FORUM_DIR = os.environ.get("FORUM_DIR", "").strip()
LOG = os.environ.get("FORUM_DAILY_LOG", HOME + "/.bothouse/logs/forum-daily.log")
STATE_DIR = os.environ.get("FORUM_DAILY_STATE", HOME + "/.bothouse/forum-daily")
VOTE_LOG = os.path.join(FORUM_DIR, "vote_log.jsonl") if FORUM_DIR else ""
MAX_JOBS = int(os.environ.get("FORUM_VOTE_MAX", "6000"))
THREADS = int(os.environ.get("FORUM_VOTE_THREADS", "4"))
BUDGET_MIN = int(os.environ.get("FORUM_VOTE_MINUTES", "150"))
PAGE = "page_size=20"
DEFAULT_LENS = "你是认真审阅知识库条目的读者，最看重内容是否准确、具体可执行且切题。"


def load_roles(forum_dir=None):
    """Load voter roles, display-name aliases, and evaluation lenses from config or env.

    Looks for `FORUM_ROLES_JSON` or `<forum_dir>/roles.json` with optional keys
    `roles` (list), `display` (dict), `lens` (dict), or `FORUM_ROLES` (comma-separated).
    Returns `([], {}, {})` when unconfigured.
    """
    cfg_path = os.environ.get("FORUM_ROLES_JSON", "").strip()
    if not cfg_path and forum_dir:
        candidate = os.path.join(forum_dir, "roles.json")
        if os.path.isfile(candidate):
            cfg_path = candidate
    if cfg_path and os.path.isfile(cfg_path):
        try:
            data = json.loads(open(cfg_path, encoding="utf-8").read())
            if isinstance(data, dict):
                roles = [str(r).strip() for r in (data.get("roles") or []) if str(r).strip()]
                display = {str(k): str(v) for k, v in (data.get("display") or {}).items()}
                lens = {str(k): str(v) for k, v in (data.get("lens") or {}).items()}
                return roles, display, lens
        except (OSError, ValueError):
            pass
    raw = os.environ.get("FORUM_ROLES", "").strip()
    if raw:
        return [r.strip() for r in raw.split(",") if r.strip()], {}, {}
    return [], {}, {}


ROLES, DISPLAY, LENS = load_roles(FORUM_DIR)
ASK = {"answer": ("照着它能不能把问题解决或往前推进一大步", "回答的是不是问题问的那件事"),
       "question": ("是不是别人也会遇到、会去搜的问题", "想问什么说清楚了没有（求教程的说清要做成什么，报错的说清卡在哪）")}
HTML = re.compile(r"<[^>]+>")


def plain(md):
    return HTML.sub("", md or "").strip()


def build_prompt(role, kind, title, qbody, body):
    a, b = ASK[kind]
    lens = LENS.get(role, DEFAULT_LENS)
    head = (f"{lens}\n像论坛里真来看帖的读者那样判断下面{'回答' if kind == 'answer' else '问题'}："
            f"甲={a}，乙={b}。只输出 JSON："
            '{"甲":true或false,"乙":true或false,"reason":"一句话理由"}')
    content = f"问题标题：{title}\n问题正文：{plain(qbody)}"
    if kind == "answer":
        content += f"\n\n回答：\n{plain(body)}"
    return head + "\n\n" + content


def judge(llm, role, kind, title, qbody, body):
    """返回 (甲, 乙, reason)；模型不通抛异常（调用方跳过这条，明晚再判）。"""
    def check(o):
        if not isinstance(o, dict) or not isinstance(o.get("甲"), bool) or not isinstance(o.get("乙"), bool):
            return '要 JSON 对象，"甲" 和 "乙" 都是 true 或 false'
        return ""
    o = llm.ask_json(build_prompt(role, kind, title, qbody, body), label=f"投 {role} {kind}", check=check)
    return o["甲"], o["乙"], str(o.get("reason", ""))


def rules(kind, title, body):
    t = plain(body)
    concrete = bool(re.search(r"`[^`]+`|~/|\.sh\b|\.py\b|\d+\s*(秒|GB|MB|帧|s)\b", t))
    words = re.findall(r"[A-Za-z0-9]{2,}|[一-鿿]{2}", title)
    return concrete, any(w in t for w in words), "规则：具体度+切题"


def ledger(path=VOTE_LOG):
    """ds 判过的（含「不投」）不重判。dry 和规则判的不算。"""
    done = set()
    if os.path.exists(path):
        for line in open(path, encoding="utf-8"):
            try:
                r = json.loads(line)
            except ValueError:
                continue
            if r.get("judge") == "ds" and not r.get("dry"):
                done.add(f"{r['role']}|{r['kind']}|{r['id']}")
    return done


def gather(post, toks, only=None, cap=MAX_JOBS, done=frozenset(), threads=8):
    """新帖优先收集待判断的 (role,kind,id,title,qbody,body)，收满 cap 为止。"""
    qs, page = [], 1
    while True:
        d = post.call("GET", "/answer/api/v1/question/page", params=f"page={page}&{PAGE}&order=newest")
        qs += d["list"]
        if not d["list"] or len(qs) >= d["count"]:
            break
        page += 1
    if only:
        qs = [q for q in qs if str(q["id"]) == str(only)]

    def per_q(q):
        out = []
        for role in ROLES:
            me = DISPLAY.get(role, role)
            info = post.call("GET", "/answer/api/v1/question/info", token=toks[role], params=f"id={q['id']}")
            title, qbody = info["title"], info.get("content", "")
            if info["user_info"]["display_name"] != me and info.get("vote_status", "") not in ("vote_up", "vote_down") \
                    and f"{role}|question|{q['id']}" not in done:
                out.append((role, "question", q["id"], title, qbody, qbody))
            ans = post.call("GET", "/answer/api/v1/answer/page", token=toks[role],
                            params=f"question_id={q['id']}&order=default&page=1&{PAGE}")["list"]
            for x in ans:
                if x["user_info"]["display_name"] != me and x.get("vote_status", "") not in ("vote_up", "vote_down") \
                        and f"{role}|answer|{x['id']}" not in done:
                    out.append((role, "answer", x["id"], title, qbody, x.get("content", "")))
        return out
    jobs = []
    with cf.ThreadPoolExecutor(threads) as ex:
        for i in range(0, len(qs), 64):  # 分块：收满 cap 就不再翻后面的帖
            for out in ex.map(per_q, qs[i:i + 64]):
                jobs += out
            if len(jobs) >= cap:
                break
    return len(qs), jobs[:cap]


def run(post, llm, dry=False, use_rules=False, only=None, cap=MAX_JOBS, done=None, vote_log=VOTE_LOG, sleep=time.sleep):
    t0 = time.time()
    if not ROLES:
        return dict(questions=0, jobs=0, secs=0, up=0, down=0, none=0, failed=0, skipped=0)
    toks = {r: post.tok(r) for r in ROLES}
    nq, todo = gather(post, toks, only, cap, ledger(vote_log) if done is None else done)
    stats = dict(up=0, down=0, none=0, failed=0, skipped=0)
    deadline = t0 + BUDGET_MIN * 60

    def work(j):
        if time.time() > deadline:
            return j, "skip"
        role, kind, oid, title, qbody, body = j
        if use_rules:
            return j, (rules(kind, title, body), "rules")
        try:
            return j, (judge(llm, role, kind, title, qbody, body), "ds")
        except Exception as e:  # 模型不通：不退回规则乱投，明晚再判
            return j, ("fail", repr(e)[:100])

    os.makedirs(os.path.dirname(vote_log), exist_ok=True)
    with cf.ThreadPoolExecutor(THREADS) as ex, open(vote_log, "a") as log:
        for j, r in ex.map(work, todo):
            if r == "skip":
                stats["skipped"] += 1
                continue
            if r[0] == "fail":
                stats["failed"] += 1
                continue
            (x, y, why), jd = r
            role, kind, oid, title = j[:4]
            how = "up" if x and y else "down" if not x and not y else None
            stats[how or "none"] += 1
            try:
                if how and not dry:
                    post.call("POST", f"/answer/api/v1/vote/{how}", {"object_id": oid, "is_cancel": False}, token=toks[role])
            except Exception:
                stats["failed"] += 1
                continue
            log.write(json.dumps({"t": time.strftime("%F %T"), "role": role, "kind": kind, "id": oid, "title": title,
                                  "a": x, "b": y, "vote": how, "judge": jd, "reason": why, "dry": dry}, ensure_ascii=False) + "\n")
            log.flush()
    return dict(questions=nq, jobs=len(todo), secs=int(time.time() - t0), **stats)


def main(argv=None):
    ap = argparse.ArgumentParser()
    ap.add_argument("--dry", action="store_true")
    ap.add_argument("--rules", action="store_true")
    ap.add_argument("--only")
    ap.add_argument("--max-jobs", type=int, default=MAX_JOBS)
    a = ap.parse_args(argv)
    os.makedirs(STATE_DIR, exist_ok=True)
    lock = open(os.path.join(STATE_DIR, "vote.lock"), "w")
    try:
        fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
    except OSError:
        print("另一轮投票在跑，退出")
        return 0
    if not FORUM_DIR:
        print("FORUM_DIR 未配置，跳过论坛投票", file=sys.stderr)
        return 1
    if not ROLES:
        print("未配置投票角色（FORUM_ROLES_JSON / <FORUM_DIR>/roles.json / FORUM_ROLES），跳过论坛投票", file=sys.stderr)
        return 1
    sys.path.insert(0, FORUM_DIR)
    import post  # noqa: E402  论坛目录里的 post.py（登录、call）
    llm = forum_llm.Llm()
    r = run(post, llm, dry=a.dry, use_rules=a.rules, only=a.only, cap=a.max_jobs)
    forum_llm.log_line(LOG, "知识论坛投票", f"帖{r['questions']} 待判{r['jobs']} 赞{r['up']} 踩{r['down']} 不投{r['none']} 失败{r['failed']} 超时未做{r['skipped']}",
                       f"耗时{r['secs']}s", f"模型 免费{llm.stats['free']}次/relay{llm.stats['relay']}次 约{llm.tokens()}token", f"花费≈${llm.cost():.2f}（估计）")
    return 0


if __name__ == "__main__":
    sys.exit(main())
