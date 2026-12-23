#!/usr/bin/env python3
"""开工时列出这件活手里现成的东西：上一棒（任务板上做过的同类活：交接、里面写到且还在的脚本和成品）、
现成做法（各家 CLI 的 skills 里对得上的）、定案（交接里程序搜出的旧定案条数）。不靠接活的人自己想起来去搜。
来源：用户 11-10「都做」，同意的方案第 1 条原文：「知道世界现在什么样。开工前程序列出这件活手里现成的东西
（上一棒的脚本、成品、定案），不靠它自己想起来去搜。今天试过让它自己搜，36 件被骂的只提醒到 4 件，不够。」
只做字面匹配，不调模型；出任何错只少这一节，不拦交活。行数有上限：清单列得太长等于没列。
阈值和条数在被骂回放上调过（#1362，~/.bothouse/roles/maomao/notes/indep1362/eval.md）。
命令行：_existing.py <交接文件> ["<任务>"] [--before <ISO 时间>]  → 打出那一节（不改文件）。"""
import http.client, importlib.util, json, math, os, re, shlex, subprocess, sys, time
from datetime import datetime
from pathlib import Path

# 下面几个值是初定后在被骂回放上实测过的（eval.md：17 件「现成的没用」列到 10 件，平均每件 4 行左右）
MAX_TASKS = 2  # 来源：回放实测 eval.md
MAX_SKILLS = 2  # 来源：回放实测 eval.md
MAX_FILES = 3  # 来源：回放实测 eval.md（上一棒交接里写到的文件，新的在前）
TASK_MIN = 4.0  # 来源：回放实测 eval.md（上一棒最低分）
SKILL_MIN = 3.0  # 来源：回放实测 eval.md（现成做法最低分）
COMMON = 0.15  # 来源：回放实测 eval.md（出现在这么多比例文档里的词不算）
HOME = Path.home()
# 各家 CLI 的 skill 目录（有就读）：Claude Code、Codex、通用 .agents、Gemini
SKILL_DIRS = [HOME / ".claude" / "skills", HOME / ".codex" / "skills", HOME / ".agents" / "skills", HOME / ".gemini" / "skills"]
# 程序自己追加的节（旧定案、原话出处、交回骨架、本节等）不当查询词；其余派活人写的节都算
PROGRAM_SECS = ("程序", "交回骨架", "手里现成的", "必须先出方案", "转交结果")
_CJK = re.compile(r"[一-鿿]+")
_LAT = re.compile(r"[A-Za-z][A-Za-z0-9_-]{2,}")
_NUM = re.compile(r"#(\d{3,5})")
_PATH = re.compile(r"(?<![\w.:/])(?:~/|/)[\w.~-][^\s`'\"，。；、）)」：*<>|]*")  # 绝对路径和 ~/ 路径；列之前查它在不在
STOP = set("用户 交接 工作区 任务 一下 什么 这个 那个 我们 你们 现在 已经 没有 就是 可以 时候 然后 还是 不是 因为 所以 一个 这件 这次 "
           "主角 角色 做成 改成 做完 交回 开工 汇报 问题 东西 需要 要求 程序 原话 总目 目标 范围 参照 实现 验收 设定 现成 "
           "外部 系统 现有 开发 安排 效果 功能 做法 如何 the and for with from this that into".split())
# 不当「现成的」列：记忆库、派活工具本身、程序附的原话导出、会话记录、系统和装好的程序
SKIP_PATH = re.compile(r"/wiki/|/\.bothouse/collaboration/|CLAUDE\.md$|\.原话\.md$|/notes/handoff-|/\.claude/projects/"
                       r"|^/(Applications|usr|bin|sbin|System|Library|etc|dev|private|opt/homebrew)(/|$)|/\.local/bin/|^/$|^/tmp/?$")


def _sections(text, names):
    out, on = [], False
    for ln in text.splitlines():
        if ln.lstrip().startswith("#"):
            on = any(n in ln for n in names)
            continue
        if on:
            out.append(ln)
    return "\n".join(out)


