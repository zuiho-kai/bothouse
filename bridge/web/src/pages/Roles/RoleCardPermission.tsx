import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import { updateProject, shownName, type AgentPermissions } from '@/api/projects';
import type { RoleInfo } from '@/api/roles';
import { permissionModes } from '@/pages/Projects/permissionModes';

export function RoleCardPermission({ role, permissions, onSaved }: { role: RoleInfo; permissions?: AgentPermissions; onSaved: (mode: string) => void }) {
  const { t, i18n } = useTranslation();
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState('');
  const { options, selected, unknown } = permissionModes(permissions, i18n.language, role.permission_mode);
  if (!options.length) return null;

  async function save(value: string) {
    setSaving(true);
    setError('');
    try {
      await updateProject(role.name, { mode: value });
      onSaved(value);
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    } finally {
      setSaving(false);
    }
  }

  return <div>
    <label className="flex flex-wrap items-center justify-between gap-2 text-xs text-ink-soft">
      {t('projects.agentMode')}
      <select aria-label={`${t('projects.agentMode')} · ${shownName(role)}`} value={selected?.key ?? ''} title={selected?.hint} disabled={saving}
        className="rounded-control border border-hairline bg-surface px-2 py-1 text-ink" onChange={event => { void save(event.target.value); }}>
        {!selected && <option value="" disabled>{unknown}</option>}
        {options.map(option => <option key={option.key} value={option.key}>{option.name}</option>)}
      </select>
    </label>
    {error && <p role="alert" className="mt-1 text-xs text-red-600">{error}</p>}
  </div>;
}
