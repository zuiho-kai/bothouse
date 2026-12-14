import { act } from 'react';
import { createRoot } from 'react-dom/client';
import { expect, it, vi } from 'vitest';
import { getSession, type SessionDetail } from '@/api/sessions';
import { useEarlierHistory } from './useEarlierHistory';

vi.mock('@/api/sessions', () => ({ getSession: vi.fn() }));
(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

function detail(start: number, content: string[]): SessionDetail {
  return {
    id: 's1', history_count: 405, history_start: start,
    history: content.map(text => ({ role: 'user', content: text, timestamp: '2026-01-01T00:00:00Z' })),
  } as SessionDetail;
}

it('requests the missing range once and discards an older project response, even for the same storage ID', async () => {
  const container = document.createElement('div');
  const root = createRoot(container);
  const first = detail(2, ['tail']);
  function Reader({ project }: { project: string }) {
    const earlier = useEarlierHistory(project, first);
    return <><button onClick={earlier.load}>{earlier.before}</button>
      {earlier.rows.map(row => <span key={row.id}>{row.content}</span>)}</>;
  }

  try {
    let resolve!: (page: SessionDetail) => void;
    vi.mocked(getSession).mockReturnValueOnce(new Promise(r => { resolve = r; }));
    await act(async () => root.render(<Reader project="harbor" />));
    const button = container.querySelector('button')!;
    act(() => { button.click(); button.click(); });
    expect(getSession).toHaveBeenCalledTimes(1);
    expect(getSession).toHaveBeenLastCalledWith('harbor', 's1', 200, 2);
    await act(async () => root.render(<Reader project="garden" />));
    await act(async () => resolve(detail(0, ['harbor', 'harbor'])));
    expect(container.textContent).toBe('2');
    vi.mocked(getSession).mockResolvedValueOnce(detail(0, ['same', 'same']));
    await act(async () => button.click());
    expect(getSession).toHaveBeenLastCalledWith('garden', 's1', 200, 2);
    expect(container.textContent).toBe('0samesame');
  } finally {
    act(() => root.unmount());
  }
});