def _written(text):
    """派活人写的部分：去掉程序追加的节。"""
    out, on = [], True
    for ln in text.splitlines():
        if ln.lstrip().startswith("#"):
            on = not any(n in ln for n in PROGRAM_SECS)
        if on:
            out.append(ln)
    return "\n".join(out)


def terms(text):
    """查询/文档的词：中文两字一组、三个字母以上的英文词（小写）；去掉常用词。"""
    out = set()
    for run in _CJK.findall(text):
        out.update(run[i:i + 2] for i in range(len(run) - 1))
    out.update(w.lower() for w in _LAT.findall(text))
    return {t for t in out if t not in STOP}


def _ts(s):
    try:
        normalized = re.sub(r"\.\d+", lambda match: match[0][:7].ljust(7, "0"), s)
        return datetime.fromisoformat(normalized.replace("Z", "+00:00")).timestamp()
    except (TypeError, ValueError):
        return None


def _rec_time(r):
    """记录交回或做完的时刻（秒）；都没有返回 0。"""
    for k in ("returned_at", "review_accepted_at", "bound"):
        t = _ts(r.get(k))
        if t:
            return t
    return 0.0


def _goal_of(where, cache):
    """（交接全文, 标题及各代交接的目标）。"""
    if not where:
        return "", ""
    if where not in cache:
        try:
            txt = Path(where).read_text(encoding="utf-8", errors="ignore")
        except OSError:
            txt = ""
        title = next((ln.lstrip("# ").strip() for ln in txt.splitlines() if ln.startswith("# ")), "")
        goals = [_sections(txt[:6000], (section,))[:300] for section in ("总目标", "验收标准", "用户原话")]
        cache[where] = (txt, "\n".join([title, *goals]))
    return cache[where]


def existing_files(text, self_where=""):
    """交接里写到、现在还在的文件或目录（脚本、成品、工作目录），新的在前，最多 MAX_FILES 个。"""
    seen, out = set(), []
    for raw in _PATH.findall(text):
        p = raw.rstrip(".:,")
        full = os.path.expanduser(p)
        if full in seen or SKIP_PATH.search(full) or full == self_where or "<" in full:
            continue
        seen.add(full)
        try:
            out.append((os.stat(full).st_mtime, p))
        except OSError:
            continue
    out.sort(reverse=True)
    return [p for _, p in out[:MAX_FILES]]


def skill_docs(before=None, dirs=None):
    """[(名字, 描述, SKILL.md 路径)]；before 给了只要那时已有的（按文件创建时间）。"""
    out = []
    for d in dirs or SKILL_DIRS:
        if not d.is_dir():
            continue
        for f in sorted(d.glob("*/SKILL.md")):
            try:
                st = f.stat()
                if before and getattr(st, "st_birthtime", st.st_mtime) > before:
                    continue
                head = f.read_text(encoding="utf-8", errors="ignore")[:1500]
            except OSError:
                continue
            m = re.search(r"^description:\s*(.+)$", head, re.M)
            if f.parent.name not in {x[0] for x in out}:  # 同名 skill 装给几家 CLI 时只列一份
                out.append((f.parent.name, (m.group(1).strip() if m else ""), str(f)))
    return out


def _score(q, docs):
    """BM25 式打分：共有词按稀有程度加权，长文档打折；出现在超过 COMMON 比例文档里的词不算。返回 [(分, 共有词数)]。"""
    n = len(docs) or 1
    df = {}
    for d in docs:
        for t in d:
            df[t] = df.get(t, 0) + 1
    avg = sum(len(d) for d in docs) / n or 1
    out = []
    for d in docs:
        shared = [t for t in q & d if df[t] <= max(2, COMMON * n)]
        s = sum(math.log(1 + n / df[t]) for t in shared)
        out.append((s / (0.5 + 0.5 * len(d) / avg), len(shared)))
    return out


def _allow_record(r, bot="", key="", self_where="", iso=None):
    if iso is None:
        try:
            import datadir  # noqa: PLC0415
        except ImportError:
            return True
        iso = datadir.isolator()
    else:
        import datadir  # noqa: PLC0415
    if not iso.is_item_denied(r):
        return True
    if bot and iso.is_item_denied(r, bot):
        return False
    owner = datadir.item_owner_chat(r)
    if key and iso.isolated_chat_of(key) == owner:
        return True
    if self_where:
        real_self = os.path.realpath(self_where)
        for item in datadir._read_board_rows():
            if item.get("where") and os.path.realpath(item["where"]) == real_self:
                return datadir.item_owner_chat(item) == owner
    return False


