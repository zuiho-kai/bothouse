"""懂你画像，每人一页（board #1160）。

Why (user 2026-11-07): 「现在我们有对每个用户去做人物画像吗，例如还有zzzx，我想把这个做成一个产品能力，因为我们这个之后会
往团队那边扩展」; 11-03 「这个应该默认的呀」. Before this the wiki had one 「懂你」 page (the owner's, rewritten nightly from
his words) and the gate pushed it to every session whoever was talking.

Now each person a bridge has heard has a page, rewritten nightly from that person's own words:

  words   <session record store>/people/<platform>-<sender id>.jsonl, one record per message the person sent, written
          by the bridge (bridge/core/people_said.go; several bots on one machine each write the same message, the
          copies are dropped here: same ts second and text)
  page    <wiki>/<PROFILE_DIR>/profile-<platform>-<sender id>.md, same five sections, line format and 「历史」 as the
          owner's page had (SOP below, moved here from ingest.py profile_pass); a person with few words gets a thin page
  push    the gate's /context pushes the page of whoever sent the turn's message (contrib/gate/ctxsvc.py
          profile_items), nobody else's
  roles   the owner's page also goes into the roles' instruction files, which every session reads anyway (to_roles,
          #1757); the gate then stops pushing it to those roles

  run(repo, lo, hi, ask, log, skip=(), commit=True)   rewrite the page of each person who said something in [lo, hi)
  rewrite(repo, key, name, transcript, citations, ask, log)   one person's page from a transcript of his USER lines
  to_roles(page, key, personas, state)   the owner's 「现状」 into each role's instruction file
"""
import calendar, json, os, re, time
import lossless  # 无损兜底：重写漏的旧行原样补进「历史」（11-18 反思）
from pathlib import Path

PROFILE_DIR = "tooling/workflow/workflow/preferences"  # same as the gate's GATE_PROFILE (bridge/core/gate_proc.go)
PAGE = "profile-{key}.md"
PROFILE_LINES = 20  # 方案 11-02 11:30「二十行左右」，用户 11:5x 回「做」
SECTIONS = ("判断标准", "在意什么", "说话和情绪", "审美口味", "生活和兴趣")
# 行尾可带论坛的楼层帖标注（<!-- 帖 … -->）：带标注的行仍是现状行（同 ingest.py PROFILE_LINE，#1757）
LINE = re.compile(r"^- (.+)（(\d\d-\d\d)「(.+?)」）(?:\s*<!--.*-->)?\s*$")
TAG = re.compile(r"\s*<!--.*-->\s*$")
HISTORY = "历史"
MAX_CHARS = 240_000  # 每次模型调用的输入上限；同 budget.MAX_CHARS（本文件会单独装进主 wiki 的 bin/ 被 gate 引用，那里没有 budget.py；test_wiki_limits 比对）
KEY = re.compile(r"[A-Za-z0-9._-]{1,120}")
SECRET = re.compile(r"(?i)(sk-[A-Za-z0-9_-]{16,}|ghp_[A-Za-z0-9]{20,}|xox[abp]-[A-Za-z0-9-]{10,}|"
                    r"(?:token|password|passwd|secret|api[_-]?key)\s*[:=]\s*\S+)")

