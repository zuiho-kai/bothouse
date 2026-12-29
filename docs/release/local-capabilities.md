# Release gate: maintainer-machine capabilities

A release is blocked until every file in the maintainer's *managed* local directories (hook scripts, helper
scripts, anything that ought to ship with the product) is either in the repository with the same content or
registered as local-only with a reason. This stops fixes from living only on one machine while new users never get
them.

## Before tagging (maintainer machine)

1. Keep the list of managed directories in `${BOTHOUSE_DATA_DIR:-~/.bothouse}/release/local-capabilities.json`
   (format in the header of `.github/release-check/local_capabilities.py`). It stays on that machine; only the
   directories listed there are read.
2. `git fetch origin develop`, then
   `python3 .github/release-check/local_capabilities.py check` — lists `differs` / `unregistered` items.
   Move each into the repository, or add it to `local_only` with a reason.
3. `python3 .github/release-check/local_capabilities.py attest --tag vX.Y.Z` — only on a pass, writes
   `docs/release-notes/vX.Y.Z.local-check.json` (counts, compared commit, result; no file names or paths).
   Commit it together with the release notes.

Exit codes: `0` consistent, `1` unregistered differences, `2` no comparable data (no config, empty list, a managed
directory missing). `2` is never reported as consistent.

## In CI

`release.yml` job `local-capabilities` runs `local_capabilities.py verify --tag <tag>` before `build`,
`build-window` and `dsh-plugin` (and therefore before publishing): the record must exist for this tag, say `pass`,
and its compared commit must be part of the tag. Users who only install Bothouse need none of this.
