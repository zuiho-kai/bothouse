"""往下传话前拦住用户原话里没有的「要代价的动作」（#2167）。

起因：11-30 Muse 那件活，用户和 zzzx0757 说的是「搞一个 muse 工作流」「跑通就行」，主角色派活写成「5 个号并发出图出视频」、
答工作区提问定了「5 个号全挂」、转用户「别登录了」时又补「跑出成品，真出图、真出视频、接成样片」，工作区照着一直登号、耗额度。
用户：「再思考一下，根因，更通用的」「可以先试一下」。根因是流程只拦做少、不拦做多：主角色补的话标了「只作参考」，
但没有哪一步拿它对用户原话。

认法：主角色（或工作区开工复述）写的话里，出现下面某一类要代价的动作（花钱、耗额度、动账号、出成品、批量），
而用户原话里同一类的说法一个都没有，就拦下。前面带否定（不再、停、别）的、引号里引的话不算在下指令，不查。
用户后来点了头：原话里有那句就带 --user-said "<用户原话片段>"，片段要真在原话里才放行。拿不准不算，宁可漏。
"""
import re

# 每类：(名字, 认这类动作的说法)。用户原话里出现同一类任何一个说法，这类就有撑腰。
KINDS = [
    ("出图", r"出图|生图|生成图|生成图片|画图|文生图|图生图"),
    ("出视频", r"出视频|生视频|生成视频|出片|跑视频|视频生成|图生视频|文生视频"),
    ("出成品", r"[出做跑造]成品|成品[片视]|样片|成片|拼片|接成|拼成|剪成"),  # 光说「成品」不算：卖号单里的「成品账号」被当成用户要成品（#2167 实测）
    ("登号", r"登号|登录|登上|登进|登好|换绑|注册|开号|建号"),
    ("批量", r"全挂|全登|全部登|全部挂|挂上|批量|并发|并行|每个号|所有号|几个号一起|多个号|多号"),
    ("花钱", r"充值|付费|付款|购买|下单|订阅|开通|领赠金|领取赠金|开机|开实例|开服务器|开台|租机|开 ?GPU|预付"),
]
_RE = [(name, re.compile(pat)) for name, pat in KINDS]
# 前面带否定：是在叫停或划边界，不是加动作
NEG = re.compile(r"(?:不|别|没|停|停下|停止|不再|不要|不用|先不|先别|暂停|免得|不另外|不额外|不必)[^，。；、\n]{0,6}$")
NEG_ANY = re.compile(r"不|别|没|停|暂停|免得")
QUOTED = re.compile(r"「[^」]*」|“[^”]*”|\"[^\"]*\"|『[^』]*』")


def _norm(t):
    return re.sub(r"\s+", "", t or "")


def kinds_in(text, user=False):
    """text 里在下指令的动作类 → {类名: 第一处说法}。主角色的话：引号里的、同一小句前面带否定的不算。
    用户原话（user）：引号里的也算；整句（到句号、换行）里前面有否定的不算撑腰——「别登录了……登个登录之后你干屁」是在骂，不是让登。"""
    body = (text or "") if user else QUOTED.sub(" ", text or "")
    out = {}
    for name, rx in _RE:
        for m in rx.finditer(body):
            pre = body[max(0, m.start() - 12):m.start()]
            if user:
                pre = re.split(r"[。！？!?\n]", body[:m.start()])[-1]
                if NEG_ANY.search(pre):
                    continue
            elif NEG.search(pre):
                continue
            out.setdefault(name, m.group(0))
            break
    return out


def extra(text, user_text, ok=()):
    """text 比用户原话多出来的动作类 [(类名, 说法)]。user_text 是用户说过的全部原话；ok 是 --user-said 片段（已核在原话里）。"""
    said = (user_text or "") + "\n" + "\n".join(ok)
    have = set(kinds_in(said, user=True))  # 用户叫停的（「别登录了」）不算撑腰
    return [(k, w) for k, w in kinds_in(text).items() if k not in have]


def said_ok(frags, user_text):
    """--user-said 片段里不在用户原话里的（有就不放行）。"""
    u = _norm(user_text)
    return [f for f in frags if _norm(f) and _norm(f) not in u]


def message(hits, who="这段话"):
    words = "、".join(f"「{w}」（{k}）" for k, w in hits)
    return (f"{who}里有用户原话没说过的动作：{words}。这类动作要花钱、耗额度、动账号或出成品，按原话最小的意思做，"
            f"不替用户补。删掉再发；确实要做就先问用户（工作区用 ws-up --ask，主角色用 ws-forward --ask-user）；"
            f"用户已经点过头的，带 --user-said \"<他那句原话>\" 再发。")


