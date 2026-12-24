import { act } from 'react';
import { createRoot } from 'react-dom/client';
import { MemoryRouter } from 'react-router-dom';
import { afterEach, describe, expect, it, vi } from 'vitest';
import RoleList from './RoleList';
import { updateProject } from '@/api/projects';
import { getRoleQuotas, listRoles, type RoleInfo } from '@/api/roles';
import { listModels, setModel } from '@/api/providers';

vi.mock('@/api/providers', () => ({ listModels: vi.fn(), setModel: vi.fn() }));

vi.mock('@/api/roles', () => ({
  listRoles: vi.fn(),
  getRoleQuotas: vi.fn(),
  restartRole: vi.fn(),
  setRolePaused: vi.fn(),
}));
vi.mock('@/api/dsh', async importOriginal => ({
  ...await importOriginal<typeof import('@/api/dsh')>(),
  getDSHSummary: vi.fn(async () => ({ members: [], channels: [] })),
  listDSHMembers: vi.fn(async () => ({ members: [] })),
}));
vi.mock('@/api/projects', async importOriginal => ({
  ...await importOriginal<typeof import('@/api/projects')>(),
  updateProject: vi.fn(),
  listAgentTypes: async () => ({
    agents: ['codex'], platforms: [],
    permissions: { codex: { default_mode: 'suggest', modes: [{ key: 'suggest', access: 'ask' }, { key: 'auto-edit', access: 'edit' }] } },
  }),
}));

vi.mock('react-i18next', () => ({
  useTranslation: () => ({ t: (_key: string, def?: string | { defaultValue?: string; count?: number }, opts?: Record<string, unknown>) => typeof def === 'string' ? def.replace(/\{\{(\w+)\}\}/g, (_m, k: string) => String(opts?.[k] ?? '')) : def?.defaultValue ? def.defaultValue.replace('{{count}}', String(def.count ?? '')) : _key, i18n: { language: 'zh' } }),
}));

