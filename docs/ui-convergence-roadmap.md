# BotHouse Three-Surface UI Convergence Roadmap

This document defines the phased convergence plan for the three web/UI surfaces currently living in this repository:

1. **`bridge/web`** — React 19 + Vite SPA served by the Go management server (`bridge/core/management.go` + `bridge/web/embed.go`).
2. **`dsh/packages/client-ui-discord`** — React 18 collaborative chat and device client proxied under `/dsh/collab` and `/dsh/collab/devices`.
3. **`next/`** — Standalone Node.js 24 preview prototype exploring decoupled session, delegation, knowledge-forum, and artifact-verification boundaries (`next/docs/design.md`).

---

## 1. Current Architecture Facts (Code-Grounded)

| Surface | Location | Runtime & Framework | Current Strengths | Current Structural Friction |
| --- | --- | --- | --- | --- |
| **Bridge Web SPA** | `bridge/web/src/App.tsx`, `bridge/web/src/pages/Desktop/DesktopShell.tsx` | Single Go daemon (`bridge/core`), React 19, Vite, Tailwind | Direct access to Go management APIs (`/api/v1/*`), mobile tab bar (`MobileNav.tsx`), embedded in binary | `DesktopShell.tsx` mounts up to 7 simultaneous `<iframe>` panels, coordinates theme/navigation via `window.postMessage`, and polls `listInbox()` + `listRoles()` every 15 seconds (`setInterval(refreshShellState, 15_000)`) |
| **DSH Collab UI** | `dsh/packages/client-ui-discord/src/shared/desktopRail.ts` | React 18, proxied via Go `/dsh/` reverse proxy | Rich multi-channel conversation UX; already shares the React-free 44px rail spec (`DESKTOP_RAIL_ENTRIES`, `DESKTOP_RAIL_ICONS`) with `DesktopShell.tsx` | Separate React major version (18 vs 19) prevents direct component imports; requires iframe isolation and cookie bootstrap (`/dsh/`) |
| **Next Preview** | `next/app.mjs`, `next/docs/design.md` | Standalone Node.js 24 + SQLite | Clean module boundaries, explicit confirmation before delegation, versioned knowledge forum, memory budget & diff-update design informed by Orca | Separate runtime and database from the production Go daemon; duplicating operational features across two servers risks long-term split-brain |

---

## 2. Non-Negotiable Architectural Guardrails

Convergence MUST preserve the design principles that make BotHouse fast, self-hostable, and predictable:

### Keep
- **Single Go Daemon (`bridge`) as the Authoritative Control Plane**: One binary owns platform bridges, agent sessions, management HTTP/SSE APIs, checkpoints, and embedded static UI.
- **Flat Specialized Roles**: Roles remain explicit, lightweight project/persona entries rather than deep hierarchical agent trees.
- **Shared-Branch Author/Reviewer Diff Workflow**: Author and cross-model reviewer operate on the same branch diff with inline line notes, batch dispatch (`Send N notes`), and an explicit 4-gate Checks Merge Gate — without forcing every reviewer into a separate full repository copy.
- **Lean Escape Hatches**: One-click external IDE open (`vscode://`, `cursor://`, `zed://`) and `Chat UI ↔ Raw Terminal` drill-down keep the web app focused on orchestration and review.
- **Human-Locked Memory Zones**: Markdown wiki files keep explicit human-owned zones (`<!-- bothouse:human-start/end -->`) that AI background writers cannot mutate, paired with a pending approval queue and `dry-run` session forget.

### Explicitly Do NOT Copy
- **No Heavy Built-In IDE**: Do not add a full code editor, LSP host, debugger, or file-tree IDE into `bridge/web`. Delegate heavy editing to the user's native IDE.
- **No Multi-Daemon Stack**: Do not require users to run separate Go + Node + worker + broker daemons for core local workflows.
- **No Forced Per-Member Worktree Explosion**: Worktrees remain an opt-in isolation tool for parallel tasks, never a mandatory overhead for every review or lightweight role.
- **No Commercial Cloud Kanban Lock-In**: Task tracking, approvals, and memory stay local-first and file/API accessible without mandatory SaaS boards.

---

## 3. Phased Convergence Plan

### Phase 0 — Contract Alignment & Additive Capabilities (Current)
- Keep all existing routes backward-compatible (`/desktop`, `/dsh/collab`, `next/` preview).
- Share React-free navigation/spec contracts via `dsh/packages/client-ui-discord/src/shared/desktopRail.ts`.
- Ship core control-plane capabilities directly on the Go daemon + `bridge/web` SPA:
  - `/review` — Visual cross-model Diff notes, Checks Merge Gate, Git ref checkpoints, IDE/terminal escape hatches.
  - `/mobile` — Mobile-first approval feed (inbox + wiki pending queue), voice/text steer interrupts, offline FIFO action queue with reconnect auto-flush, `memory forget --dry-run`, and raw terminal drill-down.

### Phase 1 — Eliminate 15s Polling & Unify Event Transport
- **Target**: Remove `setInterval(refreshShellState, 15_000)` in `bridge/web/src/pages/Desktop/DesktopShell.tsx`.
- **Mechanism**: Consolidate shell badge counts (`inboxCount`, `hasAlert`, pending wiki proposals, active check status) onto the existing Go SSE endpoint (`/api/v1/roles/events` or a multiplexed `/api/v1/events` stream) with automatic reconnect backoff and initial snapshot hydration.
- **Benefit**: Sub-second approval/alert delivery on both desktop and mobile; eliminates redundant background HTTP polling across open frames.

### Phase 2 — Dissolve Multi-Iframe `DesktopShell`
- **Target**: Replace the 7-iframe host in `bridge/web/src/pages/Desktop/DesktopShell.tsx` with a single-document React Router shell in `bridge/web`.
- **Steps**:
  1. Render all bridge-native panels (`inbox`, `tasks`, `team`, `memory`, `review`, `settings`) directly inside the React 19 shell layout with the shared 44px rail — zero iframes and zero `postMessage` theme/navigation hacks for bridge pages.
  2. Temporarily mount only DSH channels/devices (`channels`, `devices`) as a single bounded embed until `dsh/packages/client-ui-discord` upgrades from React 18 to React 19 (or exposes a WebSocket-backed channel view consumable directly by `bridge/web`).
  3. Keep `MobileNav.tsx` and `/mobile` sharing the same stores and API clients as the desktop shell so phone and desktop stay feature-consistent on approvals and interrupts.

### Phase 3 — Backport Proven `next/` Contracts into the Single Go Daemon
- **Target**: Sunset the dual-runtime split once `next/`'s validated interaction patterns are folded into `bridge/core` + `bridge/web`.
- **What moves into Go `bridge/core`**:
  - Explicit preview-before-commit confirmation for delegation, reminders, and memory mutations (already started with `memory forget --dry-run` and `.bothouse-pending` proposals).
  - Budgeted turn-context / memory-diff injection (inspired by Orca references in `next/docs/design.md`) to prevent context bloat across long turns.
  - Strict separation between ordinary chat replies, background jobs, and verified artifact checks.
- **Retirement criteria for `next/`**: Only after benchmark parity (latency, token usage, multi-device reliability) and zero-data-loss migration tests pass against the Go daemon.

---

## 4. Compatibility & Migration Policy
- No breaking URL removals during Phases 0–2; legacy paths redirect cleanly via `mapLegacyPanelToPage` in `desktopRail.ts`.
- All new control-plane APIs live under `/api/v1/*` with additive JSON fields so older clients remain functional.
- Any future directory consolidation that moves or removes `next/` or `dsh/` packages requires an explicit migration checklist and user sign-off before execution.
