// #2739: the old 概览 page (/) is now the overview at the top of /roles. These are the overview's
// tests (#610 channel failures, stale refresh) run against the role list.
import { act } from 'react';
import { createRoot, type Root } from 'react-dom/client';
import { MemoryRouter, Route, Routes } from 'react-router-dom';
import { afterEach, describe, expect, it, vi } from 'vitest';
import type { RoleInfo } from '@/api/roles';
import RoleList from './RoleList';

vi.mock('react-i18next', () => ({ useTranslation: () => ({ t: (k: string, fallback?: unknown) => typeof fallback === 'string' ? fallback : typeof fallback === 'object' && fallback && 'defaultValue' in fallback ? String((fallback as { defaultValue: string; count?: number }).defaultValue).replace('{{count}}', String((fallback as { count?: number }).count)) : k, i18n: { language: 'zh' } }) }));
(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
let root: Root; let container: HTMLDivElement;

const now = new Date().toISOString();
let responses: Record<string, unknown | (() => unknown)>;
async function renderRoles(channels: unknown[] = [], roles: RoleInfo[] = []) {
  responses = {
    '/status': { version: 'test', uptime_seconds: 1, projects_count: 1, connected_platforms: ['discord'], bridge_adapters: [] },
    '/projects': { projects: [{ name: 'cjiang', agent_type: 'codex', platforms: [], sessions_count: 3, heartbeat_enabled: false }] },
    '/dsh/summary': { running: true, status: 'running', members: [], channels },
    '/roles': { roles, dsh: { status: 'running' } },
    '/dsh/members': { members: [] },
    '/setup/dsh/status': { found: true, plugin_installed: true },
    '/modules': { modules: [], configured: 0 },
  };
  vi.stubGlobal('fetch', vi.fn(async (input: RequestInfo | URL) => {
    const key = String(input).replace('/api/v1', '').split('?')[0];
    if (!(key in responses)) throw new Error(`Unexpected endpoint ${key}`);
    const r = responses[key];
    const data = typeof r === 'function' ? await r() : r;
    return { status: 200, json: async () => ({ ok: true, data }) };
  }));
  container = document.createElement('div'); document.body.append(container); root = createRoot(container);
  await act(async () => {
    root.render(<MemoryRouter initialEntries={['/roles']}><Routes><Route path="/roles" element={<RoleList />} /></Routes></MemoryRouter>);
  });
  await act(async () => {});
  return container;
}
const overview = () => container.querySelector('[data-testid="roles-overview"]')!;

afterEach(() => { act(() => root?.unmount()); container?.remove(); vi.unstubAllGlobals(); });

it('shows the conversation model with the role default as a fallback', async () => {
  const role: RoleInfo = {
    name: 'active', agent_type: 'codex', model: 'configured-default', online: true,
    busy: false, current_task: '', paused: false, platforms: [], sessions_count: 1,
  };
  const el = await renderRoles([], [
    { ...role, conversation_model: 'conversation-model' },
    { ...role, name: 'idle', model: 'fallback-model', sessions_count: 0 },
  ]);
  expect(el.textContent).toContain('conversation-model');
  expect(el.textContent).toContain('fallback-model');
  expect(el.textContent).not.toContain('configured-default');
});

describe('overview at the top of /roles', () => {
  it('shows a login warning and amber role state instead of idle', async () => {
    const role = { name: 'coder', agent_type: 'codex', model: '', online: false, busy: false, current_task: '', paused: false, platforms: [], sessions_count: 0, login: 'codex login' };
    const el = await renderRoles([], [role]);
    expect(overview().textContent).toContain('coder 需登录');
    expect(overview().textContent).not.toContain('一切正常');
    expect(el.querySelector('article')?.textContent).toContain('需登录');
    expect(el.querySelector('article')?.querySelector('.bg-amber-500')).toBeTruthy();
  });

  it('counts the standalone channel once and does not call it DSH', async () => {
    await renderRoles();
    responses['/status'] = { version: 'test', uptime_seconds: 0, projects_count: 1, connected_platforms: ['cloud_web'] };
    responses['/dsh/summary'] = { running: true, status: 'running', standalone: true, members: [], channels: [] };
    responses['/setup/dsh/status'] = { found: false, plugin_installed: false };
    await act(async () => window.dispatchEvent(new Event('cc:refresh')));
    expect(overview().textContent).toContain('dashboard.platforms1');
    expect(overview().textContent).not.toContain('DSH 已接入');
    expect(overview().textContent).toContain('本机频道已接入');
  });

  it('sits above the role cards and carries version, numbers and sessions per project', async () => {
    const el = await renderRoles([], [{ name: 'cjiang', agent_type: 'codex', model: 'm', online: true, busy: false, current_task: '', paused: false, platforms: [], sessions_count: 3 }]);
    const ov = overview();
    expect(ov).toBeTruthy();
    const firstCard = el.querySelector('article')!;
    expect(ov.compareDocumentPosition(firstCard) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    expect(ov.textContent).toContain('dashboard.version vtest');
    expect(ov.textContent).toContain('dashboard.platforms2'); // discord + the running DSH
    expect(ov.textContent).toContain('dashboard.projects1');
    expect(ov.textContent).toContain('一切正常');
    expect([...ov.querySelectorAll('h2')].map((h) => h.textContent)).toContain('各项目会话数');
  });

  it('shows one short note for unreadable channels instead of the raw error on every row', async () => {
    const el = await renderRoles([
      { id: '1', name: 'general', updated_at: now, error: 'DSH channel messages could not be read' },
      { id: '2', name: 'ws1', updated_at: now, error: 'DSH channel messages could not be read' },
      { id: '3', name: 'ws2', updated_at: now, last_message: { role: 'user', name: 'User', content: 'hi', timestamp: now } },
      { id: '4', name: 'ws3', updated_at: now },
    ]);
    expect(el.textContent).not.toContain('could not be read');
    expect(el.querySelector('[data-testid="dashboard-dsh-read-error"]')?.textContent).toBe('2 个频道的消息暂时读不到');
    expect(el.textContent).toContain('User：hi');
    expect(el.textContent).toContain('还没有消息');
  });

  it('lists an offline role under 需要注意', async () => {
    await renderRoles([], [{ name: 'gone', agent_type: 'codex', model: 'm', online: false, busy: false, current_task: '', paused: false, platforms: [], sessions_count: 0 }]);
    expect(overview().textContent).toContain('需要注意');
    expect(overview().textContent).toContain('gone 不在线');
    expect(overview().textContent).toContain('1 件事需要看一下');
  });

  it('keeps the overview data during refresh and rejects older results', async () => {
    const status = (version: string) => ({ version, uptime_seconds: 0, projects_count: 0, connected_platforms: [] });
    await renderRoles();
    responses['/status'] = status('initial');
    await act(async () => window.dispatchEvent(new Event('cc:refresh')));
    await act(async () => {});
    expect(overview().textContent).toContain('initial');
    let resolve!: (value: unknown) => void;
    responses['/status'] = () => new Promise((r) => { resolve = r; });
    await act(async () => window.dispatchEvent(new Event('cc:refresh')));
    expect(overview().textContent).toContain('initial');
    responses['/status'] = status('latest');
    await act(async () => window.dispatchEvent(new Event('cc:refresh')));
    await act(async () => {});
    await act(async () => resolve(status('stale')));
    await act(async () => {});
    expect(overview().textContent).toContain('latest'); expect(overview().textContent).not.toContain('stale');
  });
});
