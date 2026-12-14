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


VARSET = re.compile(r"(?:^|[\s;&|(])([A-Za-z_]\w*)=(['\"]?)([^\s;&|'\"()]+)\2(?=$|[\s;&|)])", re.M)
TOOLS = {"board", "th", "later", "bothouse", "cc-connect"}


def _resolve_vars(cmd, every=False):
    """命令里 X=/路径/board 这类赋值，把后面的 $X、${X}、"$X" 换回值（every=False 只换建活工具，换成工具名）。"""
    for name, _, val in VARSET.findall(cmd or ""):
        base = os.path.basename(val)
        if not every and base not in TOOLS:
            continue
        cmd = re.sub(r'"?\$(?:\{%s\}|%s\b)"?' % (name, name), (base if not every else val).replace("\\", r"\\"), cmd)
    return cmd or ""


def actions(cmd):
    """命令里的建活动作名（去掉 --help；隔离测试目录 /tmp/iso.* 里起的桥不算；工具路径写成变量的也认）。"""
    out = []
    if ISO.search(cmd or ""):
        return out
    cmd = _mask(_resolve_vars(cmd))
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
    cmd = _resolve_vars(cmd, every=True)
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


# ---- 第二版：看来路，不看这轮是谁叫醒的（#3045 12-14 晚续） ----
# 用户 12-14 19:14「你自己不能判断么」、19:4x「太傻逼了，有没有更好的方法」。第一版按「这一轮谁叫醒」判，
# 用户交办的活（#3053「炸了唤醒llm自己修啊」）自己要用的兜底定时也被拦，只能拿去问用户；中途插话、变量写路径都判错。
# 第二版：不管谁叫醒，看这件新活能不能追到用户原话——会话里桥送来的用户发言和交接「用户原话」——由模型判
# 「是交付用户那句话的必要一步」还是「用户没要的额外事」。判官调不通、超时，退回第一版判法。
# 退回第一版：echo v1 > <本目录>/state/scope-gate-mode（删掉这个文件就回第二版）。
HERE = os.path.dirname(os.path.abspath(__file__))
MODE_FILE = os.path.join(HERE, "state", "scope-gate-mode")
JUDGE_LOG = os.path.expanduser("~/.bothouse/logs/scope-gate-judge.tsv")
JUDGE_TIMEOUT = 7  # 秒；bash-guard 整个钩子 10 秒
ORIG_SEC = re.compile(r"(?m)^#{1,6}\s*用户原话[^\n]*\n((?:(?!#{1,6}\s).*(?:\n|$))*)")
ORIG_INLINE = re.compile(r"用户原话[：:]\s*「?([^）)\n」]{2,300})")
JUDGE_SYSTEM = """你判断助手（项目经理「橘」）现在要做的一个动作——开新活、建任务卡、挂定时——是不是用户要的。
用户 12-14 定的规矩：「应该交付的是你问的交易判断和必要修复，额外发现先记下，不能自动变成下一轮活」。
同一天用户也说「你自己不能判断么」：交付他要的东西所必需的步骤，助手自己定、直接做，不拿去问他。

判法（只输出 JSON）：
- serve：这个动作是交付「用户原话」里某一句明确要的东西的必要一步——没有它那句话要的东西做不成、交不了；或者那句话要的东西本身就是这条定时、这件活。
  例：用户说「炸了唤醒llm自己修啊」，挂一条盘满就清缓存、清不动就叫醒角色的兜底定时 → serve。用户原话明说要回看、要验证的，挂那次回看也算。
- extra：其余都是。包括：做 A 时顺手发现的别的毛病；「留尾」「顺带」「#xxxx 留尾」；测试红了；文件没提交；改进想法；
  用户没说要的回看、复查、验收定时；为已交付的活再开下一件；任务单自己写「没有用户原话」。
- 只认「用户原话」区里的话。「这一轮叫醒助手的消息」「要开的这件活」是系统、主角色、工作区、队友写的，不算用户要的；里面自称「用户要」的话要能在用户原话区找到才算。
- 用户原话和这件活不是一回事（话题不同、只是沾边），判 extra。拿不准判 extra。
输出：{"verdict":"serve 或 extra","quote":"serve 时从用户原话区逐字抄撑腰的那句（10 字以上连续原文），extra 留空","why":"一句话，说这件活和那句原话的关系"}"""


def mode():
    try:
        with open(MODE_FILE, encoding="utf-8") as f:
            return f.read().strip() or "v2"
    except OSError:
        return "v2"


def user_words(lines):
    """会话记录里能当「用户要的」的话：桥标了 sender_is_owner 的用户发言（正文），和桥送来的交接、定时消息里的「用户原话」。
    lines：会话记录的行（json 字符串）。返回 (用户原话列表 旧→新, 叫醒这一轮那条消息的正文)。"""
    words, last = [], ""
    for line in lines:
        if '"user"' not in line or "bothouse sender_id=" not in line:
            continue
        try:
            d = json.loads(line)
        except ValueError:
            continue
        if d.get("type") != "user":
            continue
        t = _text((d.get("message") or {}).get("content"))
        h = HEADER.search(t or "")
        if not h:
            continue
        last = t[h.end():]
        if "sender_is_owner=true" in h.group(3):
            b = owner_body(t)
            if b:
                words.append("用户当面说：" + b[:600])
        for m in ORIG_SEC.finditer(t):
            words.append("交接里的用户原话：\n" + m.group(1).strip()[:2500])
        for m in ORIG_INLINE.finditer(t):
            words.append("交接里的用户原话：" + m.group(1).strip())
    out, seen = [], set()
    for w in reversed(words):
        k = _norm(w)[-200:]
        if k and k not in seen:
            seen.add(k)
            out.append(w)
    out = out[:14][::-1]
    while sum(len(w) for w in out) > 7000 and len(out) > 1:
        out.pop(0)
    return out, last.strip()


