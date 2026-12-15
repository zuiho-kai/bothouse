import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import { useSearchParams } from 'react-router-dom';
import api from '@/api/client';
import { updateDSHMember, type DSHManagedMember } from '@/api/dsh';
import { Button, Card, Textarea } from '@/components/ui';
import { errorMessage } from '@/components/DSHNotice';
import { withBase } from '@/lib/basePath';
import { dshChannelsUrl } from '@/lib/collabPages';

export function DSHPersonaLink() {
  const { t } = useTranslation();
  const [query] = useSearchParams();
  const desktop = query.get('embed') === 'desktop';
  return <a className="text-sm text-accent-text underline" href={desktop ? withBase('/desktop?page=channels') : dshChannelsUrl(undefined, api.getToken())} target="_top">
    {t('roles.openChatPersona', '打开对话查看成员人设')}
  </a>;
}

export function DSHPersonaPanel({ member, onSaved }: { member: DSHManagedMember; onSaved?: (member: DSHManagedMember) => void }) {
  const { t } = useTranslation();
  const [content, setContent] = useState(member.persona);
  const [saving, setSaving] = useState(false);
  const [saved, setSaved] = useState(false);
  const [error, setError] = useState('');

  const save = async () => {
    setSaving(true);
    setSaved(false);
    setError('');
    try {
      const result = await updateDSHMember(member.id, { persona: content });
      setContent(result.member.persona);
      onSaved?.(result.member);
      setSaved(true);
    } catch (e) { setError(errorMessage(e)); }
    finally { setSaving(false); }
  };

  return <Card className="space-y-3" data-testid="persona-panel">
    {member.can_edit ? <>
      <label className="block space-y-2">
        <span className="text-sm text-ink-soft">{t('projects.tabs.persona')}</span>
        <Textarea rows={12} maxLength={4000} value={content} disabled={saving}
          onChange={event => { setContent(event.target.value); setSaved(false); }} data-testid="persona-editor" />
      </label>
      <Button onClick={save} disabled={saving} data-testid="persona-save">{t('common.save')}</Button>
      {saved && <p role="status" className="text-sm text-ink-soft">{t('dshManage.saved')}</p>}
      {error && <p role="alert" className="text-sm text-red-600">{error}</p>}
    </> : <>
      <p className="text-sm text-ink-soft">{t('dshManage.readOnly')}</p>
      {member.persona && <p className="whitespace-pre-wrap text-sm">{member.persona}</p>}
      <DSHPersonaLink />
    </>}
  </Card>;
}
