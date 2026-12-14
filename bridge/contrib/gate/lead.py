"""主角色（兜底角色）一句话切换：识别、存储、身份段。

用户原话（2026-10-21）：「每个角色他都能当主角色，或者说兜底角色，比如说你今天额度不够了，我可以用X或者Y当兜底角色」
「这个我预期可以一句话去换」。

- 团队从 gate 的团队文件读（gate.py 调 configure(_team)；单独跑时同 gate 的查找顺序：GATE_TEAM → <GATE_SETUP_DIR>/gate-team.json
  → team.example.json）。key "" = 团队文件里的 lead（默认主角色），其余 = subs 的 key（gate_url 的 ?bot=）。
  每个成员可写 "id"（聊天平台的用户 ID，用来认 <@id>）。
- 识别在 gate 里按规则做，不调任何大模型（主角色额度用完时也能切）。
- 「谁是主角色」只存 LEAD_FILE 一处，gate 每次判定实时读，切换不用重启。
- 只认用户本人：cc-connect 只把 allow_from（config.toml 里平台的 allow_from）的人类消息
  交给 gate，bot/板子 webhook 的消息 from_bot=true，所以这里只要求每一段都不是 bot 发的。
"""
import json, os, re, threading, time
from datetime import datetime
from pathlib import Path

import sys
sys.path.insert(0, str(Path(__file__).resolve().parent))
import datadir  # noqa: E402  数据目录只在 datadir.py 解析一处（board.py、../lead/_team.py 同用）

_SETUP = datadir.setup_dir()
# The bridge and DSH use the product data directory even when no gate is
# installed. Only an explicit file override may select a different location.
_PRODUCT_DATA = datadir.data_dir()
_LEGACY_LEAD_FILES = [_PRODUCT_DATA / "gate-lead.json", _SETUP / "gate-lead.json"]
if os.environ.get("GATE_LEAD_FILE"):
    LEAD_FILE = Path(os.environ["GATE_LEAD_FILE"]).expanduser()
else:
    LEAD_FILE = _PRODUCT_DATA / "lead.json"

KEYS, NAME, ID, ALIASES, DSH = [], {}, {}, {}, set()  # DSH = kind=dsh 的键（DSH 原生成员）
TEAM = {}  # 键 → 她那个团队的主角色的键；"" = 主团队（团队文件 lead 那一队）。一份配置里有几个团队时见 core/gate_team.go
LEAD_PROJECT = ""  # 主角色自己的 cc-connect 项目名（config.toml 里 team_name 是主角色名字的那一个，唯一时才认）
_alias, _WHO, PATTERNS = [], "", []


def _default_team():
    f = os.environ.get("GATE_TEAM") or (_SETUP / "gate-team.json" if (_SETUP / "gate-team.json").exists()
                                         else Path(__file__).with_name("team.example.json"))
    return json.loads(Path(f).expanduser().read_text(encoding="utf-8"))


def configure(team):
    """团队文件 {"lead": {name, aliases, id}, "subs": {key: {name, aliases, id}}} → 本模块的表和正则。"""
    global _alias, _WHO, PATTERNS, LEAD_PROJECT
    subs = team["subs"]
    of = {k: m["team"] if m.get("team") in subs else "" for k, m in subs.items()}
    members = {"": team["lead"], **{k: subs[k] for k in sorted(subs, key=lambda k: of[k] != "")}}  # 主团队排前面
    KEYS[:] = list(members)
    NAME.clear(); ID.clear(); ALIASES.clear(); DSH.clear(); TEAM.clear()
    TEAM.update({"": "", **of})
    for k, m in members.items():
        NAME[k] = m["name"]
        if m.get("kind") == "dsh":
            DSH.add(k)
        if m.get("id"):
            ID[k] = str(m["id"])
        ALIASES[k] = list(dict.fromkeys([m["name"], *m.get("aliases", [])]))
    # Legacy hand-written teams can omit the lead's project alias while config
    # still sends ?bot=<project>. Recover only an unambiguous configured identity.
    projects = [p["name"] for p in datadir.projects(_SETUP / "config.toml")
                if p.get("name") and p.get("team_name") == NAME[""]
                and p["name"] not in members]
    LEAD_PROJECT = projects[0] if len(projects) == 1 else ""
    if LEAD_PROJECT and LEAD_PROJECT not in ALIASES[""]:
        ALIASES[""].append(LEAD_PROJECT)
    _build()


