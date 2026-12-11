# Capability ledger

Two files, both read by `core/capability_pins_test.go`. They exist because behaviour that was
asked for by name kept disappearing in later changes without anyone deciding to remove it:

- 2026-11-23 (#1903) the teammate status block went from every turn to once per context, and
  with it a teammate's quota running out stopped reaching the role that hands out work.
- 2026-12-09 the four `ws-*` commands became `th`; checks the old scripts made were not all
  carried over, and nothing listed which ones.

## pins.json: behaviour that was asked for by name

Each entry names the behaviour, where the request is recorded, and the tests that prove it, with
a fingerprint of each test's source. Editing or deleting a pinned test fails
`TestCapabilityPins` until the fingerprint is updated:

    cd bridge/core && CAPABILITY_PINS_UPDATE=1 go test -tags no_web -run TestCapabilityPins .

Updating the fingerprint is the decision point: read the entry's `what` and `source` first. If
the behaviour is still kept, update and say so in the PR. If it is being dropped or weakened,
that needs the person who asked for it, not only a green test.

Add an entry in the same change that adds behaviour someone asked for by name.

## retired_checks.json: commands that were replaced

One record per retired command: every refusal, check or warning the old command made, and where
it is now. `now` is one of

- `kept: <file>:<line or function>`: the replacement makes the same check;
- `dropped: <reason>`: the new flow does not need it, with the concrete reason;
- `missing`: the old command did it, the replacement does not. Allowed only with a `card`
  (the task that will restore it or decide to drop it).

`TestRetiredCommandsHaveCheckRecords` requires a record for every command on
`leadRuntimeRemoved` (core/lead_tools.go), so the change that retires a command is the change
that has to walk its checks. Names in `exempt` are files that made no checks of their own
(modules, data), each with its reason.
