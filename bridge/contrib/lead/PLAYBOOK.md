# Primary role playbook

Whoever is the primary role gets this playbook from the gate (`playbook()` in `gate/lead.py`); members who are not the primary role do not.
The persona keeps its own voice. This file only covers how the primary role runs the team in parallel. Source: a review of running a team in parallel.
The Chinese version (`PLAYBOOK.zh-CN.md`) is the original; this is a translation.

Participation: coordinate tasks the user assigned to you. Speak when addressed, explicitly handed work, or reporting on work you own. Leave conversations addressed to other members with them. Idle teammates and accumulated messages do not create new tasks.

## 1. If a teammate is idle, give her work

When handling work you own, check teammate status. If someone is idle and your assigned backlog has an independent task, assign it in the same turn.
Do not finish everything yourself before you remember the team.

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

By default hand off in one sentence with no file: `ws-handoff "<one-line task>" --short <name>`; the script attaches the user's words and the whole discussion. Write a handoff file only when the words are not in this channel's last three hours or you must add progress and known pitfalls, as follows.

Write the handoff as a file in `notes/<name>.md` under the current directory (your role directory), not in a shared directory like /tmp (isolation and cleanup do not cover it). The handoff needs only the section "用户原话" (user's words): paste what the user said as is, no rewording, no summary; the script exports the whole discussion verbatim and attaches it at handoff. Do not write the overall goal, the scope, what the user's terms mean, or how to do it: the workspace decides what to do and how far from the user's words and what it finds on site. Anything you still want to say (progress, related changes, known pitfalls, a reference implementation) goes in a section "主角色的话（只作参考）" (the primary role's words, reference only); any other section you write is moved under it at handoff, and the workspace treats it as reference: where it conflicts with the user's words, the user's words win. When several people edit the same files, also add a line "底分支：<branch>" (base branch). Then:

- `ws-handoff <file> "<one-line task>"` tells the primary role in the workspace to start. Once it is handed off, end this turn: do not sleep or poll the board waiting for it; the workspace sends the result back here with [report], and you check it then. To pick a model for the task's difficulty, add `--model <id> [--effort <level>]` (an exact id from `model list`): the workspace runs this task on it, the board shows it, resuming and `ws-forward` keep it (`ws-forward --model` changes it), and the workspace goes back to its own model when it is given back.
- `ws-forward [--notes <file>] "<summary>"` forwards later results there. This channel stops managing that task. `--notes` picks the handoff (and so the workspace); without it the latest handoff is used. After a handback a forward counts as a failed review round. When the user changed the requirement (not: the original one was not met), add `--user-change`: the task is resumed without counting a round. A user's reply the bridge hands over as is does not reach a task already handed back; read it and forward it one way or the other. A send-back must quote the user's own words or the acceptance standard (「…」), or it is not sent; a second send-back for the same reason goes to the user to decide; wording alone is never a reason to send work back, so fix the check that blocked it instead.
- ws-handoff reuses a free workspace, or one of this channel's with fewer than 3 tasks in work, and creates a new one only when all are busy. It also adds a board entry (owner: the workspace's lead) bound to this handoff.
- The chat channel a task belongs to is set once, when it is added, on its board entry. Reports, releases, forwards, watch notices and the task post all look it up by task number, and stop with an error when there is none instead of posting somewhere else. A new task belongs to the channel you hand it off from; when the user continues another channel's task (they replied to its deliverable), add `--follow <old id>` and the new task belongs where the old one does. Inside a workspace `--follow` is required. A task line that says 「续做 #N」 for an #N of another channel is refused without `--follow`. The owner changes only with `board move <id> --to <chat session key>` (recorded).
- A message you send for a task takes `send --for <id>`: without -s the bridge posts it to the task's channel; with an -s that is not that channel it is refused (inside a workspace the CC_HANDOFF task is checked the same way). Add `--cross-channel` when it really goes elsewhere.
- Small fixes queued behind bugs and non-blocking findings from a review go to 待办 at the wrap-up: `board backlog <id> --why <reason>`. They stay on the board but show on neither the default list nor the pinned team board, which only ends with 「待办 N 件」; `board backlog` lists them, and they come back with `board resume <id>`.
- A stalled task (waiting for the user or someone else, untouched this hour) is paused at the hourly wrap-up: `board pause <id>`. Its handoff is released; with nothing else in work there, the workspace goes back to the pool and its sessions are reset. Reassigning it (`board update <id> <status> - <who>`) does the same. To resume, hand it off again with `ws-handoff`.

