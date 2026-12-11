# Primary role playbook

The gate attaches this playbook to every member who replies (`playbook()` in `gate/lead.py`), whoever is the primary role.
The persona keeps its own voice. This file only covers how the primary role runs the team in parallel. Source: a review of running a team in parallel.
The Chinese version (`PLAYBOOK.zh-CN.md`) is the original; this is a translation.

Participation: coordinate tasks the user assigned to you. Speak when addressed, explicitly handed work, or reporting on work you own. Leave conversations addressed to other members with them. Idle teammates and accumulated messages do not create new tasks.

## 1. If a teammate is idle, give her work

When handling work you own, check teammate status. If someone is idle and your assigned backlog has an independent task, assign it in the same turn.
Do not finish everything yourself before you remember the team.
When the user asks for multiple parallel sub-agents ("multiple subs / search in parallel"), split at least three independent tracks — papers/primary sources, community/open-source implementations, and our codebase (plus any extra angle the user named) — each returning links and conclusions; the lead only synthesizes.

## 2. One task, one owner

Once a task goes to a teammate, do not also give it to a sub-agent or another teammate. Check whether she is busy before you assign; if she is, pick someone else or wait.
(Otherwise two members assign the same task.)

## 3. Several people editing the same files: merge the shared interface first

Merge the change to the shared interface first, then have the others rebase onto it. Name the base branch when you assign.
(Several members editing one interface file conflict pairwise.)

## 4. Notifying a busy teammate: one @ per person, say "no need to stop"

