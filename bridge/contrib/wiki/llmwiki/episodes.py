"""存来龙去脉（#2428，默认关）：一段会话整理进 wiki 后，再把它切成几件事，每件写一段「情节」（谁、为什么、怎么来的、结果），
存进 episodes/<年-月>.md，记忆推送和事实行一起搜。

为什么：#2423 LoCoMo 错题里多跳题最难（要把几次对话串起来答）。小批实测（~/work/locomo-2409/epi.py，前 2 段对话的多跳 43 题，
同检索同作答同判分）：严格 41.9%→46.5%，宽松 67.4%→74.4%；同批 71 题总严格分持平。每段会话要多调 2–3 次模型，所以默认关。
用户 12-06 23:18「也要上，然后测吧……搞小题目有收益」；21:51「需要额外模型……可选配置，默认关」。

做法照 EverMemOS / EverAlgo 原件（提示词逐字在 episode_prompts.py）：
  1. 切段：批量切分提示词，一段会话一窗，窗尾强制收尾（everalgo-boundary chat.py 头注）；超过原件硬上限先按上限切窗。
  2. 每段一次调用写 {"title", "content"}（everalgo-user-memory episode.py）。
  3. 写成一行 "- MM-DD sid8「引文」[来龙去脉] 标题: 正文"：sid8「引文」是 ingest.py 的 HAND_CITE，记忆推送附原对话
     （gate/sources.py）按它找回那段原话。

开关：wiki 的 config.json "episodes": true（默认 false）。走 forum_rules.free_ask 那条路由（FORUM_THREADS_BASE 可改）；
路由不通、回答不合格：这段会话不写情节，记一行日志，整理照常，不报错（下一段会话照样试）。
"""
import html
import json
import re
from pathlib import Path

import episode_prompts as P

DIR = "episodes"  # wiki 顶层的数据目录：没有 README，lint 不按页检查；search.py 单独认它
TAG = "[来龙去脉]"
# SPEC：everalgo-boundary 0.5.0 _detector.py:75-76 adetect_batch 的 hard_token_limit / hard_message_limit 默认值（字数当 token 数，
# 同 llmjson.LIMIT 的算法：中文约 1 字 1 token）
WINDOW_CHARS, WINDOW_MSGS = 65_536, 500
SPEAKER = re.compile(r"^([^\s:：\[][^:：\n]{0,40})[:：] ?(.*)\Z", re.S)


def messages(text):
    """ingest.extract() 的会话文本 → [(说话人, 正文)]；工具行（[Bash] …）不要（原件也只留聊天消息，_detector.py:7）。"""
    out = []
    for block in text.split("\n\n"):
        block = block.strip()
        m = SPEAKER.match(block)
        if m and m.group(2).strip():
            out.append((m.group(1).strip(), m.group(2).strip()))
    return out


def windows(msgs):
    win, size = [], 0
    for m in msgs:
        if win and (len(win) >= WINDOW_MSGS or size + len(m[1]) > WINDOW_CHARS):
            yield win
            win, size = [], 0
        win.append(m)
        size += len(m[1])
    if win:
        yield win


def boundary_user(msgs, day):
    """原件 BATCH_BOUNDARY_DETECT_USER_PROMPT：编号消息；会话里没有逐条时间，只带日期，不写 time_gap。"""
    lines = [f"[{i}] " + "\n  ".join(html.escape(f"[{day}] {sp}: {tx}", quote=False).splitlines())
             for i, (sp, tx) in enumerate(msgs)]
    return P.BOUNDARY_USER.replace("{{messages}}", "\n".join(lines)).replace("{{count}}", str(len(msgs)))


def episode_user(msgs, day):
    blocks = [f"""
                {{
                    "timestamp": {day},
                    "speaker": {sp},
                    "content": {tx}
                }}""" for sp, tx in msgs]
    return P.EPISODE_USER.replace("{{conversation_start_time}}", day).replace(
        "{{conversation}}", "\n".join(blocks).removeprefix("\n"))


def _json(raw):
    i = (raw or "").find("{")
    if i < 0:
        raise ValueError("no JSON object")
    return json.JSONDecoder().raw_decode(raw[i:])[0]


def segments(msgs, day, ask):
    segs = []
    for win in windows(msgs):
        o = _json(ask(P.BOUNDARY_SYSTEM + "\n\n" + boundary_user(win, day)))
        if not isinstance(o.get("boundaries"), list):
            raise ValueError("boundaries is not a list")
        cuts = sorted({int(b) for b in o["boundaries"] if str(b).lstrip("-").isdigit() and 0 < int(b) < len(win)})
        segs += [win[x:y] for x, y in zip([0] + cuts, cuts + [len(win)])]
    return segs


def quote(seg):
    """出处引文：这段第一条原话到第一个句末（照 ingest.short_quote，原话的前缀，sources.py 按它认那条消息）；「」前截住。"""
    for _, tx in seg:
        t = re.split(r"[「」]", tx.replace("\n", " "))[0].strip()
        m = re.search(r"[。！？!?]", t)
        if t:
            return t[:m.end()] if m else t
    return ""


def lines_for(it, ask):
    """一段会话 → 情节行；sid8 = 会话 id 前 8 位（sources.py 按它找会话记录）。"""
    msgs = messages(it["text"])
    if not msgs:
        return []
    day = it["date"]
    out = []
    for seg in segments(msgs, day, ask):
        e = _json(ask(P.EPISODE_SYSTEM + "\n\n" + episode_user(seg, day)))
        title, content = str(e.get("title") or "").strip(), str(e.get("content") or "").strip()
        if not (title and content):
            raise ValueError("title or content empty")
        q = quote(seg)
        cite = f"{day[5:]} {it['id'][:8]}「{q}」" if q else day[5:]
        out.append(f"- {cite} {TAG} " + re.sub(r"\s+", " ", f"{title}: {content}"))
    return out


def run(wiki, items, ask, log):
    """整理通过的会话各写情节，追加到 wiki/episodes/<年-月>.md；返回写过的相对路径。一段失败只跳过这段。"""
    files = []
    for it in items:
        try:
            rows = lines_for(it, ask)
        except Exception as e:  # noqa: BLE001 — 路由不通或回答不合格：这段不写情节，整理照常
            log(f"episodes {it['id'][:8]}: skipped ({type(e).__name__}: {str(e)[:150]})")
            continue
        if not rows:
            continue
        rel = f"{DIR}/{it['date'][:7]}.md"
        page = Path(wiki) / rel
        page.parent.mkdir(parents=True, exist_ok=True)
        with open(page, "a") as f:
            f.write("\n".join(rows) + "\n")
        log(f"episodes {it['id'][:8]}: {len(rows)} written to {rel}")
        files.append(rel)
    return sorted(set(files))
