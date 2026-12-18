import { act } from 'react';
import { createRoot } from 'react-dom/client';
import { MemoryRouter, Route, Routes } from 'react-router-dom';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import ProjectDetail from './ProjectDetail';
import { activateProvider, addProvider } from '@/api/providers';

// #636: the providers tab said "No providers configured for this project" while the add dialog said
// "All global providers are already linked". Both are explained by agent_types: a global provider only serves
// the CLIs it lists (config.go ResolveProviderRefs), and provider_refs keeps the name after the backend starts
// skipping it. The two views must tell the same story.
const state: {
  project: Record<string, unknown>;
  providers: unknown[];
  globals: unknown[];
  savedRefs: string[][];
  saveRefsError: string;
} = { project: {}, providers: [], globals: [], savedRefs: [], saveRefsError: '' };

vi.mock('react-i18next', () => ({ useTranslation: () => ({ t: (key: string, fallback?: string | { defaultValue?: string }) => typeof fallback === 'string' ? fallback : fallback?.defaultValue ?? key, i18n: { language: 'zh', changeLanguage: vi.fn() } }) }));
vi.mock('@/api/projects', () => ({
  getProject: async () => state.project,
  updateProject: vi.fn(),
  deleteProject: vi.fn(),
  listAgentTypes: async () => ({ agents: ['codex', 'claudecode'], platforms: [] }),
  shownName: (p?: { display_name?: string; name?: string } | null) => p?.display_name || p?.name || '',
}));
vi.mock('@/api/providers', () => ({
  listProviders: async () => ({ providers: state.providers, active_provider: '' }),
  listModels: async () => ({ models: ['gpt-5'], current: 'gpt-5' }),
  addProvider: vi.fn(), removeProvider: vi.fn(), activateProvider: vi.fn(),
  listGlobalProviders: async () => ({ providers: state.globals }),
  saveProviderRefs: async (_name: string, refs: string[]) => {
    state.savedRefs.push(refs);
    if (state.saveRefsError) throw new Error(state.saveRefsError);
    return { message: 'ok' };
  },
  setModel: vi.fn(),
}));
vi.mock('@/api/heartbeat', () => ({
  getHeartbeat: async () => null, pauseHeartbeat: vi.fn(), resumeHeartbeat: vi.fn(),
  triggerHeartbeat: vi.fn(), setHeartbeatInterval: vi.fn(),
}));
vi.mock('@/api/status', () => ({ restartSystem: vi.fn() }));
vi.mock('@/api/roles', () => ({ listRoles: async () => ({ roles: [] }) }));
(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const project = (agentType: string, providerRefs: string[]) => ({
  name: 'deepseek-DSH', display_name: 'deepseek-DSH', name_customized: false, agent_type: agentType,
  work_dir: '/tmp/work', agent_mode: 'default', provider_refs: providerRefs, platforms: [], sessions_count: 0,
  active_session_keys: [], platform_configs: [],
  settings: { admin_from: '', language: 'zh', disabled_commands: [] },
});

let root: ReturnType<typeof createRoot> | undefined;
let container: HTMLDivElement;
beforeEach(() => {
  state.project = project('codex', []);
  state.providers = [];
  state.globals = [];
  state.savedRefs = [];
  state.saveRefsError = '';
  vi.mocked(activateProvider).mockClear();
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
    <MemoryRouter initialEntries={['/projects/deepseek-DSH']}>
      <Routes><Route path="/projects/:name" element={<ProjectDetail />} /></Routes>
    </MemoryRouter>,
  ));
  await act(async () => {});
};
// The add-provider dialog is a createPortal into document.body, so query the whole document.
const clickText = async (text: string) => {
  const el = [...document.body.querySelectorAll('button')].find((b) => b.textContent?.includes(text));
  expect(el).toBeTruthy();
  await act(async () => el!.click());
};
const text = () => document.body.textContent || '';

