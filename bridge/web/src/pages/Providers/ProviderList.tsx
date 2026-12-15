import { useEffect, useState, useCallback, useRef } from 'react';
import { useTranslation } from 'react-i18next';
import {
  Plug, Plus, Trash2, Pencil, Sparkles, X, Eye, EyeOff, Check,
  Download,
} from 'lucide-react';
import { Card, Button, Badge, Modal, Input, PageHeader, EmptyState, LoadingState } from '@/components/ui';
import {
  listGlobalProviders, addGlobalProvider, updateGlobalProvider, removeGlobalProvider,
  fetchProviderPresets, fetchBuiltinProviderPresets, listCCSwitchProviders, importCCSwitchProviders,
  type GlobalProvider, type ProviderPreset, type ProviderModel, type CCSwitchProvider,
} from '@/api/providers';
import { cn } from '@/lib/utils';
import { withBase } from '@/lib/basePath';
import { errorMessage } from '@/components/DSHNotice';
import { ModelInput } from '@/components/ModelInput';
import { formatProviderMissingFields, useProviderFormValidation } from '@/lib/providerValidation';

type Tab = 'providers' | 'presets';

const retiredModels = new Set(['claude-sonnet-4-20250514', 'claude-opus-4-20250514', 'claude-haiku-3-5-20241022', 'claude-3-5-haiku-20241022', 'gemini-2.5-pro']);
const kimiAliases = new Map([['kimi-k2-7-code', 'kimi-k2.7-code'], ['kimi-k2-6', 'kimi-k2.6']]);

export function currentPreset(preset: ProviderPreset): ProviderPreset {
  const agents = Object.fromEntries(Object.entries(preset.agents || {}).map(([agent, config]) => {
    const kimi = preset.name === 'kimi' || preset.name === 'kimi-cn';
    const normalize = (name: string) => kimi ? kimiAliases.get(name) ?? name : name;
    const unavailable = (name: string) => retiredModels.has(name) || (kimi && name === 'kimi-k2-7');
    const models = config.models?.filter(name => !unavailable(name)).map(normalize);
    const model = unavailable(config.model)
      ? models?.find(candidate => candidate === 'claude-sonnet-4-6') || models?.[0] || ''
      : normalize(config.model);
    return [agent, { ...config, model, models }];
  }));
  return { ...preset, agents };
}

// Only the error box scrolls (a model-name error can list a dozen IDs): scrolling the whole form
// would clip the model picker's dropdown.
const modalErrorClass = 'rounded-card border border-amber-200 dark:border-amber-500/20 bg-amber-50 dark:bg-amber-900/10 p-4 text-sm text-amber-700 dark:text-amber-400 max-h-40 overflow-y-auto break-words whitespace-pre-wrap';

