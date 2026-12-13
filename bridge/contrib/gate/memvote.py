#!/usr/bin/env python3
"""记忆论坛当场投票：助手用到哪条推送的记忆，当轮就投。

照抄两处，不自创：
- 什么时候投：ACE（arXiv 2510.04618）Generator 回答时报出用到的 bullet_ids。五家 CLI（Claude Code、Codex、
  Gemini/antigravity、grok/acp、DSH）都有 shell，所以报编号用这条命令，不改各家回复格式。
- 怎么记票：Stack Overflow 投票规则（https://stackoverflow.com/help/privileges/vote-up 、vote-down；
  https://meta.stackexchange.com/q/7237 「How does reputation work」：一人一帖一票，可改投、可撤回，撤回后分数复原）。
  一个角色（CC_PROJECT）= 一个账号；同一条再投同向是空操作，改投反向按差值记，撤回把这票清零。

  memvote.py +编号 -编号 x编号 …   编号 = 推送行尾 [#编号]；+ 用到且对，- 内容错了/过时，x 撤回我的票

记录格式（forum_scores.py 读同一份）：votes.jsonl 每行一次动作
  {"t", "voter": 角色, "id": "页#指纹", "vote": 1|-1|0, "by": "self"|"outcome", "key": 会话, "agent": CLI}

只认外部信号：角色自报（by="self"）只当「引用」记录——照 ACE 官方代码 Generator 自报 bullet_ids（ace/logger.py），
每次报都追加一行（cite()），不去重、不动 scores.json，论坛排序不算赞（forum_scores.py）。
这条到底有没有用，由同目录 score_night.py 看被引用那轮用户下一句是不是纠正，记 by="outcome"（outcome()）。
record()（SO 一人一票、改投撤回）留给旧数据和测试用，命令行不再走它。
"""
import hashlib, json, os, re, sys, time
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parent))
import filelock  # noqa: E402  跨进程锁：Mac/Linux 用 fcntl.flock，Windows 用 msvcrt.locking

_FLOOR_TAG = re.compile(r"\s*<!-- 帖 t[0-9a-f]{10}·\d+楼.*?-->\s*$")  # 楼层帖标注（#1177，同 forum_scores.TAG）：算编号、显示时去掉


def _bare(s):
    return _FLOOR_TAG.sub("", s).strip()



EXP = Path(os.environ.get("MEMVOTE_DIR") or Path(__file__).resolve().parent)  # 隔离测试时指到副本目录
SCORES = EXP / "scores.json"
VOTES = EXP / "votes.jsonl"
PUSH = EXP / "push.jsonl"
LOCK = EXP / ".scores.lock"
HOME = Path.home()
WIKI = Path(os.environ.get("GATE_WIKI") or "~/wiki").expanduser()
try:
    from datadir import data_dir
    ROLES = data_dir() / "roles"  # 角色 wiki 在 <角色目录>/wiki（同 ctxsvc.role_wiki 的默认）
except ImportError:
    ROLES = HOME / ".bothouse/roles"
INIT = 2  # 沿用 ctxsvc.EXP_INIT（ExpeL §4.2「initial importance count of two」）
ARG = re.compile(r"^([+=x-])#?([0-9a-f]{10})$")  # 编号长度沿用 ctxsvc.exp_id 的 sha1[:10]
SIGN = {"+": 1, "-": -1, "x": 0, "=": 0}  # x 撤回（= 在 zsh 里会被展开，只在加引号时可用）


def _recs(path):
    try:
        lines = path.read_text(encoding="utf-8").splitlines()
    except OSError:
        return
    for ln in lines:
        try:
            yield json.loads(ln)
        except ValueError:
            pass


def _sha(x):
    return hashlib.sha1(_bare(x).encode()).hexdigest()[:10]


def full_id(h, scores):
    """短编号 → 分数表的键「页#指纹」（主 wiki 写相对路径，角色 wiki 写 ~/…，同 forum_scores.page_key）：
    先看推送记录和已有分数，再扫主 wiki 和各角色 wiki。"""
    for r in reversed(list(_recs(PUSH))):
        for ref in r.get("refs") or []:
            if ref.endswith("#" + h):
                return ref.partition("#")[0].rpartition(":")[0] + "#" + h
    for k in scores:
        if k.endswith("#" + h):
            return k
    for root in [WIKI] + sorted(ROLES.glob("*/wiki")):
        for f in root.rglob("*.md"):
            try:
                if any(_sha(x) == h for x in f.read_text(encoding="utf-8", errors="ignore").split("\n")):
                    rel = f.relative_to(WIKI).as_posix() if root == WIKI else "~/" + f.relative_to(HOME).as_posix()
                    return f"{rel}#{h}"
            except OSError:
                pass
    return None


