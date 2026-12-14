"""橘开新活、建卡、挂定时，只能在用户发话的那一轮做，而且要带上用户这一轮那句原话（#3045）。

起因（用户 2026-12-14 16:01–16:26 量化频道）：「为什么那么多废话和奇怪任务」「怎么规避这种傻逼情况」，
对橘的方案回「做」。那天 04:00–16:00 橘开新活、建卡、挂定时 23 次，全在定时、工作区交回、队友的话叫醒的轮里，
4 件的任务单自己写着「这件没有用户原话」也照样派出。

判定（只管橘：CC_PROJECT=maomao 或在 roles/maomao 下）：
- 动作：th give、th goal、board add、board goal、later、timer add、cron add。
- 这一轮由谁叫醒：会话记录里最近一条带桥消息头 [bothouse sender_id=...] 的消息。
  - 带 sender_is_owner=true：用户发话。动作要带上这条消息的正文（命令本身或命令里点到的任务文件里），对不上就拒。
  - sender_id=cron（定时表里的例行流程）：例行流程本身照跑；这条定时的原文里就叫派活、挂定时的（如「验收派活」）放行，
    别的和下面一样拒——12-14 查过 maomao 在用的定时表，没有一条要橘开新活或挂定时。
  - 别的真人（消息头 sender_id 是数字账号、不在桥配置的团队机器人名单里、也没有 sender_is_owner）：不归这道闸管，照装闸前放行。
    方案原文只说「定时、工作区交回这类系统消息或队友的话」，没说到别的真人（主角色 12-14 16:52 验收定）。
    机器人名单取桥 config.toml 里各角色 discord 选项的 allow_bots 和 team_lead_bot；配置读不到时不放宽，照旧拒。
  - 其余（timer、handoff、cron 以外的系统消息、队友机器人）：拒，只给两条路：返工原来那件（th again），或记一行待办。
- th give 带 --goal <编号>（长程目标的下一步）不管。
- 任务文件或命令里写着「没有用户原话」的，哪一轮都拒。
"""
import json
import os
import re

TODO = "~/.bothouse/roles/maomao/notes/todo.md"
NO_QUOTE = re.compile(r"^[\s>#*\-]*(?:用户原话\s*)?[（(]?(?:这件|整件|本件)?(?:没有|没)用户原话", re.M)  # 行首自认，不算引文里提到
HEADER = re.compile(r"\[bothouse sender_id=(\S+) sender_name=\"([^\"]*)\"([^\]]*)\]")
LATEST = "（最新，回这条）"
CRON_MARK = "（定时任务，回这条）"
MARK = "（用户这条明确 @ 了你或回复了你，必须回复，不要只回 NO_REPLY。）"

# 动作：必须在命令开头（行首、; & | ( ` 或 $( 之后，可带路径），不算引号里或别的词里的。
CREATE = re.compile(r"(?:^|[\n;&|(`])\s*(?:\S*/)?(?:(?:bothouse|cc-connect|\$B|\"\$B\")\s+)?"
                    r"(th\s+(?:give|goal)|board\s+(?:add|goal)|later|timer\s+add|cron\s+add)(?=\s)", re.M)
GOAL = re.compile(r"--goal[=\s]+['\"]?(\d+)")
PATHS = re.compile(r"""(?:^|[\s='"(])([^\s'"()<>|;&=-][^\s'"()<>|;&]*\.(?:md|txt))(?=$|[\s'")<>|;&])""")
CD = re.compile(r"(?:^|[\n;&|(])\s*cd\s+([^\s;&|)]+)")
HEREDOC = re.compile(r"<<-?\s*(['\"]?)(\w+)\1[^\n]*\n.*?\n\s*\2\s*(?=\n|$)", re.S)
ISO = re.compile(r"/tmp/iso\.\w+")  # iso-check 的隔离实例（测试用桥），不是线上
ROUTINE_ASKS = re.compile(r"th give|timer add|later |board add|cron add|ws-handoff|派给")
REPLAYED = "（这条是桥停机时发来的，开机后补回；可能已过去一段时间）"


def is_maomao(cwd=None):
    if os.environ.get("CC_PROJECT") == "maomao":
        return True
    return "/.bothouse/roles/maomao" in (cwd or "")


