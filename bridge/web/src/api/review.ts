import { api } from './client';

export interface ReviewDiffLine {
  type: 'hunk' | 'context' | 'add' | 'del';
  old_line?: number;
  new_line?: number;
  content: string;
}

export interface ReviewDiffFile {
  path: string;
  status: 'modified' | 'added' | 'deleted';
  additions: number;
  deletions: number;
  lines: ReviewDiffLine[];
}

export interface ReviewNote {
  id: string;
  file: string;
  line: number;
  side: 'add' | 'del' | 'context';
  snippet?: string;
  body: string;
  author?: string;
  status: 'pinned' | 'resolved';
  created_at: string;
  updated_at: string;
}

export interface ReviewCheckGate {
  key: 'cross_model_review' | 'test_run' | 'unresolved_notes' | 'diff_size' | string;
  label: string;
  status: 'pass' | 'warn' | 'fail' | 'pending';
  blocker: boolean;
  summary: string;
  detail?: string;
}

export interface ReviewChecksRecord {
  author_model?: string;
  reviewer_model?: string;
  review_verdict?: string;
  review_summary?: string;
  test_status?: string;
  test_command?: string;
  test_summary?: string;
  max_lines_blocker?: number;
  updated_at?: string;
}

export interface ReviewChecksResult {
  ready_to_merge: boolean;
  blockers: string[];
  gates: ReviewCheckGate[];
  record: ReviewChecksRecord;
  files_changed: number;
  additions: number;
  deletions: number;
}

export interface GitCheckpoint {
  ref: string;
  commit: string;
  base_commit?: string;
  session_key?: string;
  project?: string;
  turn_id?: string;
  label?: string;
  created_at: string;
  files_count: number;
}

export interface ReviewDispatchPacket {
  id: string;
  project: string;
  target_role: string;
  target_model: string;
  notes: ReviewNote[];
  prompt: string;
  sent_at: string;
}

export interface ReviewDiffPayload {
  project: string;
  repo_dir: string;
  branch: string;
  head: string;
  files: ReviewDiffFile[];
  additions: number;
  deletions: number;
  notes: ReviewNote[];
  checks: ReviewChecksResult;
  checkpoints: GitCheckpoint[];
  dispatches?: ReviewDispatchPacket[];
}

export interface ReviewEscapeResult {
  editor: string;
  ide_uri: string;
  path: string;
  terminal_route: string;
  terminal_cmd: string;
}

export function getReviewDiff(params?: { project?: string; repo?: string; base?: string; session?: string }) {
  const query: Record<string, string> = {};
  if (params?.project) query.project = params.project;
  if (params?.repo) query.repo = params.repo;
  if (params?.base) query.base = params.base;
  if (params?.session) query.session = params.session;
  return api.get<ReviewDiffPayload>('/review/diff', query);
}

export function createReviewNote(body: {
  project?: string;
  repo?: string;
  file: string;
  line: number;
  side?: 'add' | 'del' | 'context';
  snippet?: string;
  body: string;
  author?: string;
}) {
  return api.post<ReviewNote>('/review/notes', body);
}

export function updateReviewNote(body: {
  project?: string;
  repo?: string;
  id: string;
  body?: string;
  status?: 'pinned' | 'resolved';
}) {
  return api.patch<ReviewNote>('/review/notes', body);
}

export function deleteReviewNote(id: string, project?: string) {
  const params: Record<string, string> = { id };
  if (project) params.project = project;
  return api.request<{ deleted: string }>('DELETE', '/review/notes', undefined, params);
}

export function sendReviewNotesBatch(body: {
  project?: string;
  repo?: string;
  note_ids?: string[];
  target_role: string;
  target_model?: string;
}) {
  return api.post<ReviewDispatchPacket>('/review/notes/send', body);
}

export function updateReviewChecks(body: {
  project?: string;
  repo?: string;
  author_model?: string;
  reviewer_model?: string;
  review_verdict?: string;
  review_summary?: string;
  test_status?: string;
  test_command?: string;
  test_summary?: string;
}) {
  return api.post<ReviewChecksResult>('/review/checks', body);
}

export function createGitCheckpoint(body: {
  project?: string;
  repo?: string;
  session_key?: string;
  turn_id?: string;
  label?: string;
}) {
  return api.post<GitCheckpoint>('/review/checkpoints', body);
}

export function rollbackGitCheckpoint(body: {
  project?: string;
  repo?: string;
  ref: string;
  session_key?: string;
}) {
  return api.post<{ target_ref: string; restored_files: number; removed_files?: string[]; safety_checkpoint?: GitCheckpoint }>(
    '/review/checkpoints/rollback',
    body,
  );
}

export function openReviewEscape(body: {
  project?: string;
  repo?: string;
  editor: 'vscode' | 'cursor' | 'zed';
  file?: string;
  line?: number;
}) {
  return api.post<ReviewEscapeResult>('/review/escape', body);
}
