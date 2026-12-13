import { act } from 'react';
import { createRoot } from 'react-dom/client';
import { MemoryRouter } from 'react-router-dom';
import { afterEach, expect, it, vi } from 'vitest';
import { answerInbox, listInbox } from '@/api/inbox';
import InboxPage from './InboxPage';

vi.mock('react-i18next', () => ({ useTranslation: () => ({ t: (key: string, fallback: string) => fallback ?? key, i18n: { language: 'en' } }) }));
vi.mock('@/api/inbox', () => ({ listInbox: vi.fn(), answerInbox: vi.fn() }));

const item = {
  id: 'perm:q', kind: 'question' as const, project: 'qa', title: 'Which style?', text: 'Which style?\n1. Casual',
  channel: 'cloud_web:room-1', channel_name: '#general', question_index: 0,
  question: { options: [{ label: 'Casual', description: 'Friendly tone' }], multiSelect: false },
};

let root: ReturnType<typeof createRoot>;
let container: HTMLDivElement;

async function openQuestion() {
  vi.stubGlobal('IS_REACT_ACT_ENVIRONMENT', true);
  container = document.createElement('div');
  document.body.append(container);
  root = createRoot(container);
  await act(async () => root.render(<MemoryRouter><InboxPage /></MemoryRouter>));
  await act(async () => container.querySelector<HTMLButtonElement>('[data-testid="inbox-row"]')!.click());
}

const option = (label: string) => [...document.querySelectorAll<HTMLButtonElement>('[role="dialog"] button')].find(el => el.textContent === label);

afterEach(() => {
  act(() => root?.unmount());
  container?.remove();
  vi.useRealTimers();
  vi.resetAllMocks();
  vi.unstubAllGlobals();
});

it('answers a structured question and shows the next step when the inbox is empty', async () => {
  vi.mocked(listInbox).mockResolvedValueOnce({ items: [item] }).mockResolvedValue({ items: [] });
  vi.mocked(answerInbox).mockResolvedValue({});
  await openQuestion();
  await act(async () => option('Casual')!.click());
  expect(answerInbox).toHaveBeenCalledExactlyOnceWith('perm:q', { answer: 'askq:0:1', question_index: 0 });
  expect(container.querySelector('[data-testid="inbox-row"]')).toBeNull();
  expect(container.querySelector('[role="status"]')?.textContent).toBe('Answered · Which style?');
  expect(container.querySelector('a[href="/chat"]')).not.toBeNull();
});

it('updates an open detail after the question is answered in the channel', async () => {
  vi.useFakeTimers();
  vi.mocked(listInbox).mockResolvedValueOnce({ items: [item] }).mockResolvedValue({ items: [] });
  await openQuestion();
  expect(option('Casual')?.disabled).toBe(false);
  await act(async () => vi.advanceTimersByTimeAsync(10_000));
  expect(container.querySelector('[data-testid="inbox-row"]')).toBeNull();
  expect(document.querySelector('[role="dialog"] [role="status"]')?.textContent).toBe('Answered');
  expect(option('Casual')).toBeUndefined();
  expect(answerInbox).not.toHaveBeenCalled();
});

it('shows the next subquestion in the open detail and sends its current option index', async () => {
  vi.useFakeTimers();
  const next = { ...item, title: 'Which size?', text: 'Which size?\n1. Large', question_index: 1,
    question: { ...item.question, options: [{ label: 'Large', description: '' }] } };
  vi.mocked(listInbox).mockResolvedValueOnce({ items: [item] }).mockResolvedValueOnce({ items: [next] }).mockResolvedValue({ items: [] });
  vi.mocked(answerInbox).mockResolvedValue({});
  await openQuestion();
  await act(async () => vi.advanceTimersByTimeAsync(10_000));
  expect(document.querySelector('[role="dialog"]')?.getAttribute('aria-label')).toBe('Which size?');
  expect(option('Casual')).toBeUndefined();
  await act(async () => option('Large')!.click());
  expect(answerInbox).toHaveBeenCalledExactlyOnceWith('perm:q', { answer: 'askq:1:1', question_index: 1 });
});