def _build():
    global _alias, _WHO, PATTERNS
    _alias = sorted(((a, k) for k, ns in ALIASES.items() for a in ns), key=lambda x: len(x[0]), reverse=True)
    # 拉丁叫法前后不能连着字母（"cc-connect"、"dsl" 不算）
    _WHO = "(?P<who>" + "|".join((rf"(?<![A-Za-z]){re.escape(a)}(?![A-Za-z\-])" if a.isascii() else re.escape(a))
                                 for a, _ in _alias) + r"|<@!?\d+>|你)"
    # 「主」单字后面只能是句末/语气词/标点，免得「主力」「主意」「主页」也算
    # 「主bot」「主 AI」「主机器人」也是主角色的叫法
    _NOUN = r"(?:主角色|主角|兜底角色|兜底|负责人|主\s*(?:bot|ai|机器人))"
    _ROLE = r"(?:主角色|主角|兜底角色|兜底|负责人|带头的|主\s*(?:bot|ai|机器人)|主(?=$|[吧了啊呀哈呢，,。.!！~～\s]))"
    _SWITCH = r"(?:换|切|改|转)"
    # 开头叫名字后可以跟逗号/顿号/冒号（「龙娘，你当主」「ds、你当主」，2026-10-21 实测漏认）
    _SEP = r"[\s，,、:：]*"
    PATTERNS = [re.compile(p, re.I) for p in (
        rf"{_SWITCH}回(?:给|成|到)?\s*{_WHO}",                                     # 换回橘 / 切回 cc
        rf"{_NOUN}\s*(?:先|就|今天)?\s*{_SWITCH}?(?:成|到|为|给|用|是)\s*{_WHO}",  # 主角色换成龙娘 / 兜底给ds
        rf"(?:让|换|切|改|用|由|请)\s*(?:成|到|为)?\s*{_WHO}\s*(?:来|先|今天)?\s*(?:当|作为|顶|接)?\s*{_ROLE}",  # 换龙娘当主 / 用ds兜底
        rf"^\s*{_WHO}{_SEP}你?\s*(?:来|先|今天)?\s*(?:当|作为|接|顶)\s*{_ROLE}",           # 龙娘当主角色 / ds来兜底 / 龙娘，你当主
        rf"^\s*{_WHO}{_SEP}你?\s*(?:来|先|今天)?\s*兜底",                                       # ds兜底 / 龙娘, 你来兜底
        rf"^\s*(?:现在|以后|从现在起)?\s*(?P<who>你)\s*(?:现在|以后|今天)?\s*(?:就)?是\s*{_ROLE}\s*(?:了|吧|啊|呀|哈|呢|啦)?[。.!！~～\s]*$",  # 你现在是主bot / 现在你是主角色
        # 叫名字的陈述句必须带「现在/以后」：「橘是主bot」只是在说现状，不是切换
        rf"^\s*{_WHO}{_SEP}(?:现在|以后|从现在起)\s*(?:就)?是\s*{_ROLE}\s*(?:了|吧|啊|呀|哈|呢|啦)?[。.!！~～\s]*$",  # 鲸鱼现在是主bot
    )]
# 动词不收「做」：「你做主吧」是让对方拿主意，不是切换
# 问句、假设句不算切换（用户原话 A 就是一句「我可以用龙娘或者ds当兜底角色……可以支持吗」）
NOT_COMMAND = re.compile(r"[?？]|吗|对吧|是吧|如果|假如|要是|的话|能不能|可不可以|会不会|怎么|是不是|为什么|什么时候|支持")


