#!/usr/bin/env python3 -I
"""Fixed-question backtest for search.py ranking (reads a wiki root only; no model calls).

  python3 -I backtest_search.py --questions QUESTIONS.json [--search PATH] [--root DIR]

The questions file (or $WIKI_BACKTEST_QUESTIONS) is a JSON array of either:
  - {"question": "...", "expected": ["path/or/fragment", ...]}
  - ["question", ["path/or/fragment", ...]]

Runs `PATH --root DIR <question>` per question and counts a hit when one of the first 5 result lines (the name list
before the `──` separator) contains an expected page path or keyword. Prints per-question rank, hit count, and seconds.
"""
import argparse, json, os, subprocess, sys, time
from pathlib import Path

TOP = 5


def load_questions(path: Path) -> list[tuple[str, list[str]]]:
    data = json.loads(path.read_text(encoding="utf-8"))
    if not isinstance(data, list) or not data:
        raise ValueError("questions file must be a non-empty JSON array")
    out: list[tuple[str, list[str]]] = []
    for i, item in enumerate(data):
        if isinstance(item, dict):
            q, want = item.get("question"), item.get("expected")
        elif isinstance(item, list) and len(item) == 2:
            q, want = item[0], item[1]
        else:
            raise ValueError(f"entry {i}: expected object or [question, expected] pair")
        if not isinstance(q, str) or not q.strip() or not isinstance(want, list) or not want or not all(isinstance(w, str) and w for w in want):
            raise ValueError(f"entry {i}: question must be non-empty string and expected a non-empty list of strings")
        out.append((q, want))
    return out


def run(search: Path, root: Path, q: str) -> tuple[list[str], float]:
    t = time.time()
    out = subprocess.run([sys.executable, "-I", str(search), "--root", str(root), q],
                         capture_output=True, text=True, timeout=120).stdout
    names = []
    for line in out.splitlines():
        if line.startswith("──"):
            break
        names.append(line)
    return names, time.time() - t


def main(argv: list[str] | None = None) -> int:
    ap = argparse.ArgumentParser(description="Backtest wiki search.py ranking against an external JSON question set.")
    ap.add_argument("--questions", default="", help="JSON file of benchmark questions (or set WIKI_BACKTEST_QUESTIONS)")
    ap.add_argument("--search", default=str(Path(__file__).with_name("search.py")), help="path to search.py")
    ap.add_argument("--root", default=str(Path.home() / "wiki"), help="wiki root directory")
    args = ap.parse_args(argv)

    qpath = (args.questions or os.environ.get("WIKI_BACKTEST_QUESTIONS", "")).strip()
    if not qpath:
        print("missing question set: pass --questions <file.json> or set WIKI_BACKTEST_QUESTIONS", file=sys.stderr)
        return 2
    try:
        questions = load_questions(Path(qpath).expanduser())
    except (OSError, ValueError) as exc:
        print(f"invalid questions file: {exc}", file=sys.stderr)
        return 2

    search = Path(args.search)
    root = Path(args.root)
    hits, total = 0, 0.0
    for q, want in questions:
        names, secs = run(search, root, q)
        rank = next((i + 1 for i, n in enumerate(names) if any(w in n.split(maxsplit=1)[0] for w in want)), None)
        hits += bool(rank and rank <= TOP)
        total += secs
        print(f"{'HIT ' if rank and rank <= TOP else 'miss'} rank={rank or '-':<3} {secs:4.1f}s  {q}")
    print(f"top{TOP} hits {hits}/{len(questions)}, total {total:.1f}s, mean {total / len(questions):.1f}s")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