export default function ProviderList() {
  const { t } = useTranslation();
  const [tab, setTab] = useState<Tab>('providers');
  const [providers, setProviders] = useState<GlobalProvider[]>([]);
  const [presets, setPresets] = useState<ProviderPreset[]>([]);
  const [loading, setLoading] = useState(true);
  const [presetsLoading, setPresetsLoading] = useState(false);
  const [presetsUpdating, setPresetsUpdating] = useState(false);
  const [presetsError, setPresetsError] = useState('');
  const [editor, setEditor] = useState<{ provider: GlobalProvider; isEdit: boolean } | null>(null);
  const [deleteTarget, setDeleteTarget] = useState<string | null>(null);
  const [deleteError, setDeleteError] = useState('');
  const deleteConfirmation = useRef(0);
  const [showCCSwitchModal, setShowCCSwitchModal] = useState(false);

  const refresh = useCallback(async () => {
    setLoading(true);
    try {
      const data = await listGlobalProviders();
      setProviders(data.providers || []);
    } catch { /* empty */ }
    setLoading(false);
  }, []);

  const updatePresets = useCallback(async () => {
    setPresetsUpdating(true);
    try {
      const data = await fetchProviderPresets();
      setPresets(data.providers || []);
      setPresetsError('');
    } catch (e) {
      setPresetsError(errorMessage(e));
    } finally {
      setPresetsUpdating(false);
    }
  }, []);

  const loadPresets = useCallback(async () => {
    setPresetsLoading(true);
    try {
      const data = await fetchBuiltinProviderPresets();
      setPresets(data.providers || []);
      setPresetsError('');
    } catch (e) {
      setPresetsError(errorMessage(e));
      setPresetsLoading(false);
      return;
    }
    setPresetsLoading(false);
    void updatePresets();
  }, [updatePresets]);

  useEffect(() => { refresh(); }, [refresh]);
  useEffect(() => {
    if (tab === 'presets' && presets.length === 0) void loadPresets();
  }, [tab, presets.length, loadPresets]);

  const selectDeleteTarget = (name: string | null) => {
    deleteConfirmation.current += 1;
    setDeleteTarget(name);
    setDeleteError('');
  };

  const handleDelete = async () => {
    const target = deleteTarget;
    if (!target) return;
    const confirmation = deleteConfirmation.current;
    setDeleteError('');
    try {
      await removeGlobalProvider(target);
      await refresh();
      if (deleteConfirmation.current === confirmation) selectDeleteTarget(null);
      // A confirmation reopened for the provider just deleted has nothing left to delete.
      else setDeleteTarget(current => (current === target ? null : current));
    } catch (e) {
      if (deleteConfirmation.current === confirmation) {
        setDeleteError(e instanceof Error ? e.message : String(e));
      }
    }
  };

  const handleAddFromPreset = (source: ProviderPreset) => {
    const preset = currentPreset(source);
    const agentTypes = Object.keys(preset.agents || {});
    const firstAt = agentTypes[0] || 'claudecode';
    const firstAc = preset.agents?.[firstAt];

    const endpoints: Record<string, string> = {};
    const agentModels: Record<string, string> = {};
    const agentModelLists: Record<string, ProviderModel[]> = {};
    let codex: GlobalProvider['codex'];

    for (const [at, cfg] of Object.entries(preset.agents || {})) {
      if (at !== firstAt && cfg.base_url) endpoints[at] = cfg.base_url;
      if (at !== firstAt && cfg.model) agentModels[at] = cfg.model;
      const models = cfg.models?.map(m => ({ model: m }));
      if (models?.length && at !== firstAt) agentModelLists[at] = models;
      if (at === 'codex' && cfg.codex_config?.wire_api) {
        codex = { wire_api: cfg.codex_config.wire_api, http_headers: cfg.codex_config.http_headers };
      }
    }

    const provider: GlobalProvider = {
      name: preset.name,
      base_url: firstAc?.base_url || '',
      model: firstAc?.model || '',
      thinking: preset.thinking || '',
      models: firstAc?.models?.map(m => ({ model: m })),
      agent_types: agentTypes,
      endpoints: Object.keys(endpoints).length ? endpoints : undefined,
      agent_models: Object.keys(agentModels).length ? agentModels : undefined,
      agent_model_lists: Object.keys(agentModelLists).length ? agentModelLists : undefined,
      codex,
    };
    setEditor({ provider, isEdit: false });
  };

  return (
    <div className="space-y-5 animate-fade-in">
      <PageHeader
        icon={Plug}
        title={t('globalProviders.title')}
        description={t('globalProviders.subtitle')}
        actions={
          <>
            <Button variant="secondary" onClick={() => setShowCCSwitchModal(true)}>
              <Download size={16} /> {t('globalProviders.importCCSwitch')}
            </Button>
            <Button onClick={() => setEditor({ provider: { name: '' }, isEdit: false })}>
              <Plus size={16} /> {t('globalProviders.add')}
            </Button>
          </>
        }
      />

      <div className="rounded-card border border-hairline bg-surface p-4 text-sm text-ink-soft space-y-2">
        <p>{t('dshManage.providerScope')}</p>
        <p>{t('dshManage.dshProviderScope')} {t('dshManage.settingsModels')}</p>
        <p>{t('dshManage.cliScope')}</p>
        <a className="inline-block text-accent-text underline" href={withBase('/roles?manual=1')}>{t('globalProviders.switchModel')}</a>
      </div>

      {/* Tabs ride the sunken track with a raised pill: the same ladder the sidebar uses. */}
      <div className="flex w-fit gap-1 rounded-control bg-surface-sunken p-1 ring-1 ring-hairline">
        {(['providers', 'presets'] as const).map(key => (
          <button
            key={key}
            onClick={() => setTab(key)}
            aria-pressed={tab === key}
            className={cn(
              'rounded-control px-4 py-1.5 text-sm font-medium transition-[background-color,color,box-shadow] duration-base ease-ui-out',
              tab === key
                ? 'bg-surface text-ink ring-1 ring-hairline'
                : 'text-ink-soft hover:text-ink',
            )}
          >
            {t(`globalProviders.tab.${key}`)}
          </button>
        ))}
      </div>

      {/* Content */}
      {tab === 'providers' && (
        <ProviderGrid
          providers={providers}
          onAdd={() => setEditor({ provider: { name: '' }, isEdit: false })}
          loading={loading}
          onEdit={provider => setEditor({ provider, isEdit: true })}
          onDelete={selectDeleteTarget}
          t={t}
        />
      )}
      {tab === 'presets' && (
        <PresetGrid
          presets={presets}
          loading={presetsLoading}
          updating={presetsUpdating}
          error={presetsError}
          existingNames={new Set(providers.map(p => p.name))}
          onAdd={handleAddFromPreset}
          onRefresh={presets.length === 0 ? loadPresets : updatePresets}
          t={t}
        />
      )}

      {/* Add/Edit Modal */}
      {editor && (
        <ProviderFormModal
          {...editor}
          onClose={() => setEditor(null)}
          onSave={async (p) => {
            if (editor.isEdit) {
              await updateGlobalProvider(editor.provider.name, p);
            } else {
              await addGlobalProvider(p);
            }
            setEditor(null);
            await refresh();
          }}
          t={t}
        />
      )}

      {/* Delete confirm */}
      <Modal open={!!deleteTarget} onClose={() => selectDeleteTarget(null)} title={t('common.confirmDelete')}>
        <p className="text-sm text-ink-soft mb-4">
          {t('globalProviders.deleteHint', { name: deleteTarget })}
        </p>
        {deleteError && <div role="alert" className={cn(modalErrorClass, 'mb-4')}>{deleteError}</div>}
        <div className="flex justify-end gap-2">
          <Button variant="ghost" onClick={() => selectDeleteTarget(null)}>{t('common.cancel')}</Button>
          <Button variant="danger" onClick={handleDelete}>{t('common.delete')}</Button>
        </div>
      </Modal>

      {showCCSwitchModal && (
        <CCSwitchImportModal
          existingNames={new Set(providers.map(p => p.name))}
          onClose={() => setShowCCSwitchModal(false)}
          onImported={refresh}
          t={t}
        />
      )}
    </div>
  );
}

