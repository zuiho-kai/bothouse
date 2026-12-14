import { useEffect, useState, useCallback, useMemo } from 'react';
import { useTranslation } from 'react-i18next';
import {
  Clock, Play, Plus, Trash2, Terminal, MessageSquare, Power,
  ChevronDown,
} from 'lucide-react';
import { Button, Badge, Modal, Input, Textarea, EmptyState, PageHeader, LoadingState, Switch } from '@/components/ui';
import { listCronJobs, createCronJob, updateCronJob, deleteCronJob, triggerCronJob, type CronJob } from '@/api/cron';
import { listProjects, shownName, shownNames, type ProjectSummary } from '@/api/projects';
import { listSessions, type ProactiveSessionTarget, type Session } from '@/api/sessions';
import { platformMeta } from '@/lib/platformMeta';
import { formatTime, cn } from '@/lib/utils';

type Translate = ReturnType<typeof useTranslation>['t'];

type SessionChoice = Partial<Session> & Pick<ProactiveSessionTarget, 'session_key' | 'platform'>;

const MODE_OPTIONS = ['bypassPermissions', 'acceptEdits', 'auto', 'plan', 'dontAsk'] as const;
const MODE_LABEL_KEYS: Record<string, string> = {
  bypassPermissions: 'cron.mode_bypassPermissions',
  acceptEdits: 'cron.mode_acceptEdits',
  auto: 'cron.mode_auto',
  plan: 'cron.mode_plan',
  dontAsk: 'cron.mode_dontAsk',
};

/* ── Cron presets ── */
interface CronPreset {
  expr: string;
}

const PRESETS: CronPreset[] = [
  { expr: '* * * * *'    },
  { expr: '*/5 * * * *'  },
  { expr: '*/15 * * * *' },
  { expr: '*/30 * * * *' },
  { expr: '0 * * * *'    },
  { expr: '0 */2 * * *'  },
  { expr: '0 */6 * * *'  },
  { expr: '0 6 * * *'    },
  { expr: '0 9 * * *'    },
  { expr: '0 12 * * *'   },
  { expr: '0 18 * * *'   },
  { expr: '0 22 * * *'   },
  { expr: '0 9 * * 1-5'  },
  { expr: '0 9 * * 1'    },
  { expr: '0 0 1 * *'    },
];

const intPart = (part: string): number | null => /^\d+$/.test(part) ? Number(part) : null;
const stepPart = (part: string): number | null => {
  const match = /^\*\/(\d+)$/.exec(part);
  return match ? Number(match[1]) : null;
};
const clockText = (minute: number, hour: number) => `${hour}:${String(minute).padStart(2, '0')}`;
const weekdayText = (day: number, t: Translate) => t(`cron.weekday${day === 7 ? 0 : day}`) as string;

function describeCron(expr: string, t: Translate): string {
  const parts = expr.trim().split(/\s+/).filter(Boolean);
  if (parts.length === 0) return t('cron.freqEvent') as string;
  if (parts.length !== 5) return t('cron.freqCustom', { expr }) as string;

  const [minutePart, hourPart, domPart, monthPart, dowPart] = parts;
  const minuteStep = stepPart(minutePart);
  if (minutePart === '*' && hourPart === '*' && domPart === '*' && monthPart === '*' && dowPart === '*') {
    return t('cron.freqEveryMinute') as string;
  }
  if (minuteStep && hourPart === '*' && domPart === '*' && monthPart === '*' && dowPart === '*') {
    return t('cron.freqEveryNMinutes', { count: minuteStep }) as string;
  }

  const minute = intPart(minutePart);
  const hourStep = stepPart(hourPart);
  if (minute === 0 && hourPart === '*' && domPart === '*' && monthPart === '*' && dowPart === '*') {
    return t('cron.freqHourly') as string;
  }
  if (minute === 0 && hourStep && domPart === '*' && monthPart === '*' && dowPart === '*') {
    return t('cron.freqEveryNHours', { count: hourStep }) as string;
  }

  const hour = intPart(hourPart);
  if (minute !== null && hour !== null) {
    const time = clockText(minute, hour);
    if (domPart === '*' && monthPart === '*' && dowPart === '*') {
      return t('cron.freqDailyAt', { time }) as string;
    }
    if (domPart === '*' && monthPart === '*') {
      if (dowPart === '1-5') return t('cron.freqWeekdaysAt', { time }) as string;
      const singleDay = intPart(dowPart);
      if (singleDay !== null && singleDay >= 0 && singleDay <= 7) {
        return t('cron.freqWeeklyAt', { day: weekdayText(singleDay, t), time }) as string;
      }
      const range = /^(\d)-(\d)$/.exec(dowPart);
      if (range) {
        return t('cron.freqWeeklyRangeAt', {
          from: weekdayText(Number(range[1]), t),
          to: weekdayText(Number(range[2]), t),
          time,
        }) as string;
      }
    }
    const dayOfMonth = intPart(domPart);
    if (dayOfMonth !== null && monthPart === '*' && dowPart === '*') {
      return t('cron.freqMonthlyAt', { day: dayOfMonth, time }) as string;
    }
  }
  return t('cron.freqCustom', { expr }) as string;
}

