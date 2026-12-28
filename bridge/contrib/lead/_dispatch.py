"""核对新派任务的真人来源。事件认身份，会话只用于还原截断的正文。"""
import datetime
import hashlib
import json
import os
import re
from pathlib import Path

import _approve
import _source

# 桥自己注入的定时/重启/cron 消息也带 human=true、trigger=user，但不是真人原话（#3147）。
SYSTEM_SENDERS = {'timer', 'cron', 'system', 'bridge'}


def digest(body):
    return hashlib.sha256(body.rsplit('（最新，回这条）', 1)[-1].strip().encode()).hexdigest()


def human_turns(chat, start, *, with_identity=False, queued=None):
    matched = False
    data = Path(os.environ.get('CC_DATA_DIR') or Path.home() / '.bothouse')
    bodies = {}
    turns = []
    identities = []
    for filename in ('events.jsonl.1', 'events.jsonl'):
        try:
            stream = (data / filename).open(encoding='utf-8')
        except FileNotFoundError:
            continue
        with stream:
            for line in stream:
                if chat not in line:
                    continue
                event = json.loads(line)
                if (event.get('source') != 'bridge' or event.get('type') != 'message'
                        or event.get('session_key') != chat):
                    continue
                meta = event.get('data') or {}
                if meta.get('human') is not True or meta.get('trigger') != 'user':
                    continue
                if str(meta.get('user') or '').strip().lower() in SYSTEM_SENDERS:
                    continue
                normalized = re.sub(r'\.\d+', lambda match: match[0][:7].ljust(7, '0'), event['time'])
                stamp = datetime.datetime.fromisoformat(normalized.replace('Z', '+00:00'))
                if stamp < start:
                    continue
                body = event.get('text') or ''
                if queued:
                    # An automatic handoff runs before session history exists. Its
                    # queued event has the original digest even for a cut preview.
                    msg_id, original = queued
                    matched = (meta.get('queued') is True and meta.get('msg_id') == msg_id
                               and event.get('project') == os.environ.get('CC_PROJECT')
                               and meta.get('request_digest') == hashlib.sha256(original.encode()).hexdigest())
                    if matched:
                        body = original
                if event.get('request_digest'):
                    project = event['project']
                    if project not in bodies:
                        history, _ = _source.session_history(chat, project, start)
                        bodies[project] = {digest(content): content for _, role, content in history
                                           if role == 'user' and isinstance(content, str)}
                    body = bodies[project].get(event['request_digest'], '')
                elif body.endswith('...'):
                    body = ''
                if len(_source._LATEST.findall(body)) == 1:
                    _, reply, words = _source.latest_parts(body)
                elif '（最新，回这条）' in body or body.startswith(_source._CTX_HEAD):
                    reply, words = '', ''
                else:
                    reply, words = _source.reply_parts(body.strip())
                verified_reply = bool(reply and digest(reply) == meta.get('reply_digest'))
                turns.append((words.strip(), reply, event.get('project'), notice_topic(body) if not reply else '', verified_reply))
                if with_identity:
                    identities.append((chat, event.get('project'), event['time'], meta.get('user'), event.get('request_digest')))
    if queued and (not matched or turns[-1][0] != queued[1]):
        raise ValueError('自动派活与本频道最新真人消息不一致')
    if not with_identity:
        return turns
    if not turns:
        return turns, None
    index = request_index(turns)
    identity = identities[index]
    if any(entry[3] != identity[3] for entry in identities[index + 1:]):
        raise ValueError('后续消息与批准人不同，不能沿用之前的批准')
    return turns, identity


APPROVAL = re.compile(r'(?:go|ok|做吧?|可以|行|好|上|搞|开工|继续|都做|就这么做)[。！! ]*', re.I)
# 「可以，快速去做」是批准加催办，旧 APPROVAL 只认全句「可以」（#3147）。
APPROVAL_QUICK = re.compile(
    r'^(?:可以|行|好|ok|go)[，,]\s*(?:快速|赶快|马上|赶紧|尽快)?(?:去)?(?:做|办|搞|执行|开始)[啊吧。！!\s]*$', re.I)
