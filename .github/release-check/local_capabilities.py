#!/usr/bin/env python3
"""Release gate: capabilities that live only on the maintainer's machine must be registered before a release.

Why: fixes and features were repeatedly made in a maintainer's local hook/script directories and never reached the
repository, so new users silently lacked them. This tool compares the *explicitly managed* local directories with
the repository and refuses to report "consistent" unless every local file is either in the repository with the same
content or registered as local-only with a reason.

The maintainer keeps the list of managed directories in a local config file (never committed):

    ${BOTHOUSE_DATA_DIR:-~/.bothouse}/release/local-capabilities.json   (or --config <file>)

    {
      "managed": [
        {"name": "hooks", "local": "~/.bothouse/hooks", "repo": ["bridge/contrib/hooks", "bridge/contrib/gate"],
         "include": ["*.py"]}
      ],
      "local_only": {"hooks/my-private-check.py": "why it stays on this machine"},
      "ignore": ["hooks/old/*"]
    }

Only the directories listed under "managed" are read (no other directory is scanned), and only file hashes are
compared. Nothing is uploaded: the attestation written for a release holds counts, the compared commit and the result,
never file names, paths or contents.

Commands
  check  [--config F] [--repo DIR] [--ref origin/develop]   print the comparison; exit 0 = consistent,
                                                             1 = unregistered differences, 2 = no comparable data
  attest --tag vX.Y.Z [same options]                         run check; only when it passes, write
                                                             docs/release-notes/<tag>.local-check.json in the repo
  verify --tag vX.Y.Z [--repo DIR]                           CI (release.yml): the attestation exists for this tag,
                                                             says pass, and its commit is an ancestor of the tag

Item states
  same          in the repository with identical content
  differs       in the repository with different content (local copy ahead or behind)   -> blocks
  unregistered  not in the repository and not registered as local-only                  -> blocks
  local-only    not in the repository (or differs) and registered with a reason          -> allowed, listed
A registration whose file is gone or now identical to the repository is reported as stale (does not block).
A managed directory that does not exist, a missing config, or an empty "managed" list is "no comparable data":
exit 2, never "consistent".
"""
import argparse
import datetime
import fnmatch
import json
import os
import subprocess
import sys

ATTEST_VERSION = 1
SKIP_DIRS = {".git", "__pycache__", "node_modules", ".venv", "venv"}


class NoData(Exception):
    pass


def default_config():
    data = os.environ.get("BOTHOUSE_DATA_DIR") or os.path.expanduser("~/.bothouse")
    return os.path.join(data, "release", "local-capabilities.json")


def git(repo, *args):
    return subprocess.run(["git", "-C", repo, *args], capture_output=True, text=True, check=True).stdout


def load_config(path):
    if not os.path.isfile(path):
        raise NoData(f"no config at {path}: no comparable data, cannot report consistent "
                     "(write the managed directory list first; see the header of this script)")
    with open(path, encoding="utf-8") as f:
        cfg = json.load(f)
    managed = cfg.get("managed") or []
    if not managed:
        raise NoData(f"{path} lists no managed directories: no comparable data, cannot report consistent")
    for m in managed:
        if not m.get("name") or not m.get("local") or not m.get("repo"):
            raise NoData(f"managed entry needs name, local and repo: {m}")
    return cfg


def repo_blobs(repo, ref, dirs):
    out = git(repo, "ls-tree", "-r", ref, "--", *dirs)
    blobs = {}
    for line in out.splitlines():
        meta, path = line.split("\t", 1)
        parts = meta.split()
        if parts[1] == "blob":
            blobs[path] = parts[2]
    return blobs


def local_files(root, include, ignore, name):
    found = []
    for d, subdirs, files in os.walk(root):
        subdirs[:] = sorted(s for s in subdirs if s not in SKIP_DIRS and not s.startswith("."))
        for f in sorted(files):
            full = os.path.join(d, f)
            if os.path.islink(full) or not os.path.isfile(full):
                continue
            rel = os.path.relpath(full, root).replace(os.sep, "/")
            if include and not any(fnmatch.fnmatch(rel, p) or fnmatch.fnmatch(f, p) for p in include):
                continue
            if any(fnmatch.fnmatch(f"{name}/{rel}", p) for p in ignore):
                continue
            found.append((rel, full))
    return found


def hash_object(repo, path):
    return git(repo, "hash-object", "--no-filters", path).strip()


