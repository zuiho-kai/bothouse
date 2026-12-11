import { act } from 'react';
import { createRoot } from 'react-dom/client';
import { MemoryRouter } from 'react-router-dom';
import { expect, it, vi } from 'vitest';
import { answerInbox, listInbox } from '@/api/inbox';
import InboxPage from './InboxPage';

vi.mock('react-i18next', () => ({ useTranslation: () => ({ t: (key: string, fallback: string) => fallback ?? key, i18n: { language: 'en' } }) }));
vi.mock('@/api/inbox', () => ({ listInbox: vi.fn(), answerInbox: vi.fn() }));

it('answers a structured question and shows the next step when the inbox is empty', async () => {
  const item = {
    id: 'perm:q', kind: 'question' as const, project: 'qa', title: 'Which style?', text: 'Which style?\n1. Casual',
    channel: 'cloud_web:room-1', channel_name: '#general', question_index: 0,
    question: { options: [{ label: 'Casual', description: 'Friendly tone' }], multiSelect: false },
  };
  vi.mocked(listInbox).mockResolvedValueOnce({ items: [item] }).mockResolvedValue({ items: [] });
  vi.mocked(answerInbox).mockResolvedValue({});
  vi.stubGlobal('IS_REACT_ACT_ENVIRONMENT', true);
  const container = document.createElement('div');
  document.body.append(container);
  const root = createRoot(container);
  try {
    await act(async () => root.render(<MemoryRouter><InboxPage /></MemoryRouter>));
    await act(async () => container.querySelector<HTMLButtonElement>('[data-testid="inbox-row"]')!.click());
    const option = [...document.querySelectorAll('button')].find(el => el.textContent === 'Casual')!;
    await act(async () => option.click());
    expect(answerInbox).toHaveBeenCalledExactlyOnceWith('perm:q', { answer: 'askq:0:1' });
    expect(container.querySelector('[data-testid="inbox-row"]')).toBeNull();
    expect(container.querySelector('[role="status"]')?.textContent).toBe('Answered · Which style?');
    expect(container.querySelector('a[href="/chat"]')).not.toBeNull();
  } finally {
    act(() => root.unmount());
    container.remove();
    vi.unstubAllGlobals();
  }
});