function modeLabel(mode: string, t: Translate): string {
  if (!mode) return t('cron.modeDefault') as string;
  const key = MODE_LABEL_KEYS[mode];
  return key ? t(key) as string : mode;
}

function isZeroTime(value: string | undefined): boolean {
  return !value || value.startsWith('0001-01-01');
}

function platformLabel(platform: string | undefined, t: Translate): string {
  if (!platform) return '';
  return t(`platformName.${platform}`, platformMeta[platform]?.label ?? platform) as string;
}

function sessionDisplayName(session: SessionChoice): string {
  if (session.chat_name) return session.chat_name;
  if (session.user_name) return session.user_name;
  if (session.name && session.name !== session.session_key) return session.name;
  return '';
}

function sessionOptionLabel(session: SessionChoice, t: Translate): string {
  const name = sessionDisplayName(session);
  const platform = platformLabel(session.platform, t);
  const detail = [platform, session.session_key].filter(Boolean).join(' · ');
  return name ? `${name}（${detail}）` : session.session_key;
}

function targetLabel(sessionKey: string, catalog: Record<string, Session>, t: Translate): string {
  const session = catalog[sessionKey];
  if (!session) return sessionKey;
  const name = sessionDisplayName(session);
  const platform = platformLabel(session.platform, t);
  if (name && platform) return `${name} · ${platform}`;
  return name || sessionKey;
}

function preferredSession(sessions: SessionChoice[]): SessionChoice | undefined {
  const sorted = [...sessions].sort((a, b) => Date.parse(b.updated_at || '') - Date.parse(a.updated_at || ''));
  return sorted.find(s => s.live || s.active) ?? sorted[0];
}

/* ── Cron Schedule Picker (dropdown + custom input) ── */
const CUSTOM_VALUE = '__custom__';
const CUSTOM_SESSION_VALUE = '__custom_session__';

function CronPicker({ value, onChange }: { value: string; onChange: (v: string) => void }) {
  const { t } = useTranslation();
  const isPreset = PRESETS.some(p => p.expr === value);
  const [custom, setCustom] = useState(!isPreset && !!value);

  const selectValue = custom ? CUSTOM_VALUE : value;

  const handleSelect = (v: string) => {
    if (v === CUSTOM_VALUE) {
      setCustom(true);
    } else {
      setCustom(false);
      onChange(v);
    }
  };

  return (
    <div className="space-y-2">
      <div className="relative">
        <select
          value={selectValue}
          onChange={e => handleSelect(e.target.value)}
          className={cn(
            'w-full appearance-none rounded-control px-3 py-2 pr-8 text-sm',
            'bg-surface text-ink ring-1 ring-hairline hover:ring-hairline-strong',
            'transition-[box-shadow,background-color] duration-base ease-ui-out',
            'focus:outline-none focus:ring-2 focus:ring-accent-text focus:ring-offset-2 focus:ring-offset-canvas',
          )}
        >
          <option value="" disabled>{t('cron.selectSchedule')}</option>
          {PRESETS.map(p => (
            <option key={p.expr} value={p.expr}>
              {describeCron(p.expr, t)} ({p.expr})
            </option>
          ))}
          <option value={CUSTOM_VALUE}>{t('cron.customExpression')}</option>
        </select>
        <ChevronDown size={14} className="pointer-events-none absolute right-2.5 top-1/2 -translate-y-1/2 text-ink-mute" />
      </div>
      {custom && (
        <Input
          placeholder="0 9 * * 1-5"
          value={value}
          onChange={e => onChange(e.target.value)}
          className="font-mono text-xs"
        />
      )}
    </div>
  );
}