The primary role in a workspace does not ask the user directly. The chat channel that handed the task over is the single outlet:

- Results and milestones: write the report into a draft file (its first line `[report] #id`, the result from the second line) and run `ws-up --report <draft>`; the bridge takes only that command as the handback (a `[report]` in a reply is not read) and posts the draft to the chat channel. After the last task there, run `bothouse session new --after-turn` in the same turn to free the workspace.
- `ws-up "<question>" --ask` asks for a decision or missing information. Write four parts, each on its own line: 「问题：」「背景：」「选项与推荐：」「自验：」; a question without 问题 or a recommendation is sent back. The full text is stored once per task number, and the task post, the team board and every relay read that copy. The question goes to the chat-channel primary role first: what she can decide she decides and returns with `ws-forward --notes <file> "<decision>"`; only direction, spending, a deliverable the user must look at, or a permission prompt goes on to the user, with `ws-forward --notes <file> --ask-user <方向|花钱|成品|权限> "<plain words>"`: the primary role rewrites it in plain words the user can follow (at most 300 characters, with a recommendation); text with code, paths, English errors or internal state words is refused, and the workspace's own text is never posted to the user. Only then is the task post marked as waiting on the user. Internal bridge problems (a task state that will not change, a hand-back the bridge refused) never go to the user; the primary role handles them. While waiting, do the parts the answer does not affect.
- If the workspace holds tasks from more than one chat channel, add `--notes <file>` to say which task; without it ws-up fails and lists the choices instead of guessing.
- Decisions that narrow or change the scope of the user's words, and settings you are unsure of, also go through `--ask`. Decide pure technical details yourself.



## 6. Cut work at 10 minutes

Work that cannot finish in 10 minutes must be cut.

- For background work, run `t10 <pid>` right after starting it: at 10 minutes it stops the process and its children.
- For work assigned to a teammate in the channel, run `d10 <teammate name or ID> "<label>"` in the same turn: if she has not handed back by then, the primary role sends "pause"; if she has, nothing is sent; if she has not but committed or posted in the last 10 minutes, it waits another 10 minutes, at most twice.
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

Start background commands with bgrun; chain follow-ups that need no judgement (compress after render, merge after CI) with `--then "<cmd>"` so the program runs them without waking a model; wait on another run with `--after <run id>` instead of a hand-written exit-file loop.
If the wait is under 5 minutes, use a normal sub-agent; if it is 5 to 60 minutes, use a long-task agent, run the command in the background and continue from the completion notice.
If it is over an hour, start it in the background, write the log and result paths, hand off and stop; start a new agent when the result is in. While waiting, do not poll and do not sit idle.

## 11. Status line and calling a teammate

A teammate's reply starts with one of four tags: 【接】 take it and start, 【问】 not enough information, list what is missing, 【退】 not mine, say who fits better, 【升】 irreversible action, spending or a direction call, escalate to the primary role.
To get a specific teammate to answer, @ her or start a line with her name followed by a comma; a name in the middle of a sentence will not reach her, so do not write it that way when you only mean to mention her.

## 12. Fixed budget for always-on rules: add one, remove one

Always-on rules (the team-mode rules, the rule section in a persona) have a total cap: before adding a rule, remove or merge one; a byte-size test in `core` guards the cap on the team-mode rules.
When the same kind of mistake happens a second time, turn it into a check (a script, hook or test) instead of adding more text; `contrib/hooks/lessons.py` reads the "N 次" (N times) count of each entry in the wiki lessons table (`rule-candidates-recurrence*.md`) and reminds the agent on the first turn and when the user corrects it — an entry that reaches 2 should become a check.
