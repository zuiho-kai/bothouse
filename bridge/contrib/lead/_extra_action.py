"""往下传话前，对用户原话里没有的「要代价的动作」做退回或标记。

主角色补的话只作参考，但工作区会照着做：原话没要的登号、花钱、出成品会一路做下去。

认法：主角色（或工作区开工复述）写的话里，出现下面某一类要代价的动作（花钱、耗额度、动账号、出成品、批量），
而用户原话里同一类的说法一个都没有，就是原话外的动作。前面带否定（不再、停、别）的、引号里引的话不算在下指令，不查。
用户后来点了头：原话里有那句就带 --user-said "<用户原话片段>"，片段要真在原话里才放行。拿不准不算，宁可漏。

退回还是标记（#2415）：只有账号（登号）和花费两类退回，这两类撤不回、要真钱；其余（出图、出视频、出成品、批量）
只在 stderr 记一条标记就放行——名词匹配误伤太多，退回会把授权过的正常转述也挡掉。
"""
import re
import sys

# 每类：(名字, 认这类动作的说法)。用户原话里出现同一类任何一个说法，这类就有撑腰。
KINDS = [
    ("出图", r"出图|生图|生成图|生成图片|画图|文生图|图生图"),
    ("出视频", r"出视频|生视频|生成视频|出片|跑视频|视频生成|图生视频|文生视频"),
    ("出成品", r"[出做跑造]成品|成品[片视]|样片|成片|拼片|接成|拼成|剪成"),  # 光说「成品」不算：可能是商品名的一部分
    ("登号", r"登号|登录|登上|登进|登好|换绑|注册|开号|建号"),
    ("批量", r"全挂|全登|全部登|全部挂|挂上|批量|并发|并行|每个号|所有号|几个号一起|多个号|多号"),
    ("花钱", r"充值|付费|付款|购买|下单|订阅|开通|领赠金|领取赠金|开机|开实例|开服务器|开台|租机|开 ?GPU|预付"),
]
_RE = [(name, re.compile(pat)) for name, pat in KINDS]
# 只有这两类退回：账号动了撤不回，钱花了退不回来。其余动作只标记（#2415）。
BLOCK = ("登号", "花钱")
# 前面带否定或禁止：是在叫停、禁止或划定不执行的边界，不是加动作
_NEG_START = re.compile(
    r"(?:不另外|不额外|不再|不要|不用|不必|先不|先别|停止|停下|暂停|免得"
    r"|禁止|严禁|不得|切勿|勿|不可|不能|不许|不准|无需|无须|避免|防止|杜绝|免于|并非|并未"
    r"|不(?!仅|但|只|止|光|得不|妨|惜|管|论|如|错|少|够)"
    r"|别(?!的|人|处|说)"
    r"|没(?!关系|事|错|啥)"
    r"|未(?!来|必)"
    r"|停)"
)
_NEG_STRONG = re.compile(
    r"^(?:禁止|严禁|不得|切勿|勿|不可|不能|不许|不准|避免|防止|杜绝|免于|不要|不用|不必|无需|无须|不再|先别|先不)$"
)
_STRONG_BREAK = re.compile(r"(?:而是|反而|改为|改成|还是要去|照样去|然后|接着|随后)")
_WEAK_BREAK = re.compile(
    r"(?:就|才|便|然后|接着|随后|反而|而是|改为|改成|照样|照常|继续|还是|依然|仍|再去|(?<=.)(?:直接|先|去(?!除|掉)))"
)
_LINE_NEG_HDR = re.compile(r"^\s*(?:[-*•]\s*)?(?:不做|不改|禁止|严禁|不得|切勿|勿|不可|不能|避免|不跑|不执行)\s*[：:]")
_NEG_HDR_BREAK = re.compile(
    r"(?:而是|反而|改为|改成|还是要去|照样去|照常|然后|接着|随后|之后|以后|再去)"
    r"|[，,；;]\s*(?:但是?|却|可是|不过|然而|立即|马上|直接|赶紧|还要|也要|再去?|去(?!除|掉))"
)
_POST_NEG = re.compile(
    r"^[^，,。；;！？!?\n：:]{0,8}?(?:不(?:启用|调用|执行|运行|触发|重跑|操作|使用|开通|测试|做|跑)|禁止|禁用|严禁|不得|跳过|免去|取消)"
)
_POST_NEG_PIVOT = re.compile(r"再|后|并|就|然后")