READ = re.compile(r'查|看|找|分析|调查|解释|评估|对比|比较|核对|排查|研究|复盘|为什么|怎么回事|原因|方案|只读|读日志|inspect|investigate|explain', re.I)
ACTION = re.compile(r'安排开发|(?:另交|交付)(?:一份|一个)?新文件|合并|合入|修改|改成|改为|改下|改一下|修复|修好|修正|解决|修补|堵住|更新|写入|写进|添加|新增|补上|实现|调整|安装|重建|重启|部署|上线|删除|替换|优化|执行|创建|制作|生成|发布|提交|运行|启动|开机|下线|关闭|关掉|换上|压低|清理?|改|修|写|做|加|跑|\b(?:fix|change|update|implement|deploy|create|remove|merge)\b', re.I)
# 用户批的是一份要落地的方案（「做」）：方案里写「复用已有结果」「合入」这类改动，就是执行；
# 方案本身只让查、或还在问要不要做时，仍按只读（12-15 合入+空闲不查被误判）。
CHANGE = re.compile(r'改成|改为|换成|替换|复用|刷新|不再|不查|去掉|删掉|加上|补上|实现|合入|合并|修复|装上|上线|优化|调整|清理', re.I)
ONLY_READ = re.compile(r'只读|仅调查|只调查|只查|只看|先查|先调查|先分析|评估|复盘|研究|看看|分析|调查|查明|要不要|是否|能否|能不能|建议先|先别', re.I)
REPORT = re.compile(r'转述|转发|原话|(?:他|她|别人|对方|同事|有人|助手|机器人)(?:们)?(?:说|让|叫|要求|建议)|(?:他说|她说|据说)|(?:说|建议|要求)[：:]|\b(?:said|told me|suggested)\b', re.I)
QUESTION = re.compile(r'为什么|为啥|怎[么样]|如何|是否|是不是|能不能|要不要|可不可以|该不该|什么原因|[?？吗么]|\b(?:why|how|should)\b', re.I)
QUOTED = re.compile(r'```.*?```|`[^`]*`|「[^」]*」|“[^”]*”|"[^"]*"|『[^』]*』|^\s*>.*?$', re.S | re.M)
NEGATIVE = re.compile(r'(?:不要|无需|不用|禁止|不许|不得|别|不|勿|不能)(?:再|去|直接|自动|擅自|动手|做任何|进行)?(?:' + ACTION.pattern + r')[^，。；\n]*', re.I)
REUSE_PREFIX = re.compile(r'^(?:沿用|复用|参照|参考|按照|照着)[^，,：:；;！？!?]+[，,]\s*')
REMINDER = re.compile(r'[，,]\s*(?:为什么|为啥|怎么)还(?:要|得|需要)我(?:再)?(?:说|催|提醒|确认)(?:一遍|一次)?[啊呀呢吗？?！!。\s]*$')
BARE_REQUEST = re.compile(r'(?:请)?(?:你们?)?(?:直接|自动|赶紧|自己|现在|去)*(?:改|修|做|修改|修复|处理)(?:一下|好)?[呀啊吧！!]*')
OBJECT_FIRST = re.compile(
    r'(?P<subject>[\w./-]+?)[，,\s]*请?你们?(?:马上|现在|立刻|尽快|赶紧|直接|自己|亲自)+'
    r'(?:去|来)?(?:修复|修改|修好|修|改|处理)(?:一下|好)?[。！!]*')
DELIVERABLE = re.compile(
    r'^(?:请|你|帮我|给我|麻烦你|直接|\s)*(?:(?:帮|给|为)(?P<recipient>[\w· -]{1,24}?))?'
    r'(?:制作|生成|写|做)[^，,讨论]+(?:[，,]|$)')
DECIDER = r'(?:交给|由)?(?:你|秘书|执行方|负责人)(?:来|自己|自行|看着)?(?:决?定|分配|安排|取舍|拍板)'
TOPIC = re.compile(r'(?:讨论|分析|说明|解释|探讨|研究|议题[是：:])[^？?吗]*(?:为什么|为啥|怎么|如何|是否)[^？?吗]*$')
CHOICE = re.compile(r'(?:怎么|如何)(?:取舍|安排|分配|划分)(?:就)?' + DECIDER)


