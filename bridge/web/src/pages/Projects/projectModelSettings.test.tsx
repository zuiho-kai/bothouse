import { act } from 'react';
import { createRoot, type Root } from 'react-dom/client';
import { Link, MemoryRouter, Route, Routes } from 'react-router-dom';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import ProjectDetail from './ProjectDetail';
import zhSource from '../../i18n/locales/zh.json?raw';

const mocks = vi.hoisted(() => ({
  listModels: vi.fn(),
  setModel: vi.fn(),
}));

const project = {
  name: 'coder', display_name: '小码', name_customized: true, agent_type: 'codex',
  work_dir: '/tmp/work', agent_mode: 'default', provider_refs: [], platforms: [], sessions_count: 0,
  active_session_keys: [], platform_configs: [],
  settings: { admin_from: '', language: 'zh', disabled_commands: [] },
};

vi.mock('react-i18next', () => ({ useTranslation: () => ({ t: (key: string, fallback?: string) => fallback ?? key, i18n: { language: 'zh', changeLanguage: vi.fn() } }) }));
vi.mock('@/api/projects', () => ({
  getProject: async (name: string) => ({ ...project, name }),
  updateProject: vi.fn(),
  deleteProject: vi.fn(),
  listAgentTypes: async () => ({ agents: ['codex', 'claudecode'], platforms: [] }),
  shownName: (p?: { display_name?: string; name?: string } | null) => p?.display_name || p?.name || '',
}));
vi.mock('@/api/providers', () => ({
  listProviders: async () => ({ providers: [{ name: 'openai', active: true, model: 'gpt-test', base_url: '' }], active_provider: 'openai' }),
  addProvider: vi.fn(), removeProvider: vi.fn(), activateProvider: vi.fn(),
  listGlobalProviders: async () => ({ providers: [] }), saveProviderRefs: vi.fn(),
  listModels: mocks.listModels,
  setModel: (name: string, model: string) => mocks.setModel(name, model),
}));
vi.mock('@/api/heartbeat', () => ({
  getHeartbeat: async () => null, pauseHeartbeat: vi.fn(), resumeHeartbeat: vi.fn(),
  triggerHeartbeat: vi.fn(), setHeartbeat: vi.fn(), setHeartbeatInterval: vi.fn(),
}));
vi.mock('@/api/status', () => ({ restartSystem: vi.fn() }));

