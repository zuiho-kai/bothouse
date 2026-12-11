import { useEffect, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Check, Save } from 'lucide-react';
import { Button, Card, Textarea } from '@/components/ui';
import { ApiError } from '@/api/client';
import { listDSHMembers, type DSHManagedMember } from '@/api/dsh';
import { getPersonas, getProjectPersona, saveProjectPersona, type PersonaPreset } from '@/api/wizard';
import { isZhLang } from '@/pages/Setup/texts';
import { DSHPersonaLink, DSHPersonaPanel } from './DSHPersonaPanel';

/** Persona of a running role: the agent's instruction file (CLAUDE.md / AGENTS.md / …) —
 *  the same file the setup wizard wrote, `/memory` edits in chat, and the folder holds. */
export default function PersonaPanel({ project, preferDSH = false }: { project: string; preferDSH?: boolean }) {
  const { i18n } = useTranslation();
  const zh = isZhLang(i18n.language || 'en');
  const [path, setPath] = useState('');
  const [content, setContent] = useState('');
  const [presets, setPresets] = useState<PersonaPreset[]>([]);
  const [saved, setSaved] = useState(false);
  const [error, setError] = useState('');
  const [loadError, setLoadError] = useState<Error | null>(null);
  const [member, setMember] = useState<DSHManagedMember>();

  useEffect(() => {
    let active = true;
    async function load() {
      if (preferDSH) {
        const roster = await listDSHMembers().catch(() => undefined);
        if (!active) return;
        const match = roster?.members.find(candidate => candidate.id === project && candidate.source !== 'external');
        if (match?.can_edit) { setMember(match); return; }
      }
      try {
        const result = await getProjectPersona(project);
        if (active) { setPath(result.path); setContent(result.content); }
      } catch (e) {
        if (active) setLoadError(e instanceof Error ? e : new Error(String(e)));
      }
    }
    void load();
    return () => { active = false; };
  }, [project, preferDSH]);

  useEffect(() => {
    getPersonas(zh ? 'zh' : 'en').then((r) => setPresets(r.presets)).catch(() => {});
  }, [zh]);

  const save = async () => {
    setError('');
    try { await saveProjectPersona(project, content); setSaved(true); window.setTimeout(() => setSaved(false), 1500); } // 来源：“已保存”提示停留时间，纯界面
    catch (e: any) { setError(e?.message || String(e)); }
  };

  if (member) return <DSHPersonaPanel member={member} onSaved={setMember} />;
  if (!path) {
    const unsupported = loadError instanceof ApiError && loadError.status === 400 && loadError.message === 'this agent has no instruction file';
    const loading = zh ? '正在读取角色人设…' : 'Loading persona…';
    const unavailable = zh ? '当前引擎未向面板提供可编辑的人设文件。' : 'This agent does not expose an editable persona file to the panel.';
    return (
      <Card data-testid="persona-panel">
        <p className="text-sm text-gray-500" role="status">{unsupported ? unavailable : (loadError?.message || loading)}</p>
        {unsupported && preferDSH && <DSHPersonaLink />}
      </Card>
    );
  }

  return (
    <Card className="space-y-3" data-testid="persona-panel">
      <p className="text-xs text-gray-500">
        {zh ? '这里、在聊天里叫机器人改、直接改文件夹里的文件，三种改的是同一个文件：' : 'Here, in chat, or in the folder — all three edit the same file:'} <code>{path}</code>
      </p>
      <div className="flex flex-wrap gap-1.5">
        {presets.map((p) => (
          <Button key={p.id} size="sm" variant="secondary" onClick={() => setContent(p.text)}>{p.name}<span className="opacity-60">· {p.model}</span></Button>
        ))}
      </div>
      <Textarea rows={16} value={content} onChange={(e) => setContent(e.target.value)} data-testid="persona-editor" />
      {error && <p className="text-xs text-red-500">{error}</p>}
      <div className="flex items-center gap-2">
        <Button onClick={save} data-testid="persona-save">{saved ? <Check size={14} /> : <Save size={14} />}{zh ? '保存' : 'Save'}</Button>
        <span className="text-xs text-gray-400">{zh ? '下一轮对话生效。' : 'Takes effect from the next turn.'}</span>
      </div>
    </Card>
  );
}