def _task_finished(record):
    return bool(record.get("done_at")) or record.get("status") == "已完成"


def _task_scope(record):
    title = f"{record.get('what') or ''} {record.get('short') or ''}"
    kind = "调研/核查" if re.search(r"调研|核查|可行性|方案评估", title) else "事项"
    if _task_finished(record):
        stage = "已结束"
    elif record.get("backlog"):
        stage = "待办"
    elif record.get("returned_at"):
        stage = "已交回"
    else:
        stage = "在办"
    return f"本方任务板·{kind}{stage}"


def _matched_tasks(notes, task, self_where, before, records, bot, key, *, titles_only=False):
    q_text = _URL.sub(" ", task + "\n" + _written(notes))
    q = _goal_terms(q_text)
    cited = set(_NUM.findall(q_text))
    if records is None:
        records = _board_records()
    viewer = bot or os.environ.get("CC_PROJECT", "").strip()
    cur_key = key or os.environ.get("CC_SESSION_KEY", "").strip()
    me = os.path.realpath(self_where) if self_where else ""
    try:
        import datadir  # noqa: PLC0415
        iso = datadir.isolator()
    except ImportError:
        iso = None
    recs = [r for r in records if not r.get("paused") and not r.get("probe")
            and (not me or not r.get("where") or os.path.realpath(r["where"]) != me)
            and _allow_record(r, viewer, cur_key, self_where, iso=iso)
            and (before is None or 0 < _rec_time(r) < before)]
    cache = {}
    titles = [terms((rec.get("what") or "") + " " + (rec.get("short") or "")) for rec in recs]
    docs = titles if titles_only else [title | terms(_goal_of(rec.get("where") or "", cache)[1]) for title, rec in zip(titles, recs)]
    picked = [r for r in recs if str(r.get("id")) in cited]  # 交接里点名的编号直接算上一棒
    candidates = []
    for rec, title, doc, (score, count) in zip(recs, titles, docs, _score(q, docs)):
        overlap = len(q & doc)
        if rec in picked or not ((count >= 2 and score >= TASK_MIN) or overlap >= 3):
            continue
        candidates.append(((overlap, len(q & title), score, _rec_time(rec)), rec))
    candidates.sort(key=lambda pair: pair[0], reverse=True)
    while candidates and len(picked) < MAX_TASKS:
        best = candidates[0][0][0]
        seen = {_task_finished(rec) for rec in picked}
        index = next((pos for pos, (rank, rec) in enumerate(candidates)
                      if rank[0] >= best - 1 and _task_finished(rec) not in seen), 0)
        picked.append(candidates.pop(index)[1])
    return picked[:MAX_TASKS]


def comparison_progress(topic, bot, key):
    progress = []
    for record in _matched_tasks("", topic, "", None, None, bot, key, titles_only=True):
        number = record.get("id")
        if type(number) is int and number > 0:
            progress.append(f"#{number} {_task_scope(record).split('·')[-1]}")
    return progress