def current(voter, cid):
    v = 0
    for r in _recs(VOTES):
        if r.get("voter") == voter and r.get("id") == cid:
            v = r.get("vote", 0)
    return v


def record(voter, items, by="self", key="", agent=""):
    """items = [(编号「页#指纹」, 1|-1|0)]，按 SO 规则落票：返回 [(编号, 旧票, 新票, 分数)]；旧票等于新票的不记。"""
    out, recs = [], []
    now = time.strftime("%Y-%m-%d %H:%M:%S")
    with open(LOCK, "w") as lk:
        filelock.lock(lk)
        scores = json.loads(SCORES.read_text()) if SCORES.exists() else {}
        cur = {}
        for r in _recs(VOTES):
            if r.get("voter") == voter:
                cur[r.get("id")] = r.get("vote", 0)
        for cid, v in items:
            old = cur.get(cid, 0)
            if v != old:
                scores[cid] = scores.get(cid, INIT) + v - old
                cur[cid] = v
                recs.append({"t": now, "voter": voter, "id": cid, "vote": v, "by": by, "key": key, "agent": agent})
            out.append((cid, old, v, scores.get(cid, INIT)))
        if recs:
            tmp = SCORES.with_suffix(".vote.tmp")
            tmp.write_text(json.dumps(scores, ensure_ascii=False, indent=0))
            tmp.replace(SCORES)
            with open(VOTES, "a", encoding="utf-8") as fh:
                fh.writelines(json.dumps(r, ensure_ascii=False) + "\n" for r in recs)
    return out


def _append(recs):
    with open(LOCK, "w") as lk:
        filelock.lock(lk)
        with open(VOTES, "a", encoding="utf-8") as fh:
            fh.writelines(json.dumps(r, ensure_ascii=False) + "\n" for r in recs)
    return recs


def cite(voter, items, key="", agent=""):
    """角色自报用到的条（ACE Generator bullet_ids）：items = [(编号, 1|-1|0)]，逐条追加一行 by="self"，不去重、不改分数。"""
    now = time.strftime("%Y-%m-%d %H:%M:%S")
    return _append([{"t": now, "voter": voter, "id": cid, "vote": v, "by": "self", "key": key, "agent": agent}
                    for cid, v in items])


def outcome(items, key="", turn="", corrected=False):
    """被引用那轮的结果（MemOS mem_feedback：用户纠正带着那轮用到的记忆编号）：items = [(编号, 1 成功 | -1 失败)]。
    每次一行 by="outcome"，论坛排序逐行累加成赞、踩（不按一人一票去重）。corrected：失败是用户纠正（不是返工、
    被拦、命令失败），记一次「没管住」（#2311，ctxsvc.exp_misses 数它）。"""
    now = time.strftime("%Y-%m-%d %H:%M:%S")
    extra = {"corrected": True} if corrected else {}
    return _append([{"t": now, "voter": "user", "id": cid, "vote": v, "by": "outcome", "key": key, "turn": turn,
                     "agent": "score_night", **extra} for cid, v in items])


