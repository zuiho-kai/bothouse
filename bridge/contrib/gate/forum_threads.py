#!/usr/bin/env python3
"""记忆论坛楼层帖（#1177）：新内容先找同题帖跟楼，没有才开新帖；手工合帖、挪楼。

归帖就写在 wiki 行尾（forum_scores.TAG：<!-- 帖 t编号·N楼 -->，一楼那行另带 题「…」 述「…」 结论「…」），不另存表
（用户 11-07 定「存储仍用 wiki 页，只给行标帖子和楼层」）。编号、票按去掉标注后的行算，所以加标注不动旧票。
读它的是 forum_scores.thread_of（推送）和 forum_page（网页）。改了主 wiki 就提交。

  python3 forum_threads.py assign [--dry] [--limit N]  # 06:00 扫尾：各库每个主题里没标帖的楼，用 ingest 同一个落帖函数
                                                       # （forum_rules.plan）分进帖；主题还没分过帖的整主题一起分
  python3 forum_threads.py merge <帖A> <帖B…>  # 帖B… 的楼并进帖A，楼层按日期重排
  python3 forum_threads.py move <页#哈希> <帖|new>  # 一楼挪到别的帖，或单独开新帖（错归时用）
  python3 forum_threads.py import <旧 threads.json>  # 把旧版归帖表一次写进 wiki 行尾

用户原话（11-07）：「我可以不断的在上面加新回答，就可以减少我们的那个条目跟就是我们的那个帖子的数量」。
"""
import hashlib, json, os, subprocess, sys, tempfile
from pathlib import Path

HERE = Path(__file__).resolve().parent
sys.path.insert(0, str(HERE))
import forum_scores as fs  # noqa: E402

SWEEP_MAX = int(os.environ.get("FORUM_SWEEP_MAX") or 80)  # 一次扫尾最多问几个主题（号池单次 6–110 秒，回填 calls.jsonl 实测），其余明天接着

def load():
    return {"version": 2, "threads": fs.scan()}


def title_for(th, line):
    """帖子标题写回前重算（#1187）：从一楼原文截出来的标题（是原文开头一段，不是模型起的问句）按 forum_page.title_of 重截，
    这样括号、引号、网址、时间里不会断开；模型起的标题原样留。"""
    import forum_page
    title = th.get("title") or ""
    text = forum_page.clean(line).strip() if line else ""
    if title and text.startswith(title.rstrip("。；;：:，, ")) and not (title.endswith(("？", "?")) and forum_page._paired(title)):
        return forum_page.title_of(line)[0] or title
    return title


def tag_of(th, f, line=""):
    """标注文字（语法在 forum_rules.render）；结论楼标记跟着楼走，重排楼号不丢。"""
    one = f["floor"] == 1 and (th.get("title") or th.get("desc"))
    return fs.rules.render(th["tid"], f["floor"], conclusion=bool(f.get("conclusion")),
                           title=title_for(th, line) if one else "", desc=th.get("desc", "") if one else "")


