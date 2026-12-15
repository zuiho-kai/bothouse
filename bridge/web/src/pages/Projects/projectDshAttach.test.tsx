import { act } from 'react';
import { createRoot } from 'react-dom/client';
import { MemoryRouter, Route, Routes } from 'react-router-dom';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import ProjectDetail from '@/pages/Projects/ProjectDetail';
import en from '@/i18n/locales/en.json';

vi.mock('react-i18next', () => ({
  useTranslation: () => ({
    t: (key: string, fallback?: string) => key.split('.').reduce<any>((node, part) => node?.[part], en) ?? fallback ?? key,
    i18n: { language: 'en' },
  }),
}));
vi.mock('@/api/projects', () => ({
  getProject: async (name: string) => ({ name, agent_type: name === 'DSH' ? 'dsh' : 'codex', agent_mode: name === 'DSH' ? 'workspace-write' : 'suggest', platforms: [{ type: 'discord', connected: true }], sessions_count: 0 }),
  listAgentTypes: async () => ({
    agents: ['codex', 'dsh'], platforms: ['discord'],
    permissions: {
      codex: { default_mode: 'suggest', modes: [{ key: 'suggest', access: 'ask' }, { key: 'yolo', access: 'full' }] },
      dsh: { default_mode: 'workspace-write', modes: [
        { key: 'workspace-write', access: 'ask' }, { key: 'read-only', access: 'readonly' }, { key: 'danger-full-access', access: 'full' },
      ] },
    },
  }),
  shownName: (project: { name: string }) => project.name,
  updateProject: mocks.updateProject,
}));
vi.mock('@/api/providers', () => ({ listProviders: async () => ({ providers: [] }), listGlobalProviders: async () => ({ providers: [] }), listModels: async () => ({ models: ['Default'], current: 'Default' }), setModel: vi.fn() }));
vi.mock('@/api/heartbeat', () => ({ getHeartbeat: async () => null }));
vi.mock('@/api/roles', () => ({ listRoles: async () => ({ roles: [{ name: 'relay bot', model: 'default', conversation_model: 'in-use' }] }) }));

Object.assign(globalThis, { IS_REACT_ACT_ENVIRONMENT: true });
let root: ReturnType<typeof createRoot>;
let container: HTMLDivElement;
const fetchRequest = vi.fn<(url: string, init: RequestInit) => Promise<Response>>();
const mocks = vi.hoisted(() => ({ updateProject: vi.fn() }));

beforeEach(() => {
  fetchRequest.mockReset();
  mocks.updateProject.mockReset().mockResolvedValue({});
  vi.stubGlobal('fetch', fetchRequest);
  container = document.createElement('div');
  document.body.append(container);
  root = createRoot(container);
});
afterEach(() => {
  act(() => root.unmount());
  container.remove();
  vi.unstubAllGlobals();
});

const ok = (data: unknown) => Response.json({ ok: true, data });
const button = (text: string) => {
  const match = [...document.querySelectorAll('button')].find(element => element.textContent?.includes(text));
  expect(match).toBeDefined();
  return match!;
};
const click = async (text: string) => { await act(async () => button(text).click()); };
const picker = () => document.querySelector<HTMLSelectElement>('[role="dialog"] select')!;
const pick = async (id: string) => {
  await act(async () => {
    picker().value = id;
    picker().dispatchEvent(new Event('change', { bubbles: true }));
  });
};
const open = async () => {
  await act(async () => root.render(<MemoryRouter initialEntries={['/projects/relay%20bot']}><Routes>
    <Route path="/projects/:name" element={<ProjectDetail />} />
  </Routes></MemoryRouter>));
  await click('Add platform');
  expect(button('Cloud Web (自建 IM)')).toBeDefined();
  await click('DSH (local)');
};

it('shows the active conversation model in the role overview', async () => {
  await act(async () => root.render(<MemoryRouter initialEntries={['/projects/relay%20bot']}><Routes>
    <Route path="/projects/:name" element={<ProjectDetail />} />
  </Routes></MemoryRouter>));
  expect(container.querySelector('[data-testid="overview-model"]')?.textContent).toContain('in-use');
});

it('sets the permission mode from the embedded member overview and keeps the return route embedded', async () => {
  await act(async () => root.render(<MemoryRouter initialEntries={['/projects/relay%20bot?embed=desktop']}><Routes>
    <Route path="/projects/:name" element={<ProjectDetail />} />
  </Routes></MemoryRouter>));
  const mode = container.querySelector<HTMLSelectElement>('select')!;
  await act(async () => {
    mode.value = 'yolo';
    mode.dispatchEvent(new Event('change', { bubbles: true }));
  });
  expect(mocks.updateProject).toHaveBeenCalledExactlyOnceWith('relay bot', { mode: 'yolo' });
  expect(mode.value).toBe('yolo');
  expect(container.querySelector('a[href="/roles?embed=desktop"]')).not.toBeNull();
});

