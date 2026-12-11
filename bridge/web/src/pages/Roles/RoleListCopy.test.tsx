import { act } from 'react';
import { createRoot, type Root } from 'react-dom/client';
import { MemoryRouter } from 'react-router-dom';
import { afterEach, describe, expect, it, vi } from 'vitest';
import RoleList from './RoleList';

// #3100: the team page speaks the user's language and shows no internal ids.
const mocks = vi.hoisted(() => ({ roles: vi.fn(), members: vi.fn() }));
vi.mock('react-i18next', () => ({ useTranslation: () => ({ t: (key: string, def?: unknown) => typeof def === 'string' ? def : key, i18n: { language: 'zh' } }) }));
vi.mock('@/api/roles', () => ({ listRoles: mocks.roles, getRoleQuotas: async () => ({ roles: {}, members: {} }), restartRole: vi.fn(), setRolePaused: vi.fn() }));
vi.mock('@/api/dsh', async importOriginal => ({
  ...await importOriginal<typeof import('@/api/dsh')>(),
  listDSHMembers: mocks.members,
  getDSHSummary: vi.fn(async () => ({ members: [], channels: [] })),
}));
(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

let root: Root | undefined; let container: HTMLDivElement | undefined;
afterEach(() => { act(() => root?.unmount()); container?.remove(); vi.resetAllMocks(); });
async function render() {
  container = document.createElement('div'); document.body.append(container); root = createRoot(container);
  await act(async () => root!.render(<MemoryRouter><RoleList /></MemoryRouter>));
  await act(async () => {});
  return container;
}
const base = { model: '', online: true, busy: false, paused: false, current_task: '', sessions_count: 0 };

describe('team page copy (#3100)', () => {
  it('shows no developer notes, project ids or platform ids', async () => {
    mocks.roles.mockResolvedValue({ roles: [{ ...base, name: 'codex-cli', display_name: 'Coder', agent_type: 'codex', platforms: [{ name: 'cloud_web', ready: true }] }] });
    mocks.members.mockResolvedValue({ members: [] });
    const text = (await render()).textContent ?? '';
    expect(text).toContain('Coder');
    expect(text).toContain('Cloud Web');
    expect(text).not.toContain('codex-cli');
    expect(text).not.toContain('cloud_web');
    expect(text).not.toContain('全局忙闲唯一页');
    expect(text).not.toContain('项目页');
  });

  it('shows no member source and no "no desired configuration" line', async () => {
    mocks.roles.mockResolvedValue({ roles: [{ ...base, name: 'dsh:helper', display_name: 'helper', agent_type: 'dsh', platforms: [], source: 'dsh' }], dsh: { status: 'running' } });
    mocks.members.mockResolvedValue({ members: [{ id: 'helper', name: 'helper', source: 'ui', can_edit: true, can_delete: true, persona: '', cli: null, model: null, cliConfig: null, apply: { timing: 'next_turn', status: 'not_configured' } }] });
    const text = (await render()).textContent ?? '';
    expect(text).toContain('helper');
    expect(text).not.toContain('dshManage.source');
    expect(text).not.toContain('dshManage.apply_not_configured');
    expect(container?.querySelector('a[href="/roles/dsh/helper"]')?.textContent).toContain('角色设置');
  });
});
