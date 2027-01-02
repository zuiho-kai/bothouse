#!/usr/bin/env python3
"""Markdown Wiki human/AI zone partitioning, session forget (dry-run/apply), and pending queue.

Markers:
  <!-- bothouse:human-start -->
  ... human-locked canonical content (AI writers MUST NOT modify, delete, or move) ...
  <!-- bothouse:human-end -->

  <!-- bothouse:ai-start -->
  ... AI-maintained summary content ...
  <!-- bothouse:ai-end -->
"""
from __future__ import annotations

from dataclasses import dataclass
from datetime import datetime, timezone
import difflib
import hashlib
import json
from pathlib import Path
import re
import uuid


HUMAN_START = "<!-- bothouse:human-start -->"
HUMAN_END = "<!-- bothouse:human-end -->"
AI_START = "<!-- bothouse:ai-start -->"
AI_END = "<!-- bothouse:ai-end -->"
PENDING_DIR_NAME = ".bothouse-pending"

_MARKER_RE = re.compile(r"^\s*<!--\s*bothouse:(human|ai)-(start|end)\s*-->\s*$")
_BULLET_RE = re.compile(r"^(\s*)[-*+]\s+\S")


class ZoneSyntaxError(ValueError):
    """Raised when zone markers are unclosed, stray, or nested."""


class HumanZoneProtectedError(PermissionError):
    """Raised when an AI write attempts to alter or remove a human-locked zone."""


class PendingConflictError(RuntimeError):
    """Raised when a target wiki file changed on disk since a pending proposal was created."""


@dataclass(frozen=True)
class ZoneBlock:
    kind: str  # "human" | "ai" | "unmarked"
    start_line: int  # 0-based inclusive
    end_line: int  # 0-based exclusive
    content: str


def parse_zones(text: str) -> list[ZoneBlock]:
    """Parse Markdown text into ordered human, ai, and unmarked zone blocks."""
    lines = text.splitlines()
    blocks: list[ZoneBlock] = []
    current_kind = "unmarked"
    start = 0

    for idx, line in enumerate(lines):
        m = _MARKER_RE.match(line)
        if not m:
            continue
        kind, edge = m.group(1), m.group(2)
        if edge == "start":
            if current_kind != "unmarked":
                raise ZoneSyntaxError(
                    f"nested zone marker bothouse:{kind}-start at line {idx + 1} inside {current_kind} zone"
                )
            if idx > start:
                blocks.append(ZoneBlock("unmarked", start, idx, "\n".join(lines[start:idx])))
            current_kind = kind
            start = idx
        else:
            if current_kind != kind:
                raise ZoneSyntaxError(
                    f"unmatched closing marker bothouse:{kind}-end at line {idx + 1} (in {current_kind} zone)"
                )
            blocks.append(ZoneBlock(kind, start, idx + 1, "\n".join(lines[start : idx + 1])))
            current_kind = "unmarked"
            start = idx + 1

    if current_kind != "unmarked":
        raise ZoneSyntaxError(f"unclosed bothouse:{current_kind}-start marker starting at line {start + 1}")
    if start < len(lines):
        blocks.append(ZoneBlock("unmarked", start, len(lines), "\n".join(lines[start:])))
    return blocks


def human_line_indices(text: str) -> set[int]:
    """Return 0-based line indices that belong to any human-locked zone (including markers)."""
    indices: set[int] = set()
    for block in parse_zones(text):
        if block.kind == "human":
            indices.update(range(block.start_line, block.end_line))
    return indices


def human_zones_snapshot(text: str) -> list[str]:
    """Return the exact ordered list of human-locked zone texts."""
    return [b.content for b in parse_zones(text) if b.kind == "human"]


def assert_human_zones_preserved(before: str, after: str) -> None:
    """Verify every human-locked zone from `before` is preserved verbatim in `after`."""
    before_human = human_zones_snapshot(before)
    if not before_human:
        # Still validate marker syntax on the candidate output.
        parse_zones(after)
        return
    after_human = human_zones_snapshot(after)
    if before_human != after_human:
        raise HumanZoneProtectedError(
            "AI write attempted to modify, reorder, or remove a human-locked zone "
            "(<!-- bothouse:human-start --> ... <!-- bothouse:human-end -->)"
        )