def _mask(cmd):
    """引号里的字换成空格，只留真在跑的命令（$( ) 里的照留）；heredoc 正文先去掉。"""
    cmd = HEREDOC.sub("<<heredoc", cmd or "")
    out, stack, i = [], ["cmd"], 0
    while i < len(cmd):
        c, top = cmd[i], stack[-1]
        if top == "sq":
            if c == "'":
                stack.pop()
            out.append(" ")
        elif c == "\\" and i + 1 < len(cmd):
            out.append("  " if top == "dq" else c + cmd[i + 1])
            i += 2
            continue
        elif c == "$" and cmd[i + 1:i + 2] == "(":
            stack.append("sub")
            out.append("$(")
            i += 2
            continue
        elif top == "dq":
            if c == '"':
                stack.pop()
            out.append(" ")
        elif c == "'":
            stack.append("sq")
            out.append(" ")
        elif c == '"':
            stack.append("dq")
            out.append(" ")
        elif c == ")" and top == "sub":
            stack.pop()
            out.append(c)
        else:
            out.append(c)
        i += 1
    return "".join(out)


def actions(cmd):
    """命令里的建活动作名（去掉 --help；隔离测试目录 /tmp/iso.* 里起的桥不算）。"""
    out = []
    if ISO.search(cmd or ""):
        return out
    cmd = _mask(cmd)
    for m in CREATE.finditer(cmd):
        rest = cmd[m.end():m.end() + 12]
        if re.match(r"\s+(-h|--help)\b", rest):
            continue
        out.append(re.sub(r"\s+", " ", m.group(1)))
    return out


def _text(c):
    if isinstance(c, list):
        if any(isinstance(x, dict) and x.get("type") == "tool_result" for x in c):
            return None
        return "".join(x.get("text", "") for x in c if isinstance(x, dict) and x.get("type") == "text")
    return c if isinstance(c, str) else None


def owner_body(text):
    """用户发的那条正文：去掉桥附的材料、@ 标记、被回复的那条引文、@ 人。"""
    i = text.rfind(LATEST)
    if i >= 0:
        body = text[i + len(LATEST):]
    else:
        h = HEADER.search(text)
        body = text[h.end():] if h else text
    if MARK in body:
        body = body.rsplit(MARK, 1)[1]
    body = body.replace(REPLAYED, "").strip()
    if body.startswith("[replying to "):
        j = body.rfind("]\n")
        body = body[j + 2:] if j >= 0 else ""
    body = body.split("\n(Images also saved locally:")[0]
    body = re.sub(r"<@!?\d+>|@\S+?\(你\)|@Claude\S*", " ", body)
    return body.strip()


def header_trigger(t):
    """一条带桥消息头的消息 → (sender_id, sender_name, is_owner, 正文)；用户发的取正文，定时取定时原文，别的空。"""
    h = HEADER.search(t or "")
    if not h:
        return None
    owner = "sender_is_owner=true" in h.group(3)
    if owner:
        return h.group(1), h.group(2), True, owner_body(t)
    body = t[t.rfind(CRON_MARK) + len(CRON_MARK):] if h.group(1) == "cron" and CRON_MARK in t else ""
    return h.group(1), h.group(2), False, body


def team_bots():
    """桥配置里的团队机器人账号（各角色 discord 选项的 allow_bots、team_lead_bot）；读不到返回 None。"""
    try:
        import judge_model
        cfg = judge_model.load_config()
    except Exception:
        return None
    ids = set()
    for proj in cfg.get("projects") or []:
        for plat in proj.get("platforms") or []:
            opt = plat.get("options") or {}
            for k in ("allow_bots", "team_lead_bot"):
                ids.update(x.strip() for x in str(opt.get(k) or "").split(",") if x.strip().isdigit())  # "*" 不是名单
    return ids or None


def other_human(sid, bots=None):
    """别的真人：数字账号、不在团队机器人名单里（sender_is_owner 的另算）。名单读不到不算。"""
    if not (sid or "").isdigit():
        return False
    bots = team_bots() if bots is None else bots
    return bots is not None and sid not in bots