# 只读审稿/核查/调研语境：只放明确的不执行动词，避免把「说明/报告」等名词误当引导动词
_RO_VERB = re.compile(
    r"(?:只读(?:审[阅查稿]?|核[对查]?|检[查验]?|看)?"
    r"|审[阅查稿核]|复[审查核]|核[对查验]|检[查验]|查[看找阅询]|调[研查]|排[查错]|分[析剖]|评[估审]|诊[断]?|定位"
    r"|盘点|梳理|对照|对比|比对|阅读|读[取过]?|列[出举]|统计|回顾|复盘"
    r"|确认(?:是否|有无|有没有))"
)
_RO_DIAG_VERB = re.compile(r"^(?:排[查错]|分[析剖]|诊[断]?|复盘)$")
_RO_HDR = re.compile(
    r"^\s*(?:[-*•]\s*)?(?:只读)?(?:审[阅查稿核]|复[审查核]|核[对查验]|检[查验]|调[研查]|排[查错]|分[析剖])[^：:\n]{0,8}[：:]"
)
_RO_BREAK = re.compile(
    r"(?:完|好|过|毕|后|之后|以后)\s*(?:再|就|去|直接|顺便|并|开始|马上|立刻)"
    r"|(?:之后|以后)(?!的)"
    r"|(?<![以之最])后(?!的|面|边|续|果|台|端|门|备|期|置|缀|半|者|方|移|退|撤|悔)"
    r"|然后|接着|随后"
    r"|(?:再|顺便)\s*(?:去|直接|实际|真|动手|执行|运行|跑|调用|触发|发起|操作|更新|修改|更改|调整|开通|登录|登号|充值|付费|付款|购买|下单|出图|出视频|生图|生视频|出成品|成片|样片)"
    r"|(?:立即|马上|直接|赶紧|去(?!除|掉))"
    r"|(?:改为|改成|变成|还要|也要|并(?!发|行|非|列|入|购|存))"
)
_EXEC_VERB = re.compile(
    r"(?:执行|运行|跑通|跑一遍|跑|调用|触发|请求|发起|操作|实施|启用|开启|打开|点击|测试|实测|压测|试跑|真跑|真去|实际|进行|完成|接成|拼成|剪成|去做|去(?!除|掉)"
    r"|(?<![已未无没被所])(?:更新|更改|调整|编辑|新增|添加|补充|写入|重写|覆盖|删除|删掉|移除|清理|清除|关闭|禁用|停用|重跑|重做|重启|部署|发布|推送|提交|上线)(?!(?:的|记录|日志|历史|说明|列表|清单|摘要|详情|情况|范围|时间|频率|方式|原因))"
    r"|(?<![已未无没被所])(?:修改|改动|变更)(?=[\u4e00-\u9fffA-Za-z0-9_]{0,6}(?:配置|设置|参数|字段|开关|规则|逻辑|代码|源码|实现|函数|方法|接口|端点|路由|页面|页|弹窗|表单|按钮|组件|功能|模块|状态|数据|内容))"
    r"|(?<![已未无没被所])设置(?=[\u4e00-\u9fffA-Za-z0-9_]{0,4}(?:参数|值|价格|金额|比例|系数|上限|阈值|额度)))"
)
_STATIC_NOUN_TAIL = (
    r"配置|参数|字段|开关|规则|逻辑|代码|源码|实现|函数|方法|接口|端点|路由|页面|页|弹窗|表单|按钮|组件|卡片|样式|文案|提示"
    r"|边界|限制|上限|策略|机制|流程|状态|态|记录|日志|列表|目录|文档|说明|校验|检查|保护|拦截|门禁"
    r"|问题|缺陷|bug|异常|报错|告警|功能|模块|能力|权限|选项|条件|方案|设计"
    r"|原因|故障|错误|失误|超时|失败|卡顿|阻塞|冲突|漏拦|误拦|回归|情况|结果|过程|现象|细节|详情|表现"
    r"|链路|路径|环节|步骤|历史|摘要|清单|报告|统计|数据|信息|内容|来源|依据|时机|场景|范围|渠道|入口|位置|方式|时间|频率|明细|凭证|流水|耗时|跳转|重定向|鉴权|回调|成本|金额|余额|费用|价格"
)
_STATIC_NOUN = re.compile(
    r"^(?:(?:(?!(?:把|将|去(?!除|掉)|来|用|拿|从|往|向|对|给|让|叫|使|改|写|删|跑|做|发|出|生|画|登|充|付|买|开(?!关|发|放)|领|租|测|试"
    r"|更新(?!(?:的|记录|日志|历史|说明|列表|清单|摘要|详情|情况|范围|时间|频率|方式|原因))|更改(?!(?:的|记录|日志|历史|说明|列表|清单|摘要|详情|情况))|调整(?!(?:的|记录|日志|历史|说明|列表|清单|摘要|详情|情况))|编辑(?!的)|新增(?!的)|添加(?!的)|补充(?!的)|写入(?!的)|重写(?!的)|覆盖(?!的)"
    r"|删除|删掉|移除|清理(?!逻辑|策略|规则)|清除|关闭|禁用|停用|启用|开启|重跑|重做|重启|部署|发布|推送(?!逻辑|规则)|提交|上线"
    r"|修改(?!(?:的|记录|日志|历史|说明|列表|清单|摘要|详情))|改动(?!(?:的|记录|日志|历史|说明|列表|清单|摘要|详情))|变更(?!(?:的|记录|日志|历史|说明|列表|清单|摘要|详情))"
    r"|设置(?=[\u4e00-\u9fffA-Za-z0-9_]{0,4}(?:参数|值|价格|金额|比例|系数|上限|阈值|额度))"
    r"))[\u4e00-\u9fffA-Za-z0-9_、和与及/的]){0,12}?"
    rf"(?:{_STATIC_NOUN_TAIL}"
    r"|设置(?=$|[\s，,。；;！？!?\n：:、和与及或的]|(?:项|页面|页|弹窗|表单|按钮|开关|入口|权限|规则|逻辑|代码|边界|上限|字段|说明|文档|问题|缺陷|bug|异常|报错|告警|位置|在哪))"
    r"|(?:改动|修改|变更)(?=$|[\s，,。；;！？!?\n：:、和与及或的]|(?:记录|日志|历史|说明|列表|清单|摘要|详情|情况|范围))))"
)
_RO_QUESTION = re.compile(r"(?:是否|有无|有没有|能否|可否|要不要|需不需要|会不会|是不是|应不应该|为什么|为何|如何|怎么|怎样)[\u4e00-\u9fffA-Za-z0-9_]{0,6}$")
_RO_QUESTION_POST = re.compile(
    r"^[\u4e00-\u9fffA-Za-z0-9_]{0,6}(?:是否|有无|有没有|能否|可否|能不能|可不可以|要不要|需不需要|会不会|是不是|应不应该|为什么|为何|如何|怎么|怎样|何时|什么时候|哪[里儿个])"
)
_OPEN_ACTION_OBJ = re.compile(r"^(?:功能|能力|权限|选项|模块)(?=$|[\s，,。；;！？!?\n：:、和与及或])")
_QUESTION_MOD = re.compile(r"(?:是否|有无|有没有|能否|可否|要不要|需不需要|已|未)(?:需要|要|能|可|会|应该|应当|已经|曾)?$")
_POST_BREAK = re.compile(
    r"^(?:(?:之后|以后)(?!的)"
    r"|后(?!的|面|边|续|果|台|端|门|备|期|置|缀|半|者|方|移|退|撤|悔)"
    r"|然后|接着|随后|再去?|去(?!除|掉)"
    r"|并(?!发|行|非|列|入|购|存)"
    r"|改为|改成|变成|立即|马上|直接|赶紧|还要|也要)"
)
# 时序与顺承分句边界：避免疑问谓语或静态「的…」修饰吞掉其后（如「后／之后」）的独立执行动作
_POST_SEG_SPLIT = re.compile(
    r"(?:(?:之后|以后)(?!的)"
    r"|(?<![以之最])后(?!的|面|边|续|果|台|端|门|备|期|置|缀|半|者|方|移|退|撤|悔)"
    r"|并(?!发|行|非|列|入|购|存)|然后|接着|随后|再去?|顺便"
    r"|(?<=[完好过毕])(?:就|开始))"
)
_SEG_QUESTION = re.compile(
    r"^[\u4e00-\u9fffA-Za-z0-9_]{0,4}?(?:是否|有无|有没有|能否|可否|能不能|可不可以|要不要|需不需要|会不会|是不是|应不应该|为什么|为何|如何|怎么|怎样|何时|什么时候|哪[里儿个])"
)
_SEG_QUESTION_BREAK = re.compile(r"(?:立即|马上|直接|赶紧|改为|改成|而是|反而|就去)")
_SEG_NOMINAL_DE = re.compile(
    rf"^的(?:[\u4e00-\u9fffA-Za-z0-9_、和与及/]{{0,20}}?(?:{_STATIC_NOUN_TAIL}|脚本|事件|效果|更新|修改|改动|变更))$"
)
_SEG_NOMINAL_FORBID = re.compile(r"(?:立即|马上|直接|赶紧|实际|跑一遍|去(?!除|掉))")
NEG_ANY = re.compile(r"不|别|没|停|暂停|免得")
QUOTED = re.compile(r"「[^」]*」|“[^”]*”|\"[^\"]*\"|『[^』]*』")
# 举例（「比如生成图片视频、登号」）和描述规则的小句（「…会被拦」）是在讲规矩，不是要做的动作（#2167 交回
# 里「多出来的动作（比如生成图片视频、登号、批量、花钱）会被拦」被当成要出视频、登号）。只用于主角色/工作区的话。
EXAMPLE = re.compile(r"(?:比如|例如|譬如|诸如|像是)[^）)，,。；;\n]*")
RULE_DESC = re.compile(r"[^，,。；;\n]*(?:会被拦|被拦下|被拦住|会拦|拦下来|会被退回)[^，,。；;\n]*")