SOP = """你在给一位用户的 AI 个人助手团队写「懂你」画像。这一页只写 {name} 这一个人。助手不是纯干活的工具，是他的个人助手：
要懂他是谁、他怎么判断好坏、他在意什么、他说话的习惯和情绪、他的审美和口味。

输入：A. 上一版画像（P 编号: 行）。B. TRANSCRIPT：{name} 自己说的话（USER 行，带 U 编号和频道、时间），只有他的话。

任务：重写一页画像，约 {n} 行，分这几节（每节 0–6 行；他话少就写少，没依据的节空着，不凑）：
- 判断标准：他怎么判断一件事做得好不好
- 在意什么：他看重的东西、他讨厌的东西
- 说话和情绪：他说话的习惯；他着急、骂人、夸人时分别是什么意思，想要助手怎么回应
- 审美口味：视觉、文案、产品上的口味
- 生活和兴趣：工作以外的他（闲聊里看出来的）

规则：
1. 每行一句「他……，所以……」式的描述：前半是观察，后半是助手该怎么做；≤70 字。
2. 每行要有出处：沿用旧行填 keep（P 编号，原样保留）；新写或改写的行填 id（一个 USER 行的 U 编号）和 quote（从那行逐字摘 ≤24 字）。
   没有原话依据的不写。
3. 证据不能只来自挨骂：他夸过的、他接着往下走的（默认收下）、闲聊里聊的，都要用上。
4. 新证据和旧行冲突或更准 → 写新行替掉它（不填 keep）；同义的合成一行；仍然准的旧行填 keep 保留。
5. 不写隐私（住址、证件、健康、家人、财务账户、密码、真实姓名）和密钥；不写具体项目事实（型号、价格、路径），那是事实类记忆。
6. 写的是「他这个人」，不是规则清单；读起来像一个很熟的人写的。
7. 最要紧的是能预测他的反应：什么情况下他会追问「为什么」、什么会让他不满或发火、什么他会直接收下或夸，
   写进「判断标准」「说话和情绪」两节；反复出现的反应优先于只出现一次的。

只输出 JSON，不要别的文字：
{{"lines": [{{"section": "判断标准|在意什么|说话和情绪|审美口味|生活和兴趣", "text": "...", "keep": "<P 编号或空串>", "id": "<U 编号或空串>", "quote": "..."}}]}}

A. 上一版画像：
{old}
{fix_part}
B. TRANSCRIPT：
"""
# 主人那页多给一份「近几天他纠正助手的原话」（#1902，夜间标注 tags.jsonl 里判成纠正的那句）：模型给每行记对得上的 K 编号，
# 程序数次数、节内按次数排先后，次数只标进角色说明（to_roles），不进页（lossless 整行比对）
FIX_RULE = """
9. 每行（沿用的旧行也要）再填 fix：C 里哪几句纠正的正是这行说的事（助手没照这行做才挨的那句），写 K 编号列表，如 "fix": ["K0"]；
   一句纠正只记到最对得上的那一行，哪行都对不上就不记。fix 只用来给行排先后，不影响这行写不写、留不留。

C. 近 {days} 天他纠正助手的原话：
{fixes}
"""
COUNTS = {}  # 这次重写数出来的 {key: {现状行（去掉帖标注）: 近几天被纠正次数}}，to_roles 标在行尾


def store():
    return Path(os.path.expanduser(os.environ.get("AGENT_SESSIONS_DIR") or "~/.local/share/agent-sessions"))


def page_rel(key, repo=None):
    directory = PROFILE_DIR
    if repo is not None and (Path(repo) / ".bothouse-role").exists():
        # Source: setup_wiki.py registers misc for role dream pages; the main wiki's tooling tree is private.
        config = Path(repo) / "config.json"
        cfg = json.loads(config.read_text()) if config.exists() else {}
        directory = cfg.get("dream_dir", "misc")
    return f"{directory}/{PAGE.format(key=key)}"


def _ts(iso):
    try:
        return calendar.timegm(time.strptime(iso[:19], "%Y-%m-%dT%H:%M:%S"))
    except (TypeError, ValueError):
        return None


def own_text(text):
    """The person's own words of a recorded message: a quoted reply the platform put in front is dropped
    ("[replying to X: …*]\\n…", "[回复 X：…] …"), as ingest.py speakers() does."""
    t = text.strip()
    if t.startswith("[replying to"):
        end = re.search(r"\*\]\n", t)
        cut = end.end() if end else t.rfind("]\n") + 2
        t = t[cut:] if cut >= 2 else ""
    t = re.sub(r"^\[回复 [^：:\]]{1,40}[：:][^\]]*\] ?", "", t)
    return re.sub(r"<@!?\d+>\s*", "", t).strip()