def listing(notes, task="", self_where="", before=None, records=None, skill_dirs=None, bot="", key="", *, comparison=False):
    """开工要看的现成东西，一行一样；没有返回 []。before（秒）给了只看那时已有的（回放用）。"""
    q = _goal_terms(_URL.sub(" ", task + "\n" + _written(notes)))
    cache = {}
    lines = []
    for record in _matched_tasks(notes, task, self_where, before, records, bot, key):
        state = _task_state(record, comparison=comparison) if before is None else record.get("status") or ""
        title = record.get('short') or (record.get('what') or '')[:40]
        scope = _task_scope(record)
        if comparison:
            fact = f"- 【{scope}】#{record.get('id')}「{title}」{state}。"
            lines.append(" ".join(fact.splitlines()))
            continue
        where = record.get("where") or ""
        body = _goal_of(where, cache)[0]
        files = existing_files(body, os.path.realpath(where))
        when = record.get("done_at") or record.get("at") or ""
        line = (f"- 【{scope}，仅作跟进线索】#{record.get('id')}「{title}」"
                f"（{'，'.join(value for value in (state, when) if value)}）")
        if where:
            line += f"：{where}"
        if files:
            line += "；里面写到、现在还在：" + "、".join(files)
        lines.append(" ".join(line.splitlines()))
    sk = skill_docs(before, skill_dirs)
    sdocs = [terms(name.replace("-", " ") + " " + desc) for name, desc, _ in sk]
    for (s, k), i in sorted(zip(_score(q, sdocs), range(len(sk))), key=lambda x: -x[0][0])[:MAX_SKILLS]:
        if k >= 2 and s >= SKILL_MIN:
            name, desc, path = sk[i]
            source = f"- 【本方操作指南】{name}（仅供查阅）" if comparison else f"- 【本方操作指南】现成做法 {name}：{desc[:60]}（{path}）"
            lines.append(" ".join(source.splitlines()))
    dec = [ln for ln in _sections(notes, ("旧定案",)).splitlines() if ln.strip().startswith("-") and "没搜到" not in ln and "没搜成" not in ln]
    if dec:
        lines.append(f"- 定案：交接里「旧定案（程序搜出）」节 {len(dec)} 条，开工前读")
    if not lines:
        return []
    return ["按目标匹配的本方线索。任务标题只说明工作范围，先核实成果，复用已有、接续在办，只补确认的缺口。"] + lines


# ---- 主角色提方案前（#1436，用户 11-11「感觉你对我们整个系统这个边界能力，还有它稀有功能不清晰，都说一开始就说没有记忆」）----
# 主角色在聊天频道要加东西、改机制时，同一份清单也给它：系统自带的能力（`bothouse about`「能做什么」节，产品说明本身）
# + 做过的同类活和现成做法（同 listing）。只在用户这句是在要方案、要加或改机制时列（PROPOSAL），平时不列。
PROPOSAL = re.compile(r"架构|机制|方案|怎么搞|怎么弄|怎么设计|设计一|加个|加一个|新做|新增|做一套|搞一套|重构|改革|改造|下一代|能力边界|有没有现成")


def _features():
    import datadir
    spec = importlib.util.spec_from_file_location("_bridge", Path(__file__).with_name("_bridge.py"))
    bridge = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(bridge)
    client = bridge.UnixHTTP(datadir.data_dir() / "run" / "api.sock", timeout=0.5)
    try:
        client.request("GET", "/features")
        response = client.getresponse()
        return json.loads(response.read()) if response.status == 200 else {}
    finally:
        client.close()


def _switch_caps(snapshot, bot):
    rows = []
    for switch in snapshot.get("features") or []:
        project = switch.get("project") or ""
        if project and project != bot:
            continue
        running = switch.get("running")
        state = "已启用" if running is True else "已停用" if running is False else "启用未核实"
        if switch.get("pending_restart"):
            state += "，配置已改待重启"
        if switch.get("unconfigured"):
            state += "，服务未配置"
        service = (snapshot.get("services") or {}).get(switch["key"]) or {}
        if service.get("state"):
            state += f"，服务 {service['state']}"
        rows.append(f"{switch['name']}（已实现，{state}，实测未核实，/features {project or '全局'}/{switch['key']}）")
    return rows


def about_caps(cmd=None, *, bot=""):
    """按本轮的桥和角色取产品说明与运行值。显式指定替代命令时不混入本机开关。"""
    try:
        command = (cmd or os.environ.get("BOTHOUSE_CTX_CMD") or "bothouse ctx").removesuffix(" ctx")
        exe = shlex.split(command)[0] if command.startswith(("'", '"')) else command
        out = subprocess.run([exe, "about"], capture_output=True, text=True, encoding="utf-8", timeout=5, check=True).stdout
    except (OSError, subprocess.SubprocessError, ValueError):
        out = ""
    body = _sections(out, ("能做什么",))
    caps = []
    for ln in body.splitlines():
        m = re.match(r"^- \*\*(.+?)\*\*[：:]\s*(.+)$", ln.strip())
        if m:
            caps.append(f"{m.group(1)}（about 已列，启用和实测未核实）：{m.group(2)}")
    if cmd is None:
        try:
            switches = _switch_caps(_features(), bot or os.environ.get("CC_PROJECT", ""))
        except (ImportError, OSError, http.client.HTTPException, ValueError, KeyError, TypeError, AttributeError):
            switches = []
        caps.extend(switches or ["运行开关未核实（/features 不可用）"])
    return caps