def find_safe_insert_index(rows: list[str], section_start: int, section_end: int) -> int:
    """Choose an insertion line inside [section_start, section_end) that respects AI/human zones.

    Preference order:
    1. Right before the last `<!-- bothouse:ai-end -->` inside the section.
    2. Right before trailing blank lines at `section_end`, never inside a human zone.
    """
    ai_ends = [
        i
        for i in range(section_start + 1, section_end)
        if _MARKER_RE.match(rows[i]) and _MARKER_RE.match(rows[i]).group(1) == "ai"
        and _MARKER_RE.match(rows[i]).group(2) == "end"
    ]
    if ai_ends:
        return ai_ends[-1]

    in_human = False
    human_ranges: list[tuple[int, int]] = []
    h_start = -1
    for i in range(section_start + 1, section_end):
        m = _MARKER_RE.match(rows[i])
        if not m:
            continue
        if m.group(1) == "human" and m.group(2) == "start":
            in_human = True
            h_start = i
        elif m.group(1) == "human" and m.group(2) == "end" and in_human:
            human_ranges.append((h_start, i))
            in_human = False

    end = section_end
    while end > section_start + 1 and not rows[end - 1].strip():
        end -= 1
    for hs, he in human_ranges:
        if hs < end <= he:
            end = he + 1
    return end


def _session_pattern(session_id: str) -> re.Pattern[str]:
    escaped = re.escape(session_id.strip())
    return re.compile(
        rf"(?:session[:=]\s*{escaped}|会话[:：]\s*{escaped}|<!--\s*session:{escaped}\s*-->|\[session:{escaped}\])"
        rf"(?![A-Za-z0-9_.-])"
    )


def _block_end(lines: list[str], idx: int) -> int:
    indent = len(lines[idx]) - len(lines[idx].lstrip())
    j = idx + 1
    while j < len(lines) and lines[j].strip():
        if _MARKER_RE.match(lines[j]):
            break
        if len(lines[j]) - len(lines[j].lstrip()) > indent:
            j += 1
        else:
            break
    return j


def forget_session(root: Path | str, session_id: str, *, dry_run: bool = True) -> dict:
    """Preview (dry_run=True) or remove (dry_run=False) AI-derived memory entries for `session_id`.

    Entries inside `<!-- bothouse:human-start --> ... <!-- bothouse:human-end -->` are never removed
    and are returned in `protected_skips`.
    """
    sid = (session_id or "").strip()
    if not sid:
        raise ValueError("session_id is required")
    wiki_root = Path(root).resolve()
    pat = _session_pattern(sid)

    matched_entries: list[dict] = []
    protected_skips: list[dict] = []
    affected_files: list[str] = []
    removed_lines_total = 0

    for path in sorted(wiki_root.rglob("*.md")):
        rel = path.relative_to(wiki_root).as_posix()
        if any(part.startswith(".") for part in path.relative_to(wiki_root).parts):
            continue
        original = path.read_text(encoding="utf-8")
        lines = original.splitlines()
        human_lines = human_line_indices(original)
        to_drop: set[int] = set()
        file_had_match = False

        idx = 0
        while idx < len(lines):
            line = lines[idx]
            if pat.search(line):
                end = _block_end(lines, idx) if _BULLET_RE.match(line) else idx + 1
                block_indices = set(range(idx, end))
                if block_indices & human_lines:
                    protected_skips.append(
                        {
                            "page": rel,
                            "line_number": idx + 1,
                            "line": line.strip(),
                            "reason": "human_zone_protected",
                        }
                    )
                else:
                    file_had_match = True
                    to_drop.update(block_indices)
                    matched_entries.append(
                        {
                            "page": rel,
                            "line_number": idx + 1,
                            "end_line": end,
                            "line": line.strip(),
                            "block": "\n".join(lines[idx:end]),
                        }
                    )
                idx = end
                continue
            idx += 1

        if file_had_match:
            affected_files.append(rel)
            if not dry_run:
                kept = [l for i, l in enumerate(lines) if i not in to_drop]
                updated = "\n".join(kept) + ("\n" if original.endswith("\n") else "")
                assert_human_zones_preserved(original, updated)
                _atomic_write(path, updated)
                removed_lines_total += len(to_drop)

    return {
        "session_id": sid,
        "dry_run": dry_run,
        "applied": not dry_run,
        "affected_files": affected_files,
        "matched_entries": matched_entries,
        "protected_skips": protected_skips,
        "removed_lines": removed_lines_total if not dry_run else 0,
    }


def _sha256_text(text: str) -> str:
    return hashlib.sha256(text.encode("utf-8")).hexdigest()


def _atomic_write(path: Path, text: str) -> None:
    path.parent.mkdir(parents=True, exist_ok=True)
    tmp = path.with_name(f".{path.name}.{uuid.uuid4().hex[:8]}.tmp")
    tmp.write_text(text, encoding="utf-8")
    tmp.replace(path)