def trigger(transcript_path):
    """这一轮是谁叫醒的：(sender_id, sender_name, is_owner, 正文)；找不到返回 None。"""
    last = None
    try:
        f = open(transcript_path, encoding="utf-8", errors="replace")
    except (OSError, TypeError):
        return None
    with f:
        for line in f:
            if '"user"' not in line or "bothouse sender_id=" not in line:
                continue
            try:
                d = json.loads(line)
            except ValueError:
                continue
            if d.get("type") != "user":
                continue
            t = _text((d.get("message") or {}).get("content"))
            if not t:
                continue
            last = header_trigger(t) or last
    return last


def _norm(s):
    return re.sub(r"[\s\W_]+", "", s or "").lower()


def carried(cmd, cwd=None):
    """命令本身加上命令里点到的 .md/.txt 文件正文（相对路径照 cwd 和命令里的 cd 找；变量解不开的读不到）。"""
    cmd = cmd or ""
    parts, seen = [cmd], set()
    dirs = [cwd or ""] + [os.path.expanduser(os.path.expandvars(x.replace("$HOME", "~"))) for x in CD.findall(cmd)]
    for p in PATHS.findall(HEREDOC.sub("", cmd)):
        p = os.path.expanduser(os.path.expandvars(p.replace("$HOME", "~")))
        for q in ([p] if os.path.isabs(p) else [os.path.join(d2 if os.path.isabs(d2) else os.path.join(cwd or "", d2), p)
                                                 for d2 in reversed(dirs) if d2]):
            if q in seen:
                continue
            seen.add(q)
            try:
                with open(q, encoding="utf-8", errors="replace") as f:
                    parts.append(f.read(400_000))
                break
            except OSError:
                pass
    return "\n".join(parts)


def quoted(body, text):
    """text 里有没有用户这句原话：短句整句都在，长句要有连续 20 字在。"""
    b, t = _norm(body), _norm(text)
    if not b:
        return False
    if len(b) <= 20:
        return b in t
    return any(b[i:i + 20] in t for i in range(0, len(b) - 19))


def decide(cmd, trig, cwd=None, bots=None):
    """返回拒绝原因；放行返回 None。trig 是 trigger() 的结果；bots 是团队机器人名单（None 时读桥配置）。"""
    acts = actions(cmd)
    if not acts:
        return None
    if all(a == "th give" for a in acts) and GOAL.search(cmd):
        return None  # 长程目标的下一步
    text = carried(cmd, cwd)
    what = "、".join(dict.fromkeys(acts))
    if NO_QUOTE.search(text):
        return (f"这条要{what}，但任务单或命令里写着「没有用户原话」：没有用户原话的活不开。"
                + _ways())
    if trig is None:
        return None  # 不在桥的会话里（手动开的 claude），不管
    sid, name, owner, body = trig
    if sid == "cron" and ROUTINE_ASKS.search(body):
        return None  # 用户批过的例行流程，定时表里这条本身就叫派活或挂定时
    if not owner and other_human(sid, bots):
        return None  # 别的真人当面交办，不归这道闸管
    if not owner:
        return (f"这一轮是{name}叫醒的，不是用户发话，不能{what}（开新活、建卡、挂定时只在用户发话那一轮做）。"
                + _ways())
    if quoted(body, text):
        return None
    return (f"这一轮用户发的原话是「{body[:120]}」。要{what}，命令里或任务文件里得带上这句原话（照抄，"
            "任务文件写绝对路径，别用 $变量），程序对得上才放行。")


def _ways():
    return ("\n只剩两条路：①返工原来那件：`th again <原编号> \"<要补的话>\"`；"
            f"②记一行待办：`echo \"- <日期> <一句话>\" >> {TODO}`。"
            "\n真会让用户当天交易出错的，回复里三句话告诉他，修不修等他回一个字。")


def check(d):
    """bash-guard 调：要拒返回原因。"""
    if not is_maomao(d.get("cwd")):
        return None
    cmd = (d.get("tool_input") or {}).get("command", "")
    if not actions(cmd):
        return None
    return decide(cmd, trigger(d.get("transcript_path")), d.get("cwd"))
