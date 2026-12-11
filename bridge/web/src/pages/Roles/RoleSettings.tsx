import { useEffect, useState } from 'react';
import { Layers, Settings, UserRound } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { useNavigate, useParams, useSearchParams } from 'react-router-dom';
import { deleteDSHMember, listDSHMembers, type DSHManagedMember } from '@/api/dsh';
import { errorMessage } from '@/components/DSHNotice';
import { DSHMemberEditor } from '@/components/dsh/DSHMemberEditor';
import { Button, Card, Modal } from '@/components/ui';
import ProjectDetail from '@/pages/Projects/ProjectDetail';
import { RoleDetailLayout } from '@/pages/Projects/RoleDetailLayout';
import { DSHPersonaPanel } from '@/pages/Projects/DSHPersonaPanel';

const tabs = [{ key: 'overview', icon: Layers }, { key: 'persona', icon: UserRound }, { key: 'settings', icon: Settings }] as const;
type Tab = (typeof tabs)[number]['key'];

function DSHRoleSettings({ id, backTo, openSettings }: { id: string; backTo: string; openSettings: boolean }) {
  const { t } = useTranslation();
  const navigate = useNavigate();
  const [member, setMember] = useState<DSHManagedMember | null>();
  const [tab, setTab] = useState<Tab>(openSettings ? 'settings' : 'overview');
  const [editing, setEditing] = useState(openSettings);
  const [confirmDelete, setConfirmDelete] = useState(false);
  const [deleting, setDeleting] = useState(false);
  const [error, setError] = useState('');
  const [revision, setRevision] = useState(0);

  useEffect(() => {
    let active = true;
    listDSHMembers().then(({ members }) => {
      if (active) setMember(members.find(entry => entry.id === id) ?? null);
    }).catch(e => {
      if (active) { setError(errorMessage(e)); setMember(null); }
    });
    return () => { active = false; };
  }, [id, revision]);

  const remove = async () => {
    setDeleting(true);
    setError('');
    try {
      await deleteDSHMember(id);
      navigate(backTo, { replace: true });
    } catch (e) { setError(errorMessage(e)); }
    finally { setDeleting(false); }
  };

  return <RoleDetailLayout backTo={backTo} title={member?.name ?? t('roles.title')} tabs={[...tabs]} tab={tab} onTab={setTab}>
    {member === undefined && <p role="status">{t('common.loading')}</p>}
    {member === null && <p role="alert">{error || t('dshManage.unavailable')}</p>}
    {member && tab === 'overview' && <Card className="space-y-2 text-sm">
      <p>{t('dshManage.type')}{' · '}{member.cli ?? 'DSH'}</p>
      {(member.model || member.cliConfig?.model) && <p>{t('dshManage.model')}{' · '}{member.model?.model ?? member.cliConfig?.model}</p>}
      {member.apply.status !== 'not_configured' && <p>{t(`dshManage.apply_${member.apply.status}`)}</p>}
    </Card>}
    {member && tab === 'persona' && <DSHPersonaPanel key={member.id} member={member} onSaved={setMember} />}
    {member && tab === 'settings' && <Card className="flex flex-wrap gap-2">
      {!member.can_edit && !member.can_delete && <p className="text-sm text-ink-mute">{t('dshManage.readOnly')}</p>}
      {member.can_edit && <Button variant="secondary" onClick={() => setEditing(true)}>{t('dshManage.edit')}</Button>}
      {member.can_delete && <Button variant="secondary" onClick={() => { setError(''); setConfirmDelete(true); }}>{t('dshManage.delete')}</Button>}
    </Card>}
    {member?.can_edit && editing && <DSHMemberEditor member={member} onClose={() => setEditing(false)} onSaved={() => { setEditing(false); setRevision(n => n + 1); }} />}
    {member && <Modal open={confirmDelete} onClose={() => setConfirmDelete(false)} title={t('dshManage.delete')}>
      <p className="text-sm text-ink-soft">{t('dshManage.deleteConfirm', { name: member.name })}</p>
      {error && <p role="alert" className="mt-2 text-sm text-red-600">{error}</p>}
      <div className="mt-4 flex justify-end gap-2">
        <Button variant="secondary" onClick={() => setConfirmDelete(false)}>{t('common.cancel')}</Button>
        <Button disabled={deleting} onClick={remove}>{t('dshManage.delete')}</Button>
      </div>
    </Modal>}
  </RoleDetailLayout>;
}

export default function RoleSettings() {
  const { source, name = '' } = useParams();
  const [query] = useSearchParams();
  const backTo = query.get('embed') === 'desktop' ? '/roles?embed=desktop' : '/roles';
  return source === 'dsh'
    ? <DSHRoleSettings key={name} id={name} backTo={backTo} openSettings={query.get('tab') === 'settings'} />
    : <ProjectDetail key={name} backTo={backTo} preferDSHPersona />;
}