_URL = re.compile(r"https?://[^\s，。！？]+")
COMPARE = re.compile(r"对比|比起|相比|差在哪|差别|区别|差距|有何不同|有什么不同|比一比|跟我们比|和我们比|比我们|和咱们比|跟咱们比|差多少|差什么|还差啥|和我们.{0,8}怎么比")
DISPATCH = re.compile(r"派活|派工|派给|交给工作区|安排(?=.{0,12}(?:开发|实现|改造|接入|做))|让(?=.{0,10}(?:开发|实现|接入))")


def needs_inventory(text):
    return any(pattern.search(text or "") for pattern in (PROPOSAL, COMPARE, DISPATCH))


def _goal_terms(text):
    for pattern in (_URL, COMPARE, DISPATCH, PROPOSAL):
        text = pattern.sub(" ", text)
    return terms(text)


def _comparison_source(text):
    for clause in re.split(r"[，。！？；,!?;\n]", text):
        match = re.search(r"(?:外部平台|外部系统|其他平台|别家|别人家|对方|他们|竞品)", clause)
        if not match:
            continue
        excerpt = COMPARE.split(clause[match.start():], maxsplit=1)[0]
        excerpt = re.split(r"(?:和|跟|与|相对)(?:我们|咱们|本方|我方)", excerpt)[0].strip()
        if not (len(match.group()) < len(excerpt) <= 160) or re.search(r"我们|咱们|本方|我方|是否|有没有|吗|如何|怎么|能否", excerpt):
            continue
        return f"- 【外部·用户描述】{json.dumps(excerpt, ensure_ascii=False)}。仅作比较条件，未说明的对象、时机和反馈未知，实际实现未核实。"
    return "- 【外部】没有明确归属的描述，外部情况未知。"


def proposal_listing(text, records=None, cmd=None, bot="", key="", runtime=()):
    """用户这句在要方案、要加或改机制 → 提方案前要看的现成东西（系统自带能力 + 做过的同类活 + 现成做法），一行一样；否则 []。"""
    if not needs_inventory(text):
        return []
    comparing = COMPARE.search(text)
    planning = DISPATCH.search(text) or PROPOSAL.search(text)
    caps = about_caps(cmd, bot=bot)
    leads = listing("", text, records=records, bot=bot, key=key, comparison=bool(comparing))[1:]
    keywords = _goal_terms(text)
    matches = [(len(keywords & terms(cap)), cap) for cap in caps]
    matches.sort(key=lambda pair: -pair[0])
    selected = [cap for count, cap in matches[:3] if count >= 2 or (count and len(keywords) == 1)]
    rows = [f"- 【本方·当前环境】{detail}" for detail in runtime if detail]
    if not (selected or leads or rows or comparing) and PROPOSAL.search(text):
        selected = caps[:3]
    catalog = [f"- 【本方·产品目录】{cap}" for cap in selected]
    rows.extend(leads + catalog if comparing else catalog + leads)
    if not rows:
        rows.append("- 【本方】系统目录和同类事项未匹配，覆盖范围未核实。")
    if comparing:
        rows.insert(0, _comparison_source(text))
        rows = [f"- [{number}] {row.removeprefix('- ')}" for number, row in enumerate(rows, 1)]
        guidance = "比较事实可按编号逐条引用。保留各自的对象、时机和范围。未核实只表示未知。任务进度和指南不能证明功能可用。"
    else:
        guidance = "逐项核对本方现成能力的依据、接收方、触发时机和反馈。区分实现、启用和实测。任务进度、调研和指南不能证明功能可用。"
    if planning:
        guidance += "核对历次取舍，已有直接复用，在办接原单，未知先核查，只派确认缺的部分。"
    return [guidance] + rows


