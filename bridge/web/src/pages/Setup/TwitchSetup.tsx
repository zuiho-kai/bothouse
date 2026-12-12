import { useEffect, useState } from 'react';
import { Link } from 'react-router-dom';
import { beginTwitchSignIn, getTwitchSignIn, applyWizard, type TwitchSetupStatus, type WizardResult } from '@/api/wizard';
import { restartSystem } from '@/api/status';
import { Button, Card, Input } from '@/components/ui';
import { isZhLang, wizardTexts } from './texts';

const redirectURL = 'http://localhost:17563/twitch/callback';

export default function TwitchSetup({ lang, projects, onBack }: {
  lang: string;
  projects: { name: string; label: string }[] | null;
  onBack: () => void;
}) {
  const T = wizardTexts(lang);
  const zh = isZhLang(lang);
  const [chosenRole, setRole] = useState('');
  const [clientID, setClientID] = useState('');
  const [clientSecretName, setClientSecretName] = useState('');
  const [channel, setChannel] = useState('');
  const [access, setAccess] = useState<'keep' | 'broadcaster' | 'trusted' | 'all'>('keep');
  const [viewers, setViewers] = useState('');
  const [oauth, setOAuth] = useState<TwitchSetupStatus>();
  const [result, setResult] = useState<WizardResult>();
  const [busy, setBusy] = useState<'signin' | 'check' | 'save' | 'restart' | ''>('');
  const [error, setError] = useState('');
  const [restartRequested, setRestartRequested] = useState(false);
  const role = chosenRole || (projects?.length === 1 ? projects[0].name : '');
  const oauthID = oauth?.oauth_id;
  const pending = oauth?.code === 'pending' || oauth?.code === 'checking';
  const ready = oauth?.code === 'authorized';
  const status = result?.twitch;

  useEffect(() => {
    if (!pending || !oauthID) return;
    let stopped = false;
    let timer: ReturnType<typeof setTimeout>;
    const poll = async () => {
      try {
        const state = await getTwitchSignIn(oauthID);
        if (stopped) return;
        setOAuth(prev => ({ ...prev, ...state }));
        if (state.code === 'pending' || state.code === 'checking') timer = setTimeout(poll, 1500);
      } catch (e) {
        if (!stopped) {
          setError(e instanceof Error ? e.message : String(e));
          setOAuth(undefined);
        }
      }
    };
    timer = setTimeout(poll, 1500);
    return () => { stopped = true; clearTimeout(timer); };
  }, [oauthID, pending]);

  function editConnection(field: (value: string) => void, value: string) {
    field(value);
    setOAuth(undefined);
    setResult(undefined);
    setError('');
  }

  async function signIn() {
    setBusy('signin');
    setOAuth(undefined);
    setResult(undefined);
    setError('');
    try {
      setOAuth(await beginTwitchSignIn(clientID.trim(), role, clientSecretName.trim() || undefined));
    } catch (e) {
      setError(e instanceof Error ? e.message : String(e));
    } finally {
      setBusy('');
    }
  }

  async function submit(dryRun: boolean) {
    setBusy(dryRun ? 'check' : 'save');
    setResult(undefined);
    setError('');
    try {
      const response = await applyWizard({
        platform: 'twitch', language: lang, roles: [{ reuse_project: role }],
        twitch: {
          client_id: clientID.trim() || undefined,
          client_secret_name: clientSecretName.trim() || undefined,
          oauth_id: ready ? oauthID : undefined,
          channel: channel.trim() || undefined,
          allow_from: access === 'trusted' ? viewers.trim() : access === 'keep' ? undefined : access,
        },
        dry_run: dryRun,
      });
      setResult(response);
      if (response.saved) setOAuth(undefined);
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
      <h2 className="text-lg font-semibold">Twitch</h2>
      <p className="text-sm text-gray-500">
        {zh ? '将 Twitch 频道聊天接到桌宠。请在 Twitch 应用中添加下方的 OAuth 回调地址。'
          : 'Connect Twitch channel chat to your desktop pet. Add this OAuth redirect URL to your Twitch app.'}
      </p>
      <div className="space-y-1 text-sm">
        <a href="https://dev.twitch.tv/console/apps" target="_blank" rel="noreferrer" className="block text-accent underline">
          {zh ? '打开 Twitch 开发者控制台' : 'Open Twitch Developer Console'}
        </a>
        <code className="break-all">{redirectURL}</code>
      </div>
      {projects?.length === 0 && <p role="status">{zh ? '请先创建要连接 Twitch 的角色。' : 'Create a role first, then return to connect Twitch.'}</p>}
      {!!projects?.length && !result?.saved && (
        <fieldset disabled={!!busy} className="space-y-3">
          <label className="block text-sm">
            {zh ? '要回复的角色' : 'Role that will answer'}
            <select value={role} onChange={e => editConnection(setRole, e.target.value)}
              className="mt-1 block w-full rounded-lg border border-gray-300 bg-transparent p-2 dark:border-gray-700">
              <option value="">{zh ? '选择现有角色' : 'Choose an existing role'}</option>
              {projects.map(p => <option key={p.name} value={p.name}>{p.label}</option>)}
            </select>
          </label>
          <Input label="Twitch Client ID" value={clientID} onChange={e => editConnection(setClientID, e.target.value)}
            placeholder={zh ? '留空使用已保存的客户端 ID 或 TWITCH_CLIENT_ID' : 'Blank uses the saved Client ID or TWITCH_CLIENT_ID'} />
          <details className="space-y-2 text-sm">
            <summary className="cursor-pointer">{zh ? 'Confidential 应用' : 'Confidential app'}</summary>
            <Input label={zh ? '客户端密钥名称' : 'Client secret name'} value={clientSecretName}
              onChange={e => editConnection(setClientSecretName, e.target.value)} />
            <p className="text-gray-500">
              {zh ? '通过 bothouse secret ask 保存密钥，然后在此输入它的名称。'
                : 'Save the client secret with bothouse secret ask, then enter its name here.'}
            </p>
          </details>
          <div className="flex flex-wrap items-center gap-2">
            <Button variant="secondary" disabled={!role} loading={busy === 'signin'} onClick={() => void signIn()}>
              {ready || pending ? (zh ? '重新登录' : 'Sign in again') : (zh ? '登录 Twitch' : 'Sign in with Twitch')}
            </Button>
            {pending && oauth?.authorize_url && (
              <a className="text-sm text-accent underline" href={oauth.authorize_url} target="_blank" rel="noreferrer">
                {zh ? '在 Twitch 授权' : 'Authorize on Twitch'}
              </a>
            )}
            {oauth && <p role={ready || pending ? 'status' : 'alert'} className="text-sm">
              {ready && oauth.account ? `@${oauth.account}` : oauth.message}
            </p>}
          </div>
          <Input label={zh ? 'Twitch 频道' : 'Twitch channel'} value={channel} onChange={e => { setChannel(e.target.value); setResult(undefined); }}
            placeholder={zh ? '频道名或网址。留空使用已保存的频道或自己的频道' : 'Login or URL. Blank uses your saved channel or your own.'} />
          <label className="block text-sm">
            {zh ? '允许发消息的观众' : 'Who can prompt the role'}
            <select value={access} onChange={e => { setAccess(e.target.value as typeof access); setResult(undefined); }}
              className="mt-1 block w-full rounded-lg border border-gray-300 bg-transparent p-2 dark:border-gray-700">
              <option value="keep">{zh ? '保留现有设置（新连接仅主播）' : 'Keep current audience (broadcaster for a new connection)'}</option>
              <option value="broadcaster">{zh ? '仅主播' : 'Broadcaster only'}</option>
              <option value="trusted">{zh ? '指定观众' : 'Trusted viewers'}</option>
              <option value="all">{zh ? '所有观众' : 'Everyone in the channel'}</option>
            </select>
          </label>
          {access === 'trusted' && <Input label={zh ? '观众登录名或用户 ID（逗号分隔）' : 'Viewer logins or IDs, separated by commas'}
            value={viewers} onChange={e => { setViewers(e.target.value); setResult(undefined); }} />}
          {access === 'all' && <p className="text-sm">{zh ? '频道里的任何人都可以向此角色发消息。' : 'Anyone in this channel can prompt this role.'}</p>}
          <div className="flex flex-wrap gap-2">
            <Button variant="secondary" loading={busy === 'check'} disabled={!role || pending || (access === 'trusted' && !viewers.trim())}
              onClick={() => void submit(true)}>{zh ? '测试连接' : 'Test connection'}</Button>
            <Button loading={busy === 'save'} disabled={!result?.ok || !result.dry_run}
              onClick={() => void submit(false)}>{T.save}</Button>
          </div>
        </fieldset>
      )}
      {status && <div role={result?.ok ? 'status' : 'alert'} className="space-y-1 text-sm">
        {status.account && <p>{zh ? '读取账号' : 'Reading as'} @{status.account}</p>}
        {status.channel && <p>{zh ? '频道' : 'Channel'} @{status.channel}</p>}
        <p>{status.message}</p>
        {status.fix && <p className="text-gray-500">{status.fix}</p>}
      </div>}
      {(error || (result?.error && (!status || status.code === 'ready' || status.code === 'already_connected' || status.code === 'settings_ready'))) &&
        <p role="alert" className="text-sm text-red-500">{error || result?.error}</p>}
      {result?.saved && (
        <div className="space-y-2 text-sm" role="status">
          <p>{zh ? '已保存。请在插件页绑定桌宠，再使用允许的账号在 Twitch 聊天中发一条消息。'
            : 'Saved. Bind this role’s desktop pet in Plugins, then send a line in Twitch chat from an allowed account.'}</p>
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
