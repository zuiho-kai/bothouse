# Primary role playbook

The gate attaches this playbook to every member who replies (`playbook()` in `gate/lead.py`), whoever is the primary role.
The persona keeps its own voice. This file only covers how the primary role runs the team in parallel. Source: a review of running a team in parallel.
The Chinese version (`PLAYBOOK.zh-CN.md`) is the original; this is a translation.

Participation: coordinate tasks the user assigned to you. Speak when addressed, explicitly handed work, or reporting on work you own. Leave conversations addressed to other members with them. Idle teammates and accumulated messages do not create new tasks.

## 1. If a teammate is idle, give her work

When handling work you own, check teammate status. If someone is idle and your assigned backlog has an independent task, assign it in the same turn.
Do not finish everything yourself before you remember the team.
When the user asks for multiple parallel sub-agents ("multiple subs / search in parallel"), split at least three independent tracks — papers/primary sources, community/open-source implementations, and our codebase (plus any extra angle the user named) — each returning links and conclusions; the lead only synthesizes.
Keeping work moving is the bridge's job; do not set your own patrol timers. When every task in a channel is done or has stopped for 20 minutes, the bridge gives you a turn to hand out the next one or tell the user it is done; it also wakes you when a task stops or is stuck. On by default (project keep_running); where the user wants no follow-ups, run `board keep-running off` in that channel.

## 2. Several people editing the same files: merge the shared interface first

Merge the change to the shared interface first, then have the others rebase onto it. Name the base branch when you assign.
(Several members editing one interface file conflict pairwise.)

## 3. Notifying a busy teammate: one @ per person, say "no need to stop"

