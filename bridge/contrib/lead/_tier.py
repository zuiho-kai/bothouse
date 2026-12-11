"""换人接手长程目标时，写一行前任和现任的模型、思考档、执行人对照（#2839）。

长程目标的档位跟着角色走、不跟着这条线走：前任的高档是给它单配的，后任接手时没人知道前任是什么档、谁在执行。
这里只把两边摆出来：一个角色（派活的或执行的）第一次出现在某条目标上时，对照行写进接手人首轮（th 的 kickoff）
和任务板的目标条目（board.goal_tier）；不一样就在派活命令的输出里提示派活人。不改任何设置。

取数只走桥的 `model list --json`（core/model_command.go ModelStatus），所有 CLI 同一个出口，不按 CLI 或模型分支；
桥没报思考档的写明「拿不到」和原因，不留空。每一步的档位都记在目标条目的 goal_tiers 里，下次换人时前任照当时记的写；
没记过的旧步（这个功能之前派的）按前任现在的设置写，并注明。

取的是这一步实际干活的那个会话的值，不是角色默认：派活时用 --model 指定的模型（任务板记录的 model/effort）最优先，
其次是那个工作区会话自己的设置（桥按 手选/分档选择 > 频道单配 session_models > 角色默认 算出来的 model）。#2839 返工：
原来在桥报的模型上又套了一层「干活档」，把频道单配的 gemini 盖成了角色默认的 claude-sonnet；工作区的活桥并不按干活档切
（core/session_models.go scheduledTierModel 跳过工作区），所以不再套。
"""
import json
import subprocess

import _bridge

NONE = "拿不到"


def snapshot(project, session):
    """project 在会话 session 里跑活会用的 CLI、模型、思考档：{"agent","model","effort","why"}。
    排着没生效的切换（th give --model）算进去；别的照桥报的 model（已含手选、分档选择、频道单配），不另套干活档。
    桥没答时三项都空，why 写原因。effort 空时 why 说明为什么拿不到。"""
    try:
        r = _bridge.run("model", "list", "--json", "--project", project, "--session-key", session, timeout=30)
        st = json.loads(r.stdout)
        if not isinstance(st, dict):
            raise ValueError("not an object")
    except (OSError, ValueError, subprocess.SubprocessError) as e:
        return {"agent": "", "model": "", "effort": "", "why": f"桥没答（{type(e).__name__}）"}
    model, effort = str(st.get("model") or ""), str(st.get("effort") or "")
    pend = str(st.get("pending") or "").split()
    if pend and pend[0] != "auto":
        model, effort = pend[0], (pend[1] if len(pend) > 1 else effort)
    why = ""
    if not effort:
        why = ("写在模型名里" if st.get("effort_in_model")
               else "没单独设，跟 CLI 自己的默认" if st.get("efforts") else "这个 CLI 不报思考档")
    return {"agent": str(st.get("agent") or ""), "model": model, "effort": effort, "why": why}


def _asked(rec, it):
    """派活时用 --model 指定了模型的那一步（任务板记录 model/effort，不是按档自动选的），按指定的算：这一步就跑在它上面，
    工作区放回后桥又换回会话自己的模型，事后查会话查不到。"""
    if not (it or {}).get("model") or it.get("work_tier"):
        return rec
    out = dict(rec, model=str(it["model"]), src="派活指定")
    if it.get("effort"):
        out.update(effort=str(it["effort"]), why="")
    if it.get("effort") or not rec.get("effort"):  # 思考档也是指定的、或本来就拿不到：整行都不是「按现在的设置」
        out.pop("asof_now", None)
    return out


def _side(rec, name_of):
    effort = rec.get("effort") or NONE + (f"（{rec['why']}）" if rec.get("why") else "")
    return (f"{name_of(rec.get('by') or '') or '?'}派、{name_of(rec.get('who') or '') or '?'}做，"
            f"模型 {rec.get('model') or NONE}{'（派活指定）' if rec.get('src') == '派活指定' else ''}，思考档 {effort}，CLI {rec.get('agent') or NONE}"
            + ("（当时没记，按现在的设置）" if rec.get("asof_now") else ""))


def differs(prev, now):
    """前任和现任哪几样不一样：模型、思考档、执行人。思考档有一边拿不到就比不了，不算不一样（见 line）。"""
    out = [label for label, k in (("模型", "model"), ("执行人", "who")) if (prev.get(k) or "") != (now.get(k) or "")]
    if prev.get("effort") and now.get("effort") and prev["effort"] != now["effort"]:
        out.insert(1 if "模型" in out else 0, "思考档")
    return out


def line(gid, prev, now, name_of):
    diff = differs(prev, now)
    blind = "" if prev.get("effort") and now.get("effort") else "思考档比不了（有一边拿不到）"
    if diff:
        tail = f"不一样：{'、'.join(diff)}{'；' + blind if blind else ''}。桥不自动改设置，要对齐找派活人或主角色"
    else:
        tail = f"模型、执行人一样，{blind}" if blind else "一样"
    return f"【接手对照】长程目标 #{gid}｜前任：{_side(prev, name_of)}｜现任：{_side(now, name_of)}｜{tail}"


def _old_step(it, project_of):
    """没记过档位的旧步，从它的任务板记录认派活人和执行人。"""
    by = str(it.get("dispatcher") or "")
    who = str(it.get("executor") or "") or project_of(str(it.get("who") or "")) or by
    return by, who


def on_handover(goal, nid, by, who, session, step_of, save, name_of, project_of, snap=snapshot):
    """目标 goal 的一步 #nid 由 by 派给 who（工作区会话 session）时调：记下这一步的档位；by 或 who 第一次出现在这条
    目标上、且前面有过别的步时，返回（对照行，不一样的几样），否则返回（""，[]）。
    step_of(编号) 取任务板记录，save(目标编号, 这一步的记录, 对照行) 写回目标条目，name_of / project_of 认人。"""
    now = _asked(dict(snap(who, session), sid=nid, by=by, who=who), step_of(nid))
    recs = {r.get("sid"): r for r in goal.get("goal_tiers") or [] if r.get("sid") != nid}
    steps = [s for s in goal.get("goal_steps") or [] if s != nid]
    for s in recs:
        if s not in steps:
            steps.append(s)
    text, diff = "", []
    if steps:
        seen_by, seen_who = set(), set()
        for s in steps:
            b, w = (recs[s].get("by"), recs[s].get("who")) if s in recs else _old_step(step_of(s) or {}, project_of)
            seen_by.add(b)
            seen_who.add(w)
        if by not in seen_by or who not in seen_who:
            last = steps[-1]
            prev = recs.get(last)
            if prev is None:
                it = step_of(last) or {}
                b, w = _old_step(it, project_of)
                at = str(it.get("ws_was") or it.get("ws") or goal.get("chat") or session)  # 那一步干活的工作区会话
                prev = _asked(dict(snap(w, at), sid=last, by=b, who=w, asof_now=True), it) if w else None
            if prev:
                text, diff = line(goal["id"], prev, now, name_of), differs(prev, now)
    save(goal["id"], now, text)
    return text, diff