(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const containers: HTMLDivElement[] = [];
const roots: ReturnType<typeof createRoot>[] = [];

afterEach(() => {
  act(() => roots.splice(0).forEach((root) => root.unmount()));
  containers.splice(0).forEach((container) => container.remove());
  vi.resetAllMocks();
});

async function renderRoleList() {
  const container = document.createElement('div');
  document.body.append(container);
  containers.push(container);
  const root = createRoot(container);
  roots.push(root);
  await act(async () => {
    root.render(
      <MemoryRouter>
        <RoleList />
      </MemoryRouter>
    );
  });
  return container;
}

it('shows the conversation model while editing the role default on demand', async () => {
  vi.mocked(listRoles).mockResolvedValue({ roles: [{
    name: 'codex',
    agent_type: 'codex',
    model: 'role-default',
    conversation_model: 'conversation-model',
    online: true,
    busy: false,
    paused: false,
    current_task: '',
    platforms: [],
    sessions_count: 1,
  }] });
  const container = await renderRoleList();
  expect(container.textContent).toContain('conversation-model');
  expect(container.textContent).not.toContain('role-default');
  expect(container.querySelector('a[href="/roles/bridge/codex?tab=providers"]')?.textContent).toBe('conversation-model');
  expect(container.textContent).not.toContain('dshManage.unavailable');
  expect(listModels).not.toHaveBeenCalled();
  vi.mocked(listModels)
    .mockResolvedValueOnce({ models: ['role-default', 'new-model'], current: 'role-default' })
    .mockResolvedValueOnce({ models: ['role-default', 'new-model'], current: 'role-default' })
    .mockResolvedValueOnce({ models: ['role-default', 'new-model'], current: 'role-default' })
    .mockResolvedValue({ models: ['role-default', 'new-model'], current: 'new-model' });
  vi.mocked(setModel).mockResolvedValue({ model: 'new-model', message: 'saved' });
  const trigger = container.querySelector<HTMLButtonElement>('button[title="projects.changeModel"]');
  expect(trigger?.textContent).toContain('projects.changeModel');
  await act(async () => trigger!.click());
  expect(listModels).toHaveBeenCalledWith('codex');
  const defaultRadio = document.querySelector<HTMLInputElement>('[role="dialog"] input[type="radio"][aria-label="设默认 role-default"]')!;
  expect(defaultRadio.checked).toBe(true);
  const newRadio = document.querySelector<HTMLInputElement>('[role="dialog"] input[type="radio"][aria-label="设默认 new-model"]')!;
  await act(async () => newRadio.click());
  const save = [...document.querySelectorAll<HTMLButtonElement>('[role="dialog"] button')].find(b => b.textContent === '保存并更换默认');
  await act(async () => save!.click());
  expect(setModel).not.toHaveBeenCalled();
  const confirm = [...document.querySelectorAll<HTMLButtonElement>('[role="dialog"] button')].find(b => b.textContent === '确认更换');
  await act(async () => confirm!.click());
  expect(setModel).toHaveBeenCalledWith('codex', 'new-model');
  expect(container.textContent).toContain('conversation-model');
});

it('renders member summaries only for DSH role cards', async () => {
  vi.mocked(listRoles).mockResolvedValue({
    roles: [
      {
        name: 'codex',
        agent_type: 'codex',
        model: 'gpt-5',
        online: true,
        busy: false,
        paused: false,
        current_task: '',
        platforms: [],
        sessions_count: 1,
      },
      {
        name: 'dsh:helper',
        display_name: 'helper',
        agent_type: 'dsh',
        model: 'gpt-5',
        online: true,
        busy: false,
        paused: false,
        current_task: '',
        platforms: [],
        sessions_count: 0,
        source: 'dsh',
      },
    ],
  });
  const container = await renderRoleList();
  const cards = [...container.querySelectorAll('article')];
  expect(cards).toHaveLength(2);
  expect(cards[0].textContent).not.toContain('dshManage.unavailable');
  expect(cards[1].textContent).toContain('dshManage.unavailable');
});

it('saves only the permission mode when changed on a member card', async () => {
  const role: RoleInfo = {
    name: 'codex', agent_type: 'codex', model: '', online: true, busy: false,
    paused: false, current_task: '', platforms: [], sessions_count: 0, permission_mode: 'default',
  };
  vi.mocked(listRoles).mockResolvedValue({ roles: [role] });
  vi.mocked(updateProject).mockResolvedValue({ status: 'ok' });
  const container = await renderRoleList();
  const picker = container.querySelector<HTMLSelectElement>('select[aria-label="projects.agentMode · codex"]')!;
  expect(picker.value).toBe('suggest');
  expect(picker.selectedOptions[0].text).toBe('需批准');
  expect([...picker.options].map(option => option.value)).toEqual(['suggest', 'auto-edit']);

  vi.mocked(listRoles).mockResolvedValue({ roles: [{ ...role, permission_mode: 'auto-edit' }] });
  await act(async () => {
    picker.value = 'auto-edit';
    picker.dispatchEvent(new Event('change', { bubbles: true }));
  });
  expect(updateProject).toHaveBeenCalledExactlyOnceWith('codex', { mode: 'auto-edit' });
  expect(picker.value).toBe('auto-edit');
});

describe('RoleList quota display', () => {
  it('displays both 5h and week quota when present', async () => {
    const roles: RoleInfo[] = [
      {
        name: 'gjiang',
        display_name: '大豆包',
        agent_type: 'gemini',
        model: 'gemini-2.5-pro',
        online: true,
        busy: false,
        current_task: '空闲',
        paused: false,
        platforms: [{ name: 'web', ready: true }],
        sessions_count: 1,
        quota: {
          windows: [
            { name: '5小时', label: '5h', used_percent: 5, remaining_percent: 95, window_seconds: 18000 },
            { name: '周额度', label: '周', used_percent: 20, remaining_percent: 80, window_seconds: 604800 },
          ],
        },
      },
    ];
    vi.mocked(listRoles).mockResolvedValue({ roles });

    const container = await renderRoleList();
    const quotaSection = container.querySelector('[data-testid="role-quota-gjiang"]');
    expect(quotaSection).not.toBeNull();
    expect(quotaSection?.textContent).toContain('模型额度：');
    expect(quotaSection?.textContent).toContain('5h');
    expect(quotaSection?.textContent).toContain('剩 95%');
    expect(quotaSection?.textContent).toContain('周');
    expect(quotaSection?.textContent).toContain('剩 80%');
  });

  it('displays single quota window when partially available', async () => {
    const roles: RoleInfo[] = [
      {
        name: 'deep',
        display_name: '肥鱼',
        agent_type: 'deepseek',
        model: 'deepseek-chat',
        online: true,
        busy: false,
        current_task: '空闲',
        paused: false,
        platforms: [{ name: 'qq', ready: true }],
        sessions_count: 1,
        quota: {
          windows: [
            { name: '5小时', label: '5h', used_percent: 10, remaining_percent: 90, window_seconds: 18000 },
          ],
        },
      },
    ];
    vi.mocked(listRoles).mockResolvedValue({ roles });

    const container = await renderRoleList();
    const quotaSection = container.querySelector('[data-testid="role-quota-deep"]');
    expect(quotaSection).not.toBeNull();
    expect(quotaSection?.textContent).toContain('5h');
    expect(quotaSection?.textContent).toContain('剩 90%');
    expect(quotaSection?.textContent).not.toContain('周');
  });

  it('displays 0% remaining correctly without treating 0 as missing', async () => {
    const roles: RoleInfo[] = [
      {
        name: 'claude',
        display_name: 'C酱',
        agent_type: 'claude',
        model: 'claude-3-7-sonnet',
        online: true,
        busy: false,
        current_task: '空闲',
        paused: false,
        platforms: [{ name: 'discord', ready: true }],
        sessions_count: 1,
        quota: {
          windows: [
            { name: '5小时', label: '5h', used_percent: 100, remaining_percent: 0, window_seconds: 18000 },
          ],
        },
      },
    ];
    vi.mocked(listRoles).mockResolvedValue({ roles });

    const container = await renderRoleList();
    const quotaSection = container.querySelector('[data-testid="role-quota-claude"]');
    expect(quotaSection).not.toBeNull();
    expect(quotaSection?.textContent).toContain('5h');
    expect(quotaSection?.textContent).toContain('剩 0%');
  });

  it('explains when either no quota or an empty quota is returned', async () => {
    const roles: RoleInfo[] = [
      {
        name: 'role-no-quota',
        agent_type: 'custom',
        model: 'custom-model',
        online: true,
        busy: false,
        current_task: '空闲',
        paused: false,
        platforms: [],
        sessions_count: 0,
      },
      {
        name: 'role-empty-quota',
        agent_type: 'custom',
        model: 'custom-model',
        online: true,
        busy: false,
        current_task: '空闲',
        paused: false,
        platforms: [],
        sessions_count: 0,
        quota: { windows: [] },
      },
    ];
    vi.mocked(listRoles).mockResolvedValue({ roles });

    const container = await renderRoleList();
    expect(container.querySelector('[data-testid="role-quota-role-no-quota"]')?.textContent).toContain('当前接入没有可用的额度数据');
    expect(container.querySelector('[data-testid="role-quota-role-empty-quota"]')?.textContent).toContain('当前接入没有可用的额度数据');
  });

  it('makes one quota request per refresh and uses its results across the cards', async () => {
    const base: RoleInfo = {
      name: 'relay', agent_type: 'dsh', model: 'm', online: true, busy: false,
      current_task: '', paused: false, platforms: [], sessions_count: 0,
    };
    vi.mocked(listRoles).mockResolvedValue({ roles: [
      { ...base, quota: { kind: 'api' } },
      { ...base, name: 'dsh:helper', source: 'dsh' },
      { ...base, name: 'dsh:offline', source: 'dsh' },
    ] });
    vi.mocked(getRoleQuotas).mockResolvedValue({
      roles: { relay: { quota: { kind: 'api', balance: { currency: 'USD', amount: 0 } } } },
      members: { helper: { quota: { kind: 'api' } }, offline: { quota: null, failed: true } },
    });
    const container = await renderRoleList();
    expect(getRoleQuotas).toHaveBeenCalledExactlyOnceWith(['relay'], ['helper', 'offline']);
    expect(container.querySelector('[data-testid="role-quota-relay"]')?.textContent).toContain('USD 0.00');
    expect(container.querySelector('[data-testid="role-quota-dsh:helper"]')?.textContent).toContain('服务商没有返回账户余额');
    expect(container.querySelector('[data-testid="role-quota-dsh:offline"]')?.textContent).toContain('暂时无法读取额度');
    await act(async () => window.dispatchEvent(new Event('cc:refresh')));
    expect(getRoleQuotas).toHaveBeenCalledTimes(2);
  });
});