def save(t):
    """把归帖写回 wiki 行尾：表里的楼加（或换）标注，不在表里的去掉标注；只改有变化的页，主 wiki 的改动提交。"""
    pages = []
    for r, p in fs.md_files():
        try:
            pages.append((r, p, fs.page_key(p.relative_to(r).as_posix(), r), p.read_text(encoding="utf-8").split("\n")))
        except (OSError, UnicodeDecodeError):
            continue
    live = {f"{pg}#{hashlib.sha1(fs.bare(x).encode()).hexdigest()[:10]}" for _, _, pg, ls in pages for x in ls if x.strip()}
    want = {}
    for th in t["threads"]:  # 页里已没有的楼（改写过、挪走的行）不留；剩下的按原顺序重排楼号，标题跟着一楼走
        fl = [dict(f) for f in sorted(th["floors"], key=lambda f: f.get("floor", 0)) if f["id"] in live]
        for n, f in enumerate(fl, 1):
            f["floor"] = n
            want[f["id"]] = (th, f)
    # #1263（11-09）：06:00 这里给 108 页加了标注，提交被 pre-commit 无损检查拒（拒的是别人留在同页的未提交改动），
    # check=False 没吭声，108 页改动一直留在主 wiki，wiki 整理的结果合不回去、卡了 101 个会话。
    # 现在：主 wiki 里有别人未提交改动的页这次不标（下次再标）；提交被拒就把本次写的页原样换回，主 wiki 不留半成品。
    dirty = set()
    if (fs.WIKI / ".git").exists():
        d = subprocess.run(["git", "-C", str(fs.WIKI), "-c", "core.quotepath=off", "diff", "--name-only", "HEAD"],
                           capture_output=True, text=True)
        dirty = set(d.stdout.splitlines())
    changed, held = [], []
    for r, p, page, lines in pages:
        if r == fs.WIKI and p.relative_to(r).as_posix() in dirty:
            held.append(p.relative_to(r).as_posix())
            continue
        out = []
        for line in lines:
            b = fs.bare(line)
            if not b:
                out.append(line)
                continue
            body = fs.TAG.sub("", line)
            tag = want.get(f"{page}#{hashlib.sha1(b.encode()).hexdigest()[:10]}", "")
            if tag:
                tag = tag_of(*tag, line)  # 一楼的标题按这行原文重算（title_for）
            out.append(body + tag if (tag or fs.TAG.search(line)) else line)
        if out != lines:
            fd, tmp = tempfile.mkstemp(dir=p.parent, prefix=".ft-", suffix=".md")
            with os.fdopen(fd, "w", encoding="utf-8") as fh:
                fh.write("\n".join(out))
            os.replace(tmp, p)  # 整页换，推送和网页不读到半页
            changed.append((r, p, "\n".join(lines), "\n".join(out)))
    if held:
        print(f"skip {len(held)} page(s) with someone's uncommitted edits in the main wiki (tagged next run): "
              + ", ".join(held[:10]), file=sys.stderr)
    main = [(p, old, new) for r, p, old, new in changed if r == fs.WIKI]
    if main and (fs.WIKI / ".git").exists():
        names = [p.relative_to(fs.WIKI).as_posix() for p, _, _ in main]
        subprocess.run(["git", "-C", str(fs.WIKI), "add", "--", *names], check=False)
        c = subprocess.run(["git", "-C", str(fs.WIKI), "commit", "-q", "-m", f"forum: 楼层帖标注 {len(main)} 页（#1177 forum_threads）",
                            "--", *names], capture_output=True, text=True)
        if c.returncode:
            undone = 0
            for p, old, new in main:
                if p.read_text(encoding="utf-8") == new:  # 只换回本次写的，写后又被人改过的不动
                    p.write_text(old, encoding="utf-8")
                    undone += 1
            subprocess.run(["git", "-C", str(fs.WIKI), "reset", "-q", "--", *names], check=False)
            print(f"COMMIT REFUSED, {undone}/{len(main)} main-wiki page(s) put back as they were: "
                  + (c.stderr or c.stdout).strip()[-600:], file=sys.stderr)
            main = []
    fs._tcache.clear()
    print(json.dumps({"pages_changed": len(changed), "main_wiki": len(main), "held": len(held)}, ensure_ascii=False), file=sys.stderr)


def key(s):
    return "t" + hashlib.sha1(s.encode()).hexdigest()[:10]  # 位数同 forum_scores.entry_id


date_of = fs.date_of


def pages_of(th):
    return sorted({f["id"].partition("#")[0] for f in th["floors"]})


def renumber(th):
    """楼层按时间：最早的是一楼，没日期的排最后（"~" 比数字大）。"""
    th["floors"].sort(key=lambda f: (f.get("date") or "~", f.get("floor", 0)))
    for n, f in enumerate(th["floors"], 1):
        f["floor"] = n
    th["pages"] = pages_of(th)


def merge(t, into, others):
    by = {th["tid"]: th for th in t["threads"]}
    for o in others:
        by[into]["floors"] += by[o]["floors"]
        t["threads"].remove(by[o])
    renumber(by[into])


def move(t, cid, to):
    by = {th["tid"]: th for th in t["threads"]}
    src = next(th for th in t["threads"] if any(f["id"] == cid for f in th["floors"]))
    f = next(f for f in src["floors"] if f["id"] == cid)
    src["floors"].remove(f)
    if src["floors"]:
        renumber(src)
    else:
        t["threads"].remove(src)
    if to == "new":
        dst = {"tid": key(cid), "title": "", "desc": "", "floors": []}
        t["threads"].append(dst)
    else:
        dst = by[to]
    dst["floors"].append(f)
    renumber(dst)


def fact_pages(root):
    """库里的事实页（相对路径；forum_rules.is_fact_page，隐藏目录剪掉，同 md_files）。"""
    out = []
    for d, dirs, files in os.walk(root):
        dirs[:] = sorted(x for x in dirs if not x.startswith("."))
        out += [(Path(d) / x).relative_to(root).as_posix() for x in sorted(files) if x.endswith(".md") and not x.startswith(".")]
    return [r for r in out if fs.rules.is_fact_page(r)]


def dirty_pages(root):
    """库里有未提交改动的页（不是 git 库 = 空）：扫尾不碰，下次再来（#1263 同 save）。"""
    if not (Path(root) / ".git").exists():
        return set()
    d = subprocess.run(["git", "-C", str(root), "-c", "core.quotepath=off", "status", "--porcelain", "--untracked-files=all"],
                       capture_output=True, text=True)
    return {l[3:] for l in d.stdout.splitlines()}


