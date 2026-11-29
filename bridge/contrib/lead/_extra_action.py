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