/* ── Provider Grid ── */

function ProviderGrid({
  providers, loading, onAdd, onEdit, onDelete, t,
}: {
  providers: GlobalProvider[];
  onAdd: () => void;
  loading: boolean;
  onEdit: (p: GlobalProvider) => void;
  onDelete: (name: string) => void;
  t: (k: string, opts?: any) => string;
}) {
  if (loading) return <LoadingState label={t('common.loading')} />;
  if (providers.length === 0) {
    return <div className="text-center">
      <EmptyState icon={Plug} message={t('globalProviders.empty')} hint={t('globalProviders.emptyHint')} />
      <Button onClick={onAdd}><Plus size={16} />{t('globalProviders.add')}</Button>
    </div>;
  }
  return (
    <div className="grid gap-4 sm:grid-cols-2 lg:grid-cols-3">
      {providers.map(p => (
        <Card key={p.name} className="group relative hover:ring-hairline-strong">
          <div className="flex items-start justify-between">
            <div className="min-w-0 flex-1">
              <div className="flex items-center gap-2">
                <Plug size={16} className="text-ink-mute shrink-0" />
                <h3 className="font-medium text-ink truncate">{p.name}</h3>
              </div>
              {p.base_url && (
                <p className="mt-1 text-xs text-ink-mute truncate">{p.base_url}</p>
              )}
              {p.model && (
                <Badge className="mt-2">{p.model}</Badge>
              )}
              {p.models && p.models.length > 0 && (
                <ModelBadges models={p.models.map(m => m.alias || m.model)} limit={3} />
              )}
              {p.agent_types && p.agent_types.length > 0 && (
                <div className="mt-2 flex flex-wrap gap-1">
                  {p.agent_types.map(a => (
                    <Badge key={a} variant="info" className="text-xs">{a}</Badge>
                  ))}
                </div>
              )}
              {p.thinking && (
                <p className="mt-1.5 text-xs text-amber-600 dark:text-amber-400">thinking: {p.thinking}</p>
              )}
              {p.incomplete && (
                <div className="mt-2"><Badge variant="warning">{t('providers.incomplete')}</Badge></div>
              )}
              {p.incomplete && p.missing && p.missing.length > 0 && (
                <p className="mt-1.5 text-xs text-amber-600 dark:text-amber-400">
                  {t('providers.missingFields', { fields: formatProviderMissingFields(p.missing, t) })}
                </p>
              )}
            </div>
            <div className="flex gap-1 ring-1 ring-hairline rounded-control bg-surface/85 backdrop-blur-sm transition-opacity duration-base md:opacity-0 md:group-hover:opacity-100 md:group-focus-within:opacity-100">
              <button
                onClick={() => onEdit(p)}
                aria-label={`${t('globalProviders.edit')} ${p.name}`}
                className="grid h-11 w-11 place-items-center rounded-control text-ink-mute hover:bg-surface-sunken hover:text-ink md:h-8 md:w-8"
              >
                <Pencil size={14} />
              </button>
              <button
                onClick={() => onDelete(p.name)}
                aria-label={`${t('common.delete')} ${p.name}`}
                className="grid h-11 w-11 place-items-center rounded-control text-ink-mute hover:bg-red-500/10 hover:text-red-500 md:h-8 md:w-8"
              >
                <Trash2 size={14} />
              </button>
            </div>
          </div>
        </Card>
      ))}
    </div>
  );
}

/* ── Presets Grid ── */

