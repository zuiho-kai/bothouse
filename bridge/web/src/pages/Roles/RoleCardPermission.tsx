import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import { updateProject, shownName } from '@/api/projects';
import type { RoleInfo } from '@/api/roles';
import { permissionLabel, permissionOptions, shownPermissionMode } from '@/pages/Projects/permissionModes';

export function RoleCardPermission({ role, onSaved }: { role: RoleInfo; onSaved: (mode: string) => void }) {
  const { t } = useTranslation();
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState('');
  const options = permissionOptions(role.agent_type);
  const mode = shownPermissionMode(role.agent_type, role.permission_mode ?? '');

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
      <select aria-label={`${t('projects.agentMode')} · ${shownName(role)}`} value={mode} disabled={saving}
        className="rounded-control border border-hairline bg-surface px-2 py-1 text-ink" onChange={event => { void save(event.target.value); }}>
        {options.map(option => <option key={option.value} value={option.value}>{permissionLabel(option.label, t)}</option>)}
        {!options.some(option => option.value === mode) && <option value={mode}>{mode}</option>}
      </select>
    </label>
    {error && <p role="alert" className="mt-1 text-xs text-red-600">{error}</p>}
  </div>;
}
