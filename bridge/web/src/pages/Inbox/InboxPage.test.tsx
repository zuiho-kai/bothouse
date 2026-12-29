import { act } from 'react';
import { createRoot } from 'react-dom/client';
import { MemoryRouter } from 'react-router-dom';
import { afterEach, expect, it, vi } from 'vitest';
import { answerInbox, listInbox, markInboxSeen } from '@/api/inbox';
import InboxPage from './InboxPage';

vi.mock('react-i18next', () => ({ useTranslation: () => ({ t: (key: string, fallback: string) => fallback ?? key, i18n: { language: 'en' } }) }));
vi.mock('@/api/inbox', () => ({ listInbox: vi.fn(), answerInbox: vi.fn(), markInboxSeen: vi.fn() }));

const item = {
  id: 'perm:q', kind: 'question' as const, project: 'qa', title: 'Which style?', text: 'Which style?\n1. Casual',
  channel: 'cloud_web:room-1', channel_name: '#general', question_index: 0,
  question: { options: [{ label: 'Casual', description: 'Friendly tone' }], multiSelect: false },
};

let root: ReturnType<typeof createRoot>;
let container: HTMLDivElement;

async function renderPage() {
  vi.stubGlobal('IS_REACT_ACT_ENVIRONMENT', true);
  container = document.createElement('div');
  document.body.append(container);
  root = createRoot(container);
  await act(async () => root.render(<MemoryRouter><InboxPage /></MemoryRouter>));
}

async function openQuestion() {
  await renderPage();
  let row = container.querySelector<HTMLButtonElement>('[data-testid="inbox-row"]');
  if (!row) {
    await act(async () => container.querySelector<HTMLButtonElement>('[data-testid="inbox-results-toggle"]')?.click());
    row = container.querySelector<HTMLButtonElement>('[data-testid="inbox-row"]');
  }
  await act(async () => row!.click());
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
  expect(container.querySelector('a[href="/dsh/collab"]')).not.toBeNull();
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

it.each([
  ['result', 'Accepted result'],
  ['exception', 'Unrecoverable exception'],
] as const)('shows %s as read-only content with its owner, time and task link', async (kind, label) => {
  const notice = { ...item, id: `${kind}:3004`, kind, title: 'Task update', text: 'Full task update',
    who: 'Longniang', at: '2026-12-14T00:00:00Z', board_id: 3004, task_url: 'https://example.com/tasks/3004' };
  vi.mocked(listInbox).mockResolvedValue({ items: [notice] });
  await openQuestion();
  const detail = document.querySelector('[data-testid="inbox-detail"]')!;
  expect(detail.textContent).toContain(label);
  expect(detail.textContent).toContain('Full task update');
  expect(detail.textContent).toContain('Owner Longniang');
  expect(detail.querySelector('time')?.dateTime).toBe(notice.at);
  expect(detail.querySelector('a')?.getAttribute('href')).toBe(notice.task_url);
  expect(detail.querySelector('a')?.textContent).toBe('Back to task #3004');
  expect(detail.querySelector('a')?.getAttribute('rel')).toBe('noreferrer');
  expect(detail.querySelector('button, textarea')).toBeNull();
  expect(container.querySelector('[data-testid="inbox-pending-count"]')?.textContent).toBe('0 awaiting your answer or approval');
  expect(answerInbox).not.toHaveBeenCalled();
});

it('folds accepted results by default and counts only answer-needed items in a mixed inbox', async () => {
  vi.mocked(listInbox).mockResolvedValue({ items: [
    item,
    { ...item, id: 'ask:3004', kind: 'ask' },
    { ...item, id: 'perm:3004', kind: 'permission' },
    { ...item, id: 'result:3004', kind: 'result' },
    { ...item, id: 'exception:3004', kind: 'exception' },
  ] });
  await renderPage();
  expect(container.querySelectorAll('[data-testid="inbox-row"]')).toHaveLength(4);
  const toggle = container.querySelector<HTMLButtonElement>('[data-testid="inbox-results-toggle"]')!;
  expect(toggle.getAttribute('aria-expanded')).toBe('false');
  expect(toggle.textContent).toContain('Accepted results (1)');
  expect(container.querySelector('[data-testid="inbox-pending-count"]')?.textContent).toBe('3 awaiting your answer or approval');
  await act(async () => toggle.click());
  expect(toggle.getAttribute('aria-expanded')).toBe('true');
  expect(container.querySelectorAll('[data-testid="inbox-row"]')).toHaveLength(5);
  await act(async () => toggle.click());
  expect(container.querySelectorAll('[data-testid="inbox-row"]')).toHaveLength(4);
});

it('marks unseen action items read only while the inbox is visible', async () => {
  vi.mocked(listInbox).mockResolvedValue({ items: [item, { ...item, id: 'result:1', kind: 'result' }], badge_count: 1 });
  vi.mocked(markInboxSeen).mockResolvedValue({});
  await renderPage();
  expect(markInboxSeen).toHaveBeenCalledTimes(1);
});

it('leaves a results-only inbox unread-free', async () => {
  vi.mocked(listInbox).mockResolvedValue({ items: [{ ...item, id: 'result:1', kind: 'result' }], badge_count: 0 });
  await renderPage();
  expect(markInboxSeen).not.toHaveBeenCalled();
  expect(container.querySelector('[data-testid="inbox-results-toggle"]')?.textContent).toContain('Accepted results (1)');
  expect(container.querySelector('[data-testid="inbox-row"]')).toBeNull();
});

it.each(['javascript:alert(1)', 'JaVaScRiPt:alert(1)', 'java\nscript:alert(1)', 'data:text/html,test', 'file:///tmp/task', 'vbscript:msgbox(1)', 'http://[', ''])('does not render an unsafe or missing task URL %j', async (task_url) => {
  vi.mocked(listInbox).mockResolvedValue({ items: [{ ...item, kind: 'result', task_url }] });
  await openQuestion();
  expect(document.querySelector('[data-testid="inbox-task-link"]')).toBeNull();
  expect(document.querySelector('[data-testid="inbox-detail"] textarea')).toBeNull();
  expect(answerInbox).not.toHaveBeenCalled();
});

it.each(['https://example.com/tasks/3004', 'http://example.com/tasks/3004', '/tasks?board_id=3004'])('links an actionable item back to a safe task URL %j', async (task_url) => {
  vi.mocked(listInbox).mockResolvedValue({ items: [{ ...item, board_id: 3004, task_url }] });
  await openQuestion();
  expect(document.querySelector('[data-testid="inbox-task-link"]')?.getAttribute('href')).toBe(new URL(task_url, window.location.origin).href);
  expect(document.querySelector('[data-testid="inbox-answer"]')).not.toBeNull();
});

it.each(['result', 'exception'] as const)('keeps an open %s readable when it leaves the refreshed list', async (kind) => {
  vi.useFakeTimers();
  vi.mocked(listInbox).mockResolvedValueOnce({ items: [{ ...item, kind, text: 'Task update' }] }).mockResolvedValue({ items: [] });
  await openQuestion();
  await act(async () => vi.advanceTimersByTimeAsync(10_000));
  expect(container.querySelector('[data-testid="inbox-row"]')).toBeNull();
  expect(document.querySelector('[data-testid="inbox-detail"] pre')?.textContent).toBe('Task update');
  expect(document.querySelector('[role="dialog"] [role="status"]')).toBeNull();
  expect(document.querySelector('[data-testid="inbox-answer"]')).toBeNull();
  expect(answerInbox).not.toHaveBeenCalled();
});
