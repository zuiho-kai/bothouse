import { describe, it, expect, vi, beforeEach } from 'vitest';
import { renderToStaticMarkup } from 'react-dom/server';
import { MemoryRouter } from 'react-router-dom';
import { createRoot } from 'react-dom/client';
import { act } from 'react';
import ReviewPage from './ReviewPage';
import * as reviewApi from '@/api/review';

vi.mock('@/api/review');

const mockDiff: reviewApi.ReviewDiffPayload = {
  project: 'demo',
  repo_dir: '/workspace/demo',
  branch: 'feat/demo',
  head: 'abc1234',
  additions: 2,
  deletions: 1,
  files: [
    {
      path: 'main.go',
      status: 'modified',
      additions: 2,
      deletions: 1,
      lines: [
        { type: 'hunk', content: '@@ -1,3 +1,4 @@' },
        { type: 'context', old_line: 1, new_line: 1, content: 'package main' },
        { type: 'add', new_line: 2, content: 'println("v2")' },
      ],
    },
  ],
  notes: [
    {
      id: 'note-1',
      file: 'main.go',
      line: 2,
      side: 'add',
      body: 'Use structured logger instead of println',
      author: 'reviewer-b',
      status: 'pinned',
      created_at: '2027-01-02T10:00:00Z',
      updated_at: '2027-01-02T10:00:00Z',
    },
  ],
  checks: {
    ready_to_merge: false,
    blockers: ['Unresolved Notes: 1 unresolved pinned note(s)'],
    files_changed: 1,
    additions: 2,
    deletions: 1,
    record: { author_model: 'model-a', reviewer_model: 'model-b', review_verdict: 'approved', test_status: 'passed' },
    gates: [
      { key: 'cross_model_review', label: 'Cross-Model Review', status: 'pass', blocker: false, summary: 'Approved by model-b' },
      { key: 'test_run', label: 'Test Run', status: 'pass', blocker: false, summary: 'Tests passed' },
      { key: 'unresolved_notes', label: 'Unresolved Notes', status: 'fail', blocker: true, summary: '1 unresolved pinned note(s)' },
      { key: 'diff_size', label: 'Diff Size', status: 'pass', blocker: false, summary: '1 files (+2 / -1)' },
    ],
  },
  checkpoints: [
    {
      ref: 'refs/bothouse/checkpoints/default/1700000-turn-1',
      commit: 'deadbeef',
      turn_id: 'turn-1',
      label: 'auto pre-turn checkpoint',
      created_at: '2027-01-02T09:59:00Z',
      files_count: 2,
    },
  ],
};

describe('ReviewPage', () => {
  beforeEach(() => {
    (globalThis as unknown as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
    vi.clearAllMocks();
    vi.mocked(reviewApi.getReviewDiff).mockResolvedValue(mockDiff);
    vi.mocked(reviewApi.sendReviewNotesBatch).mockResolvedValue({
      id: 'batch-1',
      project: 'demo',
      target_role: 'author',
      target_model: '',
      notes: mockDiff.notes,
      prompt: 'Batched review feedback',
      sent_at: '2027-01-02T10:05:00Z',
    });
    vi.mocked(reviewApi.openReviewEscape).mockResolvedValue({
      editor: 'vscode',
      ide_uri: 'vscode://file/workspace/demo',
      path: '/workspace/demo',
      terminal_route: '/sessions/demo',
      terminal_cmd: 'cd "/workspace/demo"',
    });
    vi.mocked(reviewApi.rollbackGitCheckpoint).mockResolvedValue({
      target_ref: 'refs/bothouse/checkpoints/very-long-session-scope-name/1700000-turn-1',
      restored_files: 2,
    });
  });

  it('renders Checks Merge Gate, pinned line notes, Send N notes button, and escape hatches', async () => {
    const container = document.createElement('div');
    document.body.appendChild(container);
    const root = createRoot(container);

    await act(async () => {
      root.render(
        <MemoryRouter>
          <ReviewPage />
        </MemoryRouter>,
      );
    });

    expect(container.textContent).toContain('Checks Merge Gate');
    expect(container.textContent).toContain('Blocker');
    expect(container.textContent).toContain('Use structured logger instead of println');
    expect(container.textContent).toContain('Send 1 note');
    expect(container.textContent).toContain('Turn Checkpoints (1)');

    // Click Send 1 note
    const sendBtn = container.querySelector('[data-testid="send-notes-batch-btn"]') as HTMLButtonElement;
    expect(sendBtn).toBeTruthy();
    await act(async () => {
      sendBtn.click();
    });
    expect(reviewApi.sendReviewNotesBatch).toHaveBeenCalledTimes(1);

    // Toggle Raw Terminal escape hatch
    const termBtn = container.querySelector('[data-testid="escape-terminal-toggle"]') as HTMLButtonElement;
    await act(async () => {
      termBtn.click();
    });
    expect(container.querySelector('[data-testid="raw-terminal-panel"]')).toBeTruthy();

    await act(async () => {
      root.unmount();
    });
    container.remove();
  });

  it('supports SSR shell smoke render', () => {
    const html = renderToStaticMarkup(
      <MemoryRouter>
        <ReviewPage />
      </MemoryRouter>,
    );
    expect(html).toContain('Cross-Model Review');
  });

  it('wraps rollback notices and long terminal paths', async () => {
    const container = document.createElement('div');
    document.body.appendChild(container);
    const root = createRoot(container);

    await act(async () => {
      root.render(
        <MemoryRouter>
          <ReviewPage />
        </MemoryRouter>,
      );
    });

    const rollbackBtn = container.querySelector('[data-testid="checkpoint-rollback-btn"]') as HTMLButtonElement;
    expect(rollbackBtn).toBeTruthy();
    await act(async () => {
      rollbackBtn.click();
    });
    const notice = container.querySelector('[data-testid="review-notice"]') as HTMLElement;
    expect(notice).toBeTruthy();
    expect(notice.className).toContain('break-all');
    expect(notice.textContent).toContain('refs/bothouse/checkpoints/very-long-session-scope-name/1700000-turn-1');

    const termBtn = container.querySelector('[data-testid="escape-terminal-toggle"]') as HTMLButtonElement;
    await act(async () => {
      termBtn.click();
    });
    const terminal = container.querySelector('[data-testid="raw-terminal-panel"]') as HTMLElement;
    expect(terminal).toBeTruthy();
    expect(terminal.className).toContain('overflow-x-hidden');
    expect(terminal.innerHTML).toContain('break-all');

    await act(async () => {
      root.unmount();
    });
    container.remove();
  });
});
