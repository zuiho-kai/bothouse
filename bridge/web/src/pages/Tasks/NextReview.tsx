import { useEffect, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { ChevronLeft, ChevronRight, ClipboardCheck } from 'lucide-react';
import { ApiError } from '@/api/client';
import { listNextJobs, listNextRevisions, reviewNextJob, type NextFilter, type NextJob, type NextPage, type Verdict } from '@/api/next';
import { listProjects, shownName, type ProjectSummary } from '@/api/projects';
import { getStatus } from '@/api/status';
import { Badge, Button, Textarea } from '@/components/ui';
import { usePageRefresh } from '@/lib/usePageRefresh';
import { cn } from '@/lib/utils';

const pending = (job: NextJob) => job.kind === 'model' && job.status === 'done' && !job.verdict;
const priority = (job: NextJob) => pending(job) ? 0 : job.status === 'running' || job.status === 'queued' ? 1 : job.kind === 'model' ? 2 : 3;
const version = (job: NextJob) => job.id + '/' + job.revision;

function State({ job, archived }: { job: NextJob; archived?: boolean }) {
  const { t } = useTranslation();
  const state = job.verdict?.status ?? (archived ? 'archived' : pending(job) ? 'pending' : job.status);
  const tone = state === 'accepted' ? 'success' : state === 'pending' ? 'info' :
    state === 'failed' || state === 'rejected' ? 'danger' : 'default';
  return <Badge variant={tone}>{t(`nextReview.${state}`)}</Badge>;
}

function Detail({ current, reload }: { current: NextJob; reload: (saved?: Verdict) => void }) {
  const { t } = useTranslation();
  const [note, setNote] = useState('');
  const [busy, setBusy] = useState(false);
  const [message, setMessage] = useState('');
  const [locked, setLocked] = useState(false);
  const [history, setHistory] = useState<NextJob[]>();
  const [previous, setPrevious] = useState<NextJob>();
  const [historyError, setHistoryError] = useState(false);
  const job = previous ?? current;

  async function selectRevision(revision: number) {
    setHistoryError(false);
    if (revision === current.revision) {
      setPrevious(undefined);
      return;
    }
    setBusy(true);
    try {
      const versions = history ?? (await listNextRevisions(current)).rows;
      const row = versions.find(r => r.project === current.project && r.id === current.id && r.revision === revision);
      if (!row) throw new Error();
      setHistory(versions);
      setPrevious(row);
    } catch {
      setHistoryError(true);
    } finally {
      setBusy(false);
    }
  }

  async function decide(status: Verdict) {
    setBusy(true);
    setMessage('');
    try {
      await reviewNextJob(current, status, note.trim());
      setLocked(true);
      reload(status);
    } catch (e) {
      if (e instanceof ApiError && e.status === 409) {
        setLocked(true);
        setMessage('nextReview.stale');
        reload();
      } else {
        setMessage('nextReview.saveError');
      }
    } finally {
      setBusy(false);
    }
  }

  return (
    <article className="min-w-0 space-y-3 text-sm leading-relaxed [overflow-wrap:anywhere]">
      <div className="flex flex-wrap items-center gap-2 text-xs text-ink-soft">
        <State job={job} archived={!!previous} />
        <span>#{job.id.slice(0, 8)} · v{job.revision}</span>
        <span>{job.agent}</span>
        <time>{new Date(job.updatedAt).toLocaleString()}</time>
        {current.kind === 'model' && current.revision > 1 && <label className="flex items-center gap-2 sm:ml-auto">
          {t('nextReview.history')}
          <select className="h-8 rounded-control bg-surface-sunken px-2 text-ink" disabled={busy}
            data-testid="next-revision" value={job.revision} onChange={e => selectRevision(Number(e.target.value))}>
            {Array.from({ length: current.revision }, (_, i) =>
              <option key={i} value={current.revision - i}>v{current.revision - i}{i === 0 && ' · ' + t('nextReview.current')}</option>)}
          </select>
        </label>}
      </div>
      {historyError && <p role="alert">{t('nextReview.loadError')}</p>}
      {job.kind === 'model' ? <>
        <div>
          <h3 className="mb-1 text-xs font-medium text-ink-soft">{t('nextReview.request')}</h3>
          <p className="max-h-40 overflow-auto whitespace-pre-wrap">{job.input || job.title}</p>
        </div>
        {job.result && <div className="rounded-control bg-surface-sunken p-3">
          <h3 className="mb-1 text-xs font-medium text-ink-soft">{t('nextReview.result')}</h3>
          <p className="max-h-64 overflow-auto whitespace-pre-wrap">{job.result}</p>
        </div>}
      </> : <p>{t('nextReview.metadata')}</p>}
      {job.reason && <p className="text-ink-soft">{job.reason}</p>}
      <p className="text-xs tabular-nums text-ink-mute">
        {job.usage ? t('nextReview.usage', {
          input: job.usage.input ?? '—', output: job.usage.output ?? '—', cached: job.usage.cached ?? 0, written: job.usage.written ?? 0,
        }) : t('nextReview.noUsage')}
      </p>
      {job.verdict ? <div>
        <h3 className="mb-1 text-xs font-medium text-ink-soft">{t('nextReview.note')} · {new Date(job.verdict.at).toLocaleString()}</h3>
        <p className="whitespace-pre-wrap">{job.verdict.note}</p>
      </div> : !previous && pending(job) && !locked && <>
        <Textarea label={t('nextReview.note')} aria-label={t('nextReview.note')} placeholder={t('nextReview.hint')}
          rows={3} maxLength={2000} value={note} onChange={e => setNote(e.target.value)} disabled={busy} />
        <div className="flex flex-wrap gap-2">
          <Button disabled={!note.trim() || busy} onClick={() => decide('accepted')}>{t('nextReview.accept')}</Button>
          <Button variant="secondary" disabled={!note.trim() || busy} onClick={() => decide('rejected')}>{t('nextReview.reject')}</Button>
        </div>
      </>}
      {!previous && message && <p role="status">{t(message)}</p>}
    </article>
  );
}

const filters: NextFilter[] = ['recent', 'pending', 'active'];
const pageSize = 40;

interface View { filter: NextFilter; offset: number }

function ProjectJobs({ project, view, change }: {
  project: string; view: View; change: (view: View) => void;
}) {
  const { t } = useTranslation();
  const { filter, offset } = view;
  const [page, setPage] = useState<NextPage>();
  const [failed, setFailed] = useState(false);
  const [selected, setSelected] = useState('');
  const [saved, setSaved] = useState('');
  const request = useRef(0);

  async function load(verdict?: Verdict) {
    const seq = ++request.current;
    try {
      const data = await listNextJobs(project, filter, offset);
      if (seq !== request.current) return;
      const rows = data.rows.filter(job => job.project === project);
      if (filter === 'recent') rows.sort((a, b) => priority(a) - priority(b));
      setPage({ rows, stats: data.stats });
      // Saving can push this row out of either the pending queue or the bounded recent list.
      // Do not move a different selection or carry a draft into another revision.
      const reviewed = verdict && !rows.some(job => version(job) === selected);
      setSelected(previous => previous && !(reviewed && previous === selected) ? previous : rows.length ? version(rows[0]) : '');
      setFailed(false);
    } catch {
      if (seq === request.current) setFailed(true);
    }
  }
  usePageRefresh(load, 15_000);
  const current = page?.rows.find(job => version(job) === selected);
  const counts = page && { active: page.stats.running + page.stats.queued, pending: page.stats.pending };
  const total = filter === 'recent' ? 0 : counts?.[filter] ?? 0;
  return <>
    <div className="flex flex-wrap items-center justify-between gap-2 border-b border-hairline pb-3">
      <div className="flex flex-wrap gap-1">
        {filters.map(key => <button key={key} type="button" aria-current={filter === key ? 'page' : undefined}
          data-testid={'next-' + key}
          className={cn('inline-flex h-8 items-center gap-2 rounded-control px-2.5 text-sm focus-visible:outline-accent-text',
            filter === key ? 'bg-accent-wash font-medium text-accent-text' : 'text-ink-soft hover:bg-surface-sunken')}
          onClick={() => change({ filter: key, offset: 0 })}>
          {t('nextReview.' + key)}
          {key !== 'recent' && <span className="text-xs tabular-nums">{counts?.[key] ?? '—'}</span>}
        </button>)}
      </div>
      {(total > pageSize || offset > 0) && <div className="flex items-center gap-1 text-xs tabular-nums text-ink-soft">
        <Button size="sm" variant="ghost" aria-label={t('nextReview.prevPage')} disabled={!offset}
          onClick={() => change({ filter, offset: offset - pageSize })}><ChevronLeft size={16} /></Button>
        {page?.rows.length ? (offset + 1) + '–' + (offset + page.rows.length) : '0'} / {total}
        <Button size="sm" variant="ghost" aria-label={t('nextReview.nextPage')} disabled={offset + pageSize >= total}
          onClick={() => change({ filter, offset: offset + pageSize })}><ChevronRight size={16} /></Button>
      </div>}
    </div>
    {saved && <p role="status" className="text-sm text-ink-soft">{saved}</p>}
    {failed && <p role="alert">{t('nextReview.loadError')}</p>}
    {!page ? !failed && <p role="status">{t('common.loading')}</p> :
      !page.rows.length ? <p className="text-sm text-ink-soft">{t(filter === 'recent' ? 'nextReview.empty' : 'globalTasks.noMatch')}</p> :
        <div className="grid gap-4 sm:grid-cols-[minmax(0,2fr)_minmax(0,3fr)]">
          <div className="max-h-[22vh] space-y-1 overflow-y-auto rounded-control bg-surface-sunken p-1 sm:max-h-[min(50vh,26rem)]">
            {page.rows.map(job => (
              <button key={version(job)} type="button" aria-pressed={job === current}
                onClick={() => { setSelected(version(job)); setSaved(''); }}
                className={cn('block w-full rounded-control px-3 py-2 text-left focus-visible:outline-accent-text',
                  job === current ? 'bg-surface shadow-ui-1' : 'hover:bg-surface/60')}>
                <span className="block truncate text-sm font-medium">{job.kind === 'model' ? job.title : t(`nextReview.${job.kind}`)}</span>
                <span className="mt-1 flex flex-wrap items-center gap-2 text-xs text-ink-mute">
                  <State job={job} /> #{job.id.slice(0, 8)} · v{job.revision}
                </span>
              </button>
            ))}
          </div>
          {current ? <Detail key={selected} current={current} reload={verdict => {
            if (verdict) setSaved('#' + current.id.slice(0, 8) + ' · v' + current.revision + ' · ' + t('nextReview.' + verdict));
            void load(verdict);
          }} /> : <p role="status">{t('nextReview.stale')}</p>}
        </div>}
  </>;
}

function Projects() {
  const { t } = useTranslation();
  const [projects, setProjects] = useState<ProjectSummary[]>();
  const [project, setProject] = useState('');
  const [failed, setFailed] = useState(false);
  const [view, setView] = useState<View>({ filter: 'recent', offset: 0 });
  useEffect(() => {
    listProjects().then(data => {
      const ordered = [...data.projects].sort((a, b) => a.name.localeCompare(b.name));
      setProjects(ordered);
      setProject(ordered[0]?.name ?? '');
    }).catch(() => setFailed(true));
  }, []);
  return <>
    <div className="flex flex-wrap items-center justify-between gap-3">
      <h2 id="next-workspace-title" className="flex items-center gap-2 text-[15px] font-semibold text-ink">
        <ClipboardCheck size={16} className="text-accent-text" />{t('nextReview.title')}
      </h2>
      {project && <label className="flex min-w-0 items-center gap-3 text-sm font-medium">
        <span className="shrink-0">{t('nextReview.project')}</span>
        <select className="h-9 min-w-0 max-w-[48vw] rounded-control bg-surface-sunken px-2 text-sm text-ink ring-1 ring-hairline"
          value={project} onChange={e => { setProject(e.target.value); setView({ filter: 'recent', offset: 0 }); }}>
          {projects?.map(p => <option key={p.name} value={p.name}>
            {shownName(p)}{shownName(p) !== p.name && ' · ' + p.name}
          </option>)}
        </select>
      </label>}
    </div>
    {failed ? <p role="alert">{t('nextReview.loadError')}</p> :
      !projects ? <p role="status">{t('common.loading')}</p> :
      !project ? <p>{t('common.noData')}</p> :
        <ProjectJobs key={JSON.stringify([project, view.filter, view.offset])} project={project} view={view} change={setView} />}
  </>;
}

export default function NextReview() {
  const [ready, setReady] = useState(false);
  useEffect(() => {
    getStatus().then(data => setReady(data.next_ready === true)).catch(() => setReady(false));
  }, []);
  if (!ready) return null;
  return <section aria-labelledby="next-workspace-title" data-testid="next-workspace"
    className="space-y-3 rounded-card bg-surface p-4 shadow-ui-1 sm:p-5">
    <Projects />
  </section>;
}
