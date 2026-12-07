#!/usr/bin/env python3
"""该自己定还是该问：小模型对照「产品意图卡」和用户最近原话，判断一段草稿（要发给用户的问题，或要交给工作区的交接）。
四选一：self = 按用户定过的话能推出答案，不该问（附答案和依据）；reversible = 要用户批准或动手的事能撤回，该自己做
（用户 2026-11-10：沙盒、测试、能撤回的直接干，真钱、发到外面、删东西、换方向才问）；conflict = 与用户定过的冲突（附哪条和合定案的做法）；
pass = 真是方向/花钱/对外/删除，或与定案无关，放行。
判断前先用草稿里的问题搜 ~/wiki（bin/search.py），命中的定案行一起喂给模型；回复里问「要不要开工/说一声做」这类授权题，
用户最近的话或 wiki 里有「先给方案/先别做/没让你做/等我说做」就直接放行，不调模型（2026-11-02 事故）；
但用户最近一句对开工的表态已是放行（直接做/接着做/做/可以）时不快速放行，交模型按能否撤回判（#2473）。超时、出错、没装 claude 一律 pass，不卡回复、不卡交接。
来源：用户 2026-10-31「这个太笨了……我不想什么事情都要我说，你自己思考」「有没有更好的办法，更智能的办法」——
关键词拦截只认字面、推不出答案，换成带意图卡的模型判断。
调用方：choice-ask-guard.py（Stop，发问出口）、../lead/ws-forward --ask-user（转问用户出口，#2469）、../lead/ws-handoff（交接出口）。

意图卡：本文件同目录 intent-cards.txt 一行一个路径（# 开头是注释，~ 可用）；没有这个文件就只看用户原话。
模型：Haiku（claude -p，无工具、不读设置、不挂 hook）；每次延迟和花费记到 ~/.bothouse/logs/intent-judge.tsv。
命令行：intent_judge.py --file <交接文件>  → 打一行 JSON 结果（pass 时 exit 0，否则 exit 3）。"""
import json, os, re, shutil, subprocess, sys, tempfile, time
from pathlib import Path

HERE = Path(__file__).resolve().parent
CARDS = HERE / "intent-cards.txt"
LOG = Path.home() / ".bothouse" / "logs" / "intent-judge.tsv"
MODEL = os.environ.get("INTENT_JUDGE_MODEL", "haiku")
TIMEOUT = 20  # 秒；Stop hook 总超时 30 秒（settings.json 现值），留余量
# wiki 定案：判断前用草稿里的问题去搜 wiki，命中行一起喂给模型。
# 来源：2026-11-02 判断器只看最近 10 条用户话，漏了 work-process.md:27（10-29「你先给我方案，你先别做」），
# 把橘问「说一声做」判成 self，橘被逼着直接开工，用户「不符合预期，你先别做，我都没让你做」。
SEARCH = Path.home() / "wiki" / "bin" / "search.py"
WIKI_TOP = 6  # 喂给模型的命中行数
# 「要不要开工」这类授权题及「换方向/新路线」：用户定过「先给方案、等我说做」与「换方向才问你」，一律放行（不调模型）
GO_ASK = re.compile(r"说一声[「“\"]?(做|开工|开始|动手)|说[「“\"]?做[」”\"]?[我就]|要不要(开工|开做|动手|开始做|现在做|我去做|我做|交给工作区)"
                    r"|(开不开工|做不做|动不动手)|(要|需要)我(现在)?(去)?(做|开工|动手)(吗|么|？|\?)|等你(一句话|说做|点头|同意|定|定了|选|拍板)"
                    r"|等你.*?(再|才)(开工|做|动手)|新路线.*?(没选|还没选|没定|还没定)|(换|选|定)方向"
                    r"|你点头|批准(后|了)?(我)?(就)?(开工|做|动手)")
