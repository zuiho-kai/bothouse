import { useEffect, useState } from 'react';
import { Link } from 'react-router-dom';
import { beginTwitchSignIn, getTwitchSignIn, applyWizard, type TwitchSetupStatus, type WizardResult } from '@/api/wizard';
import { restartSystem } from '@/api/status';
import { copyText } from '@/lib/clipboard';
import { Button, Card, Input } from '@/components/ui';
import { isZhLang, wizardTexts } from './texts';

const redirectURL = 'http://localhost:17563/twitch/callback';

/** Connects Twitch either to a livestream room (`room`) or to an existing role (`projects`). */
export default function TwitchSetup({ lang, room, projects, onBack }: {
  lang: string;
  /** Livestream room name; when set, the room owns the chat input. */
  room?: string;
  /** Existing roles for the add-role wizard's role-based connection. */
  projects?: { name: string; label: string }[] | null;
  onBack: () => void;
}) {
  const T = wizardTexts(lang);
  const zh = isZhLang(lang);
  const roomMode = room !== undefined;
  const [chosenRole, setRole] = useState('');
  const [clientID, setClientID] = useState('');
  const [clientSecret, setClientSecret] = useState('');
  const [channel, setChannel] = useState('');
  const [allowFrom, setAllowFrom] = useState('');
  const [oauth, setOAuth] = useState<TwitchSetupStatus>();
  const [copyStatus, setCopyStatus] = useState<'copied' | 'failed'>();
  const [result, setResult] = useState<WizardResult>();
  const [busy, setBusy] = useState<'signin' | 'check' | 'save' | 'restart' | ''>('');
  const [error, setError] = useState('');
  const [restartRequested, setRestartRequested] = useState(false);
  const role = chosenRole || (projects?.length === 1 ? projects[0].name : '');
  const oauthID = oauth?.oauth_id;
  const authorizeURL = oauth?.code === 'pending' ? oauth.authorize_url : undefined;
  const pending = oauth?.code === 'pending' || oauth?.code === 'checking';
  const ready = oauth?.code === 'authorized';
  const needsSignIn = !!clientSecret.trim() && !ready;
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
    setCopyStatus(undefined);
    setResult(undefined);
    setError('');
    try {
      const secret = clientSecret.trim() || undefined;
      setOAuth(await (roomMode
        ? beginTwitchSignIn(clientID.trim(), room!, secret)
        : beginTwitchSignIn(clientID.trim(), role, secret, 'role')));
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
        platform: 'twitch', language: lang,
        ...(roomMode ? { room, roles: [] } : { roles: [{ reuse_project: role }] }),
        twitch: {
          client_id: clientID.trim() || undefined,
          client_secret: clientSecret.trim() || undefined,
          oauth_id: ready ? oauthID : undefined,
          channel: channel.trim() || undefined,
          allow_from: allowFrom.trim() || undefined,
        },
        dry_run: dryRun,
      });
      setResult(response);
      if (response.saved) {
        setClientSecret('');
        setOAuth(undefined);
      }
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

  const canConfigure = roomMode || !!projects?.length;

  return (
    <Card className="setup-card mx-auto max-w-2xl space-y-4">
      <h1 className="text-lg font-semibold">Twitch</h1>
      <p className="text-sm text-gray-500">
        {zh ? '将 Twitch 频道聊天接到桌宠。' : 'Connect Twitch channel chat to your desktop pet.'}
      </p>
      <div className="space-y-1 text-sm">
        <a href="https://dev.twitch.tv/console/apps" target="_blank" rel="noreferrer" className="block text-accent underline">
          {zh ? '打开 Twitch 开发者控制台' : 'Open Twitch Developer Console'}
        </a>
        <code className="break-all">{redirectURL}</code>
        <p className="text-ink-mute">
          {zh ? 'BotHouse 对每个 Twitch 应用都使用下方固定的回调地址。在开发者控制台中，找到与客户端 ID 对应的应用，将此地址加入 OAuth Redirect URLs 并保存。'
            : 'BotHouse uses this fixed callback URL for every Twitch app. In the Developer Console, add it under OAuth Redirect URLs for the app that matches your Client ID, then save.'}
        </p>
      </div>
      {roomMode
        ? <p className="break-words text-sm font-medium text-ink">{room}</p>
        : projects?.length === 0 && <p role="status">{zh ? '请先创建要连接 Twitch 的角色。' : 'Create a role first, then return to connect Twitch.'}</p>}
      {canConfigure && !result?.saved && (
        <fieldset disabled={!!busy} className="space-y-3">
          {!roomMode && (
            <label className="block text-sm">
              {zh ? '要回复的角色' : 'Role that will answer'}
              <select value={role} onChange={e => editConnection(setRole, e.target.value)}
                className="mt-1 block w-full rounded-lg border border-gray-300 bg-transparent p-2 dark:border-gray-700">
                <option value="">{zh ? '选择现有角色' : 'Choose an existing role'}</option>
                {projects?.map(p => <option key={p.name} value={p.name}>{p.label}</option>)}
              </select>
            </label>
          )}
          <Input label="Twitch Client ID" value={clientID} onChange={e => editConnection(setClientID, e.target.value)}
            placeholder={zh ? '留空使用已保存的客户端 ID 或 TWITCH_CLIENT_ID' : 'Blank uses the saved Client ID or TWITCH_CLIENT_ID'} />
          <label className="block space-y-1.5 text-sm">
            <span>{zh ? 'Twitch 客户端密钥' : 'Twitch Client Secret'}</span>
            <Input type="password" autoComplete="off" value={clientSecret} aria-describedby="twitch-client-secret-hint"
              onChange={e => editConnection(setClientSecret, e.target.value)} />
            <span id="twitch-client-secret-hint" className="block text-xs text-ink-mute">
              {zh ? 'Confidential 应用请粘贴对应的客户端密钥，然后登录 Twitch。Public 应用或沿用已保存的密钥时留空。'
                : 'For a Confidential app, paste its Client Secret, then sign in. Leave blank for a Public app or to reuse a saved secret.'}
            </span>
          </label>
          <div className="flex flex-wrap items-center gap-2">
            <Button variant="secondary" disabled={!roomMode && !role} loading={busy === 'signin'} onClick={() => void signIn()}>
              {ready || pending ? (zh ? '重新登录' : 'Sign in again') : (zh ? '登录 Twitch' : 'Sign in with Twitch')}
            </Button>
            {oauth && <p role={ready || pending ? 'status' : 'alert'} className="text-sm">
              {ready && oauth.account ? `@${oauth.account}` : oauth.message}
            </p>}
          </div>
          {authorizeURL && (
            <div className="space-y-1.5 text-sm">
              <div className="flex flex-wrap items-center gap-2">
                <a className="text-accent underline" href={authorizeURL} target="_blank" rel="noreferrer">
                  {zh ? '在 Twitch 授权' : 'Authorize on Twitch'}
                </a>
                <Button variant="secondary" onClick={async () => {
                  const copied = await copyText(authorizeURL);
                  setCopyStatus(copied ? 'copied' : 'failed');
                }}>
                  {zh ? '复制授权链接' : 'Copy authorization link'}
                </Button>
              </div>
              {copyStatus && (
                <p role="status">
                  {copyStatus === 'copied'
                    ? (zh ? '已复制授权链接。' : 'Authorization link copied.')
                    : (zh ? '无法复制。请尝试从授权链接的菜单复制地址。' : 'Could not copy. Try copying the address from the authorization link’s menu.')}
                </p>
              )}
              <p className="text-xs text-ink-mute">
                {zh ? '可将链接粘贴到运行 BotHouse 的电脑上的浏览器地址栏。请保持此设置页面打开。'
                  : 'You can paste this link into the address bar of another browser on the computer running BotHouse. Keep this setup page open.'}
              </p>
            </div>
          )}
          <label className="block space-y-1.5 text-sm">
            <span>{zh ? 'Twitch 频道链接或登录名' : 'Twitch channel link or login'}</span>
            <Input value={channel} placeholder="https://www.twitch.tv/yourchannel" aria-describedby="twitch-channel-hint"
              onChange={e => { setChannel(e.target.value); setResult(undefined); }} />
            <span id="twitch-channel-hint" className="block text-xs text-ink-mute">
              {zh ? '留空可使用已保存的频道，新连接则使用登录账号的频道。'
                : 'Leave blank to keep the saved channel or use the signed-in account’s channel for a new connection.'}
            </span>
          </label>
          <label className="block space-y-1.5 text-sm">
            <span>{zh ? '允许的观众' : 'Allowed viewers'}</span>
            <Input value={allowFrom} placeholder="@yourhandle, @cohost" aria-describedby="twitch-viewers-hint"
              onChange={e => { setAllowFrom(e.target.value); setResult(undefined); }} />
            <span id="twitch-viewers-hint" className="block text-xs text-ink-mute">
              {zh ? '输入用逗号分隔的 Twitch 登录名或数字用户 ID。输入 all 允许所有观众，或输入 broadcaster 仅允许主播。留空可保留该频道的现有名单，新连接则仅允许主播。'
                : 'Enter comma-separated Twitch logins or numeric user IDs. Enter all to allow everyone or broadcaster for the channel owner only. Leave blank to keep this channel’s list or default to the broadcaster.'}
            </span>
          </label>
          <p className="rounded-control border border-hairline p-3 text-sm">
            {zh ? '所有观众都可以在公开聊天中使用 all 所允许的入口。公开回复不会调用角色工具。' : 'Use all to admit everyone in chat. Public replies have no access to role tools or private messages.'}
          </p>
          <div className="flex flex-wrap gap-2">
            <Button variant="secondary" loading={busy === 'check'} disabled={(!roomMode && !role) || pending || needsSignIn}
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
          <p>{roomMode
            ? (zh ? '连接已保存。返回直播间检查公开设置后再重启。' : 'Connection saved. Check public settings in this room before restarting.')
            : (zh ? '连接已保存。在 config.toml 中为此直播间配置本地公开聊天模型和桌宠舞台，然后重启。' : 'Connection saved. Set a local public-chat model and pet stage for this room in config.toml, then restart.')}</p>
          {restartRequested ? <p>{zh ? '已请求重启。' : 'Restart requested.'}</p>
            : result.restart_required && <Button loading={busy === 'restart'} onClick={() => void restart()}>{T.restart}</Button>}
        </div>
      )}
      <div className="flex items-center gap-3">
        <Button variant="secondary" onClick={onBack} disabled={!!busy}>{T.back}</Button>
        {!roomMode && (result?.saved || projects?.length === 0) && <Link className="text-sm text-accent underline" to="/roles">
          {zh ? '打开角色' : 'Open roles'}
        </Link>}
      </div>
    </Card>
  );
}