function PresetGrid({
  presets, loading, updating, error, existingNames, onAdd, onRefresh, t,
}: {
  presets: ProviderPreset[];
  loading: boolean;
  updating: boolean;
  error: string;
  existingNames: Set<string>;
  onAdd: (p: ProviderPreset) => void;
  onRefresh: () => void;
  t: (k: string, opts?: any) => string;
}) {
  const [query, setQuery] = useState('');
  if (loading && presets.length === 0) return <LoadingState label={t('common.loading')} />;
  if (presets.length === 0) {
    if (error) return <PresetLoadError message={t('globalProviders.noPresetsHint')} error={error} updating={loading || updating} onRetry={onRefresh} t={t} />;
    return (
      <div>
        <EmptyState icon={Sparkles} message={t('globalProviders.noPresets')} hint={t('globalProviders.noPresetsHint')} />
        <div className="flex justify-center">
          <Button variant="ghost" onClick={onRefresh}>{t('bridge.retry')}</Button>
        </div>
      </div>
    );
  }
  const matches = presets.filter(preset => [preset.name, preset.display_name, ...Object.keys(preset.agents || {})]
    .some(value => value?.toLowerCase().includes(query.trim().toLowerCase())))
    .sort((left, right) => (left.display_name || left.name).localeCompare(right.display_name || right.name));
  return (
    <div className="space-y-3">
      {error && <PresetLoadError message={t('globalProviders.presetsUpdateFailed')} error={error} updating={updating} onRetry={onRefresh} t={t} />}
      <Input type="search" aria-label={t('common.search')} placeholder={t('common.search')} value={query} onChange={event => setQuery(event.target.value)} />
      {!matches.length && <p role="status">{t('common.noData')}</p>}
      {/* 模型官方和中转站分两组，注册链接放到名字下面，不和「添加」并排（ux4）。 */}
      {([
        ['official', matches.filter(p => p.tier === 1)],
        ['relay', matches.filter(p => p.tier !== 1)],
      ] as const).filter(([, list]) => list.length > 0).map(([group, list]) => (
        <section key={group} data-testid={`preset-group-${group}`} className="space-y-1.5">
          <div className="px-1">
            <h3 className="text-sm font-semibold text-ink">
              {group === 'official' ? t('globalProviders.presetGroupOfficial') : t('globalProviders.presetGroupRelay')}
            </h3>
            <p className="text-xs text-ink-mute">
              {group === 'official' ? t('globalProviders.presetGroupOfficialHint') : t('globalProviders.presetGroupRelayHint')}
            </p>
          </div>
          <div className="divide-y divide-hairline rounded-card bg-surface px-4">
            {list.map(preset => {
              const added = existingNames.has(preset.name);
              return (
                <div key={preset.name} className="flex flex-wrap items-center justify-between gap-3 py-3">
                  <div className="min-w-0 flex-1 break-words">
                    <h4 className="text-sm font-medium text-ink">{preset.display_name || preset.name}</h4>
                    <p className="text-xs text-ink-mute">
                      {Object.keys(preset.agents || {}).join(' · ')}
                      {preset.invite_url?.startsWith('https://') && <>
                        {' · '}
                        <a href={preset.invite_url} target="_blank" rel="noopener noreferrer" className="text-ink-soft underline-offset-2 hover:underline" data-testid={`preset-register-${preset.name}`}>
                          {t('globalProviders.registerLink')}
                        </a>
                      </>}
                    </p>
                  </div>
                  <Button size="sm" variant="secondary" disabled={added} onClick={() => onAdd(preset)}>
                    {added ? t('globalProviders.added') : t('globalProviders.addPreset')}
                  </Button>
                </div>
              );
            })}
          </div>
        </section>
      ))}
    </div>
  );
}

function PresetLoadError({ message, error, updating, onRetry, t }: {
  message: string;
  error: string;
  updating: boolean;
  onRetry: () => void;
  t: (k: string) => string;
}) {
  return (
    <div role="alert" className="rounded-card border border-amber-200 dark:border-amber-500/20 bg-amber-50 dark:bg-amber-900/10 p-4">
      <div className="flex flex-col gap-3 sm:flex-row sm:items-start sm:justify-between">
        <div className="min-w-0">
          <p className="text-sm font-medium text-amber-700 dark:text-amber-400">{message}</p>
          <p className="mt-1 break-words text-xs text-ink-soft">{error}</p>
        </div>
        <Button size="sm" variant="secondary" onClick={onRetry} loading={updating} className="shrink-0">
          {t('bridge.retry')}
        </Button>
      </div>
    </div>
  );
}

/* ── Model Badges (collapsible) ── */

function ModelBadges({ models, limit = 3 }: { models: string[]; limit?: number }) {
  const [expanded, setExpanded] = useState(false);
  const visible = expanded ? models : models.slice(0, limit);
  const remaining = models.length - limit;

  return (
    <div className="mt-2 flex flex-wrap gap-1 items-center">
      {visible.map(m => (
        <Badge key={m} variant="outline" className="text-xs">{m}</Badge>
      ))}
      {remaining > 0 && !expanded && (
        <button
          onClick={() => setExpanded(true)}
          className="text-[11px] text-accent hover:underline"
        >
          +{remaining} more
        </button>
      )}
      {expanded && remaining > 0 && (
        <button
          onClick={() => setExpanded(false)}
          className="text-[11px] text-ink-mute hover:text-ink-soft hover:underline"
        >
          less
        </button>
      )}
    </div>
  );
}

/* ── Model List Editor ── */