describe('project providers vs "link global" dialog (#636)', () => {
  it('says there are no global providers instead of claiming all are linked', async () => {
    await render();
    await clickText('providers.model');
    expect(text()).toContain('No providers configured for this project.');
    await clickText('providers.add');
    expect(text()).toContain('No global providers yet. Create one on the Providers page first.');
    expect(text()).not.toContain('All global providers are already linked.');
  });

  it('explains that the linked providers do not fit the agent type instead of calling the project empty', async () => {
    // The reported state: the ref is still linked, but the provider only serves claudecode, so the project's
    // resolved provider list is empty while the dialog used to say everything was linked.
    state.project = project('codex', ['gpt5']);
    state.globals = [{ name: 'gpt5', model: 'gpt-5', agent_types: ['claudecode'] }];
    await render();
    await clickText('providers.model');
    expect(text()).toContain('Linked global providers do not match this project\'s agent type.');
    expect(text()).not.toContain('No providers configured for this project.');
    await clickText('providers.add');
    expect(text()).toContain('Linked global providers do not match this project\'s agent type.');
    expect(text()).not.toContain('All global providers are already linked.');
  });

  it('still says all linked when every global provider really is linked', async () => {
    state.project = project('codex', ['gpt5']);
    state.globals = [{ name: 'gpt5', model: 'gpt-5', agent_types: ['codex'] }];
    state.providers = [{ name: 'gpt5', active: true, model: 'gpt-5', base_url: '' }];
    await render();
    await clickText('providers.model');
    expect(text()).toContain('gpt5');
    await clickText('providers.add');
    expect(text()).toContain('All global providers are already linked.');
    expect(text()).not.toContain('No global provider matches this project\'s agent type.');
  });

  it('offers a compatible unlinked global provider and links it', async () => {
    state.globals = [{ name: 'gpt5', model: 'gpt-5', agent_types: ['codex'] }];
    await render();
    await clickText('providers.model');
    await clickText('providers.add');
    expect(text()).not.toContain('No global providers yet.');
    await clickText('gpt5');
    expect(state.savedRefs).toEqual([['gpt5']]);
  });

  it('marks an incomplete provider and does not activate it', async () => {
    state.providers = [{
      name: 'empty', active: false, model: '', base_url: '',
      incomplete: true, missing: ['api_key', 'base_url', 'model'],
    }];
    await render();
    await clickText('providers.model');
    expect(text()).toContain('providers.incomplete');
    expect(text()).toContain('providers.missingFields');
    await clickText('providers.activate');
    expect(activateProvider).not.toHaveBeenCalled();
    expect(text()).toContain('providers.incompleteError');
  });

  it('shows why an incomplete provider cannot be linked without sending the refs update', async () => {
    state.globals = [{
      name: 'empty', model: '', base_url: '', agent_types: ['codex'],
      incomplete: true, missing: ['api_key', 'base_url', 'model'],
    }];
    await render();
    await clickText('providers.model');
    await clickText('providers.add');
    await clickText('empty');
    expect(state.savedRefs).toEqual([]);
    expect(text()).toContain('providers.incompleteError');
    await clickText('Add custom');
    expect(text()).not.toContain('providers.incompleteError');
  });

  it('revalidates custom settings while keeping failed saves visible', async () => {
    await render();
    await clickText('providers.model');
    await clickText('providers.add');
    await clickText('Add custom');
    const dialog = document.querySelector('[role="dialog"]')!;
    const fill = async (input: Element, value: string) => act(async () => {
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!.call(input, value);
      input.dispatchEvent(new Event('input', { bubbles: true }));
    });
    const submit = [...dialog.querySelectorAll('button')].find(b => b.textContent === 'providers.add')!;
    await fill(dialog.querySelector('input')!, 'custom');
    await act(async () => submit.click());
    expect(dialog.textContent).toContain('providers.incompleteError');
    await fill(dialog.querySelector('input[placeholder="https://api.example.com"]')!, 'https://example.test');
    expect(dialog.textContent).not.toContain('providers.incompleteError');
    vi.mocked(addProvider).mockRejectedValueOnce(new Error('disk full'));
    await act(async () => submit.click());
    expect(dialog.textContent).toContain('disk full');
  });

  it('shows a refs save error and keeps the link dialog open', async () => {
    state.globals = [{ name: 'gpt5', model: 'gpt-5', agent_types: ['codex'] }];
    state.saveRefsError = 'disk full';
    await render();
    await clickText('providers.model');
    await clickText('providers.add');
    await clickText('gpt5');
    expect(state.savedRefs).toEqual([['gpt5']]);
    expect(text()).toContain('disk full');
  });
});