def commit(root, names, msg):
    """主 wiki 的改动提交；提交被拒（pre-commit 无损检查等）就把本次写的页换回（同 save）。返回 True = 提交了。"""
    root = Path(root)
    if not names or not (root / ".git").exists():
        return False
    subprocess.run(["git", "-C", str(root), "add", "--", *names], check=False)
    c = subprocess.run(["git", "-C", str(root), "commit", "-q", "-m", msg, "--", *names], capture_output=True, text=True)
    if c.returncode:
        subprocess.run(["git", "-C", str(root), "checkout", "HEAD", "--", *names], check=False)
        print("COMMIT REFUSED, page(s) put back: " + (c.stderr or c.stdout).strip()[-600:], file=sys.stderr)
        return False
    return True


def assign(dry=False, limit=None, ask_fn=None):
    """06:00 扫尾（用户 11-30「定时总结也要改」）：主 wiki 和各角色 wiki，每个主题（forum_rules.group_topics）里没标帖的楼，
    交 forum_rules.plan(mode="sweep")——和 ingest 落帖同一个函数：跟同主题已有帖，拿不准进总览帖，新名字的对象才开新帖；
    主题还没分过帖的整主题一起分（同回填）。问模型走免费号池（forum_rules.free_ask）。
    有未提交改动的页所在主题这次跳过；一个主题出错不挡别的；一次最多问 limit 个主题，其余下次。主 wiki 的改动提交。"""
    R = fs.rules
    limit = SWEEP_MAX if limit is None else limit
    ask_fn = ask_fn or R.free_ask
    stat = {"topics": 0, "asked": 0, "placed": 0, "pages_changed": 0, "held": 0, "errors": 0, "left": 0, "dry": dry}
    for root in fs.roots():
        if not root.is_dir():
            continue
        exists = lambda r, root=root: (root / r).is_file()
        dirty = dirty_pages(root)
        written = []
        if not dry:  # 新目录补版块名（12-01「先定全局版块表」：表在 forum_rules.boards_path()，起名同一个 name_boards）
            try:
                R.ensure_boards(root, fact_pages(root), ask_fn,
                                log=lambda m: print(f"sweep {root}: {m}", file=sys.stderr))
            except Exception as e:  # noqa: BLE001 — 起不出名不挡落帖，网页退回 README 标题
                print(f"FAIL boards {root}: {type(e).__name__}: {e}"[:300], file=sys.stderr)
        for topic, rels in R.group_topics(fact_pages(root), exists).items():
            try:
                pages = {r: (root / r).read_text(encoding="utf-8").split("\n") for r in rels}
            except (OSError, UnicodeDecodeError):
                continue
            if not R.untagged(pages):
                continue
            stat["topics"] += 1
            if dirty & set(rels):
                stat["held"] += 1
                continue
            if stat["asked"] >= limit:
                stat["left"] += 1
                continue
            try:
                new, rep = R.plan(topic, pages, ask_fn, mode="sweep",
                                  log=lambda m: print(f"sweep {fs.page_key(topic, root)}: {m}", file=sys.stderr))
            except Exception as e:  # noqa: BLE001 — 一个主题坏了不挡别的
                stat["errors"] += 1
                print(f"FAIL {topic}: {type(e).__name__}: {e}"[:300], file=sys.stderr)
                continue
            stat["asked"] += bool(rep["calls"])
            stat["errors"] += bool(rep["errors"])
            stat["placed"] += rep["placed"]
            for r in (new or {}):
                if new[r] == pages[r] or dry:
                    continue
                fd, tmp = tempfile.mkstemp(dir=(root / r).parent, prefix=".ft-", suffix=".md")
                with os.fdopen(fd, "w", encoding="utf-8") as fh:
                    fh.write("\n".join(new[r]))
                os.replace(tmp, root / r)  # 整页换，推送和网页不读到半页
                written.append(r)
        stat["pages_changed"] += len(written)
        if root == fs.WIKI and written:
            commit(root, written, f"forum: 06:00 扫尾落帖 {len(written)} 页（forum_threads assign）")
    fs._tcache.clear()
    print(json.dumps(stat, ensure_ascii=False))
    return stat


if __name__ == "__main__":
    a = sys.argv[1:]
    if not a:
        sys.exit(__doc__)
    if a[0] == "assign":
        assign(dry="--dry" in a, limit=int(a[a.index("--limit") + 1]) if "--limit" in a else None)
    elif a[0] == "import":
        old = json.loads(Path(a[1]).read_text(encoding="utf-8"))
        save({"threads": old["threads"]})
    elif a[0] in ("merge", "move"):
        t = load()
        (merge(t, a[1], a[2:]) if a[0] == "merge" else move(t, a[1], a[2]))
        save(t)
    else:
        sys.exit(__doc__)