def embedded_question(detail):
    question = QUESTION.search(detail)
    if not question or CHOICE.fullmatch(detail.strip()):
        return True
    topic = TOPIC.search(detail)
    return topic is not None and topic.start() < question.start()


def imperative(words):
    tail = REMINDER.search(words)
    if not tail:
        return ''
    head = re.sub(r'^那(?=你)', '', words[:tail.start()].strip())
    if re.search(r'[，,。；;\n]|了|没|呢|不|别|勿|禁止|请问|可以|能否|可否|能改|会改|想改', head) or QUESTION.search(head):
        return ''
    verb = re.sub(r'^(?:请|你们?|帮我|直接|赶紧|现在|给我|继续|自动|自己|去)*', '', head)
    return head if ACTION.match(verb) or verb.startswith(('把', '将')) else ''


def scope(words, approved=False):
    own = QUOTED.sub('', words).strip()
    if REPORT.search(own) or re.search(r'(?:不必|先别|别再|不要|别动|暂缓|不用|先不|无需|只问|仅讨论|仅分析|只分析|只看|只查|只读)', own):
        return 'read' if READ.search(own) else ''
    if re.search(r'^(?:转|摘录|引用|讨论|原文|对话|命令)[：:]|^[^\n：:]{1,24}[说问][：:，,]', own):
        return ''
    command = OBJECT_FIRST.fullmatch(own) if own == words.strip() else None
    if command and not QUESTION.search(own) and not re.search(
            r'不|别|没|勿|禁止|暂|只|假如|如果|要是|建议|考虑|想|问|说|让|叫|等到|能否|可否|可以|已经|曾经|还是|或者',
            command['subject']):
        return 'execute'
    if approved and CHANGE.search(own) and not ONLY_READ.search(own):
        return 'execute'
    for clause in reversed(re.split(r'[。；\n]', imperative(own) or own)):
        clause = clause.strip()
        if not approved and NEGATIVE.search(clause):
            continue
        if re.search(r'^(?:请|你|帮我|麻烦你|先|只|给我|你帮我|\s)*(?:查|看|找|分析|解释|讨论|评估|研究|调查|说说|给.*方案)', clause):
            continue
        if not approved and re.search(r'建议|考虑|如果|假如|想知道|能否|要是|好像|好奇|打算|已经|之前|昨天|刚才|想问|可否|过了|了[，,]|了$', clause):
            continue
        request = REUSE_PREFIX.sub('', clause)
        delivery = DELIVERABLE.match(request)
        if QUESTION.search(clause):
            head, *details = re.split(r'[，,]', request)
            if not delivery or QUESTION.search(clause.removesuffix(request) + head) or not all(map(embedded_question, details)):
                continue
        if delivery:
            recipient = delivery['recipient'] or ''
            if READ.search(recipient) or re.search(r'不|别|勿|禁止|讨论|建议|能否|确认|判断|询问|想|是否', recipient):
                continue
            return 'execute'
        if not approved and '讨论' in clause:
            continue
        if ACTION.search(NEGATIVE.sub('', clause)) and (approved or re.match(r'^(?:请|你|帮我|麻烦|先|直接|赶紧|现在|去|把|给|将|继续|接着|再|照|按|please\b)', clause, re.I) or ACTION.match(clause) or re.search(r'(?:一下|一轮.*|起来|掉|好|成.+|吧)$', clause)):
            return 'execute'
    return 'read' if READ.search(own) else ''


def reply_body(reply):
    return re.sub(r'^\[(?:replying to [^:\n]+:|回复 [^：\n]+：)\s*', '', reply).removesuffix(']')


BADGE = re.compile(r'^\*[^*\n]*·[^*\n]*\*$')
LIST_INTRO = re.compile(r'(?:^|[。！\n])\s*(应该改成|建议改成|建议如下|提议如下)[：:][ \t]*\n')
ALTERNATIVES = re.compile(r'二选一|任选其一|选一个|选哪|互斥|或者|(?:^|\n)\s*(?:[-*•]\s*)?(?:选项|方案)?[ABＡＢ][.、．：:）)\s]')
NUMBERED_HEADING = re.compile(r'^[*# \t]*[①-⑳]', re.M)


