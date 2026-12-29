import { act } from 'react';
import { createRoot } from 'react-dom/client';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import type { NextJob } from '@/api/next';
import NextReview from './NextReview';

vi.mock('react-i18next', () => ({ useTranslation: () => ({ t: (key: string) => key }) }));

const job: NextJob = {
  project: 'one', id: 'c04edec1220000000000000000000000', revision: 2, agent: 'codex', kind: 'model', status: 'done',
  updatedAt: 300, title: 'Expenses', input: 'Please add the three items.', result: '140',
};
let root: ReturnType<typeof createRoot>;
let container: HTMLDivElement;
let rows: NextJob[];
let conflict: boolean;
let bodies: unknown[];
let requests: string[];
const stats = { total: 99, pending: 41, running: 1, queued: 1 };
const testId = (id: string) => container.querySelector<HTMLButtonElement>(`[data-testid=next-${id}]`)!;
const pick = (label: string) => [...document.querySelectorAll('button')].find(el => el.textContent === label)!;
const detail = () => document.querySelector('article');
const writeNote = async () => act(async () => {
  const note = document.querySelector('textarea')!;
  Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, 'value')!.set!.call(note, ' Checked ');
  note.dispatchEvent(new Event('input', { bubbles: true }));
});

beforeEach(async () => {
  rows = [{ ...job, id: 'shell', kind: 'shell', input: undefined, result: undefined }, job];
  conflict = false;
  bodies = [];
  requests = [];
  vi.stubGlobal('IS_REACT_ACT_ENVIRONMENT', true);
  vi.stubGlobal('fetch', async (url: string, req: RequestInit) => {
    requests.push(url);
    const reply = (data: unknown) => Response.json({ ok: true, data });
    switch (url) {
      case '/api/v1/status': return reply({ next_ready: true });
      case '/api/v1/projects': return reply({ projects: [{ name: 'one' }, { name: 'two/故' }] });
      case '/api/v1/next?project=one': return reply({ rows, stats });
      case '/api/v1/next?project=two%2F%E6%95%85':
        return reply({ rows: [job, { ...job, project: 'two/故', result: 'Other project' }], stats });
      case '/api/v1/next?project=one&kind=pending&offset=0':
        return reply({ stats, rows: Array.from({ length: 40 }, (_, i) => ({ ...job, id: String(i) })) });
      case '/api/v1/next?project=one&kind=pending&offset=40':
        return reply({ stats, rows: [{ ...job, result: 'The oldest pending result' }] });
      case '/api/v1/next?project=one&kind=active&offset=0':
        return reply({ stats, rows: [{ ...job, id: 'r', status: 'running' }, { ...job, id: 'q', status: 'queued' }] });
      case '/api/v1/next/revisions?project=one&id=' + job.id:
        return reply({ rows: [job,
          { ...job, revision: 1, project: 'other', result: 'wrong project' },
          { ...job, revision: 1, id: 'other', result: 'wrong ID' },
          { ...job, revision: 1, result: 'old result', verdict: { status: 'rejected', note: 'old note', at: 100 } },
        ] });
      case '/api/v1/next/verdict': {
        const body = JSON.parse(String(req.body));
        bodies.push(body);
        if (conflict) return Response.json({ ok: false }, { status: 409 });
        rows = rows.length === 40
          ? [...rows.slice(1), { ...job, id: 'oldest' }]
          : [{ ...job, verdict: { status: body.status, note: body.text, at: 400 } }];
        return reply({ reply: 'Saved' });
      }
      default: throw new Error('Unexpected request');
    }
  });
  container = document.createElement('div');
  document.body.append(container);
  root = createRoot(container);
  await act(async () => root.render(<NextReview />));
});

afterEach(() => {
  act(() => root.unmount());
  container.remove();
  vi.unstubAllGlobals();
});

it.each([['accept', 'accepted'], ['reject', 'rejected']])('sends the exact project, ID and revision on %s', async (action, status) => {
  expect(detail()?.textContent).toContain(job.input);
  expect(detail()?.textContent).toContain(job.result);
  expect(pick('nextReview.' + action).disabled).toBe(true);
  await writeNote();
  await act(async () => pick('nextReview.' + action).click());
  expect(bodies).toEqual([{ project: job.project, id: job.id, revision: job.revision, status, text: 'Checked' }]);
  expect(detail()?.textContent).toContain('nextReview.' + status);
  expect(detail()?.textContent).toContain('Checked');
  expect(document.querySelector('textarea')).toBeNull();
});