function ModelListEditor({
  models, onChange, defaultModel, onSetDefault, baseUrl, apiKey,
}: {
  baseUrl?: string;
  apiKey?: string;
  models: ProviderModel[];
  onChange: (models: ProviderModel[]) => void;
  defaultModel?: string;
  onSetDefault?: (model: string) => void;
}) {
  const { t } = useTranslation();
  const [input, setInput] = useState('');

  const addModel = () => {
    const name = input.trim();
    if (!name || models.some(m => m.model === name)) return;
    onChange([...models, { model: name }]);
    setInput('');
  };

  const removeModel = (model: string) => {
    onChange(models.filter(m => m.model !== model));
  };

  return (
    <div className="space-y-2">
      {models.length > 0 && (
        <div className="flex flex-wrap gap-1.5">
          {models.map(m => {
            const isDefault = defaultModel === m.model;
            return (
              <span
                key={m.model}
                className={cn(
                  'inline-flex items-center gap-1 px-2 py-0.5 rounded-lg text-xs transition-colors',
                  isDefault
                    ? 'bg-accent/15 text-accent border border-accent/30'
                    : 'bg-surface-sunken text-ink-soft hover:bg-hairline-strong',
                )}
              >
                {onSetDefault && !isDefault && (
                  <button
                    type="button"
                    onClick={() => onSetDefault(m.model)}
                    className="text-ink-mute hover:text-accent transition-colors"
                    title={t('modelInput.setDefault', '设为默认模型')}
                    aria-label={`${t('modelInput.setDefault', '设为默认模型')} ${m.model}`}
                  >
                    <Check size={12} />
                  </button>
                )}
                {isDefault && <Check size={12} className="text-accent" />}
                {m.model}
                <button
                  type="button"
                  onClick={() => removeModel(m.model)}
                  className="text-ink-mute hover:text-red-500 transition-colors"
                  aria-label={`${t('common.delete')} ${m.model}`}
                >
                  <X size={12} />
                </button>
              </span>
            );
          })}
        </div>
      )}
      <div className="flex items-end gap-2">
        <ModelInput
          value={input}
          onChange={setInput}
          onKeyDown={e => { if (e.key === 'Enter') { e.preventDefault(); addModel(); } }}
          placeholder="model-name"
          className="flex-1"
          baseUrl={baseUrl}
          apiKey={apiKey}
          fetchText={t('modelInput.fetchToAdd', '获取模型列表（添加到可用模型）')}
        />
        <Button type="button" variant="ghost" size="sm" onClick={addModel} disabled={!input.trim()}
          aria-label={t('modelInput.addModel', '添加到可用模型')} title={t('modelInput.addModel', '添加到可用模型')}>
          <Plus size={14} />
        </Button>
      </div>
    </div>
  );
}

/* ── Per-agent config type (internal form state) ── */

type AgentConfigEntry = { base_url: string; model: string; models: ProviderModel[]; wire_api?: string };

function buildPerAgentConfigs(form: GlobalProvider): Record<string, AgentConfigEntry> {
  const agents = form.agent_types || [];
  const result: Record<string, AgentConfigEntry> = {};
  for (const at of agents) {
    result[at] = {
      base_url: form.endpoints?.[at] || form.base_url || '',
      model: form.agent_models?.[at] || form.model || '',
      models: form.agent_model_lists?.[at] || form.models || [],
      wire_api: at === 'codex' ? form.codex?.wire_api || '' : undefined,
    };
  }
  return result;
}

function mergePerAgentToForm(form: GlobalProvider, configs: Record<string, AgentConfigEntry>): GlobalProvider {
  const agents = Object.keys(configs);
  if (agents.length === 0) return form;

  const first = agents[0];
  const base = configs[first];
  const endpoints: Record<string, string> = {};
  const agentModels: Record<string, string> = {};
  const agentModelLists: Record<string, ProviderModel[]> = {};
  let codex: GlobalProvider['codex'];

  for (const at of agents) {
    const cfg = configs[at];
    if (at !== first) {
      if (cfg.base_url && cfg.base_url !== base.base_url) endpoints[at] = cfg.base_url;
      if (cfg.model && cfg.model !== base.model) agentModels[at] = cfg.model;
      const modelsStr = JSON.stringify(cfg.models);
      const baseModelsStr = JSON.stringify(base.models);
      if (cfg.models.length > 0 && modelsStr !== baseModelsStr) agentModelLists[at] = cfg.models;
    }
    if (at === 'codex' && cfg.wire_api) {
      codex = { wire_api: cfg.wire_api };
    }
  }

  return {
    ...form,
    base_url: base.base_url,
    model: base.model,
    models: base.models.length > 0 ? base.models : undefined,
    endpoints: Object.keys(endpoints).length ? endpoints : undefined,
    agent_models: Object.keys(agentModels).length ? agentModels : undefined,
    agent_model_lists: Object.keys(agentModelLists).length ? agentModelLists : undefined,
    codex: codex || undefined,
  };
}

/* ── Per-agent config editor ── */