def vote(args, voter, key="", agent=""):
    """投票本体，返回 (退出码, 回执)；命令行和 gate 的 /memvote（沙盒里的角色代写）共用。"""
    want, bad = [], []
    for a in args:
        m = ARG.match(a.strip())
        (want.append((SIGN[m.group(1)], m.group(2))) if m else bad.append(a))
    if bad or not want:
        ctx = [a for a in bad if re.fullmatch(r"[+=x-]?#?[0-9a-f]{8}", a.strip())]
        # 11-05 实测：角色拿卡片/页面的 8 位取正文编号来投，两次都只看到「用法」
        out = [f"{' '.join(ctx)} 是取正文用的 8 位编号（bothouse ctx），不是记忆条，不用投；能投的是定案、经验条行尾的 10 位编号"] if ctx else []
        out.append(f"用法：memvote.py +编号（赞） -编号（踩） x编号（撤回）…；编号是定案、经验条行尾 [#…] 里那串 10 位；看不懂的：{' '.join(bad) or '无'}")
        return 2, "\n".join(out)
    sc = json.loads(SCORES.read_text()) if SCORES.exists() else {}
    items, miss = [], []
    for v, h in want:
        cid = full_id(h, sc)
        (items.append((cid, v)) if cid else miss.append(h))
    word = {1: "用到", -1: "内容有错", 0: "撤回"}
    lines = [f"#{h} 找不到这条（编号抄错了？）" for h in miss]
    for r in cite(voter, items, key=key, agent=agent):
        lines.append(f"#{r['id'].rpartition('#')[2]} 已记：{word[r['vote']]}")
        if r["vote"] == -1 and gap_wrong(r["id"], voter, key):
            lines[-1] += "，进了缺口清单（夜里整理先读；知道正确写法补一句：python3 ~/wiki/bin/gaps.py report \"<哪条>\" --wrong --ref <编号> --fix \"<正确写法>\"）"
    return 0, "\n".join(lines)


GAPS = Path(os.environ.get("WIKI_GAPS") or Path(os.environ.get("GATE_SETUP_DIR") or os.environ.get("CC_DATA_DIR")
                                                   or "~/.bothouse").expanduser() / "wiki" / "gaps.jsonl")


def gap_wrong(cid, voter, key=""):
    """踩（-1 = 这条错了或过时）同时记进缺口清单（格式同 wiki/llmwiki/gaps.py，#2467）：角色主动报「这条是错的」的入口之一。
    测试 key 不记；永不抛错，返回记上没有。"""
    try:
        if key.startswith("test:"):
            return False
        page, _, h = cid.rpartition("#")
        f = (WIKI / page) if not page.startswith("~/") else Path(page).expanduser()
        text = next((x for x in f.read_text(encoding="utf-8", errors="ignore").split("\n") if _sha(x) == h), "") if f.exists() else ""
        t = time.strftime("%Y-%m-%d %H:%M:%S")
        q = re.sub(r"\s+", " ", _bare(text) or cid).strip()[:300]
        rec = {"id": hashlib.sha1(f"{t}|vote|{cid}".encode()).hexdigest()[:10], "type": "gap", "t": t, "src": "vote",
               "kind": "wrong", "q": q, "role": voter, "session": key, "ref": h, "page": page}
        GAPS.parent.mkdir(parents=True, exist_ok=True)
        with open(GAPS, "a", encoding="utf-8") as fh:
            fh.write(json.dumps(rec, ensure_ascii=False) + "\n")
        return True
    except Exception:
        return False


def gate_url():
    """本数据目录的 gate：桥给角色的 LEAD_GATE_URL（core/role_env.go）去掉 /lead，没有就按 GATE_PORT、默认 9930（gate.py PORT）。"""
    lead = os.environ.get("LEAD_GATE_URL", "")
    if lead.endswith("/lead"):
        return lead[: -len("/lead")] + "/memvote"
    return f"http://127.0.0.1:{os.environ.get('GATE_PORT') or 9930}/memvote"


def main(args):
    voter = os.environ.get("CC_PROJECT") or "terminal"  # 终端会话没有 CC_PROJECT，算一个账号
    key, agent = os.environ.get("CC_SESSION_KEY", ""), os.environ.get("CC_AGENT", "")
    try:
        code, text = vote(args, voter, key, agent)
    except OSError:
        # #1823：DSH 成员的命令跑在 workspace-write 沙盒里，只能写自己的工作目录，写不进 gate 目录；
        # 照 #1651 写记忆页的做法，交给沙盒外的 gate 代写（同 contrib/lead/lead 走 HTTP 找 gate）。
        import urllib.request
        req = urllib.request.Request(gate_url(), method="POST", headers={"Content-Type": "application/json"},
                                     data=json.dumps({"args": args, "voter": voter, "key": key, "agent": agent}).encode())
        try:
            with urllib.request.urlopen(req, timeout=10) as resp:
                r = json.loads(resp.read() or b"{}")
            code, text = r.get("code", 1), r.get("text", "")
        except (OSError, ValueError):
            # 投票只是记账：投不上不影响这一轮，回执写明别在回话里提（截图里模型把失败写进了给用户的话）
            code, text = 0, "这次没投上，不影响回答；不用重试，也不用在回话里提。"
    print(text)
    return code


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
