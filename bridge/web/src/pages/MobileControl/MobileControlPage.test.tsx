import { act } from 'react';
import { createRoot } from 'react-dom/client';
import { MemoryRouter } from 'react-router-dom';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import MobileControlPage from './MobileControlPage';

(globalThis as unknown as { IS_REACT_ACT_ENVIRONMENT: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

vi.mock('@/api/inbox', () => ({
  listInbox: vi.fn(),
  answerInbox: vi.fn(),
}));
vi.mock('@/api/memory', () => ({
  listMemoryPending: vi.fn(),
  approveMemoryPending: vi.fn(),
  rejectMemoryPending: vi.fn(),
  previewMemoryForget: vi.fn(),
  applyMemoryForget: vi.fn(),
}));
vi.mock('@/api/roles', () => ({
  listRoles: vi.fn(),
}));
vi.mock('@/api/sessions', () => ({
  listSessions: vi.fn(),
  sendMessage: vi.fn(),
}));

import * as inboxApi from '@/api/inbox';
import * as memoryApi from '@/api/memory';
import * as rolesApi from '@/api/roles';
import * as sessionsApi from '@/api/sessions';

async function flush() {
  await act(async () => {
    await new Promise((r) => setTimeout(r, 0));
  });
}

describe('MobileControlPage', () => {
  let container: HTMLDivElement;

  beforeEach(() => {
    const store = new Map<string, string>();
    Object.defineProperty(window, 'localStorage', {
      configurable: true,
      value: {
        getItem: (k: string) => store.get(k) ?? null,
        setItem: (k: string, v: string) => { store.set(k, v); },
        removeItem: (k: string) => { store.delete(k); },
        clear: () => { store.clear(); },
      },
    });
    container = document.createElement('div');
    document.body.appendChild(container);
    vi.mocked(inboxApi.listInbox).mockResolvedValue({
      items: [
        {
          id: 'perm:1',
          kind: 'permission',
          project: 'worker-a',
          title: 'Allow running git status?',
          text: 'Read-only status check',
          channel: 'discord:1',
          channel_name: 'ops',
        },
      ],
    });
    vi.mocked(memoryApi.listMemoryPending).mockResolvedValue({
      wiki_dir: '/tmp/wiki',
      items: [
        {
          id: 'wp-1',
          page: 'ops/deploy.md',
          source: 'ingest',
          summary: 'Add cache note',
          status: 'pending',
          base_sha256: 'abc',
          proposed_content: '# Deploy',
          diff_preview: '+ - Cache enabled',
          created_at: '2027-01-02T00:00:00Z',
        },
      ],
    });
    vi.mocked(rolesApi.listRoles).mockResolvedValue({
      roles: [{ name: 'worker-a', source: 'bridge' } as never],
    });
    vi.mocked(sessionsApi.listSessions).mockResolvedValue({
      sessions: [{ id: 's1', session_key: 'main', name: 'Main' } as never],
      active_keys: {},
    });
    vi.mocked(memoryApi.previewMemoryForget).mockResolvedValue({
      session_id: 'sess-alpha',
      dry_run: true,
      applied: false,
      affected_files: ['ops/deploy.md'],
      matched_entries: [{ page: 'ops/deploy.md', line_number: 10, end_line: 11, line: '- AI note', block: '- AI note' }],
      protected_skips: [{ page: 'ops/deploy.md', line_number: 5, line: '- Human note', reason: 'human_zone_protected' }],
      removed_lines: 0,
    });
  });

  afterEach(() => {
    container.remove();
    vi.clearAllMocks();
  });

  it('renders inbox & wiki pending approvals and runs dry-run forget preview', async () => {
    const root = createRoot(container);
    await act(async () => {
      root.render(
        <MemoryRouter>
          <MobileControlPage />
        </MemoryRouter>,
      );
    });
    await flush();

    expect(container.querySelector('[data-testid="approval-inbox-perm:1"]')).not.toBeNull();
    expect(container.querySelector('[data-testid="approval-wiki-wp-1"]')).not.toBeNull();

    // Trigger dry-run memory forget preview
    const input = container.querySelector('[data-testid="forget-session-input"]') as HTMLInputElement;
    await act(async () => {
      const setter = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!;
      setter.call(input, 'sess-alpha');
      input.dispatchEvent(new Event('input', { bubbles: true }));
    });
    const previewBtn = container.querySelector('[data-testid="forget-preview-btn"]') as HTMLButtonElement;
    await act(async () => {
      previewBtn.click();
    });
    await flush();

    expect(memoryApi.previewMemoryForget).toHaveBeenCalledWith('sess-alpha');
    expect(container.querySelector('[data-testid="forget-preview-result"]')?.textContent).toContain('1 removable');
    expect(container.querySelector('[data-testid="forget-preview-result"]')?.textContent).toContain('1 human-protected');
    root.unmount();
  });
});
