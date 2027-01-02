import api from './client';

export interface WikiPendingProposal {
  id: string;
  page: string;
  source: string;
  summary: string;
  status: 'pending' | 'approved' | 'rejected';
  base_sha256: string;
  proposed_content: string;
  diff_preview: string;
  created_at: string;
  decided_at?: string;
  decision_note?: string;
}

export interface WikiForgetMatch {
  page: string;
  line_number: number;
  end_line: number;
  line: string;
  block: string;
}

export interface WikiForgetSkip {
  page: string;
  line_number: number;
  line: string;
  reason: string;
}

export interface WikiForgetResult {
  session_id: string;
  dry_run: boolean;
  applied: boolean;
  affected_files: string[];
  matched_entries: WikiForgetMatch[];
  protected_skips: WikiForgetSkip[];
  removed_lines: number;
}

export const listMemoryPending = (params?: { status?: string; wiki_dir?: string }) => {
  const q: Record<string, string> = {};
  if (params?.status) q.status = params.status;
  if (params?.wiki_dir) q.wiki_dir = params.wiki_dir;
  return api.get<{ wiki_dir: string; items: WikiPendingProposal[] }>('/memory/pending', q);
};

export const approveMemoryPending = (id: string, note = '', wikiDir?: string) =>
  api.post<WikiPendingProposal>('/memory/pending/approve', {
    id,
    ...(note ? { note } : {}),
    ...(wikiDir ? { wiki_dir: wikiDir } : {}),
  });

export const rejectMemoryPending = (id: string, note = '', wikiDir?: string) =>
  api.post<WikiPendingProposal>('/memory/pending/reject', {
    id,
    ...(note ? { note } : {}),
    ...(wikiDir ? { wiki_dir: wikiDir } : {}),
  });

export const previewMemoryForget = (sessionId: string, wikiDir?: string) =>
  api.post<WikiForgetResult>('/memory/forget/preview', {
    session_id: sessionId,
    ...(wikiDir ? { wiki_dir: wikiDir } : {}),
  });

export const applyMemoryForget = (sessionId: string, wikiDir?: string) =>
  api.post<WikiForgetResult>('/memory/forget/apply', {
    session_id: sessionId,
    confirm: true,
    ...(wikiDir ? { wiki_dir: wikiDir } : {}),
  });