def _strip_mentions(text):
    """去掉引号里的、举例和描述规则的小句，剩下的才是在下指令。先去举例再去规则小句：例子常在括号里横跨逗号。"""
    s = QUOTED.sub(" ", text or "")
    s = EXAMPLE.sub(" ", s)
    return RULE_DESC.sub(" ", s)


def _norm(t):
    return re.sub(r"\s+", "", t or "")


def _is_negated(pre, post, sent_pre):
    """当前小句或句首否定标题存在覆盖到命中词的否定/禁止约束时返回 True。"""
    hdr = _LINE_NEG_HDR.match(sent_pre)
    if hdr and not _NEG_HDR_BREAK.search(sent_pre[hdr.end():]):
        return True
    last = None
    for last in _NEG_START.finditer(pre):
        pass
    if last:
        between = pre[last.end():]
        brk = _STRONG_BREAK if _NEG_STRONG.match(last.group(0)) else _WEAK_BREAK
        if not brk.search(between):
            return True
    pm = _POST_NEG.match(post)
    if pm and not _POST_NEG_PIVOT.search(pm.group(0)):
        return True
    return False


def _has_action_exec(text, question_pre=False):
    """检查后缀片段是否包含独立执行动作，排除疑问谓语与「的…」静态名词修饰。"""
    for idx, seg in enumerate(_POST_SEG_SPLIT.split(text)):
        if not seg:
            continue
        if not _SEG_QUESTION_BREAK.search(seg):
            if (question_pre and idx == 0) or _SEG_QUESTION.match(seg):
                continue
            if _SEG_NOMINAL_DE.match(seg) and not _SEG_NOMINAL_FORBID.search(seg):
                continue
        if _EXEC_VERB.search(seg):
            return True
    return False