def listed_proposal(body, intro):
    if ALTERNATIVES.search(body) or re.search(r'先别|暂缓|不要执行|只讨论|仅供参考|```', body):
        return ''
    sections = NUMBERED_HEADING.split(body[intro.end():])
    if not NUMBERED_HEADING.search(body[:intro.start()]):
        sections = sections[:1]
    bullets = []
    for section in sections:
        started = False
        for line in section.splitlines():
            if re.match(r'^\s*[-*•]\s+', line):
                bullets.append(line.strip())
                started = True
            elif started and line.strip():
                break
    return '\n'.join([intro[1] + '：', *bullets]) if bullets else ''


def proposal(reply):
    body = reply_body(reply)
    intro = LIST_INTRO.search(body)
    if intro:
        return listed_proposal(body, intro)
    # 桥存的是整条被回复消息，模型尾注和代码围栏不是提议正文（#3141）。
    body = '\n'.join(line for line in body.splitlines()
                     if line.strip() not in ('```', '```text') and not BADGE.match(line.strip())).strip()
    parts = [part.strip() for part in re.split(r'[。！？\n]', body) if part.strip()]
    if not parts:
        return ''
    suggested = [part for part in parts if re.search(r'建议|提议|应该改成|可以帮你|我来|我会|要不要我|我可以|I (?:can|suggest)', part, re.I)]
    if suggested:
        return suggested[-1] if len(suggested) == 1 or re.search(r'建议|提议', suggested[-1]) else ''
    # #3141：用户在长消息下只回「可以」时，被回复的整条消息就是被批的原话。
    # 旧写法多句就返回空，长方案永远派不出去；是不是同一件事仍由 same_subject 核。
    return body


def same_subject(source, task, grams):
    def topics(value):
        return grams(re.sub(r'建议|帮我|请你|一下|直接|只读|问题|这个|那个|要求|然后|先把|不要|不能|用户|一个|把|将|给|请|你', ' ', ACTION.sub(' ', READ.sub(' ', value))))
    left, right = topics(source.replace('排单', '派单')), topics(task.replace('排单', '派单'))
    common = left & right
    return source == task or bool(common and (min(len(left), len(right)) == 1 or len(common) >= 2))


def notice_topic(body):
    """Only a typed bot notice can supply a topic, never a task or an approval."""
    if not body.startswith(_source._CTX_HEAD) or len(_source._LATEST.findall(body)) != 1:
        return ''
    context = body[:_source._LATEST.search(body).start()].strip()
    rows = list(_source._CTX_LINE.finditer(context))
    if not rows or not rows[-1][3].endswith('（bot）') or any('（bot）' not in row[3] for row in rows):
        return ''
    notice = context[rows[-1].end():]
    if not notice.startswith('记忆夜里有拿不准的，'):
        return ''
    if re.search(r'^今晚新冒出的加规矩候选（|^新旧打架、系统定不下来（', notice, re.M):
        return '夜间规则候选和记忆疑项推送'
    return ''


REFERENT = re.compile(r'(?:请|你|直接|也|产品上|在产品上|给我|现在|就)*把(?:这|那)(?:个|些|条)?(?:产品|东西|功能|通知|提醒|推送)?(?:给它|给我)?(改掉|关掉|关闭)[吧啊呀！!。]*')
NO_ASK = re.compile(r'(?:不要|不用|无需|别)(?:再)?问我(?=[，,。；;！!\n]|$)')
CHANGE_LIMIT = re.compile(r'不|禁止|别|勿|无需|暂缓|只[读查看问]|仅[查问]|截图|附图|如果|假如|建议|考虑|能否|可否|能不能|要不要|是否|为什么|怎么|如何|原文|引用|转达|讨论|说[，,:：]')


def disabled_objects(task):
    task = re.sub(r'^修改(?:夜间)?(?:记忆整理的?)?(?:推送|通知|提醒)(?:机制|方式)?[，,]', '', task)
    task = task.replace('加规矩候选', '规则候选').replace('内部疑项', '记忆疑项')
    if ACTION.search(re.sub('关闭|关掉', '', task)):
        return []
    clause = re.split(r'[，,。；;\n]|保留', task)[0].split('：')[-1]
    prefix = re.search(r'关闭|关掉|停发|停止|取消', clause)
    if prefix:
        affected = clause[prefix.end():] or clause[:prefix.start()]
    else:
        suffix = re.search(r'不再(?:发送|推送|推给|通知|发给)', clause)
        if not suffix:
            return []
        affected = clause[:suffix.start()]
    return re.split(r'和|以及|、|及|与', affected)


