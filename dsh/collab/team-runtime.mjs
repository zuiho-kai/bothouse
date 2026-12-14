// The bridge's team runtime scope (bridge/core/team_runtime.go TeamRuntimeScope, env CC_TEAM_RUNTIME). Role
// processes get a session scope; the channel host the bridge starts gets the team half of it
// (bridge/core/team_runtime_hub.go). JiuwenSwarm's team agent reads the same JSON (jiuwenswarm/hub-app/scripts/
// team_runtime.py), so the desk, busy/idle and wiki views here follow the same team dir and memory as the roles.
import { dirname, isAbsolute } from 'node:path';

/** The scope in env, or undefined when the bridge sent none. A scope that is not version 1 or names a relative
 * path is refused: a host reading a wrong team dir would show another team's board. */
export function teamRuntime(env) {
  const raw = String(env.CC_TEAM_RUNTIME ?? '').trim();
  if (!raw) return undefined;
  let scope;
  try { scope = JSON.parse(raw); } catch { throw Error('conest-collab: CC_TEAM_RUNTIME is not JSON'); }
  if (!scope || typeof scope !== 'object' || scope.version !== 1) throw Error('conest-collab: CC_TEAM_RUNTIME must be version 1');
  for (const key of ['team_dir', 'memory_index']) {
    if (scope[key] !== undefined && (typeof scope[key] !== 'string' || (scope[key] && !isAbsolute(scope[key])))) {
      throw Error(`conest-collab: CC_TEAM_RUNTIME ${key} must be an absolute path`);
    }
  }
  return scope;
}

/** The team dir (board.jsonl, board-events.jsonl, <project>.json) the scope names, if any. */
export const runtimeTeamDir = scope => scope?.team_dir || undefined;

/** The wiki the scope's memory index belongs to (the index is <wiki>/MEMORY.md), if any. */
export const runtimeWikiDir = scope => (scope?.memory_index ? dirname(scope.memory_index) : undefined);