it('does not apply a draft to a new revision on refresh or after a conflict', async () => {
  await writeNote();
  rows = [{ ...job, revision: 3, result: 'Latest' }];
  conflict = true;
  await act(async () => pick('nextReview.accept').click());
  expect(bodies).toHaveLength(1);
  expect(document.querySelector('textarea')).toBeNull();
  expect(document.querySelector('[role=status]')?.textContent).toContain('nextReview.stale');
  await act(async () => document.querySelector<HTMLButtonElement>('button[aria-pressed]')!.click());
  expect(detail()?.textContent).toContain('Latest');
  expect(document.querySelector('textarea')?.value).toBe('');
  rows = [{ ...job, revision: 4 }];
  await act(async () => window.dispatchEvent(new Event('cc:refresh')));
  expect(document.querySelector('textarea')).toBeNull();
  expect(bodies).toHaveLength(1);
});

it('leaves shell runs read-only and isolates the next project even for an identical ID and revision', async () => {
  await act(async () => document.querySelector<HTMLButtonElement>('button[aria-pressed=false]')!.click());
  expect(detail()?.textContent).toContain('nextReview.metadata');
  expect(document.querySelector('textarea')).toBeNull();
  await act(async () => document.querySelector<HTMLButtonElement>('button[aria-pressed=false]')!.click());
  await writeNote();
  await act(async () => {
    const project = document.querySelector('select')!;
    project.value = 'two/故';
    project.dispatchEvent(new Event('change', { bubbles: true }));
  });
  expect(detail()?.textContent).toContain('Other project');
  expect(document.querySelectorAll('button[aria-pressed]')).toHaveLength(1);
  expect(document.querySelector('textarea')?.value).toBe('');
  expect(bodies).toHaveLength(0);
});

it('opens immediately and pages through every pending review without polling other projects', async () => {
  expect(container.querySelector('[data-testid=next-workspace]')).not.toBeNull();
  expect(requests).toEqual(['/api/v1/status', '/api/v1/projects', '/api/v1/next?project=one']);
  expect(testId('pending').textContent).toContain('41');
  expect(testId('active').textContent).toContain('2');
  await act(async () => testId('pending').click());
  expect(container.querySelectorAll('button[aria-pressed]')).toHaveLength(40);
  await act(async () => container.querySelector<HTMLButtonElement>('button[aria-label="nextReview.nextPage"]')!.click());
  expect(detail()?.textContent).toContain('The oldest pending result');
  await act(async () => testId('active').click());
  expect(container.querySelectorAll('button[aria-pressed]')).toHaveLength(2);
  expect(container.querySelector('textarea')).toBeNull();
  expect(container.querySelector('button[aria-label="nextReview.prevPage"]')).toBeNull();
});

it('confirms the saved decision even when pending reviews push it out of the recent list', async () => {
  rows = [job, ...Array.from({ length: 39 }, (_, i) => ({ ...job, id: String(i), result: 'Other review' }))];
  await act(async () => window.dispatchEvent(new Event('cc:refresh')));
  await writeNote();
  await act(async () => pick('nextReview.accept').click());
  expect(container.querySelector('[role=status]')?.textContent).toContain('nextReview.accepted');
  expect(detail()?.textContent).toContain('Other review');
  expect(container.querySelector('textarea')?.value).toBe('');
});

it('reads the exact project and job history on demand, keeping decisions on the current revision', async () => {
  await writeNote();
  const choose = async (version: string) => act(async () => {
    const select = container.querySelector<HTMLSelectElement>('[data-testid=next-revision]')!;
    select.value = version;
    select.dispatchEvent(new Event('change', { bubbles: true }));
  });
  await choose('1');
  expect(detail()?.textContent).toContain('old result');
  expect(detail()?.textContent).toContain('old note');
  expect(detail()?.textContent).not.toContain('wrong');
  expect(container.querySelector('textarea')).toBeNull();
  await choose('2');
  expect(detail()?.textContent).toContain('140');
  expect(container.querySelector('textarea')?.value).toBe(' Checked ');
  expect(bodies).toHaveLength(0);
});
