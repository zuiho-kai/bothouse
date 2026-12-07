#!/usr/bin/env python3 -I
"""Fixed-question backtest for search.py ranking (reads ~/wiki only; no model, no network beyond the local forum engine).

  python3 -I backtest_search.py [--search PATH] [--root DIR]

Runs `PATH --root DIR <question>` per question and counts a hit when one of the first 5 result lines (the name list
before the `──` separator) contains an expected page path or keyword. Prints per-question rank, hit count, seconds.
Run it once with the live copy (~/.bothouse/wiki/llmwiki/search.py) and once with the changed file to compare.
"""
import subprocess, sys, time
from pathlib import Path

TOP = 5
# (question, [expected path or keyword, ...]): any one inside the path of a top-5 line is a hit (the text is not matched: a line quoting a page name is not that page). First 8: 2026-12-08 spoken-question
# probe; last 5: topics of the 11-21 answer exam (wiki-answer-exam.md), each names the page that holds the answer.
QUESTIONS = [
    ("模拟盘账本在哪", ["experiments/paper-trade/"]),
    ("new-api 渠道怎么查", ["newapi-deployment", "runtime-access", "newapi-protection"]),
    ("NAS 地址", ["home-network/nas.md"]),
    ("桥重启脚本的坑", ["watchdog/watchdog.md", "team-collab-ops/watchdog/"]),
    ("VPS 怎么登", ["hosts/vps/vps.md", "runtime-access.md"]),
    ("X 发帖脚本", ["x-account-publishing/"]),
    ("富途 OpenD 端口", ["futu-opend.md"]),
    ("Hopover 发布流程", ["hopover/launch/launch.md"]),
    ("37 个工作区为什么会有这么多", ["workspace-channels"]),
    ("推特博主 rari 是谁", ["bili-playbook"]),
    ("常驻规矩现在有几条", ["claude-rules.md"]),
    ("抖音 MV v5c 出片了吗", ["douyin-mv-sample"]),
    ("即时入库版上线了吗", ["forum-experiments"]),
    # 12-08, same fact written several times over days; the expected value is the page:line of the NEWEST line (line numbers drift when the page is edited: re-check with grep before trusting a miss)
    ("本机硬盘空闲多少", ["disk-usage.md:50"]),
    ("重启前排空上限", ["board-facts.md:60"]),
    ("九问专家团常驻吗", ["hub-and-update.md:17"]),
    ("工作区要不要切备用号", ["dispatch-routing.md:68"]),
    ("search.py 手工拷到线上生效吗", ["retrieval-search.md:14"]),
]


def run(search, root, q):
    t = time.time()
    out = subprocess.run([sys.executable, "-I", str(search), "--root", str(root), q],
                         capture_output=True, text=True, timeout=120).stdout
    names = []
    for line in out.splitlines():
        if line.startswith("──"):
            break
        names.append(line)
    return names, time.time() - t


def main():
    args = sys.argv[1:]
    opt = {a: args[i + 1] for i, a in enumerate(args) if a in ("--search", "--root")}
    search = Path(opt.get("--search", Path(__file__).with_name("search.py")))
    root = Path(opt.get("--root", Path.home() / "wiki"))
    hits, total = 0, 0.0
    for q, want in QUESTIONS:
        names, secs = run(search, root, q)
        rank = next((i + 1 for i, n in enumerate(names) if any(w in n.split(maxsplit=1)[0] for w in want)), None)
        hits += bool(rank and rank <= TOP)
        total += secs
        print(f"{'HIT ' if rank and rank <= TOP else 'miss'} rank={rank or '-':<3} {secs:4.1f}s  {q}")
    print(f"top{TOP} hits {hits}/{len(QUESTIONS)}, total {total:.1f}s, mean {total / len(QUESTIONS):.1f}s")


if __name__ == "__main__":
    main()
