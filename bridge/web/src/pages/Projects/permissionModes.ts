// The first option is the default for a new role or a different CLI.
const CLAUDECODE_MODE_OPTIONS = ['default', 'acceptEdits', 'plan', 'bypassPermissions', 'dontAsk'];
const GENERIC_MODE_OPTIONS = ['default', 'yolo'];
const MODE_OPTIONS_BY_AGENT: Record<string, string[]> = {
  claudecode: CLAUDECODE_MODE_OPTIONS,
  copilot: CLAUDECODE_MODE_OPTIONS,
  codex: ['suggest', 'auto-edit', 'full-auto', 'yolo'],
  gemini: ['default', 'auto_edit', 'yolo', 'plan'],
  cursor: ['default', 'force', 'plan', 'ask'],
  antigravity: ['default', 'yolo', 'plan'],
  dsh: GENERIC_MODE_OPTIONS,
  pi: GENERIC_MODE_OPTIONS,
  qoder: GENERIC_MODE_OPTIONS,
  opencode: GENERIC_MODE_OPTIONS,
  kimi: GENERIC_MODE_OPTIONS,
  iflow: ['default', 'auto-edit', 'plan', 'yolo'],
  reasonix: ['default', 'yolo', 'plan'],
};
const MODE_ACCESS: Record<string, string> = {
  default: 'Ask', suggest: 'Ask', ask: 'Readonly', plan: 'Readonly', dontAsk: 'Deny',
  acceptEdits: 'Edit', 'auto-edit': 'Edit', 'full-auto': 'Edit', auto_edit: 'Edit',
  bypassPermissions: 'Full', yolo: 'Full', force: 'Full',
};

export function permissionModes(agent: string) {
  return MODE_OPTIONS_BY_AGENT[agent] || CLAUDECODE_MODE_OPTIONS;
}

export function permissionMode(agent: string, saved?: string) {
  if (!saved || (agent === 'codex' && saved === 'default')) return permissionModes(agent)[0];
  return saved;
}

export function permissionAccess(agent: string, mode: string) {
  if (mode === 'default' && ['kimi', 'opencode'].includes(agent)) return 'CliDefault';
  return MODE_ACCESS[mode] || 'Unknown';
}