def _iso_datadir():
    try:
        import ingest as _ing  # noqa: PLC0415
        if hasattr(_ing, "_iso_datadir"):
            return _ing._iso_datadir()
    except Exception:  # noqa: BLE001
        pass
    import importlib.util
    cands = []
    if os.environ.get("GATE_DIR"):
        cands.append(Path(os.environ["GATE_DIR"]).expanduser())
    for k in ("BOTHOUSE_DATA_DIR", "GATE_SETUP_DIR", "CC_DATA_DIR"):
        if os.environ.get(k):
            cands.append(Path(os.environ[k]).expanduser() / "gate")
    cands += [Path(__file__).resolve().parents[2] / "gate", Path.home() / ".bothouse" / "gate"]
    for g in cands:
        p = g / "datadir.py"
        if p.is_file():
            spec = importlib.util.spec_from_file_location("_iso_datadir", str(p))
            mod = importlib.util.module_from_spec(spec)
            spec.loader.exec_module(mod)
            return mod
    return None


def people_words(lo, hi, root=None):
    """{key: (latest name, [(ts, channel, text)])} of every person's messages in [lo, hi), oldest first."""
    out = {}
    dd = _iso_datadir()
    d = (root or store()) / "people"
    for f in sorted(d.glob("*.jsonl")) if d.is_dir() else []:
        key = f.stem
        if not KEY.fullmatch(key):
            continue
        seen, rows, name = set(), [], key
        for line in f.read_text(encoding="utf-8", errors="replace").splitlines():
            try:
                r = json.loads(line)
            except ValueError:
                continue
            ts = _ts(r.get("ts") or "")
            text = own_text(str(r.get("text") or ""))
            if ts is None or not (lo <= ts < hi) or not text:
                continue
            ch = r.get("channel") or ""
            if dd and dd.isolated_chat_of(ch, ts=ts):
                continue
            if (int(ts), text) in seen:
                continue
            seen.add((int(ts), text))
            name = r.get("speaker") or name
            rows.append((ts, ch, text))
        if rows:
            out[key] = (name, sorted(rows))
    return out


def transcript_of(rows, citations):
    """USER lines with U ids; citations[U] = (MM-DD, "HH:MM channel", text) as ingest.py said_lines()."""
    lines = []
    for ts, ch, text in rows:
        day, hm = time.strftime("%m-%d", time.localtime(ts)), time.strftime("%H:%M", time.localtime(ts))
        text = SECRET.sub("[REDACTED]", text)
        key = f"U{len(citations) + 1}"
        citations[key] = (day, f"{hm} {ch}", text)
        lines.append(f"USER [{day} {hm}] {key} ({ch}): {text}")
    return "\n".join(lines) + "\n"


def read_page(text):
    """画像页 → (现状行 [(节, 原行)], 历史行)。"""
    cur, hist, part, sec = [], [], None, ""
    for ln in text.split("\n"):
        if ln.startswith("## "):
            part = ln[3:].strip()
        elif ln.startswith("### "):
            sec = ln[4:].strip()
        elif part == "现状" and LINE.match(ln):
            cur.append((sec, ln))
        elif part and (ln.startswith("- ") or ln.startswith("  ")):
            # 历史行；也收现状里对不上格式的行、别人加的其他「##」节的行——重写时不丢（11-15 被 lossless 拒提交）
            # 缩进的子条目原样收（11-17 夜主人那页漏了 2 行子条目，整页被拒）
            hist.append(ln)
    return cur, hist


def _norm(t):
    return re.sub(r"[\s，。,.！!？?、：:「」\"'…~～]+", "", t or "")


def as_list(v):
    return v if isinstance(v, list) else []