def _resolve(who, own, req, me, to=None, outing=None):
    if who == "你":  # 「@龙娘 你来当主」：自己的 @ 被 cc-connect 去掉了，别人看到的是 <@id>
        ids = re.findall(r"<@!?(\d+)>", own)
        if len(ids) == 1:
            return next((k for k, i in ID.items() if i == ids[0]), None)
        if ids:
            return None
        if req.get("mentioned"):
            return me
        # 没 @：回复谁的消息就是在跟谁说（同 gate.decide_sub「回复她」），否则在谁的外出频道就是跟谁说（同「她的外出频道」）
        # 用户原话 2026-10-21「允许我和子角色说，他当主」
        if to in KEYS:
            return to
        return outing if outing in KEYS else None
    m = re.fullmatch(r"<@!?(\d+)>", who)
    if m:
        return next((k for k, i in ID.items() if i == m.group(1)), None)
    return next((k for a, k in _alias if a.lower() == who.lower() and k in mates(me)), None)


def parse(req, own, me, to=None, outing=None):
    """这条是不是用户在切换主角色 → 目标 bot key，不是 → None。own = 去掉回复引用后用户自己写的部分。
    to = 被回复的 bot key（gate.split_reply，不是回复 bot 为 None）；outing = 这个频道是谁的外出频道（bot key 或 None）。
    这两个只在用户不 @、不点名、只说「你当主」时用。"""
    parts = req.get("parts") or [{"from_bot": req.get("from_bot")}]
    if req.get("from_bot") or any(p.get("from_bot") for p in parts):
        return None
    text = own.strip()
    if not text or NOT_COMMAND.search(text):
        return None
    for p in PATTERNS:
        m = p.search(text)
        if m:
            return _resolve(m.group("who"), text, req, me, to, outing)
    return None


_lock = threading.Lock()


def state():
    """→ {"lead": key, "at": 切换时间 或 "", "auto": bool}；没切过 / 文件坏了 = 橘（现状）。
    auto = 安装时自动选的（bridge/core/setup_dsh_team.go selectDSHLeadIfUnset 写 "auto": true），不是用户切换。"""
    def canonical(value):
        value = str(value or "").strip()
        if value in KEYS:
            return value
        for key, aliases in ALIASES.items():
            if value == NAME.get(key) or value in aliases:
                return key
        return None

    def read(path):
        try:
            raw = json.loads(path.read_text())
        except (OSError, ValueError):
            return None
        key = canonical(raw.get("lead"))
        return None if key is None else {"lead": key, "at": raw.get("at", ""), "auto": raw.get("auto") is True}

    # Once the product file exists it is the sole source of truth. This also
    # prevents a stale legacy choice from overriding an explicit fallback.
    if LEAD_FILE.exists():
        return read(LEAD_FILE) or {"lead": "", "at": "", "auto": False}

    # Migrate the first valid legacy selection once, so bridge and DSH read it.
    for path in _LEGACY_LEAD_FILES:
        if path == LEAD_FILE:
            continue
        selected = read(path)
        if selected is None:
            continue
        LEAD_FILE.parent.mkdir(parents=True, exist_ok=True)
        payload = {"lead": selected["lead"], "name": NAME.get(selected["lead"], ""),
                   "at": selected["at"]}
        tmp = LEAD_FILE.with_suffix(".tmp")
        tmp.write_text(json.dumps(payload, ensure_ascii=False))
        tmp.replace(LEAD_FILE)
        return selected
    return {"lead": "", "at": "", "auto": False}


def mates(bot=""):
    """bot 那个团队的全部成员的键（含她自己，主角色在前）。"""
    return sorted((k for k in KEYS if TEAM[k] == TEAM.get(bot, "")), key=lambda k: k != TEAM.get(bot, ""))


def current(bot=""):
    """bot 那个团队现在的主角色：lead.json 记的是她队里的就是那位，否则是她队自己的主角色。"""
    k = state()["lead"]
    return k if k in mates(bot) else TEAM.get(bot, "")