/* ── Select dropdown ── */
function Select({ label, value, onChange, options, placeholder, hint }: {
  label?: string;
  value: string;
  onChange: (v: string) => void;
  options: { value: string; label: string }[];
  placeholder?: string;
  hint?: string;
}) {
  return (
    <div className="space-y-1.5">
      {label && <label className="block text-sm font-medium text-ink-soft">{label}</label>}
      <div className="relative">
        <select
          value={value}
          onChange={e => onChange(e.target.value)}
          className={cn(
            'w-full appearance-none rounded-control px-3 py-2 pr-8 text-sm',
            'bg-surface text-ink ring-1 ring-hairline hover:ring-hairline-strong',
            'transition-[box-shadow,background-color] duration-base ease-ui-out',
            'focus:outline-none focus:ring-2 focus:ring-accent-text focus:ring-offset-2 focus:ring-offset-canvas',
          )}
        >
          {placeholder && <option value="">{placeholder}</option>}
          {options.map(o => <option key={o.value} value={o.value}>{o.label}</option>)}
        </select>
        <ChevronDown size={14} className="pointer-events-none absolute right-2.5 top-1/2 -translate-y-1/2 text-ink-mute" />
      </div>
      {hint && <p className="text-xs text-ink-mute">{hint}</p>}
    </div>
  );
}

/* ── Toggle ── */
function Toggle({ checked, onChange, label }: { checked: boolean; onChange: (v: boolean) => void; label?: string }) {
  return (
    <label className="inline-flex items-center gap-2 cursor-pointer">
      <Switch
        size="sm"
        on={checked}
        label={label || 'Toggle'}
        onClick={() => onChange(!checked)}
      />
      {label && <span className="text-sm text-ink-soft">{label}</span>}
    </label>
  );
}

/* ── Job form type ── */
interface JobForm {
  project: string;
  session_key: string;
  cron_expr: string;
  prompt: string;
  exec: string;
  description: string;
  silent: boolean;
  enabled: boolean;
  mode: string;
  _type: 'prompt' | 'exec';
}

const emptyForm: JobForm = {
  project: '', session_key: '', cron_expr: '', prompt: '', exec: '',
  description: '', silent: false, enabled: true, mode: '', _type: 'prompt',
};

