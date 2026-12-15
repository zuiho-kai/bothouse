import { useEffect, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router-dom';
import { Button, Input, Modal, Textarea } from '@/components/ui';
import { dshIsSetUp } from '@/api/modules';
import { dshChannelsUrl } from '@/lib/collabPages';
import { goToDsh } from '@/lib/openDsh';
import { connectDSHAPI, createDSHMember, updateDSHMember, getDSHModelRoutes, type DSHCli, type DSHDefaultModelRoute, type DSHManagedMember, type DSHMemberInput, type DSHModelRoute } from '@/api/dsh';
import { errorMessage } from '@/components/DSHNotice';
import { DSHSetupForm } from './DSHSetupForm';
import { cliDisplay, useSupportedCLIs } from '@/lib/supportedCLIs';

const field = 'w-full rounded-control border border-hairline bg-surface px-3 py-2 text-sm text-ink focus:outline-none focus:ring-2 focus:ring-accent-text disabled:opacity-60';

export function DSHMemberEditor({ member, onClose, onSaved }: { member: DSHManagedMember | null; onClose: () => void; onSaved: () => void }) {
  const { t } = useTranslation();
  const [name, setName] = useState(member?.name ?? '');
  const [persona, setPersona] = useState(member?.persona ?? '');
  const supported = useSupportedCLIs();
  const [cli, setCli] = useState<DSHCli | ''>(member?.cli ?? '');
  const [provider, setProvider] = useState(member?.model?.provider ?? '');
  const [model, setModel] = useState(member?.model?.model ?? '');
  const [routes, setRoutes] = useState<DSHModelRoute[] | null>(null);
  const [routeError, setRouteError] = useState('');
  // #8 (3090): the routes read fails when DSH is not reachable, and then saving fails too. Say so once,
  // up front, with a real way out, instead of a form that only fails on save.
  const [setUp, setSetUp] = useState<boolean | undefined>(undefined);
  const [opening, setOpening] = useState(false);
  const blocked = !!routeError;
  const [defaultRoute, setDefaultRoute] = useState<DSHDefaultModelRoute>();
  const [connectingAPI, setConnectingAPI] = useState(false);
  const [apiMode, setAPIMode] = useState<'official' | 'relay'>('official');
  const [apiKey, setAPIKey] = useState('');
  const [apiURL, setAPIURL] = useState('');
  const [routeRevision, setRouteRevision] = useState(0);

  useEffect(() => {
    let alive = true;
    setRouteError('');
    getDSHModelRoutes().then(r => {
      if (!alive) return;
      setRoutes(r.routes);
      setDefaultRoute(r.default_route);
    }).catch(e => { if (alive) setRouteError(errorMessage(e)); });
    return () => { alive = false; };
  }, [routeRevision]);
  useEffect(() => { if (routeError) void dshIsSetUp().then(setSetUp); }, [routeError]);
  const route = routes?.find(r => r.provider === provider);
  const fallbackLabels: Record<string, string> = {
    dsh: 'DSH CLI',
    codex: cliDisplay(supported, 'codex', 'Codex CLI'),
    claude: cliDisplay(supported, 'claudecode', 'Claude Code'),
    antigravity: cliDisplay(supported, 'antigravity', 'Antigravity CLI'),
    gemini: cliDisplay(supported, 'gemini', 'Gemini CLI'),
  };
  const cliChoices = supported.length > 0
    ? supported
        .map(s => ({ cli: s.agent_type === 'claudecode' ? 'claude' : s.agent_type, label: s.agent_type === 'dsh' ? 'DSH CLI' : (s.display || s.label) }))
        .filter(c => c.cli !== 'gemini' || member?.cli === 'gemini')
    : ['dsh', 'codex', 'claude', 'antigravity'].map(id => ({ cli: id, label: fallbackLabels[id] }));
  if (member?.cli && !cliChoices.some(choice => choice.cli === member.cli)) {
    cliChoices.push({ cli: member.cli, label: fallbackLabels[member.cli] ?? cliDisplay(supported, member.cli, member.cli) });
  }
  const saveHint = !name.trim() ? t('dshManage.nameRequired')
    : !cli && provider && !model ? t('dshManage.chooseModel') : '';
  const noRoutes = routes && !defaultRoute && !routes.some(r => !r.error && r.models.length > 0);
  const defaultLabel = defaultRoute?.model
    ? t('dshManage.inheritedDSHModel', { model: defaultRoute.model })
    : t(defaultRoute ? 'dshManage.inheritedDSHDefault' : 'dshManage.defaultRoute');
  const save = async () => {
    const body: DSHMemberInput = { name: name.trim(), persona, cli: cli || null };
    if (!cli) body.model = provider && model ? { provider, model } : null;
    if (member) await updateDSHMember(member.id, body); else await createDSHMember(body);
    onSaved();
  };
  const closeAPI = () => { setAPIKey(''); setConnectingAPI(false); };
  const saveAPI = async () => {
    await connectDSHAPI({ mode: apiMode, api_key: apiKey.trim(), ...(apiMode === 'relay' ? { base_url: apiURL.trim() } : {}) });
    closeAPI();
    setRouteRevision(revision => revision + 1);
  };

  return <Modal open onClose={connectingAPI ? closeAPI : onClose} title={connectingAPI ? t('dshManage.connectAPI') : member ? t('dshManage.edit') : t('roles.addMember')} className="max-h-[90vh] overflow-y-auto">
    {connectingAPI ? <DSHSetupForm key="api" onCancel={closeAPI} submit={{ run: saveAPI, disabled: !apiKey.trim() || (apiMode === 'relay' && !apiURL.trim()) }}>
      <label className="block space-y-1 text-sm text-ink-soft">{t('dshManage.provider')}
        <select className={field} value={apiMode} onChange={event => setAPIMode(event.target.value as 'official' | 'relay')}>
          <option value="official">DeepSeek</option><option value="relay">{t('dshManage.relayAPI')}</option>
        </select>
      </label>
      {apiMode === 'relay' && <Input label={t('providers.baseUrl')} type="url" value={apiURL} onChange={event => setAPIURL(event.target.value)} />}
      <Input label="API Key" type="password" autoComplete="off" required value={apiKey} onChange={event => setAPIKey(event.target.value)} />
    </DSHSetupForm> : <DSHSetupForm key="member" onCancel={onClose} submit={{ run: save, disabled: blocked || !!saveHint }}>
      {blocked && <div role="alert" data-testid="dsh-member-unavailable" className="flex flex-wrap items-center gap-3 rounded-control bg-amber-500/[0.08] px-3 py-2 text-sm text-amber-800 dark:text-amber-300">
        <span className="min-w-0 flex-1">{setUp === false ? t('dshManage.notSetUp') : routeError}</span>
        {setUp === false
          ? <Link to="/plugins" className="shrink-0 font-medium text-accent-text hover:underline">{t('dshManage.openPlugins')}</Link>
          : <Button type="button" size="sm" variant="secondary" disabled={opening} onClick={() => { setOpening(true); void goToDsh(dshChannelsUrl()).finally(() => setOpening(false)); }}>{t('dshManage.openDsh')}</Button>}
      </div>}
      <fieldset className="min-w-0 space-y-4" disabled={blocked}>
      <label className="block text-sm text-ink-soft">{t('dshManage.name')}<Input aria-label={t('dshManage.name')} required value={name} onChange={e => setName(e.target.value)} /></label>
      <label className="block space-y-1 text-sm text-ink-soft">{t('dshManage.type')}
        <select className={field} value={cli} onChange={e => { setCli(e.target.value as DSHCli | ''); setProvider(''); setModel(''); }}>
          <option value="">DSH</option>{cliChoices.map(choice => <option key={choice.cli} value={choice.cli}>{choice.label}</option>)}
        </select>
      </label>
      <label className="block text-sm text-ink-soft">{t('dshManage.persona')}<Textarea aria-label={t('dshManage.persona')} rows={3} value={persona} onChange={e => setPersona(e.target.value)} /></label>
      {!cli && <div className="space-y-3">
        <p className="text-xs text-ink-mute">{t('dshManage.nativeHint')}</p>
        {!routes && !routeError && <p role="status">{t('common.loading')}</p>}
        {noRoutes && <div className="space-y-2 text-sm text-ink-soft">
          <p>{t('dshManage.noRoutes')}</p>
          <Button type="button" size="sm" variant="secondary" onClick={() => setConnectingAPI(true)}>{t('dshManage.connectAPI')}</Button>
        </div>}
        {routes?.map(r => r.error && <p key={r.provider} role="alert" className="text-sm text-red-600">{r.name}: {r.error}</p>)}
        <label className="block space-y-1 text-sm text-ink-soft">{t('dshManage.provider')}<select className={field} disabled={!routes} value={provider} onChange={e => { setProvider(e.target.value); setModel(''); }}>
          <option value="">{defaultLabel}</option>{routes?.map(r => <option key={r.provider} value={r.provider}>{r.name}</option>)}{provider && !route && <option value={provider}>{provider}</option>}
        </select></label>
        <label className="block space-y-1 text-sm text-ink-soft">{t('dshManage.model')}
          <select className={field} required={!!provider} disabled={!provider} value={provider ? model : ''} onChange={e => setModel(e.target.value)}>
            <option value="">{provider ? t('dshManage.chooseModel') : defaultLabel}</option>
            {route?.models.map(m => <option key={m.id} value={m.id}>{m.name}</option>)}
            {model && !route?.models.some(m => m.id === model) && <option value={model}>{model}</option>}
          </select>
        </label>
      </div>}
      {cli && <p className="text-xs text-ink-mute">{t('dshManage.cliHint')}</p>}
      {saveHint && !blocked && <p role="status" className="text-sm text-ink-soft">{saveHint}</p>}
      </fieldset>
    </DSHSetupForm>}
  </Modal>;
}