def referenced_change(words, reply, notice, task, grams):
    clauses = re.split(r'[，,。；;！!\n]|(?<=[？?])', words)
    requests = [part.strip() for part in clauses if REFERENT.fullmatch(part.strip())]
    if not requests:
        return None
    rest = NO_ASK.sub('', words)
    if (len(requests) != 1 or REPORT.search(words) or QUOTED.search(words) or CHANGE_LIMIT.search(rest)
            or QUESTION.search(words.split(requests[0], 1)[1]) or re.search(r'[，,]\s*(?:可以|行吗|好吗)', rest)):
        return ''
    if reply:
        body = reply_body(reply)
        choices = re.findall(r'(?:发一句|回复|回一句)「([^」]+)」', body)
        if len(choices) > 1:
            return ''
        target = choices[0] if choices else proposal(reply)
    elif notice and NO_ASK.search(words):
        target = notice
    else:
        return ''
    subject = re.split(r'[，,。；;\n]', target)[0]
    if not subject or REPORT.search(subject) or NEGATIVE.search(subject) or QUESTION.search(subject):
        return ''

    def topic(value):
        return re.sub(r'夜间|夜里|推送|通知|提醒|产品|自动|关掉|关闭|停发|停止|取消', ' ', value.replace('规则草稿', '规则候选'))

    if not grams(topic(subject)):
        return ''
    if re.search(r'关掉|关闭', requests[0]) or notice or NO_ASK.search(words):
        objects = disabled_objects(task)
        if not objects or not all(same_subject(topic(subject), topic(item), grams) for item in objects):
            return ''
    elif not same_subject(topic(subject), topic(task), grams) or not re.search(r'改|修|调整', task):
        return ''
    return subject


DELEGATED_TIME = re.compile(r'(?:时间|时长|节奏|分配|取舍|安排).{0,10}?' + DECIDER)
DURATION = re.compile(r'(\d+(?:\.\d+)?|[一二两三四五六七八九十]+)\s*(小时|分钟|秒钟?)')
SPLIT = re.compile(r'\d+(?:\s*[/+：:]\s*\d+){2,}|\d+\s*[-–—至~]\s*\d+\s*(?:分钟|秒|小时)')


def durations(text):
    values = set()
    for number, unit in DURATION.findall(text):
        if not number[0].isdigit():
            digits = number.translate(str.maketrans('一二两三四五六七八九', '1223456789'))
            tens, separator, ones = digits.partition('十')
            if '十' in ones:
                continue
            number = (tens or '1') + (ones or '0') if separator else digits
        values.add(float(number) * {'小时': 3600, '分钟': 60, '秒': 1, '秒钟': 1}[unit])
    return values


def check_allocation(source, draft):
    if not DELEGATED_TIME.search(source) or not DURATION.search(source):
        return
    if durations(draft) - durations(source) or set(SPLIT.findall(draft)) - set(SPLIT.findall(source)):
        raise ValueError('用户把时间取舍交给执行方。标题、简称和验收稿只写原话的限制与目标，去掉新增分段，先咨询再定分配。未建单，可修正后重交')


CANCEL = re.compile(r'(?:取消|作废|算了|不做了|别做了|先别做|先不做了|暂停|停一下|等等再说|不改了|停止|放弃)')


def is_approval(words):
    return bool(APPROVAL.fullmatch(words) or APPROVAL_QUICK.fullmatch(words)
                or _approve.approval_only(words)
                or BARE_REQUEST.fullmatch(imperative(words)))


PROGRESS = re.compile(
    r'(?:现在|目前|最新|整体|总体|这件事|这个|[^，,。？！!?\n]+结果)?(?:进度|进展|什么情况|怎么样了?|到哪了|好了没|做完了吗|做完没|有结果了吗)'
    r'(?:呢|如何|怎么样了?|到哪了|了没)?[？?。！!\s]*')
