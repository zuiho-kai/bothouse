import { useCallback, useEffect, useState } from 'react';
import { Link, useSearchParams } from 'react-router-dom';
import { useTranslation } from 'react-i18next';
import { Cpu } from 'lucide-react';
import { listRoles, type RoleInfo } from '@/api/roles';
import { listDSHMembers, type DSHManagedMember } from '@/api/dsh';
import { Button, Card, PageHeader } from '@/components/ui';
import { DSHMemberEditor } from '@/components/dsh/DSHMemberEditor';
import { ProjectModelControl } from '@/components/ProjectModelControl';
import { useProjectModels } from '@/lib/useProjectModels';
import { dshMemberId, dshOnlyRows } from '@/lib/dshMerge';

export default function MemberModels() {
  const { t } = useTranslation();
  const [params] = useSearchParams();
  const [roles, setRoles] = useState<RoleInfo[]>();
  const [members, setMembers] = useState<DSHManagedMember[]>([]);
  const [editing, setEditing] = useState<RoleInfo>();
  const [error, setError] = useState('');
  const refresh = useCallback(async () => {
    try {
      const { roles } = await listRoles();
      setRoles(dshOnlyRows(roles, roles.filter(role => role.source !== 'dsh').map(role => role.name)));
      setError('');
      if (roles.some(role => role.source === 'dsh')) {
        const result = await listDSHMembers();
        setMembers(result.members);
      }
    } catch (err) {
      setError(err instanceof Error ? err.message : String(err));
    }
  }, []);
  useEffect(() => { void refresh(); }, [refresh]);

  const dshMember = (role: RoleInfo) => members.find(member => member.id === dshMemberId(role.name));
  const finish = () => { setEditing(undefined); void refresh(); };

  return <div className="space-y-4">
    <PageHeader icon={Cpu} title={t('providers.model')}
      actions={<Link className="text-sm text-accent-text underline" to={params.get('embed') === 'desktop' ? '/providers?embed=desktop' : '/providers'}>{t('globalProviders.title')}</Link>} />
    {error && <p role="alert" className="text-sm text-red-600">{error}</p>}
    {!roles && !error && <p role="status">{t('common.loading')}</p>}
    {roles?.length === 0 && <p>{t('roles.noRoles')}</p>}
    {roles?.map(role => {
      const member = role.source === 'dsh' ? dshMember(role) : undefined;
      const model = role.conversation_model || role.model || member?.model?.model || member?.cliConfig?.model;
      return <Card key={role.name}>
        <div className="flex items-center justify-between gap-3">
          <div className="min-w-0">
            <h3 className="font-medium text-ink">{role.display_name || role.name}</h3>
            <p className="truncate text-sm text-ink-soft">{model || t('projects.currentModelUnknown')}</p>
          </div>
          <Button size="sm" variant="secondary" disabled={role.source === 'dsh' && !member?.can_edit}
            onClick={() => setEditing(role)}>{t('projects.changeModel')}</Button>
        </div>
        {editing?.name === role.name && role.source !== 'dsh' && <div className="mt-3"><ModelEditor role={role} onSaved={finish} /></div>}
        {editing?.name === role.name && member?.can_edit && <DSHMemberEditor member={member} onClose={() => setEditing(undefined)} onSaved={finish} />}
      </Card>;
    })}
  </div>;
}

function ModelEditor({ role, onSaved }: { role: RoleInfo; onSaved: () => void }) {
  const controller = useProjectModels(role.name);
  return <ProjectModelControl controller={controller} onSaved={onSaved} roleName={role.display_name || role.name} sessionModel={role.conversation_model} />;
}