WAIT_GO = re.compile(r"先给(我)?方案|先别做|没让你做|没说做|等我说|说[「“\"]?做[」”\"]?(再|才)|别直接做|你先别")
# 用户已放行：最近一句对开工的表态是「直接做/接着做/做/可以」时，授权题不再快速放行，交模型按能否撤回判。
# 来源：12-07 12:25 用户「……你接着优化一项」，橘 12:33 仍写「你说「做」我就交」，被 wiki 里 10-29「先给方案」定案快速放行；
# 用户 13:39「怎么还要我确认，我都说这这个任务直接做」（#2473）。
GO_GIVEN = re.compile(r"直接(做|干|上|改|弄|搞)|(接着|继续)(做|干|弄|搞|改|优化|推进|上)|(你|就)(自己)?(去)?(做|干|上)吧|照(这个|你说的|你的理解)做|那就做"
                      r"|^\s*(做|可以|行|好|干|上|搞|开工|开干|做吧|可以做|去做)\s*[。！!～~]?\s*$", re.M)
SYS_MSG = "系统定时消息，不是用户发的"
LATEST = "（最新，回这条）"
GO_QUERY = "先给方案 先别做 没让你做 等我说做 说做才开工"

SYSTEM = """你是一个判断器。助手（产品经理）准备把一段话发给用户，或把一份交接交给执行者。你判断这里面要用户拍板的事，助手是不是本该自己定。
用户最讨厌两件事：一是拿按他以前的话或常识就能推出答案的事来问他（他说「我不想什么事情都要我说，你自己思考」）；二是做法和他已经定过的事冲突。

判断步骤：
1. 找出草稿里交给用户拍板的问题、选项，或者交接里定下的做法。只是陈述、反问自己、引用别人的话、问队友的，不算。
2. 对照「产品意图卡」「wiki 里用户定过的」和「用户最近的话」：
   - 草稿把问题交给用户，而按卡上的原则、用户原话或明显常识能推出答案 → self（哪怕选项里有一个和定案相反，只要合定案的那个就在选项里，也算 self）。
   - 只有用户原话逐字明确说出答案，且原话与草稿是同一件事时，才能判 conflict；basis 必须写日期并逐字引用那句话。
   - 先按时间顺序核对用户原话：交接「用户原话」里的本轮新话若明确涉及同一件事，优先于更早的 wiki 定案；它可能消除旧冲突，也可能形成新定案。
@@ASK@@   - 卡上没写的事不算冲突：卡只列用户定过的，没列的不等于被否定。
   - 先问一句「这事能不能撤回」（用户 2026-11-10 定：沙盒、测试、能撤回的直接干；真钱、发到外面、删东西、换方向才问他）：要用户批准或动手的事能撤回、出错也能改回（测试目录、隔离环境、本机文件、自己的分支、能重装的设置、能再改的草稿；把测试、工作区误改的桥配置或设置撤回用户原样也算，守则「改桥的 config 要等用户点确认」不管这种撤回）→ reversible，answer 写助手自己怎么做、怎么撤回。往桥配置、设置里加用户没要的新改动（新角色、新连接）不算撤回，照下一条。
   - 卡和原话都推不出来、用户没选过的路线（方向），或要花真钱、发到外面（发帖、发版、给外人发消息）、删掉恢复不了的东西，或只有用户本人能做（扫码、验证码、付款、实物动手）、要用户看成品才能定 → pass。
   - 草稿里没有要用户拍板的事 → pass。
   - 草稿问的是「要不要开工/说一声做我就做/要我做吗」这类授权：用户定过「先给方案，等我说做」，这类只有用户能答 → pass，绝不判 self（不能替用户授权）。例外：下面「程序核对」写了用户最近已放行（直接做、接着做、做、可以），放行的就是草稿问的这件活，之后也没说先别做，就不再问开不开工，按上面「能不能撤回」那条判：能撤回 → reversible；撤不回 → pass（用户 12-07「怎么还要我确认，我都说这这个任务直接做」）。
3. 拿不准就 pass。不要因为问题看起来重要就 pass；看能不能推出来。

只输出一个 JSON 对象，不要别的字：
{"verdict":"self|reversible|conflict|ask|pass",@@KIND@@"question":"被判断的那个问题或做法，一句话","answer":"self/reversible/conflict 的答案；ask/pass 时空","basis":"conflict 时必须写日期并逐字引用用户原话；ask 时列两种读法并说明要先问用户"}"""