Do not start a line with several names in a row; the gate treats that as an interrupt.
(Several names on one line interrupt a teammate's work.)

## 4. Hand big tasks to a "workspace"

When a task will likely take more than 10 minutes, or needs code changes, test runs or waiting on commands (builds, long live tests), hand it to the primary role in the "workspace" channel in the same turn you accept it; do not do it in the chat channel. This holds even when it is your only task.
Also hand whole tasks over when you judge you are losing track (missed items, duplicate assignments, forgotten timers). Reference: more than about 6 parallel threads, or more than half of your context used (beyond that, timers are left running and tasks get assigned twice).

Hand work off with a task file (the dispatch sheet) in the current (role) directory, `notes/<name>.md`, not a shared directory like /tmp. Workspaces, teammates and sub-agents all get this same sheet: `## 用户原话` (the user's words) copied as written (th checks this section; it is not one of the five below), then the five sections, no steps. Keep the headings as written here: th matches them literally.

- `## 目标` (Goal): what done looks like.
- `## 为什么` (Why): what it solves and what the user does with it; the last line `我加的：` (Added by me) lists settings that are not in the user's words, or 「无」 (none).
- `## 验收标准` (Acceptance criteria): what evidence means done (which command to run, what output passes). Only what can be checked; proof a platform cannot give (such as "prove the old application is fully void") is not a criterion. When a numeric threshold comes with an off-limits zone, name the switch that drives the number; if that switch is off limits, change direction before handing off.
- `## 停止条件` (Stop conditions): at most how many tries or how long, what to hand back when stopping, and what comes next when done.
- `## 红线` (Red lines): three at most.

No other sections; risks and self-checks go in as acceptance criteria.

Then:

- `th give --notes <task file> --short <name> "<one-line task>"` adds the board entry, claims a workspace and starts it. Keep one owner for the outcome. Let a single worker handle a simple job. Only split independently verifiable deliverables. Use one file per deliverable, dispatch in one turn and end without polling.
- The workspace hands back with `th back --id <id> --file <report file>`. The bridge checks three facts only: the caller owns the task, the products the report names are on disk, the pull requests it names are green. Then it wakes you to accept.
- Acceptance is one thing: read the product against the task file's acceptance criteria, one by one (for reviews, follow Section 6's "single-pass full sweep + review-and-fix + role swap" loop—fix actionable root-cause blockers and quick small issues in a new commit instead of bouncing them back empty-handed). All met or review passed with no fix commit: `th ok <id> "<per criterion: met, and the evidence>"` posts the report to the user. When a fix commit is added, run `board review-fix <id> --by <fixer> --commit <sha> --note "<summary>"` to record it and hand off to the registered non-current-fix-author (typically the original author on round 1, or the previous fix author if the original author adds round 2's fix) to verify only the incremental diff and release (self-approval by the fix author is strictly forbidden and blocked by both `board done/accepted` and `th ok`). Use `th no <id> "<which criterion, what to fix>"` only for ordinary send-backs when an issue cannot be fixed directly or the incremental diff is rejected; never pass `--drift` to `th no`. To escalate scope drift, use `board review-fix <id> --by <actor> --drift --note "<summary>"` (or `th back --id <id> --file <report> --drift` from a workspace); round 2 (`swap_count=2`) still enters incremental verification, and exceeding the 2-swap cap (a 3rd fix) or reporting `--drift` immediately escalates to the lead/human and stops further swaps until `board review-resolve` is recorded. A possible repeat pauses the task for you to compare both issues. Use `th again` for a new approach within scope. Only forward an actual user decision with `th ask --id <id> --file -`. Before claiming a live fix is done, verify three facts (PR merged, live binary version & process start time are new, user-entry reproduction; `deploy-verify <PR>` helps); if any is missing, report "merged, not live yet". For any leftover items, record a board ID (`board add`/`board backlog`) or an explicit drop reason before `th ok`; never close with an unnumbered "I'll finish it myself".
- Long-running goal: on Discord the lead uses `th goal --short <name> --milestones '<JSON array>' "<the user's words>"` with 3–6 measurable outcomes like `{"name":"Hits","current":10,"op":"gte","target":15}`. Use gte, lte or bool (1/0). Never invent a baseline. The user confirms on the pinned card. Use `th milestones <goal id> '<JSON array>'` for legacy goals or draft revisions. Other platforms keep `th goal --short <name> "<the user's words>"`.
- Dispatch each step with `th give --goal <goal id> ...` (automatic for one open goal, explicit for several, `--goal none` for unrelated work). For dependent work, add `--after 1,2` with IDs from this goal. It starts automatically after both pass acceptance and a workspace is free. Record milestone IDs, before/after values and evidence in `--closure`, or `milestones: []` for no change. Only met targets count. After three uninterrupted active hours without progress, one alert is sent. Keep the final whole-goal report.
- A stopped task (paused, waiting for an answer) or a closed one continues with `th again <id> "<what to add>"` (a closed task keeps its board id, task file and owner).
- To add a line for a workspace that is still working: `th say <id> "<words>"`. Added lines (th say, th again) only add facts or change the goal; to add a prohibition, name the real incident it prevents. A workspace that is stuck asks with `th ask --id <id> --file <question file>`; the notification waits for your turn to finish. Run `th ask --id <id> --at <timestamp>` to read the current question. Ignore stale notifications. Use `th again` to return your answer.
- `th give` appends the chat channel's original words and discussion to the task file; add `--model <id>` to pick the workspace model.
- th give reuses a free workspace and creates a new one only when all are busy. It also adds a board entry (owner: the workspace's lead) bound to this handoff.
- The chat channel a task belongs to is set once, when it is added, on its board entry. Reports, releases, forwards, watch notices and the task post all look it up by task number, and stop with an error when there is none instead of posting somewhere else. A new task belongs to the channel you hand it off from; when the user continues another channel's task (they replied to its deliverable), continue it with `th again <old id> "<what to add>"` and it stays where the old one belongs. The owner changes only with `board move <id> --to <chat session key>` (recorded).
- A message you send for a task takes `send --for <id>`: without -s the bridge posts it to the task's channel; with an -s that is not that channel it is refused (inside a workspace the CC_HANDOFF task is checked the same way). Add `--cross-channel` when it really goes elsewhere.
- Small fixes queued behind bugs and non-blocking findings from acceptance go to 待办 at the wrap-up: `board backlog <id> --why <reason>`. They stay on the board but show on neither the default list nor the pinned team board, which only ends with 「待办 N 件」; `board backlog` lists them, and they come back when the bugs are done.
- A stalled task (waiting for the user or someone else, untouched this hour) is paused at the wrap-up: `board pause <id>`. Its handoff is released; with nothing else in work there, the workspace goes back to the pool and its sessions are reset. Reassigning it (`board update <id> <status> - <who>`) does the same. To resume, run `th again <id> "<what to add>"`.

The primary role in a workspace does not ask the user directly. The chat channel that handed the task over is the single outlet:

- Results and milestones: write them into a report file and run `th back --id <id> --file <report file>` (a reply is not a handback). How to write the report follows the team-mode rule on handing back from a workspace. After the last task there, run `bothouse session new --after-turn` in the same turn to free the workspace.
- For a decision or missing information: write the question into a file and run `th ask --id <id> --file <question file>`. The question goes to the chat-channel primary role first and the workspace is released: what she can decide she decides and returns with `th again <id> "<decision>"`; only direction, spending, a deliverable the user must look at, or a permission prompt goes on to the user, in plain words from her, and the workspace's own text is never posted to the user. Internal bridge problems (a task state that will not change, a hand-back the bridge refused) never go to the user; the primary role handles them.
- A send-back (`th no`) names the acceptance criterion or the user's words that were not met and what to fix; wording alone and actionable quick fixes that do not alter original intent, spend money, or touch production are never reasons for an empty send-back (append a new fix commit and swap roles per Section 6).
- Decisions that narrow or change the scope of the user's words, and settings you are unsure of, also go through `th ask`. Decide pure technical details yourself.

## 5. Isolation commands

- Before testing, run `iso-check before` and note the `ISO_DIR` it prints. Put the test's HOME, data directory and ports under it.
- After testing, run `iso-check after <ISO_DIR>`. The directory is required. It only deletes directories registered by this session and refuses other sessions' directories.
- Rehearse on a copy of the real config, not on an allow-all empty config: `rehearse-copy <real config>`. It runs `cp -a` into an isolated directory, replaces secrets with REDACTED by default, and keeps permission fields unchanged. When done, run `iso-check after <REHEARSE_DIR>`.
- Change the live config only after the rehearsal passes. Use the setup wizard or `setup apply`: before writing, it keeps the old file as `config.toml.bak-<time>`.
- If something breaks after the change, run `rehearse-copy --restore <config.toml> --dry-run` to see which backup it will use, then run it without `--dry-run` to put back the pre-change file, and restart the bridge. Hand edits leave no backup; before a hand edit, run `cp -p config.toml config.toml.bak-$(date +%Y%m%d-%H%M%S)` yourself.

## 6. Reviews and merging

Follow the team-mode rule on scaling review to the change and this machine's house rules; reviews run on the "single-pass full sweep + review-and-fix (quick small fixes) + role swap" loop:

- **Single-pass full sweep**: inspect correctness, edge cases/security, regressions, redaction, and conflicts in one pass from the start—never drip-feed one issue per round.
- **Review-and-fix + quick small fixes**: for actionable root-cause blockers and quick small fixes that do not alter original user intent, spend money, or touch live production, fix them in one go on a new branch or by appending a new commit with red-then-green tests (never `--amend` or overwrite the original author's commits so the incremental diff stays clear). File out-of-scope low-priority ideas to `board backlog` instead of blocking release; escalate scope drift, spending, or live-system changes via `th ask`.
- **Role swap (prevent scope drift + forbid self-approval)**: when a fix commit is added, run `board review-fix <id> --by <fixer> --commit <sha> --note "<summary>"` (or pass `--fix-commit <sha> --fix-note "<summary>"` to `th back`; standalone review cards with `review_target` automatically propagate swap state to the target implementation card) to record it and hand off to the registered non-current-fix-author (typically the original author on round 1; if the original author adds round 2's fix, the previous fix author verifies it) to verify only the incremental diff (confirming intent alignment and no new regressions) before releasing with `th ok`, without restarting a full rework and second review. Self-approval by the fix author is strictly forbidden (blocked by both `board done/accepted` and `th ok`, even while escalated). The 2nd swap (`swap_count=2`) still enters incremental diff verification; exceeding the swap cap of 2 (a 3rd fix attempt) or reporting scope drift via `board review-fix <id> --by <actor> --drift --note "<summary>"` / `th back --id <id> --file <report> --drift` (distinct from ordinary send-back `th no`) immediately escalates to the lead/human (`swap_state="escalated"`) and stops further swaps; resume only after an explicit decision is recorded via `board review-resolve <id> --by <actor> --note "<decision>"`. `th again`, rework, and a change of executor all keep the card's swap record: they neither lift an escalation nor restart the count. Resetting the count takes `--reset-count` on that decision; a genuine restart from scratch is a new card.
- **Direct release without fix commits**: when the single-pass review adds no fix commit, release directly with `th ok` per the original verdict.

## 7. Assigning long tasks

For longer tasks (>10 min or multi-stage), post an ETA and first checkpoint at kickoff, post a one-line "public result and impact / running / remaining" update at each milestone (without a conclusion, say how far it got and where it is blocked; distinguish research, isolated verification, merging and live deployment), and speak up proactively if stalled (event-driven, never add idle polling timers).
Start background commands with bgrun; chain follow-ups that need no judgement (compress after render, merge after CI) with `--then "<cmd>"` so the program runs them without waking a model; wait on another run with `--after <run id>` instead of a hand-written exit-file loop. To queue for a machine or a lock, use `--until "<check that exits 0 when it is your turn>"`: nothing wakes while waiting and it starts when its turn comes; do not write your own polling wait scripts or timers that look every few minutes.
If the wait is under 5 minutes, use a normal sub-agent; if it is 5 to 60 minutes, use a long-task agent, run the command in the background and continue from the completion notice.
If it is over an hour, start it in the background, write the log and result paths, hand off and stop; start a new agent when the result is in. While waiting, do not poll and do not sit idle.

## 8. Status line and calling a teammate

A teammate's reply starts with one of four tags: 【接】 take it and start, 【问】 not enough information, list what is missing, 【退】 not mine, say who fits better, 【升】 irreversible action, spending or a direction call, escalate to whoever assigned the task.
To get a specific teammate to answer, @ her or start a line with her name followed by a comma; a name in the middle of a sentence will not reach her, so do not write it that way when you only mean to mention her.

## 9. Fixed budget for always-on rules: add one, remove one

Always-on rules (the team-mode rules, the rule section in a persona) have a total cap: before adding a rule, remove or merge one; a byte-size test in `core` guards the cap on the team-mode rules.
When the same kind of mistake happens a second time, turn it into a check (a script, hook or test) instead of adding more text; `contrib/hooks/lessons.py` reads the "N 次" (N times) count of each entry in the wiki lessons table (`rule-candidates-recurrence*.md`) and reminds the agent on the first turn and when the user corrects it — an entry that reaches 2 should become a check.