def _is_readonly_mention(hit_text, pre, post, sent_pre):
    """命中词仅在只读审稿/核查语境中作为静态或排查对象、名词修饰或诊断疑问出现时返回 True。"""
    if hit_text == "开通" and _OPEN_ACTION_OBJ.match(post) and not _QUESTION_MOD.search(pre):
        return False
    if _POST_BREAK.match(post):
        return False
    sm = _STATIC_NOUN.match(post)
    ro_question_pre = bool(_RO_QUESTION.search(pre))
    ro_question = ro_question_pre or bool(_RO_QUESTION_POST.match(post))
    tail = post[sm.end():] if sm else post
    if _has_action_exec(tail, question_pre=ro_question_pre):
        return False
    ro_hdr = _RO_HDR.match(sent_pre)
    if (sm or ro_question) and ro_hdr and not _RO_BREAK.search(sent_pre[ro_hdr.end():]) and not _EXEC_VERB.search(pre):
        return True
    last = None
    for last in _RO_VERB.finditer(pre):
        pass
    if last:
        between = pre[last.end():]
        if not _RO_BREAK.search(between) and not _EXEC_VERB.search(between):
            if sm or ro_question or _RO_DIAG_VERB.match(last.group(0)):
                return True
    if sm and not _EXEC_VERB.search(pre):
        rest = post[sm.end():]
        ro_after = _RO_VERB.search(rest)
        if ro_after and not _RO_BREAK.search(rest[:ro_after.start()]) and not _has_action_exec(rest, question_pre=ro_question_pre):
            return True
    return False