# 两种读法怎么判：回复出口（choice-ask-guard）用原来那条，一个字不动；交接出口（ws-handoff）只有方向和花钱才 ask。
# 分开的原因：2026-11-11 把新规则放进共用提示词回放，回复出口对「用户已回过的事又问一遍」从拦变成不拦。
ASK_REPLY = """   - 若存在两种合理读法，或无法从用户原话直接得到答案，输出 ask：列出两种读法，不选择、不推荐「合定案的做法」，要求先问用户并把确认原话补进交接。
"""
ASK_HANDOFF = """   - 若存在两种合理读法，或无法从用户原话直接得到答案：先定 kind。direction = 两种读法通向不同路线，其中一种是用户没选过的方向，或换掉了用户点名的东西（产品、对象、平台、目标）；money = 其中一种读法要花真钱或超预算；其余（技术细节、失败兜底、步骤先后、怎么验收、内部流程、措辞）都是 other。
     只有 direction 和 money 才输出 ask：列出两种读法，不选择、不推荐「合定案的做法」。other 是助手有权自己定的事 → pass（用户定过：只有方向和超预算的钱问他）。
   - 先核对总目标和范围：拿交接的「总目标」「范围」对「用户原话」里用户点名的东西和他同意的那件事。交接把它换成了别的（换产品、换对象、换平台、不做用户同意的那件而做另一件）→ 这是换方向：原话逐字说了就 conflict，否则 ask，kind 都写 direction。这一条优先于下面四种。
   - 下面四种不算「两种读法」，不输出 ask：
     a. 用户的「可以/好/做/行/没问题」是回复助手某一条的（原话里标了「回这条」，或紧跟在助手那条后面）：就是同意助手那条说的事；同一句里后面的话是另外追加的事。
     b. 交接「用户原话」里用户已经回过这个问题，包括「照你的理解做」「为什么还要我回复」这类话：那个问题已经定了，按助手当时说的理解做。它只管被问的那件事，不等于交接里别的改动也获批。
     c. 把方案交给主角色或派活的人看、主角色验收、队友互审：这是团队内部步骤，不是向用户加一道确认。
     d. 写在「我加的」节里并带理由的设定：由另一道检查管，这里不判。
"""
KIND_FIELD = '''"kind":"direction|money|other（这件事属于哪一类；conflict 和 ask 必填）",'''
SYSTEM_REPLY = SYSTEM.replace("@@ASK@@", ASK_REPLY).replace("@@KIND@@", "")
SYSTEM_HANDOFF = SYSTEM.replace("@@ASK@@", ASK_HANDOFF).replace("@@KIND@@", KIND_FIELD)

# ask 只留给这两类（用户定：只有方向和超预算的钱问他）；其余两种读法由助手自己定。
# 来源：2026-11-11 同一份交接被 ask 连拦三次（用户已回过的「可以」、交主角色看方案的内部步骤、写在「我加的」里的兜底），
# 主角色回头去问，用户「为什么还要我回复，你让我决定的，不是跟你理解然后去做的是一样的吗」。
ASK_KINDS = ("direction", "money")


def needs_user(r):
    """ask 是不是真要问用户：只有方向和花钱两类。调用方（ws-handoff）按它决定退回还是放行并记一行。"""
    return r.get("verdict") == "ask" and r.get("kind") in ASK_KINDS