it('offers DSH approval choices and saves the bridge mode rather than a Claude option', async () => {
  await act(async () => root.render(<MemoryRouter initialEntries={['/projects/DSH']}><Routes>
    <Route path="/projects/:name" element={<ProjectDetail />} />
  </Routes></MemoryRouter>));
  const mode = container.querySelector<HTMLSelectElement>('select')!;
  expect([...mode.options].map(option => [option.value, option.text])).toEqual([
    ['workspace-write', 'Ask for approval'], ['read-only', 'Read only'], ['danger-full-access', 'Full access'],
  ]);
  expect(mode.value).toBe('workspace-write');
  await act(async () => {
    mode.value = 'read-only';
    mode.dispatchEvent(new Event('change', { bubbles: true }));
  });
  expect(mocks.updateProject).toHaveBeenCalledExactlyOnceWith('DSH', { mode: 'read-only' });
});

it('requires a separate confirmation before applying an engine change', async () => {
  await act(async () => root.render(<MemoryRouter initialEntries={['/projects/DSH?tab=settings']}><Routes>
    <Route path="/projects/:name" element={<ProjectDetail />} />
  </Routes></MemoryRouter>));
  const engine = container.querySelector<HTMLSelectElement>('#member-engine')!;
  expect(engine.closest('details')?.open).toBe(false);
  await act(async () => {
    engine.closest('details')!.open = true;
    engine.value = 'codex';
    engine.dispatchEvent(new Event('change', { bubbles: true }));
  });
  const save = container.querySelector<HTMLButtonElement>('[data-testid="save-project-settings"]')!;
  await act(async () => save.click());
  const confirm = document.querySelector('[aria-label="Change member engine?"]')!;
  expect(confirm.textContent).toContain('Incompatible shared providers will be disconnected');
  expect(mocks.updateProject).not.toHaveBeenCalled();
  await click('Confirm engine change');
  expect(mocks.updateProject).toHaveBeenCalledExactlyOnceWith('DSH', expect.objectContaining({ agent_type: 'codex' }));
});

it('defaults to general, attaches the chosen room to this project, and prompts for restart', async () => {
  fetchRequest.mockResolvedValueOnce(ok({ rooms: [{ name: 'work', id: 2 }, { name: 'general', id: 1 }] }));
  fetchRequest.mockResolvedValueOnce(ok({ restart_required: true }));
  await open();
  expect(picker().value).toBe('1');
  expect(fetchRequest).toHaveBeenCalledWith('/api/v1/dsh/channels', expect.objectContaining({ method: 'GET' }));
  await pick('2');
  await click('Connect');
  expect(fetchRequest).toHaveBeenLastCalledWith('/api/v1/dsh/projects/relay%20bot', expect.objectContaining({ method: 'POST', body: '{"room_id":2}' }));
  expect(document.querySelector('[aria-label="Restart required"]')).not.toBeNull();
  expect(container.textContent).toContain('discord');
});

it('asks the user to choose when general is missing and still shows a failed save', async () => {
  fetchRequest.mockResolvedValueOnce(ok({ rooms: [{ name: 'work', id: 2 }] }));
  fetchRequest.mockResolvedValueOnce(Response.json({ ok: false, error: 'Choose another DSH channel.' }, { status: 400 }));
  await open();
  expect(picker().value).toBe('');
  expect(button('Connect').disabled).toBe(true);
  await pick('2');
  await click('Connect');
  expect(document.querySelector('[role="alert"]')?.textContent).toBe('Choose another DSH channel.');
  expect(picker().value).toBe('2');
  expect(document.querySelector('[aria-label="Restart required"]')).toBeNull();
});

it('offers retry for an older backend and for an empty room list', async () => {
  fetchRequest.mockResolvedValueOnce(new Response('404 page not found', { status: 404 }));
  fetchRequest.mockResolvedValueOnce(ok({ rooms: [] }));
  fetchRequest.mockResolvedValueOnce(ok({ rooms: [{ name: 'general', id: 1 }] }));
  await open();
  expect(document.querySelector('[role="alert"]')?.textContent).toContain('unavailable in this bothouse build');
  await click('Retry');
  expect(document.querySelector('[role="status"]')?.textContent).toContain('No group channels');
  await click('Retry');
  expect(picker().value).toBe('1');
});
