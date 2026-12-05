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


# #2407（12-05 16:40 交接「原话 2 条」）：频道历史里的同一条消息带开头的 @（「@Claude橘 你帮我…」「<@123> …」），
# 会话记录里桥已去掉，逐字比就成了两条原话。比对时去掉开头的 @ 提及。
_LEAD_MENTION = re.compile(r"^(?:\s*(?:<@!?&?\d+>|@\S+))+\s*")


def _same_msg(text):
    return _LEAD_MENTION.sub("", (text or "").strip())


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
    message_names = {}
    for ts, role, content in raw:
        if role != "user":
            continue
        _, _, text = _source.latest_parts(content)
        # 来源：core/engine.go 保存的 Message IDs 与频道历史 id 相同，正文提及替换不改变 id。
        mid = re.search(r"^\[Message IDs: current=(\S+?)(?: |\])", content, re.M)
        hits = [m for m in live if mid and m.get("id") == mid.group(1)]
        if len(hits) == 1:
            m = hits[0]
            message_names[(ts, text)] = m.get("author_name", "") + ("（bot）" if m.get("is_bot") or m.get("is_self") else "")
    oldest = min((_when(ts) for ts, _, _ in raw), default=start)
    oldest = min([oldest] + [when for ts, role, content in raw if role == "user"
                             for when, _, _ in _source._split_bridge(content, _when(ts))])
    events = _source._discussion(raw, agents, oldest, names, per_message=True, message_names=message_names)
    # 只从频道历史补入当前轮开始后尚未记入会话的消息，不把另一个角色的历史当成任务。
    latest = next(((ts, c) for ts, role, c in reversed(raw) if role == "user"), None)
    if latest:
        known = {(ts[:16], _same_msg(text)) for ts, _, text in events}
        for m in live:
            stamp = m.get("time")
            text = _said.own_words(m.get("content") or "")
            if not stamp or not text:
                continue
            when = _when(stamp)
            ts = when.isoformat()
            if when <= _when(latest[0]) or (ts[:16], _same_msg(text)) in known:
                continue
            who = (m.get("author_name") or "用户") + ("（bot）" if m.get("is_bot") or m.get("is_self") else "")
            events.append((ts, who, text))
            known.add((ts[:16], _same_msg(text)))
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
            _, quoted, text = _source.latest_parts(content)
            if quoted:
                replies[(ts, text.strip())] = re.sub(r"^\[(?:replying to|回复) [^:：\n]+[:：]\s*", "", quoted)[:-1]

    def batch(index):
        first = index
        who = events[index][1]
        while who != "用户" and first and first - 1 in users and events[first - 1][1] == who:
            first -= 1
        return first

    def include(index):
        first = batch(index)
        if index in chosen:
            return
        chosen.update(range(first, index + 1))
        linked = []
        for current in range(first, index + 1):
            quoted = replies.get((events[current][0], events[current][2]))
            previous = first - 1
            if quoted:
                # 来源：platform/discord/discord.go messageReference 的 ref.Short 后缀。
                suffix = "（你自己的上一条，已在上文）"
                short = quoted.endswith(("…", suffix))
                target = _source._norm(quoted.removesuffix(suffix).removesuffix("…"))
                hits = [i for i in range(current) if events[i][1] == _source._LEAD_WHO and
                        (_source._norm(events[i][2]) == target or
                         (short and target and _source._norm(events[i][2]).startswith(target)))]
                if len(hits) == 1:
                    linked.append(hits[0])
            elif current == first and previous >= 0 and events[previous][1] == _source._LEAD_WHO and _source._lead_asks(events[previous][2]):
                linked.append(previous)
        for previous in linked:
            prior = next((i for i in range(previous - 1, -1, -1) if i in users), None)
            if prior is not None:
                include(prior)

    if latest and _source._LATEST.search(latest[1]):
        _, _, text = _source.latest_parts(latest[1])
        anchor = next((i for i in reversed(users) if events[i][0] == latest[0] and events[i][2] == text), None)
        if anchor is not None:
            include(anchor)
            if events[anchor][1] == "用户":
                print("ws-handoff: 当前消息的发送者无法确认，未猜测合并相邻消息；同批原话请用 --quote 点名", file=sys.stderr)
            for i in range(anchor + 1, len(events)):
                if i not in users or events[i][1] != events[anchor][1] or events[i][1] == "用户":
                    break
                include(i)
    if not chosen and not stamps:
        raise ValueError("本轮不是用户发起的或没有可用用户原话；请用 --quote 点名：\n" + candidates())
    for stamp in stamps:
        now = dt.datetime.now().astimezone()
        try:
            fmt = "%m-%d %H:%M" if " " in stamp.strip() else "%H:%M"
            # 来源：公历 2000 年可被 400 整除，校验月日时允许 02-29；实际年份取已有消息。
            parsed = dt.datetime.strptime("2000-" + stamp.strip(), "%Y-" + fmt)
        except ValueError:
            raise ValueError(f"--quote 时刻不合法：{stamp}；写 MM-DD HH:MM 或 HH:MM\n" + candidates()) from None
        dates = [(i, _when(events[i][0])) for i in users]
        hits = [i for i, when in dates if when <= now and
                (when.hour, when.minute) == (parsed.hour, parsed.minute) and
                ((when.month, when.day) == (parsed.month, parsed.day) if fmt.startswith("%m") else when.date() == now.date())]
        if hits:
            day = max(_when(events[i][0]).date() for i in hits)
            hits = [i for i in hits if _when(events[i][0]).date() == day]
        if not hits:
            raise ValueError(f"--quote {stamp} 没找到用户消息，请核对候选：\n" + candidates())
        chosen.update(hits)
    selected = [events[i] for i in sorted(chosen)]
    start = min([start] + [_when(ts) for ts, _, _ in selected])
    omitted = [events[i] for i in users if i not in chosen and _when(events[i][0]) >= start]
    return selected, start, omitted