def compare(cfg, repo, ref):
    local_only = cfg.get("local_only") or {}
    ignore = cfg.get("ignore") or []
    items = []
    for m in cfg["managed"]:
        root = os.path.expanduser(m["local"])
        if not os.path.isdir(root):
            raise NoData(f"managed directory {m['name']} ({root}) does not exist: no comparable data")
        dirs = [d.rstrip("/") for d in m["repo"]]
        blobs = repo_blobs(repo, ref, dirs)
        for rel, full in local_files(root, m.get("include") or [], ignore, m["name"]):
            key = f"{m['name']}/{rel}"
            match = next((f"{d}/{rel}" for d in dirs if f"{d}/{rel}" in blobs), None)
            if match and blobs[match] == hash_object(repo, full):
                state = "same"
                if key in local_only:
                    state = "same (stale local-only registration)"
            elif key in local_only:
                state = "local-only"
            elif match:
                state = "differs"
            else:
                state = "unregistered"
            items.append({"key": key, "state": state, "repo": match, "reason": local_only.get(key, "")})
    present = {i["key"] for i in items}
    stale = sorted(k for k in local_only if k not in present)
    return items, stale


def report(items, stale, ref, commit):
    blocking = [i for i in items if i["state"] in ("differs", "unregistered")]
    print(f"compared {len(items)} local files with {ref} ({commit[:12]})")
    for i in items:
        if i["state"] == "same":
            continue
        extra = f"  [{i['reason']}]" if i["state"] == "local-only" else (f"  -> {i['repo']}" if i["repo"] else "")
        print(f"  {i['state']:<13} {i['key']}{extra}")
    for k in stale:
        print(f"  stale         {k}  (registered local-only, file gone)")
    if blocking:
        print(f"BLOCKED: {len(blocking)} unregistered difference(s). Move each into the repository, or register it "
              "under local_only with a reason, then run again.")
    else:
        print("OK: every managed local file is in the repository or registered as local-only")
    return blocking


def attest_path(repo, tag):
    return os.path.join(repo, "docs", "release-notes", f"{tag}.local-check.json")


def run_check(args):
    cfg = load_config(args.config)
    commit = git(args.repo, "rev-parse", args.ref).strip()
    items, stale = compare(cfg, args.repo, args.ref)
    return cfg, commit, items, report(items, stale, args.ref, commit)


def cmd_check(args):
    _, _, _, blocking = run_check(args)
    return 1 if blocking else 0


def cmd_attest(args):
    cfg, commit, items, blocking = run_check(args)
    if blocking:
        print("no attestation written")
        return 1
    out = attest_path(args.repo, args.tag)
    rec = {"version": ATTEST_VERSION, "tag": args.tag, "result": "pass", "ref": args.ref, "ref_commit": commit,
           "checked_at": datetime.datetime.now(datetime.timezone.utc).isoformat(timespec="seconds"),
           "managed_dirs": len(cfg["managed"]), "files_compared": len(items),
           "local_only": sum(1 for i in items if i["state"] == "local-only")}
    os.makedirs(os.path.dirname(out), exist_ok=True)
    with open(out, "w", encoding="utf-8") as f:
        json.dump(rec, f, indent=2)
        f.write("\n")
    print(f"wrote {os.path.relpath(out, args.repo)}; commit it with the release notes")
    return 0


def cmd_verify(args):
    path = attest_path(args.repo, args.tag)
    if not os.path.isfile(path):
        print(f"::error::{os.path.relpath(path, args.repo)} is missing. Before tagging, run on the maintainer machine: "
              f"python3 .github/release-check/local_capabilities.py attest --tag {args.tag}")
        return 1
    with open(path, encoding="utf-8") as f:
        rec = json.load(f)
    if rec.get("tag") != args.tag or rec.get("result") != "pass" or not rec.get("ref_commit"):
        print(f"::error::{os.path.relpath(path, args.repo)} is not a passing check for {args.tag}: {rec}")
        return 1
    ok = subprocess.run(["git", "-C", args.repo, "merge-base", "--is-ancestor", rec["ref_commit"], "HEAD"],
                        capture_output=True).returncode == 0
    if not ok:
        print(f"::error::the local-capability check ran against {rec['ref_commit'][:12]}, which is not part of "
              f"{args.tag}; run attest again against the release commit")
        return 1
    print(f"local-capability check for {args.tag}: pass ({rec.get('files_compared')} files, "
          f"{rec.get('local_only')} registered local-only, against {rec['ref_commit'][:12]})")
    return 0


def main(argv=None):
    p = argparse.ArgumentParser(description=__doc__.split("\n\n")[0])
    sub = p.add_subparsers(dest="cmd", required=True)
    here = os.path.dirname(os.path.dirname(os.path.dirname(os.path.abspath(__file__))))
    for name in ("check", "attest", "verify"):
        s = sub.add_parser(name)
        s.add_argument("--repo", default=here)
        if name != "verify":
            s.add_argument("--config", default=default_config())
            s.add_argument("--ref", default="origin/develop")
        if name != "check":
            s.add_argument("--tag", required=True)
    args = p.parse_args(argv)
    try:
        return {"check": cmd_check, "attest": cmd_attest, "verify": cmd_verify}[args.cmd](args)
    except NoData as e:
        print(f"NO DATA: {e}")
        return 2
    except subprocess.CalledProcessError as e:
        print(f"NO DATA: git failed: {' '.join(e.cmd)}: {e.stderr.strip()}")
        return 2


if __name__ == "__main__":
    sys.exit(main())