/* ── Main page ── */
/** embedded: shown as the lower half of the global tasks page (#2739), a section heading instead of the page title. */
export default function CronList({ embedded = false }: { embedded?: boolean } = {}) {
  const { t } = useTranslation();
  const [jobs, setJobs] = useState<CronJob[]>([]);
  const [projects, setProjects] = useState<ProjectSummary[]>([]);
  const [loading, setLoading] = useState(true);

  const [editJob, setEditJob] = useState<CronJob | null>(null);
  const [showForm, setShowForm] = useState(false);
  const [form, setForm] = useState<JobForm>({ ...emptyForm });
  const [saving, setSaving] = useState(false);
  const [triggeringId, setTriggeringId] = useState<string | null>(null);
  const [formSessions, setFormSessions] = useState<SessionChoice[]>([]);
  const [sessionManual, setSessionManual] = useState(false);
  const [sessionCatalog, setSessionCatalog] = useState<Record<string, Session>>({});
  const [formError, setFormError] = useState('');

  const isEdit = !!editJob;

  const projectOptions = useMemo(
    () => projects.map(p => ({ value: p.name, label: shownName(p) })),
    [projects],
  );

  useEffect(() => {
    if (!form.project) { setFormSessions([]); return; }
    let cancelled = false;
    listSessions(form.project).then(data => {
      if (cancelled) return;
      const sessions = (data.sessions || []).filter(s => s.session_key);
      const choices: SessionChoice[] = [...sessions];
      const known = new Set(choices.map(s => s.session_key));
      for (const target of data.proactive_targets || []) {
        if (!target.session_key || known.has(target.session_key)) continue;
        known.add(target.session_key);
        choices.push(target);
      }
      setFormSessions(choices);
      if (!isEdit) {
        setForm(current => {
          if (current.project !== form.project || current.session_key || sessionManual) return current;
          const preferred = preferredSession(choices);
          return preferred ? { ...current, session_key: preferred.session_key } : current;
        });
      }
    }).catch(() => { if (!cancelled) setFormSessions([]); });
    return () => { cancelled = true; };
  }, [form.project, isEdit, sessionManual]);

  const fetchData = useCallback(async () => {
    setLoading(true);
    try {
      const [cronData, projData] = await Promise.all([listCronJobs(), listProjects()]);
      const projectList = projData.projects || [];
      setJobs(cronData.jobs || []);
      setProjects(projectList);
      const sessionLists = await Promise.all(projectList.map(p => listSessions(p.name).catch(() => null)));
      const catalog: Record<string, Session> = {};
      for (const data of sessionLists) {
        for (const session of data?.sessions || []) {
          if (session.session_key) catalog[session.session_key] = session;
        }
      }
      setSessionCatalog(catalog);
    } finally {
      setLoading(false);
    }
  }, []);

  useEffect(() => {
    fetchData();
    const handler = () => fetchData();
    window.addEventListener('cc:refresh', handler);
    return () => window.removeEventListener('cc:refresh', handler);
  }, [fetchData]);

  const openAdd = () => {
    setEditJob(null);
    setForm({ ...emptyForm, project: projects.length === 1 ? projects[0].name : '' });
    setSessionManual(false);
    setFormError('');
    setShowForm(true);
  };

  const openEdit = (job: CronJob) => {
    setEditJob(job);
    setFormError('');
    setSessionManual(false);
    setForm({
      project: job.project,
      session_key: job.session_key,
      cron_expr: job.cron_expr,
      prompt: job.prompt,
      exec: job.exec,
      description: job.description,
      silent: !!job.silent,
      enabled: job.enabled,
      mode: job.mode || '',
      _type: job.exec ? 'exec' : 'prompt',
    });
    setShowForm(true);
  };

  // Required fields still empty, by their form labels. The submit button stays disabled while this
  // is non-empty so the user sees every gap at once instead of fixing them one click at a time.
  const missingFields = [
    !form.project && t('cron.role'),
    !form.cron_expr.trim() && t('cron.schedule'),
    !(form._type === 'prompt' ? form.prompt : form.exec).trim()
      && (form._type === 'prompt' ? t('cron.prompt') : t('cron.exec')),
    !form.session_key.trim() && t('cron.target'),
  ].filter((v): v is string => !!v);
  const missingText = missingFields.length > 0
    ? t('cron.missingRequired', {
      fields: missingFields.join(t('cron.missingSeparator')),
    })
    : '';

  const handleSave = async () => {
    const activePrompt = form._type === 'prompt' ? form.prompt : '';
    const activeExec   = form._type === 'exec'   ? form.exec   : '';
    // Check the two things the server rejects before calling it: an empty session_key is a 400
    // (core/cron.go validateCronJob) and an empty task is a 400 too. Showing it inside the modal
    // keeps the filled-in form instead of losing it behind a browser alert.
    const localError =
      !form.project ? t('cron.projectRequired')
      : !form.session_key.trim() ? t('cron.sessionKeyRequired')
      : !form.cron_expr.trim() ? t('cron.scheduleRequired')
      : !activePrompt.trim() && !activeExec.trim() ? t('cron.taskRequired')
      : '';
    if (localError) { setFormError(localError); return; }
    setFormError('');
    setSaving(true);
    try {
      if (isEdit && editJob) {
        const updates: Record<string, any> = {};
        if (form.cron_expr !== editJob.cron_expr) updates.cron_expr = form.cron_expr;
        if (form.description !== editJob.description) updates.description = form.description;
        if (activePrompt !== editJob.prompt) updates.prompt = activePrompt;
        if (activeExec !== editJob.exec) updates.exec = activeExec;
        if (form.project !== editJob.project) updates.project = form.project;
        // Trim like the create path: a pasted key with surrounding spaces saves fine but the
        // scheduler then looks up a platform named " qq" and the job only fails at run time.
        const sessionKey = form.session_key.trim();
        if (sessionKey !== editJob.session_key) updates.session_key = sessionKey;
        if (form.silent !== !!editJob.silent) updates.silent = form.silent;
        if (form.enabled !== editJob.enabled) updates.enabled = form.enabled;
        if ((form.mode || '') !== (editJob.mode || '')) updates.mode = form.mode;
        if (Object.keys(updates).length > 0) {
          await updateCronJob(editJob.id, updates);
        }
      } else {
        const body: any = { ...form, session_key: form.session_key.trim(), prompt: activePrompt, exec: activeExec };
        delete body._type;
        if (!body.prompt) delete body.prompt;
        if (!body.exec) delete body.exec;
        await createCronJob(body);
      }
      setShowForm(false);
      fetchData();
    } catch (e: any) {
      setFormError(e.message);
    } finally {
      setSaving(false);
    }
  };

  const handleDelete = async (id: string) => {
    if (!confirm(t('common.confirmDelete'))) return;
    await deleteCronJob(id);
    fetchData();
  };

  const handleToggleEnabled = async (job: CronJob) => {
    try {
      await updateCronJob(job.id, { enabled: !job.enabled });
      fetchData();
    } catch (e: any) {
      alert(e.message);
    }
  };

  const handleTrigger = async (job: CronJob) => {
    setTriggeringId(job.id);
    try {
      await triggerCronJob(job.id);
      alert(t('cron.triggerPending'));
      fetchData();
    } catch (e: any) {
      alert(e.message);
    } finally {
      setTriggeringId(null);
    }
  };

  const knownSessionKey = formSessions.some(s => s.session_key === form.session_key);
  const sessionSelectValue = sessionManual
    ? CUSTOM_SESSION_VALUE
    : form.session_key
      ? knownSessionKey ? form.session_key : CUSTOM_SESSION_VALUE
      : '';
  const showSessionInput = sessionManual || sessionSelectValue === CUSTOM_SESSION_VALUE || formSessions.length === 0;

  return (
    <div className={cn('animate-fade-in', embedded ? 'space-y-3' : 'space-y-5')}>
      {embedded ? (
        <div className="flex flex-wrap items-center justify-between gap-2">
          <div>
            <h2 className="flex items-center gap-2 text-[15px] font-semibold text-ink"><Clock size={16} className="text-accent-text" />{t('cron.title')}</h2>
            <p className="mt-0.5 text-xs text-ink-mute">{t('globalTasks.cronHint')}</p>
          </div>
          <Button size="sm" onClick={openAdd} className="transition-transform duration-base active:scale-[0.97]">
            <Plus size={14} /> {t('cron.add')}
          </Button>
        </div>
      ) : (
        <PageHeader
          icon={Clock}
          title={t('cron.title')}
          description={t('cron.pageDesc')}
          actions={
            <Button onClick={openAdd}>
              <Plus size={16} /> {t('cron.add')}
            </Button>
          }
        />
      )}

      {loading && jobs.length === 0 ? (
        <LoadingState label={t('common.loading')} />
      ) : jobs.length === 0 ? (
        <EmptyState message={t('cron.noJobs')} icon={Clock} />
      ) : (
        <div className="grid grid-cols-1 md:grid-cols-2 xl:grid-cols-3 gap-4">
          {jobs.map(job => (
            <div
              key={job.id}
              onClick={() => openEdit(job)}
              className={cn(
                'group relative cursor-pointer rounded-card bg-surface p-4 ring-1 ring-hairline transition-[box-shadow,transform,border-color,opacity] duration-state ease-ui-standard',
                job.enabled
                  ? 'hover:-translate-y-0.5 hover:ring-hairline-strong'
                  : 'opacity-75 hover:opacity-95 ring-1 ring-hairline',
              )}
            >
              {/* Header */}
              <div className="mb-2 flex items-start justify-between gap-3">
                <div className="flex min-w-0 items-center gap-2">
                  {job.prompt ? (
                    <MessageSquare size={14} className="shrink-0 text-accent-text" />
                  ) : (
                    <Terminal size={14} className="shrink-0 text-amber-600 dark:text-amber-400" />
                  )}
                  <span className="truncate text-sm font-medium text-ink">
                    {job.description || job.id}
                  </span>
                </div>

                {/* Action buttons stay visible: a state control hidden until hover is not discoverable. */}
                <div className="flex shrink-0 items-center gap-1" onClick={e => e.stopPropagation()}>
                  <button
                    onClick={() => handleTrigger(job)}
                    disabled={triggeringId === job.id}
                    className={cn(
                      'grid h-8 w-8 place-items-center rounded-control transition-colors duration-base',
                      'text-accent-text hover:bg-accent-wash disabled:cursor-wait disabled:opacity-50',
                    )}
                    title={t('cron.trigger')}
                    aria-label={t('cron.trigger')}
                  >
                    <Play size={14} />
                  </button>
                  <button
                    onClick={() => handleToggleEnabled(job)}
                    className={cn(
                      'inline-flex h-8 items-center gap-1 rounded-control px-2 text-[11px] font-medium transition-colors duration-base',
                      'text-ink-soft ring-1 ring-hairline hover:bg-surface-sunken hover:text-ink',
                    )}
                    title={job.enabled ? t('cron.disable') : t('cron.enable')}
                    aria-label={job.enabled ? t('cron.disable') : t('cron.enable')}
                  >
                    <Power size={12} />
                    {job.enabled ? t('cron.disable') : t('cron.enable')}
                  </button>
                  <button
                    onClick={() => handleDelete(job.id)}
                    className="grid h-8 w-8 place-items-center rounded-control text-red-500 transition-colors duration-base hover:bg-red-500/10 dark:text-red-400"
                    title={t('cron.delete')}
                    aria-label={t('cron.delete')}
                  >
                    <Trash2 size={14} />
                  </button>
                </div>
              </div>

              {/* Schedule badge + state badges */}
              <div className="mb-3 flex flex-wrap items-center gap-2">
                <span className="inline-flex items-center gap-1 rounded-control bg-accent-wash px-2 py-0.5 text-[11px] text-accent-text ring-1 ring-accent/20">
                  <Clock size={10} />
                  {describeCron(job.cron_expr, t)}
                </span>
                {job.system && <Badge variant="info" className="px-1.5 py-0 text-[10px]">{t('cron.system')}</Badge>}
                {/* State is always spelled out as a badge; the Power button beside the title is the action.
                    A green "停用" button alone read as "this job is disabled" (#3090 r-bug4). */}
                {job.enabled
                  ? <Badge variant="success" className="px-1.5 py-0 text-[10px]">{t('cron.enabled')}</Badge>
                  : <Badge variant="warning" className="px-1.5 py-0 text-[10px]">{t('cron.disabled')}</Badge>}
                {job.silent && <Badge variant="outline" className="px-1.5 py-0 text-[10px]">{t('cron.silent')}</Badge>}
                <Badge variant="default" className="px-1.5 py-0 text-[10px]">{modeLabel(job.mode, t)}</Badge>
              </div>

              {/* Info */}
              <div className="space-y-1 text-xs text-ink-soft">
                <div className="flex items-center gap-1.5">
                  <span className="w-14 shrink-0 font-medium text-ink-mute">{t('cron.role')}</span>
                  <span className="truncate">{shownNames(projects)(job.project)}</span>
                </div>
                <div className="flex items-center gap-1.5">
                  <span className="w-14 shrink-0 font-medium text-ink-mute">{t('cron.target')}</span>
                  <span className="truncate" title={job.session_key}>{targetLabel(job.session_key, sessionCatalog, t)}</span>
                </div>
                {job.prompt && (
                  <div className="flex items-start gap-1.5">
                    <span className="w-14 shrink-0 font-medium text-ink-mute">{t('cron.prompt')}</span>
                    <span className="line-clamp-2">{job.prompt}</span>
                  </div>
                )}
                {job.exec && (
                  <div className="flex items-start gap-1.5">
                    <span className="w-14 shrink-0 pt-0.5 font-medium text-ink-mute">{t('cron.exec')}</span>
                    <details className="min-w-0 flex-1" onClick={e => e.stopPropagation()}>
                      <summary className="cursor-pointer list-none text-[11px] font-medium text-accent-text hover:underline">
                        {t('cron.showCommand')}
                      </summary>
                      <code className="mt-1 block whitespace-pre-wrap break-all rounded-control bg-surface-sunken p-2 text-[11px] text-ink-soft ring-1 ring-hairline">
                        {job.exec}
                      </code>
                    </details>
                  </div>
                )}
                <div className="mt-1 space-y-1 border-t border-hairline pt-1">
                  <div className="flex items-center gap-1.5">
                    <span className="w-14 shrink-0 font-medium text-ink-mute">{t('cron.lastRun')}</span>
                    <span>{isZeroTime(job.last_run) ? t('cron.neverRun') : formatTime(job.last_run)}</span>
                  </div>
                  <div className="flex items-center gap-1.5">
                    <span className="w-14 shrink-0 font-medium text-ink-mute">{t('cron.nextRun')}</span>
                    <span>
                      {!job.enabled
                        ? t('cron.nextRunDisabled')
                        : job.next_run ? formatTime(job.next_run) : t('cron.nextRunUnknown')}
                    </span>
                  </div>
                </div>
              </div>

              {job.last_error && (
                <p className="text-[11px] text-red-500 mt-2 line-clamp-1">{job.last_error}</p>
              )}
            </div>
          ))}
        </div>
      )}

      {/* Add / Edit modal */}
      <Modal
        open={showForm}
        onClose={() => setShowForm(false)}
        title={isEdit ? t('cron.editJob') : t('cron.add')}
        className="max-w-xl"
      >
        <div className="space-y-4">
          <Select
            label={t('cron.role')}
            value={form.project}
            onChange={v => {
              if (v === form.project) return;
              setSessionManual(false);
              setForm({ ...form, project: v, session_key: '' });
            }}
            options={projectOptions}
            placeholder={t('cron.selectProject')}
            hint={t('cron.projectHint')}
          />

          <div>
            <label className="mb-1.5 block text-sm font-medium text-ink-soft">
              {t('cron.schedule')}
            </label>
            <CronPicker value={form.cron_expr} onChange={v => setForm({ ...form, cron_expr: v })} />
          </div>

          <Input
            label={t('cron.description')}
            value={form.description}
            onChange={e => setForm({ ...form, description: e.target.value })}
            placeholder={t('cron.descPlaceholder')}
          />

          {/* Task type: prompt or exec, mutually exclusive */}
          <div>
            <label className="mb-1.5 block text-sm font-medium text-ink-soft">
              {t('cron.taskType')}
            </label>
            <div className="flex gap-2">
              <button
                type="button"
                onClick={() => setForm({ ...form, _type: 'prompt' as const })}
                className={cn(
                  'flex-1 flex items-center justify-center gap-1.5 py-2 rounded-lg text-sm font-medium transition-all',
                  form._type === 'prompt'
                    ? 'bg-accent/15 text-accent ring-1 ring-accent/30'
                    : 'bg-surface-sunken text-ink-soft hover:bg-accent-wash hover:text-ink',
                )}
              >
                <MessageSquare size={14} /> {t('cron.prompt')}
              </button>
              <button
                type="button"
                onClick={() => setForm({ ...form, _type: 'exec' as const })}
                className={cn(
                  'flex-1 flex items-center justify-center gap-1.5 py-2 rounded-lg text-sm font-medium transition-all',
                  form._type === 'exec'
                    ? 'bg-amber-500/15 text-amber-600 dark:text-amber-400 ring-1 ring-amber-500/30'
                    : 'bg-surface-sunken text-ink-soft hover:bg-accent-wash hover:text-ink',
                )}
              >
                <Terminal size={14} /> {t('cron.exec')}
              </button>
            </div>
          </div>

          {form._type === 'prompt' ? (
            <Textarea
              label={t('cron.prompt')}
              value={form.prompt}
              onChange={e => setForm({ ...form, prompt: e.target.value })}
              rows={3}
              placeholder={t('cron.promptPlaceholder')}
            />
          ) : (
            <Input
              label={t('cron.exec')}
              value={form.exec}
              onChange={e => setForm({ ...form, exec: e.target.value })}
              placeholder="npm run report"
            />
          )}

          {/* Existing chats are pickable; a custom key stays available because a brand-new chat has
              no stored session yet (the picker-only version made those jobs impossible). */}
          <div className="space-y-1.5">
            <label className="block text-sm font-medium text-ink-soft">{t('cron.target')}</label>
            <div className="relative">
              <select
                data-testid="cron-session-select"
                value={sessionSelectValue}
                onChange={e => {
                  const value = e.target.value;
                  const manual = value === CUSTOM_SESSION_VALUE;
                  setSessionManual(manual);
                  setForm({
                    ...form,
                    session_key: manual
                      ? knownSessionKey ? '' : form.session_key
                      : value,
                  });
                }}
                className={cn(
                  'w-full appearance-none rounded-control px-3 py-2 pr-8 text-sm',
                  'bg-surface text-ink ring-1 ring-hairline hover:ring-hairline-strong',
                  'transition-[box-shadow,background-color] duration-base ease-ui-out',
                  'focus:outline-none focus:ring-2 focus:ring-accent-text focus:ring-offset-2 focus:ring-offset-canvas',
                )}
              >
                <option value="" disabled>
                  {formSessions.length > 0 ? t('cron.selectTarget') : t('cron.noKnownSessions')}
                </option>
                {formSessions.map(session => (
                  <option key={session.session_key} value={session.session_key}>
                    {sessionOptionLabel(session, t)}
                  </option>
                ))}
                <option value={CUSTOM_SESSION_VALUE}>{t('cron.customSessionKey')}</option>
              </select>
              <ChevronDown size={14} className="pointer-events-none absolute right-2.5 top-1/2 -translate-y-1/2 text-ink-mute" />
            </div>
            {showSessionInput && (
              <Input
                data-testid="cron-session-input"
                value={form.session_key}
                onChange={e => setForm({ ...form, session_key: e.target.value })}
                placeholder={t('cron.selectSessionKey')}
                autoComplete="off"
                className="font-mono"
              />
            )}
            <p className="text-xs text-ink-mute">{t('cron.sessionKeyHint')}</p>
          </div>

          <Select
            label={t('cron.mode')}
            value={form.mode}
            onChange={v => setForm({ ...form, mode: v })}
            options={MODE_OPTIONS.map(m => ({ value: m, label: modeLabel(m, t) }))}
            placeholder={t('cron.modeDefault')}
            hint={t('cron.modeHint')}
          />

          <div>
            <div className="flex items-center gap-6 pt-1">
              <Toggle checked={form.enabled} onChange={v => setForm({ ...form, enabled: v })} label={t('cron.enabled')} />
              <Toggle checked={form.silent} onChange={v => setForm({ ...form, silent: v })} label={t('cron.silent')} />
            </div>
            <p className="mt-1.5 text-xs text-ink-mute">{t('cron.silentHint')}</p>
          </div>

          {formError && (
            <p role="alert" className="rounded-control bg-red-50 px-3 py-2 text-sm text-red-600 dark:bg-red-900/20 dark:text-red-400">
              {formError}
            </p>
          )}

          {!formError && missingText && (
            <p data-testid="cron-missing" className="text-xs text-ink-mute">{missingText}</p>
          )}

          <div className="flex justify-end gap-2 border-t border-hairline pt-3">
            <Button variant="secondary" onClick={() => setShowForm(false)}>{t('common.cancel')}</Button>
            <Button onClick={handleSave} loading={saving} disabled={missingFields.length > 0}>
              {isEdit ? t('common.save') : t('cron.add')}
            </Button>
          </div>
        </div>
      </Modal>
    </div>
  );
}
