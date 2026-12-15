import type { AgentPermissions } from '@/api/projects';
import { en, zh } from '../../../../../dsh/packages/client-ui-discord/src/client/locales.ts';

const labels = {
  ask: 'accessAsk', edit: 'accessEdit', full: 'accessFull', readonly: 'accessReadonly',
  deny: 'accessDeny', cliDefault: 'accessCliDefault',
} as const;

export function permissionModes(permissions: AgentPermissions | undefined, language: string, modeKey?: string) {
  const chinese = language.startsWith('zh');
  const text = chinese ? zh : en;
  const modes = permissions?.modes ?? [];
  // Several modes of one agent can share an access level (Codex auto-edit and full-auto are both "edit"):
  // the shared level name would show two identical choices, so those modes keep the agent's own names.
  const shared = (access: string) => modes.filter(mode => mode.access === access).length > 1;
  const options = modes.map(mode => {
    const label = labels[mode.access as keyof typeof labels];
    const own = (chinese && mode.name_zh) || mode.name;
    const ownHint = (chinese && mode.desc_zh) || mode.desc;
    if (label && !shared(mode.access)) return { key: mode.key, name: text[label], hint: text[`${label}Hint`] };
    return { key: mode.key, name: own || (label ? text[label] : mode.key), hint: ownHint || (label ? text[`${label}Hint`] : '') };
  });
  // Last resort: names that still collide get the mode key, so no two choices read the same.
  const collides = options.map(option => options.some(other => other !== option && other.name === option.name));
  options.forEach((option, i) => { if (collides[i]) option.name = `${option.name} (${option.key})`; });
  const selected = options.find(mode => mode.key === modeKey)
    ?? options.find(mode => mode.key === permissions?.default_mode);
  return { options, selected, unknown: text.accessUnknown };
}
