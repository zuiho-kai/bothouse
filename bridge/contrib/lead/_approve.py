#!/usr/bin/env python3
"""th give 前查：用户只回了「都做」「可以」这类批准、批的是我们的提议时，提议原文要整段贴进「用户原话」节，
每条一个编号 [P1] [P2]…，验收标准里每个编号至少一行。缺了就不收。

来源：#3039。12-14 15:41 二号提了几条、龙娘提了几条，用户 16:00 只回「都做，你们分工一下」；二号写派活单时只摘了标题，
验收凭印象写、往小里缩（「互审完就定」成了只统计，龙娘的统一运行时成了「先盘点」），用户 16:11「你们做的和你们刚刚说的
不是一个东西啊」。派活规矩只防了「比原话多」，没防「少」；一句规矩回放两次都没拦住，所以做成程序检查。

用户的话在「用户原话」节里认这两种写法：「用户：「…」」「用户说「…」」（用户和引号之间不超过 12 个字）。
最后一句用户的话去掉 @、批准词和「你们分工一下」这类话后没剩实词，就算「只批准」。
"""
import re

QUOTE_SEC = "用户原话"
ACC_SEC = "验收标准"
TAG = re.compile(r"\[P(\d+)\]")
ITEM = re.compile(r"^\s*(?:[-*•]\s*)?\[P(\d+)\]\s*(.*)$")
_USER_SAID = re.compile(r"用户[^「」\n]{0,12}「([^」]*)」")
_MENTION = re.compile(r"<@!?\d+>|@\S+")
_EXPEDITED = re.compile(
    r"(?:可以|好的?|行|同意|就这么办|都做|照做|ok)[，,。！!\s]*"
    r"(?:快速|尽快|马上|立刻|赶紧|抓紧)(?:去|开始)?(?:做|办|执行|落实|处理|推进)(?:吧|一下)?[。！!\s]*", re.I)
# 只批准时会说的词，和随口带上的分工、语气词
_APPROVE = re.compile(
    r"都做|全做|全都做|都要|都搞|都上|照做|就这么(办|做|定)|按(你|你们)(说|的)(的)?(做|办|来)?|就这样|同意|没问题|可以|行|好的?|嗯+|对|做吧|做|搞吧|搞|上吧|批了?|ok|OK|Ok|okay"
    r"|你们(俩|两个)?(自己)?分工(一下)?|分工(一下)?|你们(自己)?看着办|看着办|一下|吧|啊|呀|呢|哈|了|的|都")
_PUNCT = re.compile(r"[\s，。！？!?,.、~～…：:；;（）()]+")

MIN_ITEM = 20  # 一条提议原文至少这么多字（去空白后）；只贴标题不算整段

HOW = ("用户只回了「{said}」，批的是前面我们的提议：把提议原文整段贴进「用户原话」节，每条一行、编号 [P1] [P2]…"
       "（例：「- [P1] 二号 12-14 15:41：「经验要先过盲测才进技能库。……」」），验收标准里每个编号至少写一行验收（行里带 [P1]）。"
       "要缩小哪条，先问用户，别在派活单里自己缩。")


def section(text, name):
    m = re.search(rf"^#+\s*{re.escape(name)}\s*\n(.*?)(?=^#+\s|\Z)", text, re.S | re.M)
    return m.group(1) if m else ""


def last_user_words(quote_body):
    got = _USER_SAID.findall(quote_body or "")
    return got[-1] if got else None


def approval_only(said):
    if said is None or re.search(r'[?？]', said):
        return False
    rest = _MENTION.sub("", said)
    if _EXPEDITED.fullmatch(rest.strip()):
        return True
    rest = _APPROVE.sub("", rest)
    rest = _PUNCT.sub("", rest)
    return said.strip() != "" and len(rest) == 0


def items(quote_body):
    """[(编号, 原文)]：一条从 [Pn] 那行起，接到下一条 [Pn] 或下一个列表项、空行为止。"""
    out, cur = [], None
    for line in (quote_body or "").splitlines():
        m = ITEM.match(line)
        if m:
            cur = [m.group(1), m.group(2)]
            out.append(cur)
            continue
        if cur is None:
            continue
        if not line.strip() or re.match(r"^\s*[-*•]\s", line) and not line.startswith(("  ", "\t")):
            cur = None
            continue
        cur[1] += "\n" + line
    return [(n, t) for n, t in out]


def norm(t):
    return re.sub(r"[\s*`>「」“”\"']+", "", t or "")


def body_of(item_text):
    """提议条的原文部分：有「…」取引号里的，没有取冒号后的整段。"""
    m = re.search(r"「(.+)」", item_text, re.S)
    if m:
        return m.group(1)
    return re.sub(r"^[^：:]{0,30}[：:]", "", item_text, count=1)


def check(text, said_texts=None):
    """返回不收的原因（空串 = 放行）。said_texts：频道里说过的原文列表，给了就核提议是不是原样照抄。"""
    quote = section(text, QUOTE_SEC)
    said = last_user_words(quote)
    if not approval_only(said):
        return ""
    how = HOW.format(said=(said or "").strip())
    got = items(quote)
    if not got:
        return f"任务文件「用户原话」节没有被批的提议原文。{how}"
    short = [f"[P{n}]" for n, t in got if len(norm(body_of(t))) < MIN_ITEM]
    if short:
        return f"{'、'.join(short)} 太短，像只贴了标题，不是提议原文整段。{how}"
    if said_texts:
        pool = norm("\n".join(said_texts))
        miss = [f"[P{n}]" for n, t in got if norm(body_of(t)) not in pool]
        if miss:
            return (f"{'、'.join(miss)} 在频道原文里找不到一样的话：要原样复制提议原文，不改写、不摘要"
                    f"（去掉空白和 * 号后逐字对）。{how}")
    acc = set(TAG.findall(section(text, ACC_SEC)))
    lack = [f"[P{n}]" for n, _ in got if n not in acc]
    if lack:
        return f"验收标准里没有 {'、'.join(lack)} 的验收行。{how}"
    return ""