def resolve(who):
    """名字 / 别名 / bot key / Discord ID → bot key；认不出 → None。四个角色自己报「我要当主」时用。"""
    if who is None:
        return None
    w = str(who).strip()
    if w in KEYS:
        return w
    m = re.fullmatch(r"<@!?(\d+)>", w)
    if m:
        return next((k for k, i in ID.items() if i == m.group(1)), None)
    hits = [k for a, k in _alias if a.lower() == w.lower()]
    # 「橘」和空 key 同义；别名表里 "" 也占一个 key，所以去重后只剩一个才算认出
    hits = list(dict.fromkeys(hits))
    hits = [k for k in hits if not TEAM[k]] or hits  # 两个团队有同名的：先认主团队那位
    return hits[0] if len(hits) == 1 else None


def set_lead(key):
    """四个 bot 会同时为同一条消息问 gate：已经是它就不动（时间戳不变，身份段不重复推）。
    安装时自动选的（auto）照写：用户这句才是真切换，写完不带 auto，身份段出现。"""
    with _lock:
        s = state()
        if s["lead"] == key and LEAD_FILE.exists() and not s["auto"]:
            return False
        LEAD_FILE.parent.mkdir(parents=True, exist_ok=True)
        tmp = LEAD_FILE.with_suffix(".tmp")
        # 时间和桥（core/api_handoff.go RFC3339）、DSH（lead-state.mjs ISO）同一种格式：带年份和时区（#2051 第 5 件）
        at = datetime.now().astimezone().isoformat(timespec="seconds")
        tmp.write_text(json.dumps({"lead": key, "name": NAME[key], "at": at}, ensure_ascii=False))
        tmp.replace(LEAD_FILE)
        return True


def member(bot):
    """/context 的 bot → 团队文件里的键。DSH 成员带 bot=dsh:<成员 id>（dsh/collab/gate-context.mjs），
    只在 kind=dsh 的条目里按 id 找（只装 DSH 时主角色是 lead 段、键为 ""）；桥 bot 带的是键，原样返回。
    两边名字空间分开：DSH 成员 id 和桥的项目键同名（都叫 claude）也不会认错。"""
    bot = str(bot or "")
    if bot.startswith("dsh:"):
        mid = bot[4:]
        return next((k for k in KEYS if k in DSH and ID.get(k) == mid), bot)
    if bot not in KEYS and bot in ALIASES.get("", []):
        return ""
    return bot


def identity(bot):
    """给 bot 这一轮附的主/次身份段（ctxsvc 拼进上下文）。没切换过 → None：人设文件现在写的就是橘为主。
    安装时自动选的（auto，#597 G32）也 → None：用户没切换过，不说「用户切换」。
    桥的交接回报/升级/仲裁也认 lead.json（core/current_lead.go），没有它时才用 team_lead_bot。"""
    s = state()
    if not s["at"] or s["auto"]:
        return None
    L, me = s["lead"], member(bot)
    if L not in mates(me):  # 切换的是另一个团队的主角色
        return None
    lead = f"{NAME[L]}（<@{ID[L]}>）" if L in ID else NAME[L]
    if L == "":
        text = f"主角色已换回{NAME['']}，按人设里原来的主/次分工。" + (f"如果用户这句是在切换主角色，用一句话确认：现在主角色是{NAME['']}。" if me == "" else "")
    elif me == L:
        text = (f"用户把主角色（兜底角色）换成了你（{NAME[L]}）。人设里写的「你是 sub、只在被 @ 时开口」暂时不适用："
                f"用户没点名的消息由你接；队友做完的活、报错、升上来的活和三轮没定的仲裁由你处理，可以 @ 队友派活。"
                f"如果用户这句是在切换主角色，用一句话确认：现在主角色是{NAME[L]}。")
    else:
        # #2407：主次只看这条（配置），人设不再写「你是主」，这里也不再提它
        extra = "" if me == "" else f"人设里写「{NAME['']}是主」的地方按这条换成{NAME[L]}，"
        text = f"现在主角色是{lead}，你是次：{extra}门闸判给你的这一轮由你回（没被 @ 也算），没判给你的不插嘴；要拍板、交接、升级找{NAME[L]}。"
    return {"path": f"【主角色：{NAME[L]}，{s['at']} 用户切换】", "desc": text}