function AgentConfigEditor({
  agentType, config, onChange, t, apiKey,
}: {
  apiKey?: string;
  agentType: string;
  config: AgentConfigEntry;
  onChange: (cfg: AgentConfigEntry) => void;
  t: (k: string) => string;
}) {
  return (
    <div className="space-y-3 pt-2">
      <div>
        <label className="block text-xs font-medium text-ink-soft mb-1">
          {t('globalProviders.form.baseUrl')}
        </label>
        <Input
          value={config.base_url}
          onChange={e => onChange({ ...config, base_url: e.target.value })}
          placeholder="https://api.example.com/v1"
        />
      </div>
      <div>
        <ModelInput
          label={t('globalProviders.form.model')}
          value={config.model}
          onChange={model => onChange({ ...config, model })}
          placeholder="model-name"
          baseUrl={config.base_url}
          apiKey={apiKey}
          noFetch
        />
      </div>
      <div>
        <label className="block text-xs font-medium text-ink-soft mb-1">
          {t('globalProviders.form.models')}
        </label>
        <ModelListEditor
          baseUrl={config.base_url}
          apiKey={apiKey}
          models={config.models}
          onChange={models => onChange({ ...config, models })}
          defaultModel={config.model}
          onSetDefault={model => onChange({ ...config, model })}
        />
      </div>
      {agentType === 'codex' && (
        <div>
          <label className="block text-xs font-medium text-ink-soft mb-1">
            {t('globalProviders.form.codexWireApi')}
          </label>
          <select
            value={config.wire_api || ''}
            onChange={e => onChange({ ...config, wire_api: e.target.value || undefined })}
            className={cn(
              'w-full rounded-card border px-3 py-2 text-sm outline-none transition-colors',
              'bg-surface text-ink ring-1 ring-hairline hover:ring-hairline-strong',
              'focus:outline-none focus:ring-2 focus:ring-accent-text focus:ring-offset-2 focus:ring-offset-canvas',
            )}
          >
            <option value="">default</option>
            <option value="responses">responses</option>
            <option value="chat">chat</option>
          </select>
        </div>
      )}
    </div>
  );
}

/* ── Add/Edit Form Modal ── */