SELF_ASSIGNMENT = re.compile(r'(?:为什么你(?:排|派)[，,])?你(?:自己|亲自)做[啊吧]?(?:[，,](?:这种事情)?别让[他她]做)?[。！!]*')
# 「修好了，你再试试」是让人重试同一件事，不改批准内容，也不该把之前的批准作废。
RETRY = re.compile(r'(?:已)?(?:修好|改好|弄好|好)?了?[，,。！!\s]*(?:你)?(?:再|重)(?:试|试试|试一次|派|派一次|发|发一次|跑|跑一下)(?:吧|啊)?[。！!\s]*')
# 纯催办/要结果的短句：整句匹配才跳过，带新要求的长句不能被吞（#3147）。
_URGE = r'(?:快速|赶紧|赶快|马上|立刻|尽快|快点|抓紧)'
_PUSH_DONE = r'(?:做完|看到|完成|搞定)'
PUSH = re.compile(
    r'(?:[^，,。；;！？!?\n]{0,12}[，,]\s*)?'  # 前面可以带一句骂/感叹
    r'(?:'
    + _URGE + r'(?:点|点儿)?(?:去|开始)?(?:做|干|搞|办|修|完成)(?:一下|一遍)?(?:啊|吧|呀|了|没)?'
    r'(?:[，,]\s*(?:我)?\d+\s*分钟内?[^，,。；;！？!?\n]*' + _PUSH_DONE + r')?'
    r'|(?:我)?\d+\s*分钟内?[^，,。；;！？!?\n]*' + _PUSH_DONE +
    r'|(?:做完|搞定|完成)(?:啊|吧|了|没)?[。！!]*'
    r')'
    r'(?:[，,]\s*(?:我)?\d+\s*分钟内?[^，,。；;！？!?\n]*' + _PUSH_DONE + r')?'
    r'[。！!，,\s]*')


# 最新一句若是在改方向/缩小范围，不能拿旧批准来套（#3147 回归）。
REDIRECT = re.compile(r'^(?:只|仅|就先|先|改成|换成|改为|不要|别|暂缓|分[两三四五六七八九十\d]|第[一二三四五六七八九十\d])')


def approval_by_subject(turns, task, grams, limit=12):
    """批准后隔了几句追问/催办：按主题往回找最近一条匹配这次任务的批准。"""
    for index in range(len(turns) - 1, max(-1, len(turns) - limit - 1), -1):
        words, reply, project = turns[index][:3]
        if project != turns[-1][2]:
            break
        if CANCEL.search(words) or NEGATIVE.search(words):
            return None
        if not is_approval(words):
            continue
        plan = proposal(reply)
        if plan and same_subject(plan, task, grams):
            return index
    return None


def request_index(turns):
    # 最新一句是纯催办时，它只表示「快点」，本身不是派活来源：往回找到最近一次批准。
    # 其它消息仍按老规矩，遇到新要求就停，避免借用别的事项的同意。
    pushed = bool(turns and PUSH.fullmatch(turns[-1][0] or ''))
    for index in range(len(turns) - 1, -1, -1):
        words, _, project = turns[index][:3]
        if not words or project != turns[-1][2] or CANCEL.search(words) or NEGATIVE.search(words):
            break
        if is_approval(words):
            return index
        if pushed:
            continue
        if not (PROGRESS.fullmatch(words) or SELF_ASSIGNMENT.fullmatch(words) or RETRY.fullmatch(words)
                or PUSH.fullmatch(words)):
            break
    return len(turns) - 1


COUNT = r'(?P<count>[1-9]\d*)\s*(?:道|个|条)?\s*(?P<unit>题|样本|案例|用例)'
SAMPLE_REQUEST = re.compile(r'(?:' + _URGE + r'\s*(?:跑|测|做)?|跑|测|做)\s*' + COUNT + r'[。！!]*')
SEQUENCE = re.compile(r'^(?P<head>[^，,。；;\n]+?)(?:[，,][^，,。；;\n]*)*[，,。；;]\s*(?:然后|接着|再)\s*(?P<tail>跑|测|运行|执行)[一下吧啊。！!\s]*$')
POLITE_ACTION = re.compile(r'^(?P<object>[^，,。；;?!？!\n]*?)(?:能不能|可不可以)\s*(?P<action>(?:' + _URGE + r')?\s*(?:修复|修|改|修改|调整|补上|更新|处理)[^，,。；;?!？!\n]*?)$')


