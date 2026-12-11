import { act } from 'react';
import { createRoot } from 'react-dom/client';
import { MemoryRouter, Route, Routes, useLocation } from 'react-router-dom';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import RoleList from './RoleList';
import { listRoles } from '@/api/roles';

vi.mock('@/api/roles', () => ({ listRoles: vi.fn(), restartRole: vi.fn(), setRolePaused: vi.fn() }));
vi.mock('@/api/dsh', () => ({
  getDSHSummary: vi.fn(async () => { throw new Error('x'); }), dshStatus: () => 'running', connectedSources: () => [],
  listDSHMembers: vi.fn(async () => ({ members: [] })),
  createDSHMember: vi.fn(), updateDSHMember: vi.fn(), deleteDSHMember: vi.fn(),
  getDSHModelRoutes: vi.fn(async () => ({ routes: [] })), getDSHCliOptions: vi.fn(),
}));
vi.mock('react-i18next', () => ({ useTranslation: () => ({ t: (key: string) => key, i18n: { language: 'zh' } }) }));

(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

let root: ReturnType<typeof createRoot> | undefined;
let container: HTMLDivElement;
afterEach(() => { act(() => root?.unmount()); container?.remove(); vi.resetAllMocks(); });

const Location = () => <span data-testid="here">{useLocation().pathname + useLocation().search}</span>;

async function renderPage() {
  container = document.createElement('div');
  document.body.append(container);
  root = createRoot(container);
  await act(async () => root!.render(
    <MemoryRouter initialEntries={['/roles']}>
      <Routes>
        <Route path="/roles" element={<><RoleList /><Location /></>} />
        <Route path="/setup" element={<Location />} />
      </Routes>
    </MemoryRouter>,
  ));
}

const button = (testid: string) => container.querySelector<HTMLButtonElement>(`[data-testid="${testid}"]`);
const click = async (testid: string) => { await act(async () => button(testid)!.click()); };

beforeEach(() => {
  vi.mocked(listRoles).mockResolvedValue({ roles: [], dsh: { status: 'running' } });
});

describe('roles page add entry', () => {
  it('offers the two add paths behind the single add button', async () => {
    await renderPage();
    expect(container.querySelectorAll('[role="menu"]')).toHaveLength(0);
    await click('roles-add');
    const items = [...container.querySelectorAll('[role="menuitem"]')].map((el) => el.textContent);
    expect(items).toHaveLength(2);
    expect(items[0]).toContain('dshManage.add');
    expect(items[1]).toContain('nav.addRole');
  });

  it('opens the DSH member editor for an existing role', async () => {
    await renderPage();
    await click('roles-add');
    await click('roles-add-dsh');
    expect(document.querySelector('[role="dialog"]')).toBeTruthy();
    expect(container.querySelectorAll('[role="menu"]')).toHaveLength(0);
  });

  it('goes to the setup wizard for a new role', async () => {
    await renderPage();
    await click('roles-add');
    await click('roles-add-new');
    expect(container.querySelector('[data-testid="here"]')?.textContent).toBe('/setup?add=1');
  });
});