def _task_state(record, *, comparison=False):
    state = [record.get("status") or ""]
    if record.get("pr_merge"):
        state.append("已合并")
    if record.get("deployed"):
        state.append("已部署")
    verdict = record.get("_verdict") or {}
    since = max(_ts(record.get(field)) or 0 for field in ("bound", "returned_at"))
    if since and (_ts(verdict.get("at")) or 0) >= since and verdict.get("action") in ("pass", "reject"):
        result = "通过" if verdict["action"] == "pass" else "退回"
        state.append(f"验收{result} {verdict['at']}（verdicts.json #{record['id']}）")
    elif record.get("review_rejected"):
        state.append("验收退回")
    elif _ts(record.get("review_accepted_at")) and _ts(record["review_accepted_at"]) >= since:
        state.append(f"验收登记 {record['review_accepted_at']}")
    elif record.get("returned_at") and not _task_finished(record):
        state.append("已交回待验收")
    progress = "，".join(filter(None, state))
    capability = "启用未核实" if record.get("pr_merge") or record.get("deployed") else "实现和启用未核实"
    evidence = _test_evidence(record) or "实测未核实"
    if comparison:
        return "。".join(filter(None, (progress, f"功能{capability}，{evidence}")))
    return "，".join(filter(None, (progress, capability, evidence)))


def _test_evidence(record):
    binding = record.get("pr_binding") or {}
    if not isinstance(binding, dict) or not binding.get("bound") or binding["bound"] != record.get("bound"):
        return None
    match = re.fullmatch(r"https://github\.com/([\w.-]+)/([\w.-]+)/pull/([1-9]\d*)", binding.get("url") or "")
    if not match:
        return None
    import datadir
    root = datadir.guard(os.environ.get("MERGE_EVIDENCE_DIR") or datadir.data_dir() / "merge-evidence")
    source = Path(root) / f"github-{match[1]}_{match[2]}-{match[3]}.json"
    try:
        entries = json.loads(source.read_text(encoding="utf-8"))
        for entry in reversed(entries):
            commit = entry.get("commit", "")
            if not re.fullmatch(r"[0-9a-f]{7,40}", commit) or not entry.get("proof") or not entry.get("entry") or not entry.get("login"):
                continue
            if (_ts(entry.get("at")) or 0) < (_ts(binding["bound"]) or float("inf")):
                continue
            if all(Path(path).is_file() and Path(path).stat().st_size for path in entry["proof"]):
                return f"历史入口实测仅限 {commit[:12]}（{source.name}），当前版本未核实"
    except (OSError, TypeError, AttributeError, ValueError):
        return None


def _board_records():
    """任务板上做完的和进行中的活（../gate/board.py）。读不到返回 []。
    自动收起的暂停条目（auto_pruned）不是做完，是作废的暂停活，不当「上一棒」列（同 board.done_item）。"""
    try:
        import board  # noqa: PLC0415  调用方已把 gate 目录放进 sys.path
        latest = {row["id"]: row for row in board.done_records()}
        latest.update((row["id"], row) for row in board.items())
    except Exception:  # noqa: BLE001
        return []
    try:
        import datadir
        verdicts = datadir.read_json("team-reports/verdicts.json", {})
    except ImportError:
        verdicts = {}
    records = []
    for row in latest.values():
        if row.get("auto_pruned") or row.get("archived"):
            continue
        verdict = verdicts.get(str(row["id"])) if isinstance(verdicts, dict) else None
        records.append(dict(row, _verdict=verdict) if isinstance(verdict, dict) else row)
    return records


if __name__ == "__main__":
    sys.path.insert(0, os.environ.get("GATE_DIR") or str(Path(__file__).resolve().parent.parent / "gate"))
    args = sys.argv[1:]
    before = None
    if "--before" in args:
        i = args.index("--before")
        before = _ts(args[i + 1])
        del args[i:i + 2]
    if not args:
        sys.exit(__doc__)
    t0 = time.time()
    rows = listing(Path(args[0]).read_text(encoding="utf-8"), args[1] if len(args) > 1 else "", args[0], before)
    print("\n".join(rows) or "（没有可列的）")
    print(f"（{time.time() - t0:.1f} 秒）", file=sys.stderr)
