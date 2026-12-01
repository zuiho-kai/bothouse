"""Select a handoff's user messages from turn and reply boundaries."""
import datetime as dt
import re
import sys

import _source
import _said
import _team


def _when(stamp):
    # 来源：Go 的会话时间可含任意位小数；Python 3.9 fromisoformat 只认三位或六位。
    stamp = re.sub(r"\.(\d+)", lambda m: "." + (m[1] + "000000")[:6], stamp)
    return dt.datetime.fromisoformat(stamp.replace("Z", "+00:00")).astimezone()


def _live_history(chat, project):
    try:
        if _team.api_socket().exists():
            messages = _team.channel_history(chat, project)
            if messages is not None:
                return messages
    except OSError as exc:
        print(f"ws-handoff: 忙时插话未核对：{exc}", file=sys.stderr)
        return []
    print("ws-handoff: 频道历史不可用，忙时插话只含已进入会话记录的部分", file=sys.stderr)
    return []


def select(chat, project, stamps=()):
    """返回 (选中原话, 背景起点, 未选候选)；系统轮必须显式点名。"""
    raw, agents = _source.session_history(chat, project)
    raw = [(_when(ts).isoformat(), role, text) for ts, role, text in raw]
    start = _source._window_start("")  # 沿用讨论全文的三小时窗口；不用于判断任务归属。
    live = _live_history(chat, project)
    pairs = [
        (_said.own_words(m.get("content", "")),
         m.get("author_name", "") + ("（bot）" if m.get("is_bot") or m.get("is_self") else ""))
        for m in live]
    for ts, role, content in raw:
        if role == "user":
            pairs.extend((text, who) for _, who, text in _source._split_bridge(content, _when(ts)) if who)
    names = _source._unique_senders(pairs)
    oldest = min((_when(ts) for ts, _, _ in raw), default=start)
    oldest = min([oldest] + [when for ts, role, content in raw if role == "user"
                             for when, _, _ in _source._split_bridge(content, _when(ts))])
    events = _source._discussion(raw, agents, oldest, names, per_message=True)
    # 只从频道历史补入当前轮开始后尚未记入会话的消息，不把另一个角色的历史当成任务。
    latest = next(((ts, c) for ts, role, c in reversed(raw) if role == "user"), None)
    if latest:
        known = {(ts[:16], text) for ts, _, text in events}
        for m in live:
            stamp = m.get("time")
            text = _said.own_words(m.get("content") or "")
            if not stamp or not text:
                continue
            when = _when(stamp)
            ts = when.isoformat()
            if when <= _when(latest[0]) or (ts[:16], text) in known:
                continue
            who = (m.get("author_name") or "用户") + ("（bot）" if m.get("is_bot") or m.get("is_self") else "")
            events.append((ts, who, text))
            known.add((ts[:16], text))
    events.sort(key=lambda m: _when(m[0]))
    users = [i for i, (_, who, text) in enumerate(events) if _source.is_user(who, text)]
    chosen = set()

    def candidates():
        return "\n".join(f"  {_when(events[i][0]):%m-%d %H:%M} {events[i][2].splitlines()[0]}"
                         for i in users if _when(events[i][0]) >= start) or "  没有候选用户消息"

    # 原始记录保留回复关系；讨论原文已经剥掉引文，不能反推。
    replies = {}
    for ts, role, content in raw:
        marker = _source._LATEST.search(content) if role == "user" else None
        if marker:
            tail = _source._TASK_FACT.sub("", content[marker.end():])
            quoted, text = _source.reply_parts(_source._SYS_TAIL.sub("", tail))
            if quoted:
                replies[(ts, text.strip())] = re.sub(r"^\[replying to [^:：\n]+[:：]\s*", "", quoted)[:-1]

    def batch(index):
        first = index
        who = events[index][1]
        while first and first - 1 in users and events[first - 1][1] == who:
            first -= 1
        return first

    def include(index):
        first = batch(index)
        if index in chosen:
            return
        chosen.update(range(first, index + 1))
        quoted = replies.get((events[first][0], events[first][2]))
        previous = first - 1
        if quoted:
            target = _source._norm(quoted).rstrip("…")
            previous = next((i for i in range(first - 1, -1, -1)
                             if events[i][1] == _source._LEAD_WHO and
                             (_source._norm(events[i][2]) == target or
                              (quoted.endswith("…") and target and _source._norm(events[i][2]).startswith(target)))), -1)
        elif previous < 0 or events[previous][1] != _source._LEAD_WHO or not _source._lead_asks(events[previous][2]):
            return
        if previous >= 0 and events[previous][1] == _source._LEAD_WHO:
            prior = next((i for i in range(previous - 1, -1, -1) if i in users), None)
            if prior is not None:
                include(prior)

    if latest and _source._LATEST.search(latest[1]):
        marker = _source._LATEST.search(latest[1])
        text = _source.reply_parts(_source._SYS_TAIL.sub("", _source._TASK_FACT.sub("", latest[1][marker.end():])))[1].strip()
        anchor = next((i for i in reversed(users) if events[i][0] == latest[0] and events[i][2] == text), None)
        if anchor is not None:
            include(anchor)
            chosen.update(i for i in users if i > anchor)
    if not chosen and not stamps:
        raise ValueError("本轮不是用户发起的或没有可用用户原话；请用 --quote 点名：\n" + candidates())
    for stamp in stamps:
        now = dt.datetime.now().astimezone()
        try:
            fmt = "%m-%d %H:%M" if " " in stamp.strip() else "%H:%M"
            parsed = dt.datetime.strptime(stamp.strip(), fmt)
            wanted = now.replace(hour=parsed.hour, minute=parsed.minute, second=0, microsecond=0)
            if fmt.startswith("%m"):
                wanted = wanted.replace(month=parsed.month, day=parsed.day)
                if wanted > now:
                    wanted = wanted.replace(year=wanted.year - 1)
        except ValueError:
            raise ValueError(f"--quote 时刻不合法：{stamp}；写 MM-DD HH:MM 或 HH:MM\n" + candidates()) from None
        hits = [i for i in users if _when(events[i][0]).replace(second=0, microsecond=0) == wanted]
        if not hits:
            raise ValueError(f"--quote {stamp} 没找到用户消息，请核对候选：\n" + candidates())
        chosen.update(hits)
    selected = [events[i] for i in sorted(chosen)]
    start = min([start] + [_when(ts) for ts, _, _ in selected])
    omitted = [events[i] for i in users if i not in chosen and _when(events[i][0]) >= start]
    return selected, start, omitted
