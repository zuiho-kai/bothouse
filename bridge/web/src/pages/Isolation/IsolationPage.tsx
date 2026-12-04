import { useCallback, useEffect, useMemo, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Check, Info, Lock, Plus, RotateCw, Trash2 } from 'lucide-react';
import { Badge, Button, LoadingState, PageHeader, Section } from '@/components/ui';
import { cn } from '@/lib/utils';
import {
  getIsolationSettings,
  saveIsolationSettings,
  type ChannelIsolationRule,
  type IsolationSettings,
} from '@/api/isolation';
import { isolationTexts } from './texts';

function normalizeRule(rule: ChannelIsolationRule): ChannelIsolationRule {
  const seen = new Set<string>();
  const deny_bots: string[] = [];
  for (const raw of rule.deny_bots) {
    const clean = raw.trim().replace(/^dsh:/, '');
    if (clean && !seen.has(clean)) {
      seen.add(clean);
      deny_bots.push(clean);
    }
  }
  deny_bots.sort();
  return { channel: rule.channel.trim(), deny_bots };
}

function rulesEqual(a: ChannelIsolationRule[], b: ChannelIsolationRule[]): boolean {
  const na = a.map(normalizeRule).sort((x, y) => x.channel.localeCompare(y.channel));
  const nb = b.map(normalizeRule).sort((x, y) => x.channel.localeCompare(y.channel));
  return JSON.stringify(na) === JSON.stringify(nb);
}