GROUP_NUMBER = re.compile(r'([1-9]\d*|[一二两三四五六七八九十])\s*组')


def group_number(value):
    return int(value) if value.isdigit() else '零一二三四五六七八九十'.index(value.replace('两', '二'))


def bound_reply_request(words, reply, task, draft, grams):
    own = re.sub(r'能不能|可不可以', '', words)
    if not reply or QUOTED.search(words) or REPORT.search(words) or CANCEL.search(words) or NEGATIVE.search(own):
        return ''
    body = reply_body(reply)
    if ALTERNATIVES.search(body) or body.endswith(('…', '（你自己的上一条，已在上文）')):
        return ''
    sample = SAMPLE_REQUEST.fullmatch(words)
    if sample:
        requested = int(sample['count'])
        sizes = [size for size in re.finditer(COUNT, body) if size['unit'] == sample['unit']]
        if len(sizes) != 1 or requested > int(sizes[0]['count']):
            return ''
        start = body.rfind('\n', 0, sizes[0].start()) + 1
        end = body.find('\n', sizes[0].end())
        line = body[start:end if end >= 0 else len(body)]
        proposal_line = re.sub(r'^\s*(?:我的)?建议[：:]\s*', '', line.replace('**', ''))
        clause = next((part for part in re.split(r'[。；;]', proposal_line)
                       if any(match['unit'] == sample['unit'] for match in re.finditer(COUNT, part))), '')
        if (scope(clause) != 'execute' or REPORT.search(proposal_line) or NEGATIVE.search(proposal_line)
                or not same_subject(proposal_line, task, grams)):
            return ''
        for part in re.split(r'并且|顺便|同时|以及|然后|再|并|[，,；;。]', task):
            if ACTION.search(part) and not same_subject(proposal_line, part, grams):
                raise ValueError('派活包含本次评测以外的动作')
        counts = {int(size['count']) for size in re.finditer(COUNT, draft) if size['unit'] == sample['unit']}
        if counts != {requested}:
            raise ValueError('派活标题或验收的题量与这次真人指定的题量不一致')
        return line[:sizes[0].start('count') - start] + sample['count'] + line[sizes[0].end('count') - start:]
    sequence = SEQUENCE.fullmatch(words)
    if not sequence or re.search(r'[?？]|为什么|怎么|如果|假如|要是|先别|不要|仅讨论|只问', words):
        return ''
    polite = POLITE_ACTION.fullmatch(sequence['head'])
    if not polite or QUESTION.search(polite['object'] + polite['action']):
        return ''
    first = polite['object'] + re.sub(r'^' + _URGE, '', polite['action'].strip())
    intro, _, rest = body.partition('\n')
    bullets = rest.strip().split('\n\n', 1)[0].splitlines()
    if not bullets or not all(re.match(r'^\s*[-*•]\s+\S', line) for line in bullets):
        return ''
    plan = '\n'.join((intro, *bullets))
    if not re.search(COUNT, plan) or not same_subject(first, task, grams):
        return ''
    if any(group_number(value) != len(bullets) for value in GROUP_NUMBER.findall(draft)):
        raise ValueError('派活组数与回复清单不一致')
    if not same_subject(plan, task, grams):
        summary = re.fullmatch(r'([^，,；;。]+)[，,；;。]\s*(?:然后|接着|再)?(?:跑|测|运行|执行)\s*'
                               + GROUP_NUMBER.pattern + r'\s*(?:各)?' + COUNT + r'[。！!]*', task)
        if not summary or not same_subject(first, summary[1], grams) or not re.search(COUNT, intro):
            return ''
        if len(ACTION.findall(summary[1])) != 1 or re.search(r'顺便|同时|以及|并|再', summary[1]):
            return ''
    for part in re.split(r'并且|顺便|同时|以及|并|[，,；;。\n]', draft):
        if ACTION.search(part) and not (same_subject(first, part, grams) or same_subject(plan, part, grams)
                                       or re.fullmatch(r'\s*(?:然后|接着|再)?(?:跑|测|运行|执行)\s*'
                                                       + GROUP_NUMBER.pattern + r'\s*各?' + COUNT + r'\s*', part)):
            raise ValueError('派活包含已回复清单以外的动作')
    if re.search(r'先别|不要|仅讨论|只读|暂缓|禁止|仅供参考|```', plan):
        return ''
    expected = {(size['unit'], int(size['count'])) for size in re.finditer(COUNT, plan)}
    actual = {(size['unit'], int(size['count'])) for size in re.finditer(COUNT, draft)}
    if expected != actual:
        raise ValueError('派活标题或验收的题量与这次真人回复的计划不一致')
    return first + '\n' + sequence['tail'] + '已回复的计划：\n' + plan.strip()


