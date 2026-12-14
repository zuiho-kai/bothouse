import { useEffect, useRef, useState } from 'react';
import { Loader2 } from 'lucide-react';
import { Button, Input } from '@/components/ui';
import { getCLILogin, loginCLI, saveDSHApi, type CLILoginState } from '@/api/wizard';
import type { WizardTexts } from './texts';

const LOGIN_POLL_MS = 1500; // 来源：与 CLI 安装/频道页登录检查同一量级，1.5 秒轮询本机登录态
const ONE_CLICK_LOGIN_CLIS = new Set(['codex', 'claudecode']);

/**
 * Handles sign-in / API setup directly in the wizard (#3093):
 * - DSH CLI opens an inline API key form (POST /setup/dsh/api), matching the channel page.
 * - Codex / Claude Code start a background one-click sign-in (POST /setup/cli/login).
 * - Other CLIs show their terminal login command.
 */
export default function CLILoginAction({ agentType, loginCmd, T, onDone }: {
  agentType: string;
  loginCmd?: string;
  T: WizardTexts;
  onDone: () => void;
}) {
  const [apiOpen, setApiOpen] = useState(false);
  const [mode, setMode] = useState<'official' | 'relay'>('official');
  const [baseUrl, setBaseUrl] = useState('');
  const [apiKey, setApiKey] = useState('');
  const [apiBusy, setApiBusy] = useState(false);
  const [apiErr, setApiErr] = useState('');

  const [job, setJob] = useState<CLILoginState>({ state: 'idle' });
  const timer = useRef<ReturnType<typeof setInterval> | undefined>(undefined);
  useEffect(() => () => { clearInterval(timer.current); }, []);

  if (agentType === 'dsh') {
    const submit = async (e: React.FormEvent) => {
      e.preventDefault();
      setApiBusy(true);
      setApiErr('');
      try {
        await saveDSHApi({ mode, api_key: apiKey.trim(), ...(mode === 'relay' ? { base_url: baseUrl.trim() } : {}) });
        setApiOpen(false);
        setApiKey('');
        onDone();
      } catch (err) {
        setApiErr(err instanceof Error ? err.message : String(err));
      } finally {
        setApiBusy(false);
      }
    };
    return (
      <div className="w-full space-y-2 pt-1">
        <div className="flex items-center gap-2">
          <Button size="sm" variant="secondary" className="h-6" onClick={() => setApiOpen((v) => !v)} data-testid="cli-dsh-api-btn">
            {apiOpen ? T.dshApiCancel : T.prereqConnectApi}
          </Button>
        </div>
        {apiOpen && (
          <form onSubmit={submit} className="space-y-2 rounded-lg border border-gray-200 dark:border-gray-700 p-2.5 text-xs" data-testid="cli-dsh-api-form">
            <div className="flex gap-4">
              {(['official', 'relay'] as const).map((m) => (
                <label key={m} className="inline-flex items-center gap-1.5 cursor-pointer">
                  <input type="radio" name="dsh-api-mode" checked={mode === m} onChange={() => { setMode(m); setApiErr(''); }} />
                  {m === 'official' ? T.dshApiOfficial : T.dshApiRelay}
                </label>
              ))}
            </div>
            {mode === 'relay' && (
              <Input label={T.dshApiBase} placeholder="https://..." value={baseUrl} data-testid="cli-dsh-api-base"
                onChange={(e) => setBaseUrl(e.target.value)} />
            )}
            <Input type="password" label={T.dshApiKey} placeholder="sk-…" value={apiKey} data-testid="cli-dsh-api-key"
              onChange={(e) => setApiKey(e.target.value)} />
            {apiErr && <p className="text-red-500" role="alert" data-testid="cli-dsh-api-error">{apiErr}</p>}
            <div className="flex gap-2">
              <Button type="submit" size="sm" disabled={apiBusy || !apiKey.trim() || (mode === 'relay' && !baseUrl.trim())} data-testid="cli-dsh-api-save">
                {T.dshApiSave}
              </Button>
            </div>
          </form>
        )}
      </div>
    );
  }

  if (!ONE_CLICK_LOGIN_CLIS.has(agentType)) {
    return loginCmd ? <span className="text-xs text-gray-500">{T.prereqLoginHow} <code>{loginCmd}</code></span> : null;
  }

  const settle = (r: CLILoginState) => {
    setJob(r);
    if (r.state !== 'running') {
      clearInterval(timer.current);
      if (r.state === 'logged_in') onDone();
    }
  };
  const start = () => {
    setJob({ state: 'running' });
    loginCLI(agentType)
      .then((r) => {
        if (r.state === 'running') {
          setJob(r);
          clearInterval(timer.current);
          timer.current = setInterval(() => { getCLILogin(agentType).then(settle).catch(() => {}); }, LOGIN_POLL_MS);
        } else {
          settle(r);
        }
      })
      .catch((err) => setJob({ state: 'failed', error: err instanceof Error ? err.message : String(err), typed: loginCmd }));
  };

  const running = job.state === 'running';
  return (
    <>
      <Button size="sm" variant="secondary" className="h-6" disabled={running} onClick={start} data-testid={`cli-login-${agentType}`}>
        {running ? <><Loader2 size={12} className="animate-spin" />{T.prereqLoggingIn}</> : T.prereqOneClickLogin}
      </Button>
      {job.state === 'failed' && (
        <span className="text-xs text-red-500" role="alert" data-testid={`cli-login-error-${agentType}`}>
          {T.prereqLoginFailed}{job.error && <> {job.error}</>}{(job.typed || loginCmd) && <> <code>{job.typed || loginCmd}</code></>}
        </span>
      )}
    </>
  );
}