def take_user_said(argv):
    """argv 里的 --user-said <片段>（可重复）拿出来 → (其余 argv, [片段])。"""
    rest, ok, i = [], [], 0
    while i < len(argv):
        if argv[i] == "--user-said" and i + 1 < len(argv):
            ok.append(argv[i + 1])
            i += 2
            continue
        rest.append(argv[i])
        i += 1
    return rest, ok


def lead_text(notes):
    """交接里主角色自己写的部分：标题含「原话」的节（用户原话、讨论原文）之外的行。"""
    out, skip = [], False
    for ln in (notes or "").splitlines():
        if ln.lstrip().startswith("#"):
            skip = "原话" in ln
            continue
        if not skip:
            out.append(ln)
    return "\n".join(out)


def user_text_of(path):
    """这件活用户说过的全部原话（讨论原文 + 交接用户原话节），拼成一段。"""
    import _source
    try:
        return "\n".join(t for _, t in _source.user_words(path))
    except Exception:  # noqa: BLE001  读不到原话就不拦
        return None


AUTO_NAME = "handoff-auto-"  # 一句话交活时程序写的交接文件名（ws-handoff auto_notes）


def own_text(path):
    """只属于这件活的用户原话：交接「用户原话」节里主角色为这件活引的话。讨论原文是整个频道的，别的活说过的词也在里面，不算。
    一句话交活的那节是程序把近三小时整个频道的话附进去的，分不清哪句是这件的，返回空（登号、花钱就先问）。"""
    import os
    import _handoff_rules, _source
    if os.path.basename(path).startswith(AUTO_NAME):
        return ""
    with open(path, encoding="utf-8") as fh:
        lines = fh.read().splitlines()
    lead = _handoff_rules.load().get("lead", "")
    return "\n".join(ln for seg in _handoff_rules._sections(lines, _source._QUOTE_SEC, lead) for ln in seg[1:])


def check(text, path, ok=(), who="这段话"):
    """拦就返回报错文字，放行返回 None。读不到用户原话（旧交接）不拦。"""
    user = user_text_of(path)
    if not user:
        return None
    bad = said_ok(ok, user)
    if bad:
        return f"--user-said 的这几句不在用户原话里：{'；'.join(bad)}。只能引用户真说过的话。"
    hits = extra(text, user, ok)
    return message(hits, who) if hits else None


# ---- 首次交活（ws-handoff）：不退回，在命中的地方标记 ----
# 主角色的话（ORDER）只认下指令：提到名词多是背景或功能名，不等于要做。用户原话（ASK）往宽里认：动词和名词之间常隔着修饰语。
# 范围由用户原话管，主角色的话只作参考，所以没对上的只标给工作区看，不退回（退回只会让人改词，改了词照样能多做）。
# 登号、花钱做了收不回来，在开工提示里要求先问到答复。ws-forward、ws-up --kickoff、--resume 走上面的 check。

