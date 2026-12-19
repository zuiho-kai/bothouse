import { useEffect, useRef, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { ClipboardCheck, RefreshCw } from 'lucide-react';
import { ApiError } from '@/api/client';
import { listNextJobs, reviewNextJob, type NextJob, type Verdict } from '@/api/next';
import { listProjects, shownName, type ProjectSummary } from '@/api/projects';
import { getStatus } from '@/api/status';
import { Badge, Button, Modal, Textarea } from '@/components/ui';
import { usePageRefresh } from '@/lib/usePageRefresh';
import { cn } from '@/lib/utils';

const pending = (job: NextJob) => job.kind === 'model' && job.status === 'done' && !job.verdict;
const priority = (job: NextJob) => pending(job) ? 0 : job.kind === 'model' ? 1 : 2;
const version = (job: NextJob) => job.id + '/' + job.revision;

function State({ job }: { job: NextJob }) {
  const { t } = useTranslation();
  const state = job.verdict?.status ?? (pending(job) ? 'pending' : job.status);
  const tone = state === 'accepted' ? 'success' : state === 'pending' ? 'info' :
    state === 'failed' || state === 'rejected' ? 'danger' : 'default';
  return <Badge variant={tone}>{t(`nextReview.${state}`)}</Badge>;
}

function Detail({ job, reload }: { job: NextJob; reload: () => void }) {
  const { t } = useTranslation();
  const [note, setNote] = useState('');
  const [busy, setBusy] = useState(false);
  const [message, setMessage] = useState('');
  const [locked, setLocked] = useState(false);

  async function decide(status: Verdict) {
    setBusy(true);
    setMessage('');
    try {
      await reviewNextJob(job, status, note.trim());
      setLocked(true);
      setMessage('common.saved');
      reload();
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
    <article className="min-w-0 space-y-4 text-sm leading-relaxed [overflow-wrap:anywhere]">
      <div className="flex flex-wrap items-center gap-2 text-xs text-ink-soft">
        <State job={job} />
        <span>#{job.id.slice(0, 8)} · v{job.revision}</span>
        <span>{job.agent}</span>
        <time>{new Date(job.updatedAt).toLocaleString()}</time>
      </div>
      {job.kind === 'model' ? <>
        <div>
          <h3 className="mb-1 text-xs font-medium text-ink-soft">{t('nextReview.request')}</h3>
          <p className="whitespace-pre-wrap">{job.input || job.title}</p>
        </div>
        {job.result && <div className="rounded-control bg-surface-sunken p-3">
          <h3 className="mb-1 text-xs font-medium text-ink-soft">{t('nextReview.result')}</h3>
          <p className="whitespace-pre-wrap">{job.result}</p>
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
      </div> : pending(job) && !locked && <>
        <Textarea label={t('nextReview.note')} aria-label={t('nextReview.note')} placeholder={t('nextReview.hint')}
          rows={3} maxLength={2000} value={note} onChange={e => setNote(e.target.value)} disabled={busy} />
        <div className="flex flex-wrap gap-2">
          <Button disabled={!note.trim() || busy} onClick={() => decide('accepted')}>{t('nextReview.accept')}</Button>
          <Button variant="secondary" disabled={!note.trim() || busy} onClick={() => decide('rejected')}>{t('nextReview.reject')}</Button>
        </div>
      </>}
      {message && <p role="status">{t(message)}</p>}
    </article>
  );
}

function ProjectJobs({ project }: { project: string }) {
  const { t } = useTranslation();
  const [rows, setRows] = useState<NextJob[]>();
  const [failed, setFailed] = useState(false);
  const [selected, setSelected] = useState('');
  const request = useRef(0);
  async function load() {
    const seq = ++request.current;
    try {
      const data = await listNextJobs(project);
      if (seq !== request.current) return;
      const ordered = data.rows.filter(job => job.project === project).sort((a, b) => priority(a) - priority(b));
      setRows(ordered);
      setSelected(previous => previous || (ordered.length ? version(ordered[0]) : ''));
      setFailed(false);
    } catch {
      if (seq === request.current) setFailed(true);
    }
  }
  usePageRefresh(load, 15_000);
  // Keep a draft pinned to the revision the reviewer read, even when a new result arrives.
  const current = rows?.find(job => version(job) === selected);
  return <>
    <div className="mb-3 flex items-center justify-between text-xs text-ink-soft">
      <span>{t('nextReview.recent')}</span>
      <Button variant="ghost" size="sm" onClick={load}><RefreshCw size={14} />{t('common.refresh')}</Button>
    </div>
    {failed && <p role="alert">{t('nextReview.loadError')}</p>}
    {!rows ? !failed && <p role="status">{t('common.loading')}</p> :
      !rows.length ? <p>{t('nextReview.empty')}</p> :
        <div className="grid gap-5 sm:grid-cols-[minmax(0,2fr)_minmax(0,3fr)]">
          <div className="max-h-[22vh] space-y-1 overflow-y-auto rounded-control bg-surface-sunken p-1 sm:max-h-[60vh]">
            {rows.map(job => (
              <button key={version(job)} type="button" aria-pressed={job === current}
                onClick={() => setSelected(version(job))}
                className={cn('block w-full rounded-control px-3 py-2 text-left focus-visible:outline-accent-text',
                  job === current ? 'bg-surface shadow-ui-1' : 'hover:bg-surface/60')}>
                <span className="block truncate text-sm font-medium">{job.kind === 'model' ? job.title : t(`nextReview.${job.kind}`)}</span>
                <span className="mt-1 flex flex-wrap items-center gap-2 text-xs text-ink-mute">
                  <State job={job} /> #{job.id.slice(0, 8)} · v{job.revision}
                </span>
              </button>
            ))}
          </div>
          {current ? <Detail key={selected} job={current} reload={load} /> : <p role="status">{t('nextReview.stale')}</p>}
        </div>}
  </>;
}

function Projects() {
  const { t } = useTranslation();
  const [projects, setProjects] = useState<ProjectSummary[]>();
  const [project, setProject] = useState('');
  const [failed, setFailed] = useState(false);
  useEffect(() => {
    listProjects().then(data => {
      const ordered = [...data.projects].sort((a, b) => a.name.localeCompare(b.name));
      setProjects(ordered);
      setProject(ordered[0]?.name ?? '');
    }).catch(() => setFailed(true));
  }, []);
  if (failed) return <p role="alert">{t('nextReview.loadError')}</p>;
  if (!projects) return <p role="status">{t('common.loading')}</p>;
  if (!project) return <p>{t('common.noData')}</p>;
  return <>
    <label className="flex items-center gap-3 text-sm font-medium">
      {t('nextReview.project')}
      <select className="h-9 min-w-0 rounded-control bg-surface-sunken px-2 text-sm text-ink ring-1 ring-hairline"
        value={project} onChange={e => setProject(e.target.value)}>
        {projects.map(p => <option key={p.name} value={p.name}>
          {shownName(p)}{shownName(p) !== p.name && ' · ' + p.name}
        </option>)}
      </select>
    </label>
    <ProjectJobs key={project} project={project} />
  </>;
}

export default function NextReview() {
  const { t } = useTranslation();
  const [ready, setReady] = useState(false);
  const [open, setOpen] = useState(false);
  useEffect(() => {
    getStatus().then(data => setReady(data.next_ready === true)).catch(() => setReady(false));
  }, []);
  if (!ready) return null;
  return <>
    <Button data-testid="next-review" onClick={() => setOpen(true)}>
      <ClipboardCheck size={16} />{t('nextReview.title')}
    </Button>
    {open && <Modal open title={t('nextReview.title')} onClose={() => setOpen(false)} className="!max-w-4xl max-h-[90vh] overflow-y-auto">
      <Projects />
    </Modal>}
  </>;
}