def load_cards():
    out = []
    try:
        lines = CARDS.read_text(encoding="utf-8").splitlines()
    except OSError:
        return ""
    for l in lines:
        l = l.strip()
        if not l or l.startswith("#"):
            continue
        p = Path(os.path.expanduser(l))
        try:
            out.append(f"### {p.stem}\n" + p.read_text(encoding="utf-8"))
        except OSError:
            continue
    return "\n\n".join(out)


def _ask_lines(draft):
    """草稿里像在问的行（问号、要不要、你定……），拿来当检索词；没有就用开头一段。"""
    ls = [l.strip() for l in draft.splitlines() if re.search(r"[？?]|你定|拍板|选哪|要不要|要你做|说一声", l)]
    return (" ".join(ls) or draft)[:400]


def wiki_hits(query, top=WIKI_TOP):
    """search.py 命中行（`路径:行  原文`），只要行、不要页描述；出错返回 []。"""
    try:
        p = subprocess.run([sys.executable, "-I", str(SEARCH), query], capture_output=True, text=True, timeout=5)
    except Exception:
        return []
    return [l.strip().replace(str(Path.home()), "~") for l in p.stdout.splitlines()
            if l.strip() and not l.startswith((" ", "\t"))][:top]


def user_words(u):
    """一条用户消息里用户自己写的字：桥把系统块放前面、用户原话放最后（「（最新，回这条）」之后），
    去掉桥加的括号提示行和引用的助手原话（[replying to …]）；系统定时消息整条不算。"""
    if SYS_MSG in u:
        return ""
    if LATEST in u:
        u = u.rsplit(LATEST, 1)[1]
    if "[replying to " in u or "已在上文）]" in u:  # 引用块可能被截掉开头，按收尾的「]」换行切
        u = u.rsplit("]\n", 1)[-1]
    return "\n".join(l for l in u.splitlines() if not l.lstrip().startswith(("（", "[回复")))


def go_given(user_msgs):
    """用户最近一次对开工的表态：放行（「直接做/接着做/做/可以」）→ (那几个字, 那条用户原话末段)；「先给方案/先别做」或从没表态 → None。
    从新往旧找第一条有表态的；同一条两种都有，看谁在后面（「先别做」在后就不算放行）。
    放行的是不是草稿问的这件活，交模型对着原话判（12-07 14:34 只问「还能提升么」，13:39 的「直接做」管的是另一件）。"""
    for u in reversed(list(user_msgs)):
        w = user_words(u).strip()
        g = list(GO_GIVEN.finditer(w))
        s = list(WAIT_GO.finditer(w))
        if not g and not s:
            continue
        if g and (not s or g[-1].start() > s[-1].start()):
            return g[-1].group(0).strip(), w[-200:]
        return None
    return None


def go_ask_pass(draft, user_msgs):
    """授权题且用户定过「等我说做」，或换方向/新路线用户还没选（用户定「换方向才问你」）→ 放行理由，否则 None。"""
    body = re.sub(r"```.*?```", "", draft, flags=re.S)
    m = GO_ASK.search(body)
    if not m:
        return None
    matched = m.group(0)
    if re.search(r"新路线|换方向|(?:选|定)方向", matched):
        return f"问的是换方向/新路线（「{matched}」），用户 2026-11-10 定「真钱、发到外面、删东西、换方向才问你」：新路线只有用户能选，放行"
    if go_given(user_msgs):
        return None  # 用户最近已放行这件：不快速放行，交模型按能否撤回判（#2473）
    for u in reversed(list(user_msgs)):
        w = WAIT_GO.search(u)
        if w:
            return f"问的是开不开工（「{matched}」），用户本会话说过「{w.group(0)}」：开工只有用户能批，放行"
    # 用户定案页（preferences/）排前面，规则候选、复盘页在后
    for h in sorted(wiki_hits(GO_QUERY, top=10), key=lambda h: "/preferences/" not in h):
        w = WAIT_GO.search(h)
        if w:
            return f"问的是开不开工（「{matched}」），wiki 定案 {h[:160]}：开工只有用户能批，放行"
    return None


