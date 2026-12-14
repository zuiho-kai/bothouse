"""The one place every llmwiki tool gets the wiki it works on (#2064).

Run as a script: the wiki whose bin/ holds it. A link there counts (absolute, not resolve): ~/wiki/bin/lint.py may be a
link to the shared copy the bridge installs, and following the link would land on the install directory, not a wiki.
Imported (ingest.py, restate.py ... import each other): WIKI_DIR, else ~/wiki.
New tools take WIKI from here; test_wikiroot.py fails a tool that works out its own."""
import os
from pathlib import Path

HOME_WIKI = Path.home() / "wiki"


def wiki_root(file, name):
    """`file`, `name`: the calling module's __file__ and __name__."""
    if name == "__main__":
        return Path(file).absolute().parent.parent
    return Path(os.environ.get("WIKI_DIR") or HOME_WIKI)


def load_datadir(*extra):
    """Load gate/datadir.py from GATE_DIR, data-dir env vars, caller paths, or ~/.bothouse(~/.cc-connect)/gate."""
    import importlib.util
    cands = []
    if os.environ.get("GATE_DIR"):
        cands.append(Path(os.environ["GATE_DIR"]).expanduser())
    for k in ("BOTHOUSE_DATA_DIR", "GATE_SETUP_DIR", "CC_DATA_DIR"):
        if os.environ.get(k):
            cands.append(Path(os.environ[k]).expanduser() / "gate")
    cands.extend(Path(p) for p in extra if p)
    cands.append(Path(__file__).resolve().parents[2] / "gate")
    preferred = Path.home() / ".bothouse"
    legacy = Path.home() / ".cc-connect"
    cands.append((legacy if not preferred.exists() and legacy.is_dir() else preferred) / "gate")
    for g in cands:
        p = g / "datadir.py"
        if p.is_file():
            spec = importlib.util.spec_from_file_location("_iso_datadir", str(p))
            mod = importlib.util.module_from_spec(spec)
            spec.loader.exec_module(mod)
            return mod
    return None


def is_isolated_source(dd, name, src, head_limit=None, recs=None, iso=None):
    """Return True when session transcript `src` (`name`) belongs to an isolated channel."""
    iso = iso or (dd.isolator() if dd is not None else None)
    if iso is None or not iso.rules:
        return False
    iso_sids = iso.isolated_session_ids()
    if any(sid == name or sid in name for sid in iso_sids if len(sid) >= 8):
        return True
    try:
        text = src.read_text(encoding="utf-8", errors="ignore")
        if head_limit is not None:
            text = text[:head_limit]
        if iso.is_text_isolated(text):
            return True
    except OSError:
        pass
    if recs and any(iso.is_text_isolated(str((r.get("message") or {}).get("content") or "")) for r in recs):
        return True
    return False
