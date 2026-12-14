import { act } from 'react';
import { createRoot } from 'react-dom/client';
import { expect, it, vi } from 'vitest';
import { getSession, type SessionDetail } from '@/api/sessions';
import { useSessionTarget } from './HistoricalSessionNotice';

vi.mock('@/api/sessions', () => ({ getSession: vi.fn() }));
(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

it('keeps a rejected target read-only even if an earlier focus lookup returns late', async () => {
  const session = { id: 's1', session_key: 'chat-key', active: true };
  const container = document.createElement('div');
  const root = createRoot(container);
  let finish!: (detail: SessionDetail) => void;
  vi.mocked(getSession).mockImplementationOnce(() => new Promise(resolve => { finish = resolve; }));
  function Page() {
    const target = useSessionTarget('role', session);
    return <button onClick={() => target.reject({
      type: 'session_changed', project: 'role', session_key: 'chat-key',
      expected_session_id: 's1', active_session_id: 's2',
    })}>{target.readOnly ? target.activeId : 'editable'}</button>;
  }
  try {
    await act(async () => root.render(<Page />));
    act(() => { window.dispatchEvent(new Event('focus')); });
    expect(getSession).toHaveBeenCalledWith('role', 's1', 1);
    act(() => container.querySelector('button')!.click());
    expect(container.textContent).toBe('s2');
    await act(async () => finish(session as SessionDetail));
    expect(container.textContent).toBe('s2');
  } finally {
    act(() => root.unmount());
  }
});