def _cc_bin():
    for c in (os.environ.get("CC_BIN"), shutil.which("bothouse"), shutil.which("cc-connect"),
              "/Applications/Bothouse.app/Contents/MacOS/bothouse"):
        if c and os.path.isfile(c) and os.access(c, os.X_OK):
            return c
    return ""


def self_route(text):
    """「要你做的」或请求口气的行让用户放文件、跑命令、改设置 → 退回理由（让它换路），否则 None。
    规则只有一份，在桥里（team-exit-rules.json self_route），经 `bothouse report check --self-route` 调；
    找不到命令、命令太旧（不认这个开关）或出错一律放行。用户 2026-11-10「你自己搞，你忘了我跟你说的事情了么」。"""
    b = _cc_bin()
    if not b or not text.strip():
        return None
    try:
        p = subprocess.run([b, "report", "check", "--self-route", "-"], input=text, capture_output=True, text=True, timeout=10)
    except Exception:
        return None
    if p.returncode != 1:
        return None
    why = [l[2:].strip() for l in p.stdout.splitlines() if l.startswith("- ")]
    return "；".join(why) or None


def _log(kind, verdict, ms, cost, q):
    try:
        LOG.parent.mkdir(parents=True, exist_ok=True)
        with LOG.open("a", encoding="utf-8") as f:
            f.write(f"{time.strftime('%Y-%m-%d %H:%M:%S')}\t{kind}\t{verdict}\t{ms}\t{cost}\t{q[:60]}\n")
    except OSError:
        pass


def _validate_conflict(r, draft, user_msgs):
    """A conflict needs a verbatim citation from current user wording in the handoff or turn."""
    if r["verdict"] != "conflict":
        return r
    quote = re.search(r"[「『\"]([^」』\"]+)[」』\"]", r["basis"])
    original_section = re.search(r"(?ims)^#{1,6}\s*用户原话\s*$([\s\S]*?)(?=^#{1,6}\s|\Z)", draft)
    evidence = "\n".join([*(str(m) for m in user_msgs), original_section.group(1) if original_section else ""])
    if not quote or quote.group(1) not in evidence:
        r.update(verdict="ask", answer="", basis=f"无法在本轮用户原话中逐字核对冲突依据；{r['basis']}")
    return r


def block_reason(r):
    """reversible / conflict 判定拦回时给助手看的话；choice-ask-guard（回复出口）和 ws-forward --ask-user（转问用户出口）共用（#2469）。"""
    if r["verdict"] == "self":
        return (f"这个不用问用户，按他定过的话能推出来：「{r['question']}」→ {r['answer']}（{r['basis'].rstrip('。')}）。"
                "删掉这个问题，照这个答案做完再报结果。要是判断器漏了什么（这事其实要用户拍板），就照常发问，写明为什么推不出来。")
    if r["verdict"] == "reversible":
        return (f"这事能撤回，按用户 11-10 定的规矩自己做，不问用户：「{r['question']}」→ {r['answer']}（{r['basis'].rstrip('。')}）。"
                "沙盒、测试、能撤回的直接干；只有真钱、发到外面、删东西、换方向才问他。删掉这个问题，自己做完再报结果。"
                "要是判断器漏了什么（这步其实撤不回），就照常发问，写明为什么撤不回。")
    return (f"这条和用户定过的冲突：「{r['question']}」违背 {r['basis'].rstrip('。')}。合定案的做法：{r['answer']}。"
            "按定案改，不要拿冲突的选项去问用户；确实要推翻定案，才问用户，并引用那条原话。")


