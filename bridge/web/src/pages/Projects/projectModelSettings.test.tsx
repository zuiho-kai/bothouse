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
let server: { models: string[]; current: string };
let writer: { models: string[]; current: string };

beforeEach(() => {
  vi.clearAllMocks();
  localStorage.clear();
  server = { models: ['gpt-test-mini', 'gpt-test-pro'], current: 'gpt-test-mini' };
  writer = { models: ['writer-model'], current: 'writer-model' };
  mocks.listModels.mockImplementation(async (name: string) => {
    const target = name === 'writer' ? writer : server;
    return { models: [...target.models], current: target.current };
  });
  mocks.setModel.mockImplementation(async (name: string, model: string) => {
    (name === 'writer' ? writer : server).current = model;
    return { model };
  });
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
  const el = [...container.querySelectorAll('button')].find((b) => b.textContent?.trim() === text);
  expect(el, text).toBeTruthy();
  await act(async () => el!.click());
};
const button = (text: string) => [...container.querySelectorAll<HTMLButtonElement>('button')].find(b => b.textContent?.trim() === text);
const radio = (model: string) => container.querySelector<HTMLInputElement>(`input[type="radio"][aria-label="设默认 ${model}"]`)!;
const checkbox = (model: string) => container.querySelector<HTMLInputElement>(`input[type="checkbox"][aria-label="候选模型 ${model}"]`)!;
const click = async (element: Element | null | undefined) => {
  expect(element).toBeTruthy();
  await act(async () => { (element as HTMLElement).click(); });
};

describe('project detail model display and switching', () => {
  it('keeps the next project independent of a pending model save', async () => {
    let finish!: (result: { model: string }) => void;
    mocks.setModel.mockReturnValueOnce(new Promise(resolve => { finish = resolve; }));
    await render();
    await clickText('换模型');
    await click(radio('gpt-test-pro'));
    await clickText('保存并更换默认');
    expect(mocks.setModel).not.toHaveBeenCalled();
    await clickText('确认更换');
    expect(mocks.setModel).toHaveBeenCalledWith('coder', 'gpt-test-pro');

    await act(async () => container.querySelector('a')!.click());
    expect(mocks.listModels).toHaveBeenLastCalledWith('writer');
    server.current = 'gpt-test-pro';
    await act(async () => finish({ model: 'gpt-test-pro' }));
    await clickText('projects.tabs.settings');
    expect(radio('writer-model')?.checked).toBe(true);
    expect(container.textContent).not.toContain('已从 Bothouse 读回并确认新默认');
  });

  it('shows the current model on the overview and opens the model control through 换模型', async () => {
    await render();

    expect(container.querySelector('[data-testid="project-current-model"]')?.textContent).toBe('gpt-test-mini');
    expect(container.textContent).toContain('服务商: openai');

    await clickText('换模型');
    expect(container.textContent).toContain('只换这个成员之后新会话使用的模型，不换引擎或服务商。');
    expect(radio('gpt-test-mini').checked).toBe(true);
    expect(checkbox('gpt-test-mini').checked).toBe(true);
    expect(container.textContent).toContain('当前默认');
  });

  it('allows saving the initial first model when the engine has no current model', async () => {
    server.current = '';
    await render();
    await clickText('projects.tabs.settings');

    expect(radio('gpt-test-mini').checked).toBe(true);
    expect(button('保存并更换默认')?.disabled).toBe(false);
    await clickText('保存并更换默认');
    await clickText('确认更换');

    expect(mocks.setModel).toHaveBeenCalledWith('coder', 'gpt-test-mini');
    expect(button('保存候选')?.disabled).toBe(true);
    expect(container.textContent).toContain('已从 Bothouse 读回并确认新默认');
  });

  it('allows choosing another model then returning to the first model when current is empty', async () => {
    server.current = '';
    await render();
    await clickText('projects.tabs.settings');

    expect(button('保存并更换默认')?.disabled).toBe(false);
    await click(radio('gpt-test-pro'));
    expect(button('保存并更换默认')?.disabled).toBe(false);
    await click(radio('gpt-test-mini'));
    expect(button('保存并更换默认')?.disabled).toBe(false);
    await clickText('保存并更换默认');
    await clickText('确认更换');

    expect(mocks.setModel).toHaveBeenCalledWith('coder', 'gpt-test-mini');
    expect(button('保存候选')?.disabled).toBe(true);
  });

  it('saves a selected model through the model endpoint', async () => {
    await render();
    await clickText('projects.tabs.settings');

    expect(button('保存候选')?.disabled).toBe(true);
    await click(radio('gpt-test-mini'));
    expect(button('保存候选')?.disabled).toBe(true);
    await click(radio('gpt-test-pro'));
    expect(button('保存并更换默认')?.disabled).toBe(false);
    await clickText('保存并更换默认');
    expect(mocks.setModel).not.toHaveBeenCalled();
    expect(container.querySelector('[role="alertdialog"]')).not.toBeNull();

    await clickText('取消');
    expect(mocks.setModel).not.toHaveBeenCalled();
    expect(radio('gpt-test-pro').checked).toBe(true);
    expect(button('保存并更换默认')?.disabled).toBe(false);

    await clickText('保存并更换默认');
    await clickText('确认更换');

    expect(mocks.setModel).toHaveBeenCalledWith('coder', 'gpt-test-pro');
    expect(button('保存候选')?.disabled).toBe(true);
    expect(container.textContent).toContain('已从 Bothouse 读回并确认新默认');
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
