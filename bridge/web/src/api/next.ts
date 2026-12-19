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

export const listNextJobs = (project: string) => api.get<{ rows: NextJob[] }>('/next', { project });

export const reviewNextJob = ({ project, id, revision }: NextJob, status: Verdict, text: string) =>
  api.post<{ reply: string }>('/next/verdict', { project, id, revision, status, text });
