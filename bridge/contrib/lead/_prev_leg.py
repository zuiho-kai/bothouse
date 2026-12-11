"""一件活换工作区时，上一棒留下了什么（#2845）。

换工作区是清空会话重来的（这是设计）。12-11 #2836：第一个工作区 17:27 开工、17:39 收回，接手的工作区不知道上一棒
做到哪、文件放在哪，从头满盘找。规矩要上一棒自己在交接里记检查点，靠不住，改成程序在重派那一刻自己整理一节附进任务文件：
上一棒这件活期间新建、改过的文件（完整路径）和它最后几步。

两样东西都是桥自己记的，哪种 CLI、哪个模型都一样，不读各家 CLI 自己的会话文件：
- <数据目录>/team_task_events.jsonl：每件活进出工作区的时间（core/team_task_state.go），从它知道上一棒是哪个工作区、几点到几点；
- <数据目录>/events.jsonl（写满就轮到 .1）：每个会话每次工具调用一行（core/events.go），正文是截短的，
  data.paths 是这次调用入参里写到的全部路径（不截），data.dir 是会话的工作目录。

文件清单怎么来：上一棒那段时间里，它每次工具调用写到的路径，现在盘上是文件、改动时间不早于它开工的，算它新建或改过的；
写文件类工具（名字带 write/edit/patch/replace/create）点了名、现在却不在盘上的，也列出来标「已不在盘上」。
拿不到的：脚本内部写出、命令里没出现路径的文件（哪种 CLI 都一样）；data.paths 是 #2845 才加的，装新桥之前的调用只有截短的正文，
长补丁、长写入的路径可能在截掉的部分里。这两条写在这一节里，不装作全。
"""
import json, os, re
from datetime import datetime

SECTION = "上一棒留下的（程序附）"
NOTHING = "上一棒没有留下文件"
# 「最后几步」列几步——沿用已有配置：桥给接手的人看后台命令尾巴的行数（core/background_run_recovery.go bgrunTailLines）
LAST_STEPS = 15
WRITE_TOOL = re.compile(r"(?i)write|edit|patch|replace|create|multi")
ABS = re.compile(r"(?:^|[\s\"'=:(\[>,])((?:~/|/)[^\s\"'<>|;&()\\,*?$`{}=\[\]]+)")
REL = re.compile(r"(?:^|[\s\"'=(\[>,])((?:\.{1,2}/)?[A-Za-z0-9_][A-Za-z0-9_.\-]*(?:/[A-Za-z0-9_.\-]+)*\.[A-Za-z][A-Za-z0-9]*)(?=$|[\s\"',;)\]:])")
CD = re.compile(r"(?:^|[\"'\s;&(])cd\s+([^\s;&|\"')]+)")
IN_DIR = re.compile(r"\n\(in ([^)\n]+)\)\s*$")  # Codex 的命令事件末尾带的工作目录
NOISE = re.compile(r"/\.git/|/__pycache__/|/node_modules/|^/dev/|^/proc/|^/private/var/folders/|\.pyc$")
MICRO = "000000"


def _when(s):
    """桥写的 RFC 3339 时间 → epoch；小数位数不定，补齐到微秒再解。读不出返回 0。"""
    s = re.sub(r"\.(\d+)", lambda m: "." + m.group(1).ljust(len(MICRO), "0")[:len(MICRO)], str(s or ""))
    try:
        return datetime.fromisoformat(s.replace("Z", "+00:00")).timestamp()
    except ValueError:
        return 0.0


def legs(data_dir, nid):
    """这件活待过的每一棒：[{ws, start, end}]，end 为 0 是还在里面。按 team_task_events.jsonl 的进出记录。"""
    out = []
    try:
        lines = open(os.path.join(str(data_dir), "team_task_events.jsonl"), encoding="utf-8", errors="replace")
    except OSError:
        return out
    with lines:
        for line in lines:
            if f'"id":{nid}' not in line.replace(" ", ""):
                continue
            try:
                ev = json.loads(line)
            except ValueError:
                continue
            if ev.get("id") != nid:
                continue
            at, to, ws = _when(ev.get("at")), ev.get("to"), str(ev.get("ws") or "")
            cur = out[-1] if out and not out[-1]["end"] else None
            if to == "dispatched" and ws:
                if cur and cur["ws"] == ws:
                    continue
                if cur:
                    cur["end"] = at
                out.append({"ws": ws, "start": at, "end": 0.0})
            elif to != "working" and cur:
                cur["end"] = at
    return out


def previous(data_dir, nid, now_ws):
    """刚把活认领给 now_ws 之后调：上一棒（和 now_ws 不是同一个工作区才算换了）。没有或没换返回 None。"""
    ls = legs(data_dir, nid)
    if ls and not ls[-1]["end"] and ls[-1]["ws"] == now_ws:
        ls = ls[:-1]
    if not ls or ls[-1]["ws"] == now_ws:
        return None
    leg = dict(ls[-1])
    leg["end"] = leg["end"] or datetime.now().timestamp()
    return leg


def events(data_dir, leg):
    """上一棒那个工作区、那段时间里的事件（工具调用和回复），按时间。返回（事件, 流水最早一行的时间）。"""
    got, oldest, tag = [], 0.0, json.dumps(leg["ws"])
    for name in ("events.jsonl.1", "events.jsonl"):
        try:
            fh = open(os.path.join(str(data_dir), name), encoding="utf-8", errors="replace")
        except OSError:
            continue
        with fh:
            first = fh.readline()
            if not oldest:
                try:
                    oldest = _when(json.loads(first).get("time"))
                except ValueError:
                    pass
            for line in [first, *fh]:
                if tag not in line:
                    continue
                try:
                    ev = json.loads(line)
                except ValueError:
                    continue
                t = _when(ev.get("time"))
                if ev.get("session_key") == leg["ws"] and leg["start"] <= t <= leg["end"] and ev.get("type") in ("tool", "reply"):
                    ev["_t"] = t
                    got.append(ev)
    got.sort(key=lambda e: e["_t"])
    return got, oldest


