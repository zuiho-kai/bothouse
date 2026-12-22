import { useState } from 'react';
import { Link } from 'react-router-dom';
import type { WizardResult } from '@/api/wizard';
import { applyYouTubeConnection } from '@/api/youtube';
import { restartSystem } from '@/api/status';
import { Button, Card, Input, LoadingState } from '@/components/ui';
import { isZhLang, wizardTexts } from './texts';

export default function YouTubeSetup({ lang, projects, initialProject, onBack }: {
  lang: string;
  projects: { name: string; label: string }[] | null;
  initialProject?: string;
  onBack: () => void;
}) {
  const T = wizardTexts(lang);
  const zh = isZhLang(lang);
  const [chosenProject, setProject] = useState('');
  const [broadcast, setBroadcast] = useState('');
  const [apiKey, setAPIKey] = useState('');
  const [allowFrom, setAllowFrom] = useState('');
  const [busy, setBusy] = useState<'check' | 'save' | 'restart' | ''>('');
  const [result, setResult] = useState<WizardResult>();
  const [error, setError] = useState('');
  const [restartRequested, setRestartRequested] = useState(false);
  const defaultProject = projects?.find(({ name }) => name === initialProject)?.name ?? (projects?.length === 1 ? projects[0].name : '');
  const project = chosenProject || defaultProject;
  const status = result?.youtube;
  const broadcastTitle = [status?.title, status?.channel].filter(Boolean).join(' · ');

  const edit = (set: (value: string) => void, value: string) => {
    set(value);
    setResult(undefined);
    setError('');
  };

  async function submit(dryRun: boolean) {
    setBusy(dryRun ? 'check' : 'save');
    setResult(undefined);
    setError('');
    try {
      const response = await applyYouTubeConnection({ project, language: lang, target: broadcast, apiKey, allowFrom, dryRun });
      setResult(response);
      if (response.saved) setAPIKey('');
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setBusy('');
    }
  }

  async function restart() {
    setBusy('restart');
    setError('');
    try {
      await restartSystem();
      setRestartRequested(true);
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setBusy('');
    }
  }

  return (
    <Card className="setup-card mx-auto max-w-2xl space-y-4">
      <h1 className="text-lg font-semibold">YouTube Live</h1>
      <p className="text-sm text-gray-500">
        {zh ? '将公开直播的聊天接到桌宠。请先在 Google Cloud 中启用 YouTube Data API v3，并创建仅限该 API 的密钥。'
          : 'Connect public livestream chat to your desktop pet. Enable YouTube Data API v3 in Google Cloud and restrict your key to that API.'}
      </p>
      <a href="https://console.cloud.google.com/apis/library/youtube.googleapis.com" target="_blank" rel="noreferrer" className="text-sm text-accent underline">
        {zh ? '在 Google Cloud 中打开 YouTube Data API v3' : 'Open YouTube Data API v3 in Google Cloud'}
      </a>
      {projects === null && <LoadingState label={zh ? '正在读取角色…' : 'Loading roles…'} />}
      {projects?.length === 0 && (
        <p role="status" className="text-sm">{zh ? '请先创建角色，再回来连接直播。' : 'Create a role first, then return to connect your livestream.'}</p>
      )}
      {!!projects?.length && !result?.saved && (
        <fieldset disabled={!!busy} className="space-y-3">
          <label className="block text-sm">
            {zh ? '要回复的角色' : 'Role that will answer'}
            <select className="mt-1 block w-full rounded-lg border border-gray-300 bg-transparent p-2 dark:border-gray-700"
              value={project} onChange={e => edit(setProject, e.target.value)}>
              <option value="">{zh ? '选择现有角色' : 'Choose an existing role'}</option>
              {projects.map(p => <option key={p.name} value={p.name}>{p.label}</option>)}
            </select>
          </label>
          <label className="block space-y-1.5 text-sm">
            <span>{zh ? '直播链接、视频 ID 或频道 ID' : 'Livestream link, video ID, or channel ID'}</span>
            <Input value={broadcast} aria-describedby="youtube-target-hint" onChange={e => edit(setBroadcast, e.target.value)} />
            <span id="youtube-target-hint" className="block text-xs text-ink-mute">
              {zh ? '输入以 UC 开头的频道 ID，即可自动跟随该频道的公开直播。'
                : 'Enter a channel ID beginning with UC to follow its public livestreams automatically.'}
            </span>
          </label>
          <label className="block space-y-1.5 text-sm">
            <span>{zh ? 'YouTube API 密钥' : 'YouTube API key'}</span>
            <Input type="password" autoComplete="off" value={apiKey} aria-describedby="youtube-key-hint"
              onChange={e => edit(setAPIKey, e.target.value)} />
            <span id="youtube-key-hint" className="block text-xs text-ink-mute">
              {zh ? '密钥保存在本机密钥库。留空可使用已保存的密钥或 YOUTUBE_API_KEY。' : 'Keys are saved in the local secret store. Leave blank to reuse a saved key or YOUTUBE_API_KEY.'}
            </span>
          </label>
          <label className="block space-y-1.5 text-sm">
            <span>{zh ? '允许的观众' : 'Allowed viewers'}</span>
            <Input value={allowFrom} aria-describedby="youtube-viewers-hint"
              placeholder="@yourhandle, @cohost" onChange={e => edit(setAllowFrom, e.target.value)} />
            <span id="youtube-viewers-hint" className="block text-xs text-ink-mute">
              {zh ? '输入用逗号分隔的 @handle 或频道 ID，或输入 all 允许所有观众。留空可保留现有名单。'
                : 'Enter comma-separated @handles or channel IDs, or enter all to allow everyone. Leave blank to keep the existing list.'}
            </span>
          </label>
          <div className="flex flex-wrap gap-2">
            <Button variant="secondary" loading={busy === 'check'} disabled={!project || !broadcast.trim()}
              onClick={() => void submit(true)}>{zh ? '测试连接' : 'Test connection'}</Button>
            <Button loading={busy === 'save'} disabled={!result?.ok || !result.dry_run}
              onClick={() => void submit(false)}>{T.save}</Button>
          </div>
        </fieldset>
      )}
      {status && (
        <div role={result?.ok ? 'status' : 'alert'} className="space-y-1 text-sm">
          {broadcastTitle && <p className="font-medium">{broadcastTitle}</p>}
          <p>{status.code === 'waiting_for_stream' && zh ? (status.channel_id ? '已找到频道，启动后将自动查找正在进行的公开直播。' : '等待直播开始。') : status.code === 'ready' && zh ? '可读取 YouTube 直播聊天。' : status.message}</p>
          {status.fix && <p className="text-gray-500">{status.fix}</p>}
        </div>
      )}
      {(error || (result?.error && (!status || (status.code === 'ready' || status.code === 'waiting_for_stream')))) &&
        <p role="alert" className="text-sm text-red-500">{error || result?.error}</p>}
      {result?.saved && (
        <div className="space-y-2 text-sm" role="status">
          <p>{zh ? '连接已保存。请为此直播间选择公开聊天模型，在 config.toml 中确认桌宠舞台端口，然后重启。'
            : 'Connection saved. Choose a public model and check the pet stage port in config.toml before restarting.'}</p>
          <Link className="block text-accent underline" to="/livestreams">{zh ? '前往直播页面选择模型' : 'Choose a model in Livestreams'}</Link>
          {restartRequested ? <p>{zh ? '已请求重启。' : 'Restart requested.'}</p>
            : result.restart_required && <Button loading={busy === 'restart'} onClick={() => void restart()}>{T.restart}</Button>}
        </div>
      )}
      <div className="flex items-center gap-3">
        <Button variant="secondary" onClick={onBack} disabled={!!busy}>{T.back}</Button>
        {(result?.saved || projects?.length === 0) && <Link className="text-sm text-accent underline" to="/roles">
          {zh ? '打开角色' : 'Open roles'}
        </Link>}
      </div>
    </Card>
  );
}