function ProviderFormModal({
  provider, isEdit, onClose, onSave, t,
}: {
  provider: GlobalProvider;
  isEdit: boolean;
  onClose: () => void;
  onSave: (p: GlobalProvider) => Promise<void>;
  t: (k: string, opts?: any) => string;
}) {
  const [form, setForm] = useState(provider);
  const [saving, setSaving] = useState(false);
  const [showKey, setShowKey] = useState(false);
  const [perAgent, setPerAgent] = useState<Record<string, AgentConfigEntry>>(() =>
    buildPerAgentConfigs(provider),
  );
  const [activeAgentTab, setActiveAgentTab] = useState<string>('');

  const agents = form.agent_types || [];
  const multiAgent = agents.length >= 2;

  const updatePerAgent = (at: string, cfg: AgentConfigEntry) => {
    setPerAgent(prev => ({ ...prev, [at]: cfg }));
  };

  const set = (key: keyof GlobalProvider, value: any) => {
    setForm(f => {
      const next = { ...f, [key]: value };
      if (key === 'agent_types') {
        const newAgents = value as string[];
        setPerAgent(prev => {
          const updated = { ...prev };
          for (const at of newAgents) {
            if (!updated[at]) {
              updated[at] = { base_url: f.base_url || '', model: f.model || '', models: [...(f.models || [])] };
              if (at === 'codex') updated[at].wire_api = f.codex?.wire_api || '';
            }
          }
          for (const at of Object.keys(updated)) {
            if (!newAgents.includes(at)) delete updated[at];
          }
          return updated;
        });
        if (newAgents.length >= 2 && !newAgents.includes(activeAgentTab)) {
          setActiveAgentTab(newAgents[0]);
        }
      }
      return next;
    });
  };

  const final = multiAgent ? mergePerAgentToForm(form, perAgent) : form;
  const { error, validate, setSaveError } = useProviderFormValidation(final);

  const handleSubmit = async () => {
    if (!form.name || !validate()) return;
    setSaving(true);
    try {
      await onSave(final);
    } catch (e) {
      setSaveError(e instanceof Error ? e.message : String(e));
    } finally {
      setSaving(false);
    }
  };

  return (
    <Modal open onClose={onClose} title={isEdit ? t('globalProviders.edit') : t('globalProviders.add')}>
      <div className="space-y-5">
        <div className="space-y-4">
          {/* Name */}
          <div>
            <label className="block text-sm font-medium text-ink-soft mb-1">
              {t('globalProviders.form.name')} *
            </label>
            <Input
              value={form.name}
              onChange={e => set('name', e.target.value)}
              placeholder="e.g. minimaxi"
              disabled={isEdit}
            />
          </div>

          {/* API Key */}
          <div>
            <label className="block text-sm font-medium text-ink-soft mb-1">
              API Key
            </label>
            <div className="relative">
              <Input
                type={showKey ? 'text' : 'password'}
                value={form.api_key || ''}
                onChange={e => set('api_key', e.target.value)}
                placeholder="sk-..."
                className="pr-10"
              />
              <button
                type="button"
                onClick={() => setShowKey(!showKey)}
                className="absolute right-2 top-1/2 -translate-y-1/2 text-ink-mute hover:text-ink-soft"
              >
                {showKey ? <EyeOff size={16} /> : <Eye size={16} />}
              </button>
            </div>
          </div>

          {/* Agent Types */}
          <div>
            <label className="block text-sm font-medium text-ink-soft mb-1">
              {t('globalProviders.form.agentTypes')}
            </label>
            <div className="flex flex-wrap gap-2">
              {['claudecode', 'codex', 'opencode', 'cursor', 'kimi', 'qoder', 'acp'].map(at => {
                const selected = agents.includes(at);
                return (
                  <button
                    key={at}
                    type="button"
                    onClick={() => {
                      set('agent_types', selected ? agents.filter(x => x !== at) : [...agents, at]);
                    }}
                    className={cn(
                      'px-2.5 py-1 rounded-lg text-xs font-medium border transition-colors',
                      selected
                        ? 'bg-accent/10 text-accent border-accent/30'
                        : 'bg-transparent text-ink-mute border-hairline hover:border-hairline-strong',
                    )}
                  >
                    {at}
                  </button>
                );
              })}
            </div>
            <p className="mt-1 text-xs text-ink-mute">{t('globalProviders.form.agentTypesHint')}</p>
          </div>

          {/* Base URL / Model / Models — flat when <= 1 agent, tabbed when >= 2 */}
          {!multiAgent ? (
            <>
              <div>
                <label className="block text-sm font-medium text-ink-soft mb-1">
                  {t('globalProviders.form.baseUrl')}
                </label>
                <Input
                  value={form.base_url || ''}
                  onChange={e => set('base_url', e.target.value)}
                  placeholder="https://api.example.com/v1"
                />
              </div>
              <div>
                <ModelInput
                  label={t('globalProviders.form.model')}
                  value={form.model || ''}
                  onChange={v => set('model', v)}
                  placeholder="claude-sonnet-4-20250514"
                  baseUrl={form.base_url}
                  apiKey={form.api_key}
                  testid="gp-model"
                  noFetch
                />
                <p className="mt-1 text-xs text-ink-mute">{t('globalProviders.form.modelHint')}</p>
              </div>
              <div>
                <label className="block text-sm font-medium text-ink-soft mb-1">
                  {t('globalProviders.form.models')}
                </label>
                <ModelListEditor
                  baseUrl={form.base_url}
                  apiKey={form.api_key}
                  models={form.models || []}
                  onChange={models => set('models', models)}
                  defaultModel={form.model}
                  onSetDefault={model => set('model', model)}
                />
                <p className="mt-1 text-xs text-ink-mute">{t('globalProviders.form.modelsHint')}</p>
              </div>
            </>
          ) : (
            <div className="rounded-card border border-hairline dark:border-white/10 overflow-hidden">
              <p className="px-3 pt-3 text-xs text-ink-mute">{t('globalProviders.form.perAgentHint')}</p>
              <div className="flex gap-1 px-3 pt-2 pb-0">
                {agents.map(at => (
                  <button
                    key={at}
                    type="button"
                    onClick={() => setActiveAgentTab(at)}
                    className={cn(
                      'px-3 py-1.5 rounded-t-lg text-xs font-medium transition-colors',
                      (activeAgentTab || agents[0]) === at
                        ? 'bg-surface text-ink ring-1 ring-hairline'
                        : 'text-ink-mute hover:text-ink-soft dark:hover:text-ink-mute',
                    )}
                  >
                    {at}
                  </button>
                ))}
              </div>
              <div className="px-3 pb-3 bg-surface">
                {agents.map(at => {
                  if ((activeAgentTab || agents[0]) !== at) return null;
                  return (
                    <AgentConfigEditor
                      key={at}
                      agentType={at}
                      config={perAgent[at] || { base_url: '', model: '', models: [] }}
                      onChange={cfg => updatePerAgent(at, cfg)}
                      t={t}
                      apiKey={form.api_key}
                    />
                  );
                })}
              </div>
            </div>
          )}

          {/* Thinking */}
          <div>
            <label className="block text-sm font-medium text-ink-soft mb-1">
              {t('globalProviders.form.thinking')}
            </label>
            <select
              value={form.thinking || ''}
              onChange={e => set('thinking', e.target.value)}
              className={cn(
                'w-full rounded-card border px-3 py-2 text-sm outline-none transition-colors',
                'bg-surface text-ink ring-1 ring-hairline hover:ring-hairline-strong',
                'focus:outline-none focus:ring-2 focus:ring-accent-text focus:ring-offset-2 focus:ring-offset-canvas',
              )}
            >
              <option value="">{t('globalProviders.form.thinkingDefault')}</option>
              <option value="enabled">{t('globalProviders.form.thinkingEnabled')}</option>
              <option value="disabled">{t('globalProviders.form.thinkingDisabled')}</option>
            </select>
          </div>
        </div>

        {error && <div role="alert" className={modalErrorClass}>{error}</div>}
        <div className="flex justify-end gap-2 pt-2">
          <Button variant="ghost" onClick={onClose}>{t('common.cancel')}</Button>
          <Button onClick={handleSubmit} disabled={!form.name || saving}>
            {saving ? t('common.loading') : t('common.save')}
          </Button>
        </div>
      </div>
    </Modal>
  );
}