(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

let root: Root | undefined;
let container: HTMLDivElement;

beforeEach(() => {
  vi.clearAllMocks();
  mocks.listModels.mockResolvedValue({ models: ['gpt-test-mini', 'gpt-test-pro'], current: 'gpt-test-mini' });
  mocks.setModel.mockImplementation((_name: string, model: string) => Promise.resolve({ model }));
});
afterEach(() => {
  act(() => root?.unmount());
  container?.remove();
  document.body.innerHTML = '';
});

const render = async () => {
  container = document.createElement('div');
  document.body.append(container);
  root = createRoot(container);
  await act(async () => root!.render(
    <MemoryRouter initialEntries={['/projects/coder']}>
      <Link to="/projects/writer">Writer</Link>
      <Routes><Route path="/projects/:name" element={<ProjectDetail />} /></Routes>
    </MemoryRouter>,
  ));
  await act(async () => {});
};
const clickText = async (text: string) => {
  const el = [...container.querySelectorAll('button')].find((b) => b.textContent === text);
  expect(el, text).toBeTruthy();
  await act(async () => el!.click());
};
const setSelect = async (el: HTMLSelectElement, value: string) => {
  await act(async () => {
    Object.getOwnPropertyDescriptor(HTMLSelectElement.prototype, 'value')!.set!.call(el, value);
    el.dispatchEvent(new Event('change', { bubbles: true }));
  });
};

describe('project detail model display and switching', () => {
  it('keeps the next project independent of a pending model save', async () => {
    let finish!: (result: { model: string }) => void;
    mocks.setModel.mockReturnValueOnce(new Promise(resolve => { finish = resolve; }));
    await render();
    await clickText('换模型');
    await setSelect(container.querySelector('select[aria-label="模型"]')!, 'gpt-test-pro');
    await clickText('保存模型');
    expect(mocks.setModel).toHaveBeenCalledWith('coder', 'gpt-test-pro');

    mocks.listModels.mockResolvedValueOnce({ models: ['writer-model'], current: 'writer-model' });
    await act(async () => container.querySelector('a')!.click());
    expect(mocks.listModels).toHaveBeenLastCalledWith('writer');
    await act(async () => finish({ model: 'gpt-test-pro' }));
    await clickText('projects.tabs.settings');
    expect(container.querySelector<HTMLSelectElement>('select[aria-label="模型"]')?.value).toBe('writer-model');
    expect(container.textContent).not.toContain('模型已保存');
  });

  it('shows the current model on the overview and opens the model control through 换模型', async () => {
    await render();

    expect(container.querySelector('[data-testid="project-current-model"]')?.textContent).toBe('gpt-test-mini');
    expect(container.textContent).toContain('服务商: openai');

    await clickText('换模型');
    expect(container.textContent).toContain('只换这个成员之后新会话使用的模型，不换引擎或服务商。');
    expect(container.querySelector<HTMLSelectElement>('select[aria-label="模型"]')?.value).toBe('gpt-test-mini');
  });

  it('allows saving the initial first model when the engine has no current model', async () => {
    mocks.listModels.mockResolvedValue({ models: ['gpt-test-mini', 'gpt-test-pro'], current: '' });
    await render();
    await clickText('projects.tabs.settings');

    const select = container.querySelector<HTMLSelectElement>('select[aria-label="模型"]')!;
    const save = [...container.querySelectorAll('button')].find((b) => b.textContent === '保存模型')!;
    expect(select.value).toBe('gpt-test-mini');
    expect(save.disabled).toBe(false);
    await act(async () => save.click());

    expect(mocks.setModel).toHaveBeenCalledWith('coder', 'gpt-test-mini');
    expect(save.disabled).toBe(true);
    expect(container.textContent).toContain('模型已保存');
  });

  it('allows choosing another model then returning to the first model when current is empty', async () => {
    mocks.listModels.mockResolvedValue({ models: ['gpt-test-mini', 'gpt-test-pro'], current: '' });
    await render();
    await clickText('projects.tabs.settings');

    const select = container.querySelector<HTMLSelectElement>('select[aria-label="模型"]')!;
    const save = [...container.querySelectorAll('button')].find((b) => b.textContent === '保存模型')!;
    await setSelect(select, 'gpt-test-pro');
    expect(save.disabled).toBe(false);
    await setSelect(select, 'gpt-test-mini');
    expect(save.disabled).toBe(false);
    await act(async () => save.click());

    expect(mocks.setModel).toHaveBeenCalledWith('coder', 'gpt-test-mini');
    expect(save.disabled).toBe(true);
  });

  it('saves a selected model through the model endpoint', async () => {
    await render();
    await clickText('projects.tabs.settings');

    const select = container.querySelector<HTMLSelectElement>('select[aria-label="模型"]')!;
    const save = [...container.querySelectorAll('button')].find((b) => b.textContent === '保存模型')!;
    expect(save.disabled).toBe(true);
    await setSelect(select, 'gpt-test-pro');
    expect(save.disabled).toBe(false);
    await setSelect(select, 'gpt-test-mini');
    expect(save.disabled).toBe(true);
    await act(async () => save.click());
    expect(mocks.setModel).not.toHaveBeenCalled();

    await setSelect(select, 'gpt-test-pro');
    expect(save.disabled).toBe(false);
    await act(async () => save.click());

    expect(mocks.setModel).toHaveBeenCalledWith('coder', 'gpt-test-pro');
    expect(save.disabled).toBe(true);
    expect(container.textContent).toContain('模型已保存');
  });

  it('uses one provider term in the Chinese provider copy', async () => {
    const zh = JSON.parse(zhSource) as {
      providers: { title: string };
      projects: { tabs: { providers: string } };
      nav: { addRole: string };
    };
    expect(zh.providers.title).toBe(zh.projects.tabs.providers);
    expect(zh.providers.title).toBe('服务商');
    expect(zh.nav.addRole).toBe('添加角色');
  });
});