def check(text, task, turns, grams, short=''):
    if not turns or not _source.is_user('用户', turns[-1][0]):
        raise ValueError('没有可核实的本轮真人正文，图片、点名和内部建议不能派活')
    latest, reply, project, *context = turns[-1]
    if project != os.environ.get('CC_PROJECT'):
        raise ValueError('最新真人消息属于另一个接话角色')
    quote = _approve.section(text, _approve.QUOTE_SEC)
    head = imperative(latest)
    request = turns[request_index(turns)]
    approved = is_approval(request[0])
    draft = '\n'.join((task, short or '', _approve.section(text, '验收标准')))
    verified_reply = len(context) > 1 and context[1] is True
    bound = bound_reply_request(latest, reply, task, draft, grams) if not approved and verified_reply else ''
    if not approved and not bound and scope(latest) != 'execute' and not REDIRECT.match(latest):
        found = approval_by_subject(turns, task, grams)
        if found is not None:
            request, approved = turns[found], True
    source = proposal(request[1]) if approved else (bound or head or latest)
    if approved and not source:
        raise ValueError('短答没有指向可核实的具体提议')
    if len(re.findall(r'^#+\s*用户原话\s*$', text, re.M)) != 1:
        raise ValueError('需要唯一的用户原话节')
    known = {turn[0] for turn in turns if turn[0]}
    cited = []
    for line in ([quote.strip()] if quote.strip() in known else quote.splitlines()):
        if line not in known:
            line = re.sub(r'^\s*(?:[-*>•]\s*)?(?:用户(?:说)?[：:]?\s*)?', '', line).strip()
        if not line:
            continue
        if approved and _approve.ITEM.match(line):
            if _approve.body_of(_approve.ITEM.match(line).group(2)) not in request[1]:
                raise ValueError('提议不在这次回复引用的消息里')
            continue
        if line not in known and line.startswith('「') and line.endswith('」'):
            line = line[1:-1]
        if line not in known:
            raise ValueError('用户原话含未核实的内容，请逐条照抄真人正文，内部建议另列')
        cited.append(line)
    if not cited or (cited[-1] != latest and not approved):
        raise ValueError('原话末条与所属频道最新真人正文不一致')
    if approved and request[0] not in cited:
        raise ValueError('被批准的那句话不在用户原话里，请照抄')
    mode = 'execute' if bound else scope(source, approved)
    target = referenced_change(latest, reply, context[0] if context else '', task, grams) if not approved else None
    if target and not re.match(r'^(?:只读|调查|查明|核对|分析|看看)', task):
        mode, source = 'execute', latest + '\n指代对象：' + target
    elif not mode:
        raise ValueError('没有识别到明确的执行或调查指令，请核对原话和被回复的提议')
    elif (target is not None and mode == 'execute') or not same_subject(source, task, grams):
        raise ValueError('真人请求或被回复提议与派活内容不符，不能借用其他事项的同意')
    if approved and LIST_INTRO.match(source):
        clauses = re.split(r'(?:[，,；;。\n]|并且|并|顺便|同时|以及)\s*(?=' + ACTION.pattern + ')', task)
        if any(not same_subject(source, clause, grams) for clause in clauses):
            raise ValueError('派活包含未匹配到已批准清单的动作，请分开核对')
    check_allocation(source, draft)
    if mode == 'read':
        draft = task + '\n' + text.replace(quote, '', 1)
        if not READ.search(task) or ACTION.search(NEGATIVE.sub('', draft)):
            raise ValueError('只获准调查，任务标题和验收均不得要求修改')
    return mode, source
