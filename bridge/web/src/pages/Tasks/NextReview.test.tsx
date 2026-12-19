import { act } from 'react';
import { createRoot } from 'react-dom/client';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import type { NextJob } from '@/api/next';
import NextReview from './NextReview';

vi.mock('react-i18next', () => ({ useTranslation: () => ({ t: (key: string) => key }) }));

const job: NextJob = {
  project: 'one', id: 'c04edec122', revision: 2, agent: 'codex', kind: 'model', status: 'done',
  updatedAt: 300, title: 'Expenses', input: 'Please add the three items.', result: '140',
};
let root: ReturnType<typeof createRoot>;
let container: HTMLDivElement;
let rows: NextJob[];
let conflict: boolean;
let bodies: unknown[];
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
  vi.stubGlobal('IS_REACT_ACT_ENVIRONMENT', true);
  vi.stubGlobal('fetch', async (url: string, req: RequestInit) => {
    const reply = (data: unknown) => Response.json({ ok: true, data });
    switch (url) {
      case '/api/v1/status': return reply({ next_ready: true });
      case '/api/v1/projects': return reply({ projects: [{ name: 'one' }, { name: 'two/故' }] });
      case '/api/v1/next?project=one': return reply({ rows });
      case '/api/v1/next?project=two%2F%E6%95%85':
        return reply({ rows: [job, { ...job, project: 'two/故', result: 'Other project' }] });
      case '/api/v1/next/verdict': {
        const body = JSON.parse(String(req.body));
        bodies.push(body);
        if (conflict) return Response.json({ ok: false }, { status: 409 });
        rows = [{ ...job, verdict: { status: body.status, note: body.text, at: 400 } }];
        return reply({ reply: 'Saved' });
      }
      default: throw new Error('Unexpected request');
    }
  });
  container = document.createElement('div');
  document.body.append(container);
  root = createRoot(container);
  await act(async () => root.render(<NextReview />));
  await act(async () => pick('nextReview.title').click());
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