/* ── CC-Switch Import Modal ── */

function CCSwitchImportModal({
  existingNames,
  onClose,
  onImported,
  t,
}: {
  existingNames: Set<string>;
  onClose: () => void;
  onImported: () => void;
  t: (key: string, opts?: any) => string;
}) {
  const [providers, setProviders] = useState<CCSwitchProvider[]>([]);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState('');
  const [selected, setSelected] = useState<Set<string>>(new Set());
  const [importing, setImporting] = useState(false);
  const [result, setResult] = useState<{ imported: string[]; skipped: string[] } | null>(null);

  useEffect(() => {
    (async () => {
      try {
        const data = await listCCSwitchProviders();
        if (!data.available) {
          setError(data.error || t('globalProviders.ccSwitch.notFound'));
        } else {
          setProviders(data.providers || []);
          const selectable = (data.providers || []).filter(p => !existingNames.has(p.name));
          setSelected(new Set(selectable.map(p => p.name)));
        }
      } catch {
        setError(t('globalProviders.ccSwitch.notFound'));
      }
      setLoading(false);
    })();
  }, []);

  const toggle = (name: string) => {
    setSelected(prev => {
      const next = new Set(prev);
      if (next.has(name)) next.delete(name);
      else next.add(name);
      return next;
    });
  };

  const handleImport = async () => {
    setImporting(true);
    try {
      const res = await importCCSwitchProviders([...selected]);
      setResult(res);
      onImported();
    } catch { /* empty */ }
    setImporting(false);
  };

  return (
    <Modal open onClose={onClose} title={t('globalProviders.ccSwitch.title')}>
      <div className="space-y-4">
        {loading && (
          <div className="flex justify-center py-8">
            <div className="animate-spin rounded-full h-6 w-6 border-2 border-accent border-t-transparent" />
          </div>
        )}

        {error && (
          <div className="rounded-card border border-amber-200 dark:border-amber-500/20 bg-amber-50 dark:bg-amber-900/10 p-4 text-sm text-amber-700 dark:text-amber-400">
            {error}
          </div>
        )}

        {!loading && !error && providers.length === 0 && (
          <p className="text-sm text-ink-soft text-center py-4">
            {t('globalProviders.ccSwitch.empty')}
          </p>
        )}

        {!loading && !error && providers.length > 0 && !result && (
          <>
            <p className="text-sm text-ink-soft">
              {t('globalProviders.ccSwitch.hint', { count: providers.length })}
            </p>
            <div className="max-h-72 overflow-y-auto space-y-1">
              {providers.map(p => {
                const exists = existingNames.has(p.name);
                return (
                  <label
                    key={p.name}
                    className={cn(
                      'flex items-center gap-3 rounded-card px-3 py-2.5 transition-colors cursor-pointer',
                      exists
                        ? 'opacity-50 cursor-not-allowed'
                        : selected.has(p.name)
                          ? 'bg-accent/10 dark:bg-accent/5'
                          : 'hover:bg-surface-sunken',
                    )}
                  >
                    <input
                      type="checkbox"
                      checked={selected.has(p.name)}
                      disabled={exists}
                      onChange={() => !exists && toggle(p.name)}
                      className="rounded border-hairline-strong accent-text focus:ring-accent/30"
                    />
                    <div className="flex-1 min-w-0">
                      <div className="flex items-center gap-2">
                        <span className="text-sm font-medium text-ink truncate">
                          {p.name}
                        </span>
                        <Badge variant={p.app_type === 'claude' ? 'default' : 'info'}>
                          {p.app_type}
                        </Badge>
                        {p.is_current && <Badge variant="success">{t('globalProviders.ccSwitch.active')}</Badge>}
                        {exists && <Badge variant="warning">{t('globalProviders.ccSwitch.exists')}</Badge>}
                      </div>
                      <div className="text-xs text-ink-mute mt-0.5 truncate">
                        {p.model && <span>{p.model}</span>}
                        {p.model && p.base_url && <span> · </span>}
                        {p.base_url && <span>{p.base_url}</span>}
                      </div>
                    </div>
                  </label>
                );
              })}
            </div>
            <div className="flex justify-end gap-2 pt-2">
              <Button variant="ghost" onClick={onClose}>{t('common.cancel')}</Button>
              <Button onClick={handleImport} disabled={selected.size === 0 || importing}>
                {importing ? t('common.saving') : t('globalProviders.ccSwitch.import', { count: selected.size })}
              </Button>
            </div>
          </>
        )}

        {result && (
          <>
            <div className="rounded-card border border-green-200 dark:border-green-500/20 bg-green-50 dark:bg-green-900/10 p-4 text-sm text-green-700 dark:text-green-400">
              {t('globalProviders.ccSwitch.result', { imported: result.imported?.length || 0, skipped: result.skipped?.length || 0 })}
            </div>
            <div className="flex justify-end">
              <Button onClick={onClose}>{t('common.close')}</Button>
            </div>
          </>
        )}
      </div>
    </Modal>
  );
}