def kinds_in(text, user=False):
    """text 里在下指令的动作类 → {类名: 第一处说法}。主角色的话：引号里的、否定/禁止约束内的、只读审稿提及的静态对象不算。
    用户原话（user）：引号里的也算；整句（到句号、换行）里前面有否定的不算撑腰：叫停之后再提到，不是让做。"""
    body = (text or "") if user else _strip_mentions(text)
    out = {}
    for name, rx in _RE:
        for m in rx.finditer(body):
            if user:
                pre = re.split(r"[。！？!?\n]", body[:m.start()])[-1]
                if NEG_ANY.search(pre):
                    continue
            else:
                sent_pre = re.split(r"[。！？!?\n]", body[:m.start()])[-1]
                pre = re.split(r"[，,。；;！？!?\n：:]", body[:m.start()])[-1]
                post = re.split(r"[，,。；;！？!?\n：:]", body[m.end():])[0]
                if _is_negated(pre, post, sent_pre) or _is_readonly_mention(m.group(0), pre, post, sent_pre):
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


def mark(hits, who="这段话"):
    """非账号/花费的原话外动作：只记一条，不退回（#2415）。"""
    words = "、".join(f"「{w}」（{k}）" for k, w in hits)
    return (f"标记：{who}里有用户原话没说过的动作：{words}。不是账号或花费，不退回；按原话最小的意思做，"
            f"别替用户加（#2415）。")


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
    """账号或花费退回就返回报错文字，放行返回 None。读不到用户原话（旧交接）不拦。
    其余类（出图、出视频、出成品、批量）只往 stderr 记一条标记，不退回（#2415）。"""
    user = user_text_of(path)
    if not user:
        return None
    bad = said_ok(ok, user)
    if bad:
        return f"--user-said 的这几句不在用户原话里：{'；'.join(bad)}。只能引用户真说过的话。"
    hits = extra(text, user, ok)
    soft = [(k, w) for k, w in hits if k not in BLOCK]
    if soft:
        print(mark(soft, who), file=sys.stderr)
    hard = [(k, w) for k, w in hits if k in BLOCK]
    return message(hard, who) if hard else None
