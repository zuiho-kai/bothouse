#!/usr/bin/env python3
"""Stop：用户要方案、回复列了两条以上编号方案，这一轮却没查过我们现有的功能 → 拦一次，先查再写。

起因（#2255，用户 12-02 13:24）：「这个又是经典问题了，为什么你干之前没有去搜？……我们现有的做法能够解决这问题吗？」
13:20 那轮用户「现在给个方案给我」，回复照别人项目写了七条，论坛打叉下沉、后台页面我们早就有，这一轮只看了定时任务列表。
推送里本来有「手里现成的（提方案前）」那块（gate ctxsvc.proposal_items），但只给主角色，换主后回话的收不到；
推送超时时整包也丢。这条是兜底：推送没到、到了没看，回复前都再拦一次。不分主次，谁回话都管（用户 13:36「应该通用化」）。

判定全是看得见的事实，不调模型：
- 用户这句（桥的「（最新，回这条）」之后、去掉引用块）要方案、要加或改机制：同 lead/_existing.py 的 PROPOSAL；
- 回复里有两行以上编号条目（1. / 1、 / 1) / **1.**）；
- 用户这句之后没跑过 `bothouse about`（系统自带功能清单，记忆论坛打叉折叠、打分排序都写在里面）。
  只搜过 wiki 不算：13:20 那轮搜了「空闲 半小时 整理」，只查了用户问的那一件，方案里五条现成功能一条没对。
只拦一次（stop_hook_active 时放行）；读不到会话记录放行。新检查先只记录，回放达标才真拦（run.py → gate_trials.py）。"""
import json, re, sys

# 和 lead/_existing.py PROPOSAL 同一份词（那边决定推不推「手里现成的」，这边决定查没查）；改一处两处一起改，测试对齐
PROPOSAL = re.compile(r"架构|机制|方案|怎么搞|怎么弄|怎么设计|设计一|加个|加一个|新做|新增|做一套|搞一套|重构|改革|改造|下一代|能力边界|有没有现成")
LATEST = "（最新，回这条）"
MUST = "（用户这条明确 @ 了你或回复了你，必须回复，不要只回 NO_REPLY。）"
NUMBERED = re.compile(r"^\s*(?:\*\*)?\s*\d{1,2}\s*[.、)）]", re.M)
CHECKED = re.compile(r"\bbothouse\s+about\b")
REASON = ("用户要方案，你列了{n}条，可这一轮没查过我们现有的功能（用户 12-02「为什么你干之前没有去搜？」）。"
          "先跑 `bothouse about` 看系统自带什么，再用 wiki 搜索（search.py <关键词>）查做过的同类活；"
          "每条写成「现成的哪样、差在哪、补什么」，现成的已经够用就删掉那条，再把完整回复从头重写。")


def _text(c):
    if isinstance(c, str):
        return c
    if isinstance(c, list):
        return "\n".join(b.get("text", "") for b in c if isinstance(b, dict) and b.get("type") == "text")
    return ""


SENDER = re.compile(r"\[bothouse sender_id=(\S+)")
TEAMMATE = re.compile(r"^【[^】\n]{1,12}】")  # 桥转来的队友消息以「【名字】」开头


def own_words(t):
    """桥发来的整条里只取用户这句：「（最新，回这条）」之后，去掉「必须回复」提示和 [replying to …] 引用块。没有桥标记的照原文。
    不是真人说的回 ""：发话人是 timer、handoff 这类程序（sender_id 不是数字），或是队友（「【名字】」开头）。
    回放 12-02 前三天 1379 轮：不判这两类时 22 轮命中里 10 轮是工作区交接、定时消息和队友审稿。"""
    who = SENDER.findall(t)
    if who and not who[-1].isdigit():
        return ""
    if LATEST in t:
        t = t.rsplit(LATEST, 1)[1]
    t = t.replace(MUST, "").lstrip("\n ")
    if t.startswith("[replying to") and "]\n" in t:
        t = t.split("]\n", 1)[1]
    t = t.strip()
    return "" if TEAMMATE.match(t) else t


def read_turn(path):
    """(用户这句, 这句之后的 Bash 命令和读过的路径, 最后一条助手文字)。用户这句 = 最后一条带文字的真人消息（钩子回话不算）。"""
    words, done, last = "", [], ""
    try:
        f = open(path, encoding="utf-8")
    except (OSError, TypeError):
        return None
    with f:
        for line in f:
            try:
                e = json.loads(line)
            except ValueError:
                continue
            c = (e.get("message") or {}).get("content")
            if e.get("type") == "user" and not e.get("isMeta"):
                t = _text(c).strip()
                if t and not t.startswith("Stop hook feedback") and "<task-notification>" not in t:
                    words, done, last = own_words(t), [], ""
            elif e.get("type") == "assistant":
                for b in c or []:
                    if not isinstance(b, dict):
                        continue
                    if b.get("type") == "tool_use":
                        i = b.get("input") or {}
                        done.append(" ".join(str(i.get(k) or "") for k in ("command", "file_path", "path", "pattern", "prompt")))
                    elif b.get("type") == "text" and b.get("text", "").strip():
                        last = b["text"]
    return words, done, last


def check(words, done, reply):
    """要拦返回理由，否则 None。"""
    if not PROPOSAL.search(words or ""):
        return None
    n = len(NUMBERED.findall(reply or ""))
    if n < 2 or any(CHECKED.search(x) for x in done):
        return None
    return REASON.format(n=n)


def main():
    try:
        d = json.load(sys.stdin)
    except ValueError:
        return
    if d.get("stop_hook_active") or d.get("agent_id"):
        return
    got = read_turn(d.get("transcript_path"))
    if got is None:
        return
    words, done, last = got
    why = check(words, done, d.get("last_assistant_message") or last)
    if why:
        print(json.dumps({"decision": "block", "reason": why}, ensure_ascii=False))


if __name__ == "__main__":
    main()