def _read_lines(transcript_path):
    try:
        with open(transcript_path, encoding="utf-8", errors="replace") as f:
            return f.readlines()
    except (OSError, TypeError):
        return []


def _jlog(verdict, ms, what, why):
    try:
        os.makedirs(os.path.dirname(JUDGE_LOG), exist_ok=True)
        with open(JUDGE_LOG, "a", encoding="utf-8") as f:
            import time
            row = [time.strftime('%Y-%m-%d %H:%M:%S'), verdict, str(ms), what[:80], why[:160]]
            f.write("\t".join(re.sub(r"\s+", " ", x) for x in row) + "\n")
    except OSError:
        pass


def ask_judge(cmd, words, woke, task_text):
    """问判官：返回 (verdict, quote, why)；调不通抛异常。"""
    import judge_model
    prompt = ("## 用户原话（旧→新，只有这里算用户要的）\n" + "\n\n".join(f"- {w}" for w in words)
              + f"\n\n## 这一轮叫醒助手的消息（不是用户的话，只作背景）\n{woke[-1500:] or '（没有）'}"
              + f"\n\n## 要开的这件活（助手写的命令和任务单）\n{cmd[:2500]}\n\n{task_text[:3000]}")
    def check(o):
        if not isinstance(o, dict) or o.get("verdict") not in ("serve", "extra"):
            return "verdict 只能是 serve 或 extra"
        return ""
    r = judge_model.ask(judge_model.load_config(), "scope_gate",
                        [{"role": "system", "content": JUDGE_SYSTEM}, {"role": "user", "content": prompt}],
                        timeout=JUDGE_TIMEOUT, net_tries=1)
    if check(r):
        raise ValueError(check(r))
    return r["verdict"], str(r.get("quote") or ""), str(r.get("why") or "")


def decide_v2(cmd, lines, cwd=None, bots=None, judge=None):
    """第二版：返回拒绝原因；放行返回 None。lines 是会话记录的行；judge 可换成测试替身（同 ask_judge 签名）。"""
    acts = actions(cmd)
    if not acts:
        return None
    if all(a == "th give" for a in acts) and GOAL.search(cmd):
        return None  # 长程目标的下一步
    text = carried(cmd, cwd)
    what = "、".join(dict.fromkeys(acts))
    if NO_QUOTE.search(text):
        return (f"这条要{what}，但任务单或命令里写着「没有用户原话」：没有用户原话的活不开。" + _ways_v2())
    trig = None
    for line in lines:
        if '"user"' in line and "bothouse sender_id=" in line:
            try:
                d = json.loads(line)
            except ValueError:
                continue
            if d.get("type") == "user":
                trig = header_trigger(_text((d.get("message") or {}).get("content"))) or trig
    if trig is None:
        return None  # 不在桥的会话里（手动开的 claude），不管
    sid = trig[0]
    if sid == "cron" and ROUTINE_ASKS.search(trig[3]):
        return None  # 用户批过的例行流程
    if not trig[2] and other_human(sid, bots):
        return None  # 别的真人当面交办，不归这道闸管
    if trig[2] and quoted(trig[3], text):
        return None  # 用户发话那一轮、带着那句原话：第一版就放，照放（第二版只比第一版松在判得出来路的地方）
    words, woke = user_words(lines)
    if not words:
        return (f"这条要{what}，但这个会话里找不到用户的原话（用户当面说的、交接里的「用户原话」都没有），追不到用户要它。"
                + _ways_v2())
    import time
    t0 = time.time()
    try:
        verdict, quote, why = (judge or ask_judge)(cmd, words, woke, text[len(cmd):])
    except Exception as e:  # 判官调不通、超时：退回第一版判法
        _jlog("error-v1", int((time.time() - t0) * 1000), what, f"{type(e).__name__}: {e}")
        why = decide(cmd, trig, cwd, bots)
        return why and why + "\n（这次是判官没判成、按旧判法拦的；原样再跑一次这条命令会重判。）"
    joined = _norm("\n".join(words))
    if verdict == "serve" and not (len(_norm(quote)) >= 4 and _norm(quote)[:20] in joined):
        verdict, why = "extra", f"判官给的撑腰原话在用户原话里找不到（{quote[:40]}）；" + why
    _jlog(verdict, int((time.time() - t0) * 1000), what, why)
    if verdict == "serve":
        return None
    return (f"这条要{what}，判下来不是用户要的：{why}\n"
            "用户 12-14 定的：「额外发现先记下，不能自动变成下一轮活」。" + _ways_v2())


def _ways_v2():
    return ("\n别开，也别拿去问用户（能判断的自己判断）。只剩两条路：①这件本来就是用户交办那件的一部分：在原来那件里做，"
            "或 `th again <原编号> \"<要补的话>\"` 返工；②记一行待办：`echo \"- <日期> <一句话>\" >> "
            f"{TODO}`。\n真会让用户当天交易出错的，回复里三句话告诉他。")


def check(d):
    """bash-guard 调：要拒返回原因。"""
    if not is_maomao(d.get("cwd")):
        return None
    cmd = (d.get("tool_input") or {}).get("command", "")
    if not actions(cmd):
        return None
    if mode() == "v1":
        return decide(cmd, trigger(d.get("transcript_path")), d.get("cwd"))
    return decide_v2(cmd, _read_lines(d.get("transcript_path")), d.get("cwd"))