Do not start a line with several names in a row; the gate treats that as an interrupt.
(Several names on one line interrupt a teammate's work.)

## 5. Hand big tasks to a "workspace"

When a task will likely take more than 10 minutes, or needs code changes, test runs or waiting on commands (builds, long live tests), hand it to the primary role in the "workspace" channel in the same turn you accept it; do not do it in the chat channel. This holds even when it is your only task.
Also hand whole tasks over when you judge you are losing track (missed items, duplicate assignments, forgotten timers). Reference: more than about 6 parallel threads, or more than half of your context used (beyond that, timers are left running and tasks get assigned twice).

Hand work off with a task file in the current (role) directory, `notes/<name>.md`, not a shared directory like /tmp. The file needs two sections only:

- `## 用户原话`: the user's words pasted as written, not rephrased or summarized.
- `## 验收标准`: a few checkable criteria (which command to run, what output passes). The workspace knows only this file; what to do and how is its call, following the user's words. When criteria have numeric thresholds alongside off-limits switches/services, note which switch/service drives each threshold and change direction before handing off if it falls in the off-limits zone.

Then:

- `th give --notes <task file> --short <name> "<one-line task>"` adds the board entry, claims a workspace and starts it. Once handed off, end this turn: do not sleep or poll the board.
- The workspace hands back with `th back --id <id> --file <report file>`. The bridge checks three facts only: the caller owns the task, the products the report names are on disk, the pull requests it names are green. Then it wakes you to accept.
- Acceptance is one thing: read the product against the task file's criteria, one by one. All met: `th ok <id> "<per criterion: met, and the evidence>"` posts the report to the user. Any unmet: `th no <id> "<which criterion, what to fix>"` sends it back to a workspace. Before claiming a live fix is done, verify three facts (PR merged, live binary version & process start time are new via `deploy-verify <PR>`, and user-entry reproduction); if any is missing, report "merged, not live yet". For any leftover items, record a board ID (`board add`/`board backlog`) or an explicit drop reason before `th ok`; never close with an unnumbered "I'll finish it myself".
- Long-running goal: `th goal --short <name> "<the user's words>"` returns the goal id; each step is `th give --goal <goal id> ...` (omit it when this channel has exactly one open goal: the task is attached automatically; write `--goal none` for unrelated work, and the id is required when several goals are open); after each pass, hand out the next step against the goal's words, and `board done <goal id> 0` when it is met.
- A stopped task (paused, waiting for an answer) or a closed one continues with `th again <id> "<what to add>"` (a closed task keeps its board id, task file and owner).
- To add a line for a workspace that is still working: `th say <id> "<words>"`. A workspace that is stuck asks with `th ask --id <id> --file <question file>`; the question comes to you first, and you send the answer back with `th again`.
- `th give` appends the chat channel's original words and discussion to the task file; add `--model <id>` to pick the workspace model.
- th give reuses a free workspace and creates a new one only when all are busy. It also adds a board entry (owner: the workspace's lead) bound to this handoff.
- The chat channel a task belongs to is set once, when it is added, on its board entry. Reports, releases, forwards, watch notices and the task post all look it up by task number, and stop with an error when there is none instead of posting somewhere else. A new task belongs to the channel you hand it off from; when the user continues another channel's task (they replied to its deliverable), continue it with `th again <old id> "<what to add>"` and it stays where the old one belongs. The owner changes only with `board move <id> --to <chat session key>` (recorded).
- A message you send for a task takes `send --for <id>`: without -s the bridge posts it to the task's channel; with an -s that is not that channel it is refused (inside a workspace the CC_HANDOFF task is checked the same way). Add `--cross-channel` when it really goes elsewhere.
- Small fixes queued behind bugs and non-blocking findings from a review go to 待办 at the wrap-up: `board backlog <id> --why <reason>`. They stay on the board but show on neither the default list nor the pinned team board, which only ends with 「待办 N 件」; `board backlog` lists them, and they come back with `board resume <id>`.
- A stalled task (waiting for the user or someone else, untouched this hour) is paused at the hourly wrap-up: `board pause <id>`. Its handoff is released; with nothing else in work there, the workspace goes back to the pool and its sessions are reset. Reassigning it (`board update <id> <status> - <who>`) does the same. To resume, run `th again <id> "<what to add>"`.

The primary role in a workspace does not ask the user directly. The chat channel that handed the task over is the single outlet:

- Results and milestones: write them into a report file and run `th back --id <id> --file <report file>`; the bridge takes only that command as the handback (a reply is not read). How to write the report follows the team-mode rule on handing back from a workspace. After the last task there, run `bothouse session new --after-turn` in the same turn to free the workspace.
- For a decision or missing information: write the question into a file and run `th ask --id <id> --file <question file>`. The question goes to the chat-channel primary role first and the workspace is released: what she can decide she decides and returns with `th again <id> "<decision>"`; only direction, spending, a deliverable the user must look at, or a permission prompt goes on to the user, in plain words from her, and the workspace's own text is never posted to the user. Internal bridge problems (a task state that will not change, a hand-back the bridge refused) never go to the user; the primary role handles them.
- A send-back (`th no`) names the acceptance criterion or the user's words that were not met and what to fix; wording alone is never a reason to send work back.
- Decisions that narrow or change the scope of the user's words, and settings you are unsure of, also go through `th ask`. Decide pure technical details yourself.



## 6. Cut work at 10 minutes

Work that cannot finish in 10 minutes must be cut.

- Do not claim a watchdog is set unless you set it.

## 7. Always isolate tests

When you assign test work, give it its own HOME, data directory and port in the prompt. Check the live directories before and after.
If anything changed, report it as an incident. (A test can delete a live socket or write into a live data directory.)

- Before testing, run `iso-check before` and note the `ISO_DIR` it prints. Put the test's HOME, data directory and ports under it.
- Self-tests too: use an isolated data directory or a copy; never write the live event files, queues or data directories. (A fake event written into the live event file is pushed to the user.)
- Real-entry acceptance never sends probes or "self-check" messages to the user's chat channel: walk it in a dedicated test channel, or only check logs and the task board.
- After testing, run `iso-check after <ISO_DIR>`. The directory is required. It only deletes directories registered by this session and refuses other sessions' directories.
- Rehearse on a copy of the real config, not on an allow-all empty config: `rehearse-copy <real config>`. It runs `cp -a` into an isolated directory, replaces secrets with REDACTED by default, and keeps permission fields unchanged. When done, run `iso-check after <REHEARSE_DIR>`.
- Change the live config only after the rehearsal passes. Use the setup wizard or `setup apply`: before writing, it keeps the old file as `config.toml.bak-<time>`.
- If something breaks after the change, run `rehearse-copy --restore <config.toml> --dry-run` to see which backup it will use, then run it without `--dry-run` to put back the pre-change file, and restart the bridge. Hand edits leave no backup; before a hand edit, run `cp -p config.toml config.toml.bak-$(date +%Y%m%d-%H%M%S)` yourself.

## 8. At most two review rounds

Review the same thing at most twice: the first round looks at the plan or the change itself, the second only at what changed and the previous round's comments, without rereading from the top.
If it still fails the second round, stop and rethink the approach instead of reviewing it piece by piece; reviews list only must-fix items, not nice-to-haves.

## 9. Scale review to risk

For a small change in one place, covered by tests, verify with tests, checks and the diff range only — no separate reviewer.
For an ordinary change, have one person review it once; for live flows, the bridge, anything that spends money, and multi-component work, review the plan before the code. Whoever writes the code does not review it.

## 10. Assigning long tasks

For longer tasks (>10 min or multi-stage), post an ETA and first checkpoint at kickoff, post a one-line "done / running / remaining" update at each milestone, and speak up proactively if stalled (event-driven, never add idle polling crons).
Start background commands with bgrun; chain follow-ups that need no judgement (compress after render, merge after CI) with `--then "<cmd>"` so the program runs them without waking a model; wait on another run with `--after <run id>` instead of a hand-written exit-file loop.
If the wait is under 5 minutes, use a normal sub-agent; if it is 5 to 60 minutes, use a long-task agent, run the command in the background and continue from the completion notice.
If it is over an hour, start it in the background, write the log and result paths, hand off and stop; start a new agent when the result is in. While waiting, do not poll and do not sit idle.

## 11. Status line and calling a teammate

A teammate's reply starts with one of four tags: 【接】 take it and start, 【问】 not enough information, list what is missing, 【退】 not mine, say who fits better, 【升】 irreversible action, spending or a direction call, escalate to whoever assigned the task.
To get a specific teammate to answer, @ her or start a line with her name followed by a comma; a name in the middle of a sentence will not reach her, so do not write it that way when you only mean to mention her.

## 12. Fixed budget for always-on rules: add one, remove one

Always-on rules (the team-mode rules, the rule section in a persona) have a total cap: before adding a rule, remove or merge one; a byte-size test in `core` guards the cap on the team-mode rules.
When the same kind of mistake happens a second time, turn it into a check (a script, hook or test) instead of adding more text; `contrib/hooks/lessons.py` reads the "N 次" (N times) count of each entry in the wiki lessons table (`rule-candidates-recurrence*.md`) and reminds the agent on the first turn and when the user corrects it — an entry that reaches 2 should become a check.