export default function IsolationPage() {
  const { i18n } = useTranslation();
  const T = isolationTexts(i18n.language || 'en');

  const [data, setData] = useState<IsolationSettings | null>(null);
  const [loading, setLoading] = useState(true);
  const [error, setError] = useState('');

  const [enabled, setEnabled] = useState(false);
  const [rules, setRules] = useState<ChannelIsolationRule[]>([]);

  const [newChannelSelect, setNewChannelSelect] = useState('__custom__');
  const [newChannelInput, setNewChannelInput] = useState('');
  const [newDenyBots, setNewDenyBots] = useState<string[]>([]);
  const [customRoleInput, setCustomRoleInput] = useState('');
  const [formErr, setFormErr] = useState('');
  const [saveState, setSaveState] = useState<{ saving: boolean; msg: string; err: string }>({
    saving: false,
    msg: '',
    err: '',
  });

  const load = useCallback(async () => {
    setLoading(true);
    try {
      const res = await getIsolationSettings();
      setData(res);
      setEnabled(res.enabled);
      setRules((res.rules ?? []).map(normalizeRule));
      setError('');
    } catch (e: any) {
      setError(e?.message || String(e));
    } finally {
      setLoading(false);
    }
  }, []);

  useEffect(() => {
    load();
  }, [load]);

  const roleChoices = useMemo(() => {
    const seen = new Map<string, string>();
    for (const r of data?.roles ?? []) {
      seen.set(r.project, r.display_name || r.project);
    }
    for (const rule of rules) {
      for (const b of rule.deny_bots) {
        if (b !== '*' && !seen.has(b)) {
          seen.set(b, b);
        }
      }
    }
    return [...seen.entries()]
      .map(([project, display_name]) => ({ project, display_name }))
      .sort((a, b) => a.project.localeCompare(b.project));
  }, [data?.roles, rules]);

  const channelLabel = useCallback(
    (key: string) => {
      const hit = (data?.channels ?? []).find((c) => c.key === key);
      return hit?.name ? `${hit.name} (${key})` : key;
    },
    [data?.channels],
  );

  const availableNewChannels = useMemo(() => {
    const used = new Set(rules.map((r) => r.channel));
    return (data?.channels ?? []).filter((c) => !used.has(c.key));
  }, [data?.channels, rules]);

  const dirty = useMemo(() => {
    if (!data) return false;
    return enabled !== data.enabled || !rulesEqual(rules, data.rules ?? []);
  }, [data, enabled, rules]);

  const toggleRuleRole = (channel: string, role: string) => {
    setRules((prev) =>
      prev.map((r) => {
        if (r.channel !== channel) return r;
        const has = r.deny_bots.includes(role);
        const next = has ? r.deny_bots.filter((x) => x !== role) : [...r.deny_bots, role];
        return { ...r, deny_bots: next };
      }),
    );
    setSaveState({ saving: false, msg: '', err: '' });
  };

  const removeRule = (channel: string) => {
    setRules((prev) => prev.filter((r) => r.channel !== channel));
    setSaveState({ saving: false, msg: '', err: '' });
  };

  const toggleNewRole = (role: string) => {
    setNewDenyBots((prev) => (prev.includes(role) ? prev.filter((x) => x !== role) : [...prev, role]));
    setFormErr('');
  };

  const addCustomRole = () => {
    const clean = customRoleInput.trim().replace(/^dsh:/, '');
    if (!clean) return;
    if (!newDenyBots.includes(clean)) {
      setNewDenyBots((prev) => [...prev, clean]);
    }
    setCustomRoleInput('');
    setFormErr('');
  };

  const addRule = () => {
    const channel = (newChannelSelect === '__custom__' ? newChannelInput : newChannelSelect).trim();
    if (!channel) {
      setFormErr(T.validationNeedChannel);
      return;
    }
    if (rules.some((r) => r.channel === channel)) {
      setFormErr(T.validationDuplicate);
      return;
    }
    const normalized = normalizeRule({ channel, deny_bots: newDenyBots });
    if (normalized.deny_bots.length === 0) {
      setFormErr(T.validationNeedRole);
      return;
    }
    setRules((prev) => [...prev, normalized].sort((a, b) => a.channel.localeCompare(b.channel)));
    setNewChannelSelect('__custom__');
    setNewChannelInput('');
    setNewDenyBots([]);
    setFormErr('');
    setSaveState({ saving: false, msg: '', err: '' });
  };

  const doSave = async () => {
    for (const r of rules) {
      if (normalizeRule(r).deny_bots.length === 0) {
        setSaveState({ saving: false, msg: '', err: `${r.channel}: ${T.validationNeedRole}` });
        return;
      }
    }
    setSaveState({ saving: true, msg: '', err: '' });
    try {
      const res = await saveIsolationSettings({
        enabled,
        rules: rules.map(normalizeRule),
      });
      setData(res);
      setEnabled(res.enabled);
      setRules((res.rules ?? []).map(normalizeRule));
      setSaveState({
        saving: false,
        msg: T.saved,
        err: res.reload_error ? `${T.reloadError} ${res.reload_error}` : '',
      });
    } catch (e: any) {
      setSaveState({ saving: false, msg: '', err: `${T.saveFailed}: ${e?.message || e}` });
    }
  };

  return (
    <div className="space-y-5 animate-fade-in" data-testid="isolation-page">
      <PageHeader
        icon={Lock}
        title={T.title}
        description={T.subtitle}
        actions={
          <Button variant="secondary" size="sm" onClick={load} disabled={loading}>
            <RotateCw size={14} className={loading ? 'animate-spin' : ''} />
            {T.refresh}
          </Button>
        }
      />

      {error && (
        <div className="rounded-card bg-surface p-4 text-sm ring-1 ring-hairline" data-testid="isolation-load-error">
          <p className="font-medium text-ink">{T.loadFailed}</p>
          <p className="mt-1 break-words text-xs text-ink-mute">{error}</p>
        </div>
      )}

      {loading && !data ? (
        <LoadingState label={T.loading} />
      ) : data && (
        <>
          <Section title={T.switchTitle} description={T.switchHint}>
            <div className="flex items-center justify-between gap-4 py-1">
              <div className="min-w-0">
                <div className="flex flex-wrap items-center gap-2">
                  <span className="text-sm font-medium text-ink">{T.switchLabel}</span>
                  <Badge variant="outline">{T.defaultOff}</Badge>
                </div>
                <code className="mt-1 inline-block rounded bg-surface-sunken px-1.5 py-0.5 font-mono text-[10px] text-ink-mute">
                  {data.feature_switch || 'channel_isolation.enabled'}
                </code>
              </div>
              <button
                type="button"
                role="switch"
                data-testid="isolation-enabled-switch"
                aria-checked={enabled}
                aria-label={T.switchLabel}
                onClick={() => {
                  setEnabled((v) => !v);
                  setSaveState({ saving: false, msg: '', err: '' });
                }}
                className={cn(
                  'h-6 w-10 shrink-0 rounded-pill transition-colors duration-base ease-ui-standard',
                  enabled ? 'bg-accent' : 'bg-hairline-strong',
                )}
              >
                <span
                  className={cn(
                    'mx-1 block h-4 w-4 rounded-full bg-surface shadow-sm transition-transform duration-base ease-ui-out',
                    enabled ? 'translate-x-4' : 'translate-x-0',
                  )}
                />
              </button>
            </div>
          </Section>

          <Section title={T.rulesTitle} description={T.rulesHint}>
            {rules.length === 0 ? (
              <p className="py-2 text-xs text-ink-mute" data-testid="isolation-empty-rules">
                {T.emptyRules}
              </p>
            ) : (
              <ul className="divide-y divide-hairline" data-testid="isolation-rules-list">
                {rules.map((rule) => (
                  <li key={rule.channel} className="space-y-2 py-3" data-testid={`isolation-rule-${rule.channel}`}>
                    <div className="flex items-start justify-between gap-3">
                      <div className="min-w-0">
                        <span className="break-all text-sm font-medium text-ink">{channelLabel(rule.channel)}</span>
                      </div>
                      <Button
                        variant="ghost"
                        size="sm"
                        className="shrink-0 whitespace-nowrap"
                        data-testid={`isolation-remove-${rule.channel}`}
                        onClick={() => removeRule(rule.channel)}
                      >
                        <Trash2 size={13} />
                        {T.removeRule}
                      </Button>
                    </div>
                    <div className="flex flex-wrap gap-3">
                      <label className="inline-flex items-center gap-1.5 text-xs text-ink-soft">
                        <input
                          type="checkbox"
                          checked={rule.deny_bots.includes('*')}
                          onChange={() => toggleRuleRole(rule.channel, '*')}
                        />
                        {T.allRoles}
                      </label>
                      {roleChoices.map((rc) => (
                        <label key={rc.project} className="inline-flex items-center gap-1.5 text-xs text-ink-soft">
                          <input
                            type="checkbox"
                            checked={rule.deny_bots.includes(rc.project)}
                            onChange={() => toggleRuleRole(rule.channel, rc.project)}
                          />
                          {rc.display_name !== rc.project ? `${rc.display_name} (${rc.project})` : rc.project}
                        </label>
                      ))}
                    </div>
                  </li>
                ))}
              </ul>
            )}

            <div className="mt-4 space-y-3 rounded-card bg-surface-sunken p-3 ring-1 ring-hairline" data-testid="isolation-add-box">
              <p className="text-xs font-medium text-ink">{T.addTitle}</p>
              <div className="grid grid-cols-1 gap-2 sm:grid-cols-2">
                <select
                  aria-label={T.knownChannelsLabel}
                  data-testid="isolation-channel-select"
                  value={newChannelSelect}
                  onChange={(e) => {
                    setNewChannelSelect(e.target.value);
                    setFormErr('');
                  }}
                  className="rounded-control bg-surface px-3 py-2 text-xs text-ink ring-1 ring-hairline"
                >
                  <option value="__custom__">{T.customChannelOption}</option>
                  {availableNewChannels.map((ch) => (
                    <option key={ch.key} value={ch.key}>
                      {ch.name ? `${ch.name} (${ch.key})` : ch.key}
                    </option>
                  ))}
                </select>
                {newChannelSelect === '__custom__' && (
                  <input
                    type="text"
                    data-testid="isolation-channel-input"
                    value={newChannelInput}
                    onChange={(e) => {
                      setNewChannelInput(e.target.value);
                      setFormErr('');
                    }}
                    placeholder={T.channelPlaceholder}
                    className="rounded-control bg-surface px-3 py-2 text-xs text-ink ring-1 ring-hairline"
                  />
                )}
              </div>

              <div className="flex flex-wrap gap-3">
                <label className="inline-flex items-center gap-1.5 text-xs text-ink-soft">
                  <input
                    type="checkbox"
                    data-testid="isolation-new-role-all"
                    checked={newDenyBots.includes('*')}
                    onChange={() => toggleNewRole('*')}
                  />
                  {T.allRoles}
                </label>
                {roleChoices.map((rc) => (
                  <label key={rc.project} className="inline-flex items-center gap-1.5 text-xs text-ink-soft">
                    <input
                      type="checkbox"
                      data-testid={`isolation-new-role-${rc.project}`}
                      checked={newDenyBots.includes(rc.project)}
                      onChange={() => toggleNewRole(rc.project)}
                    />
                    {rc.display_name !== rc.project ? `${rc.display_name} (${rc.project})` : rc.project}
                  </label>
                ))}
                {newDenyBots
                  .filter((b) => b !== '*' && !roleChoices.some((rc) => rc.project === b))
                  .map((b) => (
                    <label key={b} className="inline-flex items-center gap-1.5 text-xs text-ink-soft">
                      <input type="checkbox" checked onChange={() => toggleNewRole(b)} />
                      {b}
                    </label>
                  ))}
              </div>

              <div className="flex flex-wrap items-center gap-2">
                <input
                  type="text"
                  data-testid="isolation-custom-role-input"
                  value={customRoleInput}
                  onChange={(e) => setCustomRoleInput(e.target.value)}
                  onKeyDown={(e) => {
                    if (e.key === 'Enter') {
                      e.preventDefault();
                      addCustomRole();
                    }
                  }}
                  placeholder={T.customRolePlaceholder}
                  className="min-w-[200px] flex-1 rounded-control bg-surface px-3 py-1.5 text-xs text-ink ring-1 ring-hairline"
                />
                <Button variant="secondary" size="sm" onClick={addCustomRole}>
                  {T.addCustomRole}
                </Button>
                <Button variant="secondary" size="sm" data-testid="isolation-add-rule-btn" onClick={addRule}>
                  <Plus size={13} />
                  {T.addRule}
                </Button>
              </div>
              {formErr && (
                <p className="text-xs text-red-500" data-testid="isolation-form-error">
                  {formErr}
                </p>
              )}
            </div>

            <div className="mt-4 flex flex-wrap items-center gap-3">
              <Button
                data-testid="isolation-save-btn"
                onClick={doSave}
                disabled={!dirty || saveState.saving}
                loading={saveState.saving}
              >
                {saveState.saving ? T.saving : T.save}
              </Button>
              {saveState.msg && (
                <span className="flex items-center gap-1 text-xs text-emerald-600" data-testid="isolation-saved">
                  <Check size={13} />
                  {saveState.msg}
                </span>
              )}
              {!dirty && !saveState.msg && <span className="text-xs text-ink-mute">{T.nothingChanged}</span>}
            </div>
            {saveState.err && (
              <p className="mt-2 break-words text-xs text-red-500" data-testid="isolation-save-error">
                {saveState.err}
              </p>
            )}
            {data.rules_path && (
              <p className="mt-2 break-all text-[11px] text-ink-mute">
                {T.rulesFileLabel}: <code className="rounded bg-surface-sunken px-1.5 py-0.5 break-all">{data.rules_path}</code>
              </p>
            )}
          </Section>

          <Section title={T.boundaryTitle}>
            <div className="space-y-2 text-xs leading-relaxed text-ink-soft" data-testid="isolation-boundary">
              <p className="flex items-start gap-2">
                <Info size={14} className="mt-0.5 shrink-0 text-ink-mute" />
                <span>{T.boundaryCovers}</span>
              </p>
              <p className="rounded-control bg-surface-sunken p-3 text-ink-mute ring-1 ring-hairline">
                {T.boundaryLimits}
              </p>
            </div>
          </Section>
        </>
      )}
    </div>
  );
}
