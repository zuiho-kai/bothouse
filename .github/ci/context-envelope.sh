set -euo pipefail
fixture=bridge/core/context_envelope_test.go
cp "$fixture" ".policy/$fixture"
measure() {
  (cd "$1/bridge" && go test -tags no_web -count=1 -timeout 90s -v ./core -run "$2") | tee "$3"
}
measure .policy '^TestContextEnvelopeBaseline$' "$RUNNER_TEMP/context-base"
measure . '^Test(ContextEnvelopeContract|ContextSafety.*|ContextDelivery.*|TaskStateFollowupInFreshChat|TeamWorkspaceCheck.*|TeamRulesOnce.*|WithHookRules|RefreshAgentHookRulesRewritesStaleBlock|HouseRules.*|TaskCheckpointSwitch3038|HandoffDialogue.*|EngineShapeRatchet|ChannelBackfill(CapsHistoryAt4000Runes|_SkipsUnmentionedAttachments)|DelegatedPermission_AuthorityInjectedOnDemand|GoalFollowBusyDeferralHasBoundedFallback)$' "$RUNNER_TEMP/context-head"
(cd bridge && go test -tags no_web -count=1 -v ./agent/claudecode ./agent/codex -run '^Test(CompactionEventsCarryMarker|AgentNativeCompactBothBackends|AgentNativeCompactUsesSessionInstructionsAndPermissionProfile)$')
python3 -I bridge/contrib/gate/test_ctxsvc.py T.test_scoped_profile_keeps_shared_snapshot T.test_confirmed_snapshot_reversion_removal_and_recovery
python3 - "$RUNNER_TEMP/context-base" "$RUNNER_TEMP/context-head" <<'PY'
import pathlib, re, sys
def costs(path):
    matches = re.findall(r'envelope step=(\d+) chars=(\d+) tokens=(\d+)', pathlib.Path(path).read_text())
    return {int(step): (int(chars), int(tokens)) for step, chars, tokens in matches}
base, head = map(costs, sys.argv[1:])
if set(base) != {0, 1, 2} or set(head) != set(base):
    sys.exit('missing final prompt measurement')
for step, scenario in enumerate(('cold', 'same sender', 'sender switch')):
    print(f'{scenario} (chars, estimated tokens): {base[step]} -> {head[step]}')
    if head[step][1] > base[step][1]:
        sys.exit(f'{scenario}: background grew')
PY