def _safe_page_path(root: Path, page: str) -> tuple[str, Path]:
    clean = (page or "").strip().lstrip("/")
    if not clean or ".." in Path(clean).parts or not clean.endswith(".md"):
        raise ValueError(f"invalid wiki page path: {page!r}")
    resolved_root = root.resolve()
    target = (resolved_root / clean).resolve()
    if resolved_root not in target.parents:
        raise ValueError(f"wiki page escapes root: {page!r}")
    return Path(clean).as_posix(), target


def _pending_dir(root: Path | str) -> Path:
    return Path(root).resolve() / PENDING_DIR_NAME


def _now_iso() -> str:
    return datetime.now(timezone.utc).strftime("%Y-%m-%dT%H:%M:%SZ")


def enqueue_pending(
    root: Path | str,
    page: str,
    proposed_content: str,
    *,
    source: str = "background",
    summary: str = "",
) -> dict:
    """Queue a background wiki update for explicit human approval without touching the target file."""
    wiki_root = Path(root).resolve()
    rel, target = _safe_page_path(wiki_root, page)
    current = target.read_text(encoding="utf-8") if target.exists() else ""
    assert_human_zones_preserved(current, proposed_content)

    diff_lines = list(
        difflib.unified_diff(
            current.splitlines(),
            proposed_content.splitlines(),
            fromfile=f"a/{rel}",
            tofile=f"b/{rel}",
            lineterm="",
        )
    )
    proposal_id = f"wp-{uuid.uuid4().hex[:12]}"
    item = {
        "id": proposal_id,
        "page": rel,
        "source": source or "background",
        "summary": summary or f"Update {rel}",
        "status": "pending",
        "base_sha256": _sha256_text(current) if target.exists() else "",
        "proposed_content": proposed_content,
        "diff_preview": "\n".join(diff_lines[:120]),
        "created_at": _now_iso(),
        "decided_at": "",
        "decision_note": "",
    }
    pdir = _pending_dir(wiki_root)
    pdir.mkdir(parents=True, exist_ok=True)
    _atomic_write(pdir / f"{proposal_id}.json", json.dumps(item, ensure_ascii=False, indent=2) + "\n")
    return item


def list_pending(root: Path | str, *, status: str = "pending") -> list[dict]:
    """List pending (or all) queued wiki proposals."""
    pdir = _pending_dir(root)
    if not pdir.is_dir():
        return []
    out: list[dict] = []
    for f in sorted(pdir.glob("*.json")):
        try:
            item = json.loads(f.read_text(encoding="utf-8"))
        except (OSError, ValueError):
            continue
        if status and status != "all" and item.get("status") != status:
            continue
        out.append(item)
    out.sort(key=lambda x: x.get("created_at", ""), reverse=True)
    return out


def approve_pending(root: Path | str, proposal_id: str, *, note: str = "") -> dict:
    """Approve a queued proposal after verifying base SHA-256 and human-zone preservation."""
    wiki_root = Path(root).resolve()
    pfile = _pending_dir(wiki_root) / f"{proposal_id}.json"
    if not pfile.is_file():
        raise FileNotFoundError(f"pending proposal not found: {proposal_id}")
    item = json.loads(pfile.read_text(encoding="utf-8"))
    if item.get("status") != "pending":
        raise ValueError(f"proposal {proposal_id} is already {item.get('status')}")

    _, target = _safe_page_path(wiki_root, item["page"])
    current = target.read_text(encoding="utf-8") if target.exists() else ""
    current_hash = _sha256_text(current) if target.exists() else ""
    if current_hash != item.get("base_sha256", ""):
        raise PendingConflictError(
            f"target file {item['page']} changed since proposal {proposal_id} was created; "
            "reject and regenerate against current disk content"
        )
    assert_human_zones_preserved(current, item["proposed_content"])
    _atomic_write(target, item["proposed_content"])
    item["status"] = "approved"
    item["decided_at"] = _now_iso()
    item["decision_note"] = note
    _atomic_write(pfile, json.dumps(item, ensure_ascii=False, indent=2) + "\n")
    return item


def reject_pending(root: Path | str, proposal_id: str, *, note: str = "") -> dict:
    """Reject a queued proposal without modifying the target wiki file."""
    wiki_root = Path(root).resolve()
    pfile = _pending_dir(wiki_root) / f"{proposal_id}.json"
    if not pfile.is_file():
        raise FileNotFoundError(f"pending proposal not found: {proposal_id}")
    item = json.loads(pfile.read_text(encoding="utf-8"))
    if item.get("status") != "pending":
        raise ValueError(f"proposal {proposal_id} is already {item.get('status')}")
    item["status"] = "rejected"
    item["decided_at"] = _now_iso()
    item["decision_note"] = note
    _atomic_write(pfile, json.dumps(item, ensure_ascii=False, indent=2) + "\n")
    return item
