import { act } from 'react';
import { createRoot } from 'react-dom/client';
import { MemoryRouter, Route, Routes } from 'react-router-dom';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { zh } from '../../../../../dsh/packages/client-ui-discord/src/client/locales.ts';
import ProjectDetail from './ProjectDetail';

const updateProject = vi.fn(async (_name: string, _body: unknown) => ({ message: 'ok' }));
const project = {
  name: 'coder', display_name: 'Codex', name_customized: false, agent_type: 'codex',
  work_dir: '/tmp/work', agent_mode: 'default', provider_refs: [], platforms: [], sessions_count: 0,
  active_session_keys: [], platform_configs: [],
  settings: { admin_from: '', language: 'zh', disabled_commands: [] },
};
vi.mock('react-i18next', () => ({ useTranslation: () => ({ t: (key: string, fallback?: string | { defaultValue?: string }) => typeof fallback === 'string' ? fallback : fallback?.defaultValue ?? key, i18n: { language: 'zh', changeLanguage: vi.fn() } }) }));
vi.mock('@/api/projects', () => ({
  getProject: async () => currentProject,
  updateProject: (name: string, body: unknown) => updateProject(name, body),
  deleteProject: vi.fn(),
  listAgentTypes: async () => ({
    agents: ['codex', 'claudecode', 'copilot', 'tmux'], platforms: [],
    permissions: {
      codex: { default_mode: 'suggest', modes: [{ key: 'suggest', access: 'ask' }, { key: 'yolo', access: 'full' }] },
      claudecode: { default_mode: 'default', modes: [{ key: 'default', access: 'ask' }, { key: 'plan', access: 'readonly' }] },
      copilot: { default_mode: 'default', modes: [{ key: 'bypassPermissions', access: 'full' }, { key: 'default', access: 'ask' }] },
    },
  }),
  shownName: (p?: { display_name?: string; name?: string } | null) => p?.display_name || p?.name || '',
}));
vi.mock('@/api/providers', () => ({
  listProviders: async () => ({ providers: [], active_provider: '' }),
  listModels: async () => ({ models: ['gpt'], current: 'gpt' }),
  addProvider: vi.fn(), removeProvider: vi.fn(), activateProvider: vi.fn(),
  listGlobalProviders: async () => ({ providers: [] }), saveProviderRefs: vi.fn(),
  setModel: vi.fn(),
}));
vi.mock('@/api/heartbeat', () => ({
  getHeartbeat: async () => null, pauseHeartbeat: vi.fn(), resumeHeartbeat: vi.fn(),
  triggerHeartbeat: vi.fn(), setHeartbeatInterval: vi.fn(),
}));
vi.mock('@/api/status', () => ({ restartSystem: vi.fn() }));
vi.mock('@/api/roles', () => ({ listRoles: async () => ({ roles: [] }) }));
(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

let root: ReturnType<typeof createRoot> | undefined;
let container: HTMLDivElement;
let currentProject: typeof project;
beforeEach(() => { updateProject.mockClear(); currentProject = { ...project }; });
afterEach(() => { act(() => root?.unmount()); container?.remove(); });

const render = async () => {
  container = document.createElement('div');
  document.body.append(container);
  root = createRoot(container);
  await act(async () => root!.render(
    <MemoryRouter initialEntries={['/projects/coder']}>
      <Routes><Route path="/projects/:name" element={<ProjectDetail />} /></Routes>
    </MemoryRouter>,
  ));
  await act(async () => {});
};
const clickText = async (text: string) => {
  const el = [...container.querySelectorAll('button')].find((b) => b.textContent?.includes(text));
  expect(el).toBeTruthy();
  await act(async () => el!.click());
};
const setInput = async (el: HTMLInputElement, value: string) => {
  await act(async () => {
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!.call(el, value);
    el.dispatchEvent(new Event('input', { bubbles: true }));
  });
};
const setSelect = async (el: HTMLSelectElement, value: string) => {
  await act(async () => {
    Object.getOwnPropertyDescriptor(HTMLSelectElement.prototype, 'value')!.set!.call(el, value);
    el.dispatchEvent(new Event('change', { bubbles: true }));
  });
};
const saveSettings = async () => {
  await act(async () => container.querySelector<HTMLButtonElement>('[data-testid="save-project-settings"]')!.click());
};
const confirmEngine = async () => {
  const dialog = document.querySelector('[aria-label="Change member engine?"]');
  const action = [...(dialog?.querySelectorAll('button') ?? [])].find(button => button.textContent === 'projects.confirmEngineAction');
  expect(action).toBeDefined();
  await act(async () => action!.click());
};

describe('project detail settings naming', () => {
  it('keeps unsaved settings and shows the server error when saving fails', async () => {
    updateProject.mockRejectedValueOnce(new Error('config is read-only'));
    await render();
    await clickText('projects.tabs.settings');
    await setInput([...container.querySelectorAll('input')].find((i) => i.value === 'Codex')!, 'Coder');
    await saveSettings();
    expect(container.querySelector('[role="alert"]')?.textContent).toContain('config is read-only');
    expect(container.querySelector('[role="status"]')).toBeNull();
    expect([...container.querySelectorAll('input')].some((i) => i.value === 'Coder')).toBe(true);
    await saveSettings();
    expect(updateProject).toHaveBeenLastCalledWith('coder', expect.objectContaining({ display_name: 'Coder' }));
    expect(container.querySelector('[role="alert"]')).toBeNull();
    expect(container.querySelector('[role="status"]')?.textContent).toBe('Saved');
  });

  it('shows the new backend label and leaves the name to the backend when the CLI changes', async () => {
    await render();
    await clickText('projects.tabs.settings');
    const name = [...container.querySelectorAll('input')].find((i) => i.value === 'Codex')!;
    expect(name).toBeTruthy();
    const agent = [...container.querySelectorAll('select')].find((s) => [...s.options].some((o) => o.value === 'claudecode'))!;
    await setSelect(agent, 'claudecode');
    expect([...container.querySelectorAll('input')].some((i) => i.value === 'Claude Code')).toBe(true);
    expect(container.querySelector('h2')?.textContent).toBe('Claude Code');
    await saveSettings();
    expect(updateProject).not.toHaveBeenCalled();
    await confirmEngine();
    expect(updateProject).toHaveBeenCalledWith('coder', expect.objectContaining({ agent_type: 'claudecode' }));
    const body = updateProject.mock.calls[0]![1] as Record<string, unknown>;
    expect(body.display_name).toBeUndefined();
    expect(body.name_customized).toBeUndefined();
  });

  it('uses the new CLI default instead of carrying full access across a switch', async () => {
    await render();
    await clickText('projects.tabs.settings');
    const agent = container.querySelector<HTMLSelectElement>('select:has(option[value="claudecode"])')!;
    const mode = container.querySelector<HTMLSelectElement>('select:has(option[value="suggest"])')!;
    await setSelect(mode, 'yolo');
    await setSelect(agent, 'claudecode');
    expect(mode.value).toBe('default');
    await setSelect(agent, 'codex');
    expect(mode.value).toBe('suggest');
    await saveSettings();
    expect(updateProject).toHaveBeenCalledWith('coder', expect.objectContaining({ mode: 'suggest' }));
  });

  it('saves and reopens only the permissions advertised by Copilot', async () => {
    await render();
    await clickText('projects.tabs.settings');
    const mode = () => container.querySelector<HTMLSelectElement>('select:has(option[value="bypassPermissions"])')!;
    await setSelect(container.querySelector<HTMLSelectElement>('select:has(option[value="copilot"])')!, 'copilot');
    expect([...mode().options].map(o => o.value)).toEqual(['bypassPermissions', 'default']);
    expect(mode().value).toBe('default');
    await setSelect(mode(), 'bypassPermissions');
    await saveSettings();
    await confirmEngine();
    const saved = updateProject.mock.calls[0]![1] as { agent_type: string; mode: string };
    expect(saved).toMatchObject({ agent_type: 'copilot', mode: 'bypassPermissions' });
    currentProject = { ...project, agent_type: saved.agent_type, agent_mode: saved.mode };
    act(() => root!.unmount());
    container.remove();
    await render();
    await clickText('projects.tabs.settings');
    expect(mode().value).toBe('bypassPermissions');
    await setSelect(mode(), 'default');
    await saveSettings();
    expect(updateProject).toHaveBeenLastCalledWith('coder', expect.objectContaining({ mode: 'default' }));
  });

  it('drops obsolete modes and omits mode for a CLI without capabilities', async () => {
    currentProject = { ...project, agent_type: 'copilot', agent_mode: 'plan' };
    await render();
    await clickText('projects.tabs.settings');
    expect(container.querySelector('option[value="plan"]')).toBeNull();
    await setSelect(container.querySelector<HTMLSelectElement>('select:has(option[value="tmux"])')!, 'tmux');
    expect(container.querySelector('option[value="bypassPermissions"]')).toBeNull();
    await saveSettings();
    await confirmEngine();
    expect(updateProject.mock.calls[0]![1]).not.toHaveProperty('mode');
  });

  it('keeps an edited name across the CLI switch and saves it as customized', async () => {
    await render();
    await clickText('projects.tabs.settings');
    const name = [...container.querySelectorAll('input')].find((i) => i.value === 'Codex')!;
    await setInput(name, '小码');
    const agent = [...container.querySelectorAll('select')].find((s) => [...s.options].some((o) => o.value === 'claudecode'))!;
    await setSelect(agent, 'claudecode');
    expect(name.value).toBe('小码');
    expect(container.querySelector('h2')?.textContent).toBe('小码·Claude Code');
    await saveSettings();
    expect(updateProject).not.toHaveBeenCalled();
    await confirmEngine();
    expect(updateProject).toHaveBeenCalledWith('coder', expect.objectContaining({ display_name: '小码', name_customized: true, agent_type: 'claudecode' }));
  });
});

it('explains permission consequences without backend jargon', async () => {
  await render();
  await clickText('projects.tabs.settings');
  const mode = [...container.querySelectorAll('select')].find(s => [...s.options].some(o => o.value === 'yolo'))!;
  expect(mode).toBeTruthy();
  expect(mode.textContent).not.toContain('yolo (bypass)');
  expect(mode.querySelector('option[value="yolo"]')!.textContent).toContain('完全访问');
  expect(container.textContent).toContain(zh.accessAskHint);
});