def _named(ev):
    """这次工具调用写到的路径，都化成完整路径。相对路径按这次调用所在的目录接（命令里的 cd、Codex 标的目录、会话工作目录）。"""
    data, text = ev.get("data") or {}, str(ev.get("text") or "")
    base = str(data.get("dir") or "")
    m = IN_DIR.search(text)
    if m:
        base = m.group(1).strip()
    raw = [str(p) for p in data.get("paths") or []] + [m.group(1) for m in ABS.finditer(text)]
    if text.startswith(("/", "~/")) and "\n" not in text:
        raw.append(text.strip())  # 写文件类工具的正文就是那个路径（可能带空格）
    for m in CD.finditer(text):
        d = os.path.expanduser(m.group(1))
        if os.path.isabs(d) and os.path.isdir(d):
            base = d
    raw += [m.group(1) for m in REL.finditer(text)]
    out = []
    for p in raw:
        p = os.path.expanduser(p.strip().rstrip(".,:"))
        if not os.path.isabs(p):
            if not base:
                continue
            p = os.path.join(base, p)
        p = os.path.normpath(p)
        if p not in out and not NOISE.search(p):
            out.append(p)
    return out


def files(evs, leg, skip=()):
    """（上一棒新建或改过、现在在盘上的文件 [(路径, 改动时间)]，写文件类工具点了名但现在不在盘上的 [路径]）。"""
    kept, gone = {}, []
    for ev in evs:
        if ev.get("type") != "tool":
            continue
        wrote = bool(WRITE_TOOL.search(str((ev.get("data") or {}).get("tool") or "")))
        for p in _named(ev):
            if p in skip:
                continue
            try:
                st = os.stat(p)
            except OSError:
                if wrote and p not in gone and "." in os.path.basename(p):
                    gone.append(p)
                continue
            if os.path.isfile(p) and st.st_mtime >= leg["start"]:
                kept[p] = st.st_mtime
    return sorted(kept.items(), key=lambda kv: kv[1]), [p for p in gone if p not in kept]


def _one_line(s):
    return re.sub(r"\s+", " ", str(s or "")).strip()


def _hm(t):
    return datetime.fromtimestamp(t).strftime("%H:%M")


def section(data_dir, nid, now_ws, name_of=lambda ws: "", skip=()):
    """任务文件里要加的那一节（含标题，前后不带空行）；没换工作区返回 ""。name_of：工作区 key → 名字；skip：不算成品的路径（任务文件自己）。"""
    leg = previous(data_dir, nid, now_ws)
    if not leg:
        return ""
    evs, oldest = events(data_dir, leg)
    tools = [e for e in evs if e.get("type") == "tool"]
    who = "、".join(dict.fromkeys(str(e.get("project") or "") for e in evs if e.get("project")))
    head = (f"## {SECTION} {datetime.now().strftime('%m-%d %H:%M')}\n"
            f"这件活换了工作区，会话是新的。上一棒：{name_of(leg['ws']) or leg['ws']}"
            + (f"（{who}）" if who else "") + f"，{_hm(leg['start'])}–{_hm(leg['end'])}，工具调用 {len(tools)} 次。"
            "下面是程序从桥的记录里整理的，不是上一棒自己写的；先看这些再动手，别从头找。\n")
    if not tools and oldest and oldest > leg["start"]:
        return (head + f"- 文件清单拿不到：桥的工具调用流水只留最近一段（现在最早到 {datetime.fromtimestamp(oldest).strftime('%m-%d %H:%M')}），"
                "上一棒那段已经轮转掉了。退路：到它的工作目录看 git status 和最近改动的文件，或用 th ask 问主角色。")
    kept, gone = files(evs, leg, skip)
    out = [head.rstrip("\n")]
    if kept or gone:
        out.append("新建、改过的文件（完整路径，按改动时间）：")
        out += [f"- {p}（{_hm(t)}）" for p, t in kept]
        out += [f"- {p}（上一棒写过，已不在盘上）" for p in gone]
    else:
        out.append(f"{NOTHING}。" + ("它一次工具都没调用过。" if not tools else "它调用的工具里没有写到在它干活期间新建或改过的文件。"))
    if tools:
        out.append(f"最后 {min(LAST_STEPS, len(tools))} 步（时间 工具 输入）：")
        out += [f"- {_hm(e['_t'])} {(e.get('data') or {}).get('tool') or '?'} {_one_line(e.get('text'))}" for e in tools[-LAST_STEPS:]]
    said = next((str(e.get("text") or "") for e in reversed(evs) if e.get("type") == "reply"
                 and str(e.get("text") or "").replace("NO_REPLY", "").strip()), "")
    if said:
        out.append(f"最后说的话：{_one_line(said.replace('NO_REPLY', ''))}")
    old = bool(tools) and not any("paths" in (e.get("data") or {}) or "dir" in (e.get("data") or {}) for e in tools)
    out.append("（清单只含上一棒工具调用里写到路径的文件；脚本内部写出、命令里没出现路径的不在内，"
               + ("这一棒的记录是装新桥之前的、正文截短过，长补丁和长写入的路径可能没记到，" if old else "")
               + "要全就到它的工作目录看 git status。）")
    return "\n".join(out)
