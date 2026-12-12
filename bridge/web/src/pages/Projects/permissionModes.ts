// Permission mode options per agent type. The values must match the keys
// emitted by each agent's `normalizeMode` / `PermissionModes` so that
// "save" round-trips correctly. See:
//   claudecode: agent/claudecode/claudecode.go:818  (PermissionModes)
//   codex:      agent/codex/codex.go:129            (normalizeMode)
const CLAUDECODE_MODE_OPTIONS: { value: string; label: string }[] = [
  { value: 'default', label: 'default' },
  { value: 'acceptEdits', label: 'acceptEdits (edit)' },
  { value: 'plan', label: 'plan' },
  { value: 'bypassPermissions', label: 'bypassPermissions (yolo)' },
  { value: 'dontAsk', label: 'dontAsk' },
];
const CODEX_MODE_OPTIONS: { value: string; label: string }[] = [
  { value: 'suggest', label: 'projects.permissionDefault' },
  { value: 'auto-edit', label: 'projects.permissionAutoEdit' },
  { value: 'full-auto', label: 'projects.permissionFullAuto' },
  { value: 'yolo', label: 'projects.permissionAutomatic' },
];
const GEMINI_MODE_OPTIONS: { value: string; label: string }[] = [
  { value: 'default', label: 'default' },
  { value: 'auto_edit', label: 'auto_edit' },
  { value: 'yolo', label: 'yolo' },
  { value: 'plan', label: 'plan' },
];
const CURSOR_MODE_OPTIONS: { value: string; label: string }[] = [
  { value: 'default', label: 'default' },
  { value: 'force', label: 'force (yolo)' },
  { value: 'plan', label: 'plan' },
  { value: 'ask', label: 'ask' },
];
const GENERIC_YOLO_MODE_OPTIONS: { value: string; label: string }[] = [
  { value: 'default', label: 'default' },
  { value: 'yolo', label: 'yolo' },
];
const MODE_OPTIONS_BY_AGENT: Record<string, { value: string; label: string }[]> = {
  claudecode: CLAUDECODE_MODE_OPTIONS,
  copilot: CLAUDECODE_MODE_OPTIONS,
  codex: CODEX_MODE_OPTIONS,
  gemini: GEMINI_MODE_OPTIONS,
  cursor: CURSOR_MODE_OPTIONS,
  antigravity: [
    { value: 'default', label: 'default' },
    { value: 'yolo', label: 'yolo' },
    { value: 'plan', label: 'plan' },
  ],
  pi: GENERIC_YOLO_MODE_OPTIONS,
  qoder: GENERIC_YOLO_MODE_OPTIONS,
  opencode: GENERIC_YOLO_MODE_OPTIONS,
  kimi: GENERIC_YOLO_MODE_OPTIONS,
  iflow: [
    { value: 'default', label: 'default' },
    { value: 'auto-edit', label: 'auto-edit' },
    { value: 'plan', label: 'plan' },
    { value: 'yolo', label: 'yolo' },
  ],
  reasonix: [
    { value: 'default', label: 'default' },
    { value: 'yolo', label: 'yolo' },
    { value: 'plan', label: 'plan' },
  ],
};

const DSH_MODE_OPTIONS = [
  { value: 'yolo', label: 'projects.permissionAutomatic' },
  { value: 'default', label: 'projects.permissionAsk' },
];

export function permissionOptions(agentType: string) {
  return agentType === 'dsh' ? DSH_MODE_OPTIONS : (MODE_OPTIONS_BY_AGENT[agentType] || CLAUDECODE_MODE_OPTIONS);
}

export function shownPermissionMode(agentType: string, mode: string) {
  if (agentType === 'codex' && (!mode || mode === 'default')) return 'suggest';
  if (agentType !== 'dsh') return mode || 'default';
  // Same bridge auto-approval aliases as isYoloModeStr in core/engine_permission.go.
  return ['yolo', 'bypasspermissions', 'bypass-permissions', 'bypass_permissions', 'force'].includes(mode.trim().toLowerCase()) ? 'yolo' : 'default';
}

export function permissionLabel(label: string, translate: (key: string) => string) {
  return label.startsWith('projects.') ? translate(label) : label;
}
