import api from './client';

export type Verdict = 'accepted' | 'rejected';

export interface NextJob {
  project: string;
  id: string;
  revision: number;
  kind: 'model' | 'chat' | 'cron' | 'shell';
  title: string;
  agent: string;
  status: 'queued' | 'running' | 'done' | 'failed' | 'cancelled' | 'interrupted';
  updatedAt: number;
  input?: string;
  result?: string;
  reason?: string;
  usage?: { input?: number; output?: number; cached?: number; written?: number };
  verdict?: { status: Verdict; note: string; at: number };
}

export type NextFilter = 'recent' | 'pending' | 'active';
export interface NextPage {
  rows: NextJob[];
  stats: { total: number; pending: number; running: number; queued: number };
}

export const listNextJobs = (project: string, filter: NextFilter, offset: number) =>
  api.get<NextPage>('/next', filter === 'recent' ? { project } : { project, kind: filter, offset: String(offset) });

export const listNextRevisions = ({ project, id }: NextJob) =>
  api.get<{ rows: NextJob[] }>('/next/revisions', { project, id });

export const reviewNextJob = ({ project, id, revision }: NextJob, status: Verdict, text: string) =>
  api.post<{ reply: string }>('/next/verdict', { project, id, revision, status, text });