_N = r"(?:[一两二三四五六七八九十几]|\d+)"
_C = r"[^，。；、！？!?\n]"  # 同一小句
_NOUN = r"(?!态|页|失败|日志|状态|方式|接口|框|口|入口|流程|限制|防|环境|/|、|和|与)"  # 「登录页」「登录/注册」说的是功能
_TOOL = r"(?!接口|服务|技能|守则|体系|任务|分工|模型|共享)"  # 「生图接口」「生视频服务」说的是工具
_DO = rf"(?:真实?|实际|实测|再|先|去|来|直接|接着|开始|重新|并发|并行|批量|(?<!调)用(?!户){_C}{{0,10}}?)\s*"
# 主角色的话：每类下指令的说法
ORDER = [
    ("出图", rf"{_DO}(?:出|生|跑|生成)图{_TOOL}|(?:出|生成?|跑|画)\s*{_N}\s*[张组套]{_C}{{0,6}}图"),
    ("出视频", rf"{_DO}(?:出|生|跑|生成)视频{_TOOL}|{_DO}出片|(?:出|生成?|跑|做)\s*{_N}\s*[条段个]{_C}{{0,8}}视频"),
    ("出成品", rf"[出做跑造]成品(?!账)|(?:[出接剪做跑合拼]){_C}{{0,6}}(?:样片|成片)|(?:接|剪|拼)成(?:片|视频|{_N}[条段])|拼片"),
    ("登号", rf"登号|(?<!公)开号|建号|换绑|(?:开|注册|登录?)\s*{_N}\s*个{_C}{{0,3}}号"
             rf"|号{_C}{{0,6}}(?<![已未掉])(?:登录|登上|登好|登进){_NOUN}|(?:去|先|重新|自动|帮{_C}{{0,3}})登录{_NOUN}"
             rf"|(?<![已未掉])登录{_NOUN}{_C}{{0,4}}号|(?<!未)注册{_NOUN}{_C}{{0,4}}号"),
    ("批量", rf"全(?:部)?登|号{_C}{{0,8}}全挂|全挂上|全部挂|挂上{_C}{{0,6}}号"
             rf"|(?:每个|所有|多个?|{_N}\s*个){_C}{{0,3}}号{_C}{{0,4}}(?:一起|同时|并发|并行|挂|登|跑)"
             rf"|(?:并发|并行|批量)\s*(?:出图|出视频|生图|生视频|生成{_C}{{0,4}}(?:图|视频)|出片|登|注册|开号|抽卡)"),
    ("花钱", rf"(?:去|先|再|直接|自动|帮{_C}{{0,4}})(?:购买|下单|付款|充值|付费|订阅|开通)|给{_C}{{0,8}}充值|充值\s*\d"
             rf"|付费(?:开|买|订|跑|调用)|领取?赠金|(?:买|续|开通){_C}{{0,6}}(?:订阅|会员|套餐)"
             rf"|(?:开|租)\s*{_N}\s*台|租机|开实例|(?<!公)开服务器|开 ?GPU|预付"),
]
_MAKE = r"(?:生成|制作|做|剪|拍|搞|弄|整|出|来|画)"
# 要一条视频：首帧图、片段、成片都算要了。「生图或者生视频」「视频分组」这种提到名词的不算
_FILM = (rf"{_MAKE}[^，。；！？!?\n]{{0,20}}?(?<!生)(?:视频|短片|短剧|片子|样片)(?!分组|模型|渠道|接口|任务|价格|号|类)"
         r"|抽卡|重抽|补拍|复刻|视频[^。！？!?\n]{0,12}换成")
# 用户原话：每类算要求过的说法
ASK = [
    ("出图", rf"出图|生图|生成图|画图|文生图|图生图|{_MAKE}[^，。；！？!?\n]{{0,20}}?(?:照片|图片|海报|封面|头像|三视图|首图|配图|张图|套图)|" + _FILM),
    ("出视频", r"出视频|生视频|生成视频|出片|跑视频|视频生成|图生视频|文生视频|" + _FILM),
    ("出成品", r"[出做跑造]成品|成品[片视]|样片|成片|拼片|接成|拼成|剪成|" + _FILM),  # 光说「成品」不算：可能是商品名的一部分
    ("登号", r"登号|登录|登上|登进|登好|换绑|注册|开号|建号|登[^，。；！？!?\n]{0,6}号|换账?号"),
    ("批量", rf"全挂|全登|全部登|全部挂|挂上|批量|并发|并行|每个号|所有号|多个?号|{_N}\s*个[^，。；！？!?\n]{{0,4}}号|一起跑|同时"),
    ("花钱", rf"充值|付费|付款|购买|下单|订阅|开通|赠金|开机|开实例|开服务器|开台|租机|开 ?GPU|预付|充[点个\d]|买[个一下点\d]|{_MAKE}?租{_N}?台"),
]
# --user-said 片段说的是不是这一类的事：他引的那句本身就是点头，认到话题即可
TOPIC = {"出图": r"图|照片|封面|海报|头像|视频|片|镜", "出视频": r"视频|片|镜|集", "出成品": r"视频|片|镜|集|成品",
         "登号": r"登|号", "批量": r"号|并发|并行|批量|一起|同时|全", "花钱": r"钱|元|块|毛|买|充|订阅|付|租|开通"}
_ORDER = [(n, re.compile(p)) for n, p in ORDER]
_ASK = [(n, re.compile(p)) for n, p in ASK]
# 前面带否定：是在叫停或划边界，不是加动作
_NO = r"(?:不(?!错|够)|别(?!的)|没(?!问题|事)|停|暂停|免得|严禁|禁止|避免|无需|勿)"
_ORDER_NEG = re.compile(rf"{_NO}[^，。；、\n]{{0,6}}$")
USER_NEG = re.compile(rf"{_NO}[^，。；、\s]{{0,6}}$")
_OFF = re.compile(r"(?:不做|不改|不碰|严禁|禁止)(?:[:：]|[^，。；\n]{0,3})[^。；\n]*$")  # 「不做：改代码、push、去付费」整句都是边界
_PLAN = re.compile(r"方案|研究|调研|能自动化|自动化吗")  # 只让研究的句子不算要成片
_CITED = re.compile(r"「[^」]*」|“[^”]*”|\"[^\"\n]*\"|『[^』]*』|`[^`\n]*`")