def judge(draft, user_msgs=(), kind="reply", go_ask=True):
    """返回 dict(verdict, question, answer, basis, ms, cost)；出任何错都返回 verdict=pass。
    go_ask=False：不走「开不开工」快速放行。ws-forward --ask-user 用：工作区中途的提问出在用户已经交下来的活里，
    「要你点头」问的是某一步要不要做，不是开不开工（#2469：「改桥配置要你点头」被当授权题直接放行，没过能否撤回）。"""
    t0 = time.time()
    res = {"verdict": "pass", "kind": "", "question": "", "answer": "", "basis": "", "ms": 0, "cost": 0}
    if kind == "reply" and go_ask:
        why = go_ask_pass(draft, user_msgs)
        if why:
            q_name = "换方向/新路线" if ("新路线" in why or "换方向" in why) else "开不开工"
            res.update(question=q_name, basis=why, ms=int((time.time() - t0) * 1000))
            _log(kind, "pass-go", res["ms"], 0, draft.strip()[:60])
            return res
    cards = load_cards()
    hits = wiki_hits(_ask_lines(draft))
    go = go_given(user_msgs) if kind == "reply" else None
    check = (f"\n\n## 程序核对\n用户最近一次对开工的表态是放行「{go[0]}」，之后没说先别做。那条用户原话（末段）：\n{go[1]}\n"
             "先看这句放行的是不是草稿里问的这件活：草稿问的事是这句放行那件活往下做出来的（它的清单、盘点结果、下一步、其中几项）就算同一件，"
             "不要因为数量或措辞没逐字对上就当成另一件；用户在放行之后换了话题、草稿问的是新话题里的事 → 另一件。同一件 → 按能否撤回判；另一件 → 照授权题 pass。" if go else "")
    prompt = (f"## 产品意图卡\n{cards or '（没有）'}\n\n"
              f"## wiki 里用户定过的（按草稿里的问题检索命中，文件:行  原文）\n" + ("\n".join(f"- {h}" for h in hits) or "（没有命中）") +
              f"\n\n## 用户最近的话（旧→新）\n" + ("\n".join(f"- {m}" for m in user_msgs) or "（没有）") + check +
              f"\n\n## 草稿（{'要发给用户的回复' if kind == 'reply' else '要交给执行者的交接'}）\n{draft}")
    try:
        p = subprocess.run(
            ["claude", "-p", "--model", MODEL, "--tools", "", "--setting-sources", "", "--strict-mcp-config",
             "--no-session-persistence", "--system-prompt", SYSTEM_HANDOFF if kind == "handoff" else SYSTEM_REPLY,
             "--output-format", "json"],
            input=prompt, capture_output=True, text=True, timeout=TIMEOUT, cwd=tempfile.gettempdir())
        d = json.loads(p.stdout)
        res["cost"] = round(d.get("total_cost_usd") or 0, 5)
        txt = (d.get("result") or "").strip()
        j = json.loads(txt[txt.find("{"):txt.rfind("}") + 1])
        if j.get("verdict") in ("self", "reversible", "conflict", "ask", "pass"):
            res.update({k: str(j.get(k, "")) for k in ("verdict", "question", "answer", "basis")})
            k = str(j.get("kind", "")).strip().lower()
            res["kind"] = k if k in ASK_KINDS else "other"
            _validate_conflict(res, draft, user_msgs)
    except Exception as e:  # 超时、没装 claude、输出不是 JSON：放行
        res["basis"] = f"判断器出错，放行：{type(e).__name__}"
    res["ms"] = int((time.time() - t0) * 1000)
    _log(kind, res["verdict"], res["ms"], res["cost"], res["question"] or draft.strip()[:60])
    return res


def main(argv):
    if argv[:1] != ["--file"] or len(argv) != 2:
        sys.exit("用法：intent_judge.py --file <交接文件>")
    r = judge(Path(argv[1]).read_text(encoding="utf-8"), kind="handoff")
    print(json.dumps(r, ensure_ascii=False))
    sys.exit(0 if r["verdict"] == "pass" else 3)


if __name__ == "__main__":
    main(sys.argv[1:])