def rewrite(repo, key, name, transcript, citations, ask, log, rel=None, sop=None, n=PROFILE_LINES,
            head_lines=None, fixes=None, days=7):
    """One person's page from `transcript` (his USER lines). `ask(prompt)` answers JSON. Returns (说明, 写了的文件)
    (说明 "" = not written). A rewrite keeps the old page unless at least half its lines (≥ 1) come back good."""
    rel = rel or page_rel(key, repo)
    page = Path(repo) / rel
    old_text = page.read_text(encoding="utf-8") if page.exists() else ""
    cur, hist = read_page(old_text)
    old = "\n".join(f"P{i}: [{s}] {TAG.sub('', l[2:])}" for i, (s, l) in enumerate(cur)) or "（暂无，第一次写）"
    fix_part = "" if fixes is None else FIX_RULE.format(
        days=days, fixes="\n".join(f"K{i}: {t}" for i, t in enumerate(fixes)) or "（没有）")
    head = (sop or SOP).format(n=n, old=old, name=name, fix_part=fix_part)
    room = MAX_CHARS - len(head)
    ans = ask(head + (transcript[-room:] if len(transcript) > room else transcript))
    good, seen, hits = [], set(), {}  # hits: {行: 对得上的 K 编号}
    for x in as_list(ans.get("lines") if isinstance(ans, dict) else None):
        if not isinstance(x, dict) or str(x.get("section")) not in SECTIONS:
            continue
        sec, keep = str(x["section"]), str(x.get("keep") or "").strip().lstrip("Pp")
        if keep.isdigit() and int(keep) < len(cur):
            line = cur[int(keep)][1]
        else:
            ev = citations.get(str(x.get("id") or "").strip())
            text, q = str(x.get("text") or "").strip().rstrip("。"), str(x.get("quote") or "").strip()
            if q and _norm(q) and (not ev or ev[0] == "?" or _norm(q) not in _norm(ev[2])):
                # 模型常漏填或填错 U 编号（11-04 夜丢了 8 条，id 全空）：按原话逐字回查这个人的行补出处（用户 11-05「改吧」）
                ev = next((e for e in citations.values() if e and e[0] != "?" and _norm(q) in _norm(e[2])), ev)
            if not ev or ev[0] == "?" or not text or not q or len(q) > 40 or _norm(q) not in _norm(ev[2]) \
                    or "（" in text[-3:]:
                log(f"profile {key}: line dropped (no matching quote): {x}")
                continue
            line = f"- {text}（{ev[0]}「{q}」）"
        if line not in seen:
            seen.add(line)
            good.append((sec, line))
        if fixes:  # 次数由程序数：只认 C 里真有的编号，同一句不重复算；模型没填、填错就是 0
            ks = {int(k) for k in (str(v).strip().lstrip("Kk") for v in as_list(x.get("fix"))) if k.isdigit()}
            hits.setdefault(line, set()).update(k for k in ks if k < len(fixes))
    need = min(n // 2, max(1, len(cur) // 2))
    if len(good) < need:
        log(f"profile {key}: only {len(good)} good lines (need {need}), last version kept")
        return "", []
    keep = {l for _, l in good}
    gone = [l for _, l in cur if l not in keep]
    stem = Path(rel).stem
    out = head_lines(stem, name) if head_lines else [
        "---", f"name: {stem}",
        f"description: 懂你：{name} 的画像（判断标准、在意什么、说话和情绪、审美口味、生活和兴趣），每行带原话出处，他发消息时注入",
        "metadata:", f"  scope: 助手对 {name}（{key}）这个人的整体画像，夜间 dream 只从他自己的原话滚动重写",
        "---", f"# 懂你：{name}", ""]
    # 这行不带日期：带日期的话每次重写它都变，wiki 的无损检查（lossless.py）会把旧行当成丢了，整页提交被拒
    # （11-06 夜主人那页就这样没提交上）；哪天重写看 log.md
    out += ["夜间 dream 只从他自己的原话重写，新说法替掉旧说法，旧行原样挪进「历史」；他发消息的会话推「现状」一节。",
            "", "## 现状"]
    # 只排先后（#1902）：节内按次数降序，节按节里最高次数降序；sorted 稳定，没给 fixes 或全 0 时照原来的先后
    n_of = {l: len(hits.get(l, ())) for _, l in good}
    rows_of = {sec: sorted((l for s, l in good if s == sec), key=lambda l: -n_of[l]) for sec in SECTIONS}
    for sec in sorted(SECTIONS, key=lambda s: -max((n_of[l] for l in rows_of[s]), default=0)):
        out += ([f"### {sec}"] + rows_of[sec]) if rows_of[sec] else []
    if fixes is not None:
        COUNTS[key] = {TAG.sub("", l): k for l, k in n_of.items()}
        log(f"profile {key}: 近 {days} 天纠正 {len(fixes)} 句，对上 {sum(1 for k in n_of.values() if k)}/{len(n_of)} 行")
    hist_all = list(dict.fromkeys(gone + hist))
    # 兜底：旧页哪行在新页里都找不到（lossless.lost，同 pre-commit 的判法），原样补进「历史」再写（11-18 反思）
    lost = lossless.lost(old_text, "\n".join(out + hist_all), rel)
    if lost:
        log(f"profile {key}: {len(lost)} old line(s) not kept by the rewrite, moved to 历史 verbatim")
        hist_all += lost
    out += (["", "## " + HISTORY] + hist_all) if hist_all else []
    page.parent.mkdir(parents=True, exist_ok=True)
    page.write_text("\n".join(out) + "\n", encoding="utf-8")
    files = [rel]
    readme = page.parent / "README.md"
    if readme.exists() and f"({page.name})" not in readme.read_text(encoding="utf-8"):
        readme.write_text(readme.read_text(encoding="utf-8").rstrip("\n") +
                          f"\n- [{stem}]({page.name}) — 懂你：{name[:20]}\n", encoding="utf-8")  # wiki lint: 一行 ≤120 字
        files.append(str(readme.relative_to(repo)))
    return f"{len(good)} lines, {len(gone)} replaced", files


def run(repo, lo, hi, ask, log, skip=(), deadline=None, root=None, fixes_for=None, days=7):
    """Rewrite the page of each person (not in `skip`) who said something in [lo, hi). Returns {key: 说明} and the
    files written (the caller commits them with log.md). `fixes_for(key)`: that person's recent corrections (list) to
    rank lines by (#1902), None = not ranked."""
    done, files = {}, []
    for key, (name, rows) in people_words(lo, hi, root).items():
        if key in skip:
            continue
        if deadline and time.time() > deadline:
            log("profile: night budget used up, the rest waits for tomorrow")
            break
        cites = {}
        try:
            what, fs = rewrite(repo, key, name, transcript_of(rows, cites), cites, ask, log,
                               fixes=fixes_for(key) if fixes_for else None, days=days)
        except Exception as e:  # noqa: BLE001 — one person's failed call does not stop the others
            log(f"profile {key} failed: {type(e).__name__}: {e}")
            continue
        if what:
            done[key] = f"{name}: {what}"
            files += fs
    return done, files


# 主人画像进角色说明（#1757，用户 11-17「根因是他召回的效果不好……对我的那个人物画像没有清晰的认知」「这个方向对，具体做法有点笨」）：
# 角色说明文件（CLAUDE.md / AGENTS.md / GEMINI.md）每个会话本来就读，主人那页的「现状」夜里写进去，不靠每轮推送。
# 说明文件自己写明要哪种，两样都没有的不动：
#   一行 `@owner-profile.md`：Claude Code 的引用，只认说明文件所在目录里的文件（目录外的要人点过同意才读，11-17 实测）
#       → 写它旁边的 owner-profile.md
#   一对标记 ROLE_MARKS：codex、agy 的说明文件不认引用（11-17 实测）→ 换掉标记之间那段
# 带上了的角色记进 state（bots.json 旁的 ROLE_STATE），gate 对这些角色不再推这个人那页（ctxsvc.profile_items）。
ROLE_FILE = "owner-profile.md"
ROLE_MARKS = ("<!-- owner-profile:start -->", "<!-- owner-profile:end -->")
ROLE_STATE = "owner-profile.json"


def keep_old(f, role, keep, kept):
    """覆盖角色说明前留底（#2311）：旧文件原样存进 `keep`/<角色>-<文件名>.prev（同人设改前留底的
    ~/wiki/rules/history/persona/ 约定；一个角色一份，更早的靠 wiki 的 git 留）。不叫 .md：留底整份覆盖，
    lossless 钩子会把被换掉的旧画像行当成丢了拒收（它只查 .md）。留底路径追加进 `kept`。"""
    if keep is None or not f.is_file():
        return
    dst = Path(keep) / f"{role}-{f.name}.prev"
    old = f.read_text(encoding="utf-8")
    if dst.is_file() and dst.read_text(encoding="utf-8") == old:
        return
    dst.parent.mkdir(parents=True, exist_ok=True)
    dst.write_text(old, encoding="utf-8")
    kept.append(dst)


def restore(role, target, keep):
    """把 `keep` 里 `role` 的留底写回 `target`（覆盖后恢复旧版）。返回用的留底文件。"""
    target = Path(target).expanduser()
    src = Path(keep) / f"{role}-{target.name}.prev"
    target.write_text(src.read_text(encoding="utf-8"), encoding="utf-8")
    return src


def to_roles(page, key, personas, state, counts=None, days=7, keep=None, kept=None):
    """`page`（主人 `key` 那页）的「现状」→ `personas` {角色: 说明文件} 里要它的那些；名单写进 `state`。返回带上了的角色。
    `counts` {行: 近 `days` 天被纠正的次数}（#1902，ingest.profile_pass 数的）：给了就在行尾标次数（0 次不标）、开头说明
    一句排法；行序照页里的（页已按次数排好）。次数只标在角色这份里，不进 wiki 页（lossless 整行比对）。
    `keep`（#2311）：给了就在覆盖前把旧文件留底（keep_old），留底路径追加进 `kept`，由调用方随画像一起提交。"""
    text = Path(page).read_text(encoding="utf-8")
    cur = re.search(r"^## 现状\n(.*?)(?=^## |\Z)", text, re.S | re.M).group(1)
    name = re.search(r"^# 懂你：(.+)$", text, re.M).group(1).strip()
    counts = counts or {}
    mark = lambda ln: ln + (f"〔近{days}天被纠正 {counts[ln]} 次〕" if counts.get(ln) else "")
    order = f"每节里近 {days} 天被纠正最多的排最前，行尾标次数，先照这些改。" if any(counts.values()) else ""
    body = (f"## 主人画像：{name}\n\n夜间从他自己的原话重写，括号里是他的原话。照这些懂他，说话做事贴他的判断和口味。{order}\n\n"
            + "\n".join(mark(TAG.sub("", ln)) for ln in cur.strip().split("\n")) + "\n")
    start, end = ROLE_MARKS
    carried = []
    for role, f in personas.items():
        f = Path(f).expanduser()
        if not f.is_file():
            continue
        old = f.read_text(encoding="utf-8")
        a, b = old.find(start), old.find(end)
        kept = [] if kept is None else kept
        if 0 <= a < b:
            new = old[:a + len(start)] + "\n" + body + old[b:]
            if new != old:
                keep_old(f, role, keep, kept)
                f.write_text(new, encoding="utf-8")
        elif re.search(rf"^@{re.escape(ROLE_FILE)}\s*$", old, re.M):
            g = f.parent / ROLE_FILE
            if not g.is_file() or g.read_text(encoding="utf-8") != body:
                keep_old(g, role, keep, kept)
                g.write_text(body, encoding="utf-8")
        else:
            continue
        carried.append(role)
    Path(state).write_text(json.dumps({"key": key, "roles": carried}, ensure_ascii=False) + "\n", encoding="utf-8")
    return carried


if __name__ == "__main__":  # 覆盖后恢复旧版（#2311）：profiles.py restore <角色> <说明文件> [留底目录]
    import sys
    a = sys.argv[1:]
    if len(a) >= 3 and a[0] == "restore":
        print(f"已用 {restore(a[1], a[2], a[3] if len(a) > 3 else Path.home() / 'wiki/rules/history/persona')} 恢复 {a[2]}")
    else:
        sys.exit("用法：profiles.py restore <角色> <说明文件> [留底目录]")