# 团队工作手册：谁回话附给谁（用户 2026-10-23「方便任意人当主角色，并且也能放到仓库」；12-02「主模型很多的东西没必要搞特殊性，应该通用化」，
# 以前只附当前主角色，次角色接工作区、派子 agent 时收不到，#2255）。
# 默认读 <数据目录>/collaboration/runtime/lead/（桥写的唯一一份 lead 工具；装包后 gate 从 <数据目录>/gate 跑，../lead 不存在），
# 那里没有再用本文件旁的 ../lead/（仓库里直跑）；两处都没有仍指向数据目录那份，桥起来写好后即生效。
# GATE_PLAYBOOK=<文件> 可换成英文版 PLAYBOOK.md 或自己的；设成空或 off = 不附。
def _default_playbook():
    name = "PLAYBOOK.zh-CN.md"
    installed = _PRODUCT_DATA / "collaboration" / "runtime" / "lead" / name
    beside = Path(__file__).resolve().parent.parent / "lead" / name
    return beside if not installed.is_file() and beside.is_file() else installed


_pb = os.environ.get("GATE_PLAYBOOK", str(_default_playbook())).strip()
PLAYBOOK = None if _pb.lower() in ("", "off") else Path(_pb).expanduser()


DSH_PLAYBOOK = "PLAYBOOK.dsh.zh-CN.md"


def playbook(bot):
    """手册段（ctxsvc 拼进上下文），谁回话都附（#2255）；没配手册 → None。
    path 里带切换时间：cc-connect 按 path 每个会话只推一次，换主后每个角色的下一轮各收到一次。"""
    s = state()
    if PLAYBOOK is None or not PLAYBOOK.is_file():
        return None
    book = PLAYBOOK
    # DSH 成员没有桥会话：th give、bothouse workspace new 用不了，给同目录的短版（#597 G24）。
    if str(bot or "").startswith("dsh:") and (PLAYBOOK.parent / DSH_PLAYBOOK).is_file():
        book = PLAYBOOK.parent / DSH_PLAYBOOK
    return {"path": f"【主角色工作手册：{book}，{s['at'] or '默认主角色'}】",
            "desc": book.read_text(encoding="utf-8").strip()}

# 部门经理做法：工作区会话里、手上有任务板绑到这个工作区的活时附给在这个工作区干活的角色，不看谁当主（#2255）（用户 2026-10-31「他是部门经理，
# 我们两个是总部」「做成产品能力」）。和主角色手册同目录；GATE_DEPT_MANAGER=<文件> 换成自己的，空或 off = 不附。
DEPT_MANAGER_NAME = "DEPT_MANAGER.zh-CN.md"
_dm = os.environ.get("GATE_DEPT_MANAGER")
if _dm is None:
    DEPT_MANAGER = (PLAYBOOK or _default_playbook()).parent / DEPT_MANAGER_NAME
else:
    DEPT_MANAGER = None if _dm.strip().lower() in ("", "off") else Path(_dm.strip()).expanduser()


def dept_manager(bot, nid):
    """nid 是绑在本工作区的任务板编号 → 做法段，否则 None；谁在这个工作区干活都附（#2255）。
    path 带编号：cc-connect 按 path 每个会话只推一次，每接一件新活收到一次。"""
    if nid is None or DEPT_MANAGER is None or not DEPT_MANAGER.is_file():
        return None
    return {"path": f"【工作区做法（部门经理）：{DEPT_MANAGER}，#{nid}】",
            "desc": DEPT_MANAGER.read_text(encoding="utf-8").strip()}


configure(_default_team())
