import type { AgentPermissions } from '@/api/projects';
import { en, zh } from '../../../../../dsh/packages/client-ui-discord/src/client/locales.ts';

const labels = {
  ask: 'accessAsk', edit: 'accessEdit', full: 'accessFull', readonly: 'accessReadonly',
  deny: 'accessDeny', cliDefault: 'accessCliDefault',
} as const;

export function permissionModes(permissions: AgentPermissions | undefined, language: string, modeKey?: string) {
  const chinese = language.startsWith('zh');
  const text = chinese ? zh : en;
  const options = (permissions?.modes ?? []).map(mode => {
    const label = labels[mode.access as keyof typeof labels];
    return {
      key: mode.key,
      name: label ? text[label] : (chinese && mode.name_zh) || mode.name,
      hint: label ? text[`${label}Hint`] : (chinese && mode.desc_zh) || mode.desc,
    };
  });
  const selected = options.find(mode => mode.key === modeKey)
    ?? options.find(mode => mode.key === permissions?.default_mode);
  return { options, selected, unknown: text.accessUnknown };
}