def orders_in(text):
    """主角色的话里在下指令的动作类 → {类名: 第一处说法}。"""
    body, out = _CITED.sub(" ", text or ""), {}
    for name, rx in _ORDER:
        for m in rx.finditer(body):
            pre = re.split(r"[。；\n]", body[:m.start()])[-1]
            if _ORDER_NEG.search(pre) or _OFF.search(pre):
                continue
            out[name] = m.group(0)
            break
    return out


def asked_in(text):
    """用户原话里要求过的动作类。逐句看：同一句里这一类被叫停过（前半句叫停、后半句又提到）的整句不算。"""
    out = set()
    for sent in re.split(r"[。！？!?\n]", text or ""):
        film = re.compile(_FILM)
        for name, rx in _ASK:
            hits = list(rx.finditer(sent))
            if _PLAN.search(sent):
                hits = [m for m in hits if not film.fullmatch(m.group(0))]
            if hits and not any(USER_NEG.search(sent[:m.start()]) for m in hits):
                out.add(name)
    return out


def _said_kinds(frag):
    """--user-said 片段点头的动作类：按小句看，带否定的小句不算。"""
    return {k for k, pat in TOPIC.items() for c in re.split(r"[，。；！？!?\s]", frag)
            if re.search(pat, c) and not re.search(_NO, c)}


ASK_FIRST = ("登号", "花钱")  # 动账号、真花钱：做了收不回来，先问到答复再动手
MARK = "【原话没对上："
_MARKED = re.compile(re.escape(MARK) + r"「([^」]*)」（([^）]*)）")
_PROGRAM = re.compile(r"原话|程序|交回骨架|转交结果")  # 这些节不是主角色交活时写的


def _mark(word, kind):
    what = "先 ws-up --ask 问到答复再动手" if kind in ASK_FIRST else "原话没要就不做，拿不准先 ws-up --ask"
    return f"{MARK}「{word}」（{kind}），{what}】"


def mark_notes(path, task, said=()):
    """在交接里主角色写的行尾标出原话没对上的动作，活名里的另列一节。返回 --user-said 里不在原话中的片段（不算数，不拦）。
    登号、花钱只认这件活自己的原话（own_text）和 --user-said。读不到用户原话就不标。"""
    user = user_text_of(path)
    if not user:
        return []
    bad = said_ok(said, user)
    nod = set().union(*(_said_kinds(f) for f in said if f not in bad))
    mine = asked_in(own_text(path))  # 登号、花钱只认这件活自己的原话；别的类照整段讨论认
    have = nod | {k for k in asked_in(user) if k not in ASK_FIRST or k in mine}

    def marks(text):
        return "".join(_mark(w, k) for k, w in orders_in(text).items() if k not in have)

    with open(path, encoding="utf-8") as fh:
        lines = [ln for ln in fh.read().splitlines()]
    skip = fenced = False
    for i, ln in enumerate(lines):
        if ln.lstrip().startswith("```"):
            fenced = not fenced
        elif not fenced and ln.lstrip().startswith("#"):
            skip = bool(_PROGRAM.search(ln))
        elif not skip and not fenced and MARK not in ln:
            lines[i] = ln + marks(ln)
    in_task = marks(task)
    if in_task:
        lines += ["", "## 活名里原话没对上的（程序标）", "", in_task]
    with open(path, "w", encoding="utf-8") as fh:
        fh.write("\n".join(lines) + "\n")
    return bad


def kickoff_line(note):
    """开工提示里的一句：交接里标了什么；登号、花钱写明先问。没标返回空串。"""
    got = list(dict.fromkeys(_MARKED.findall(note)))
    if not got:
        return ""
    names = lambda rows: "、".join(f"「{w}」（{k}）" for w, k in rows)
    first = [r for r in got if r[1] in ASK_FIRST]
    rest = [r for r in got if r[1] not in ASK_FIRST]
    return ((f"交接里这些动作用户原话没说过，动账号或花钱，先 ws-up --ask 问到答复再动手：{names(first)}。" if first else "")
            + (f"交接里这些动作用户原话没对上，原话没要就不做，拿不准先 ws-up --ask：{names(rest)}。" if rest else ""))
