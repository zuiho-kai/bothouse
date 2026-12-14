import { act } from 'react';
import { createRoot } from 'react-dom/client';
import { MemoryRouter } from 'react-router-dom';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { DSHMemberEditor } from './DSHMemberEditor';
import { getDSHModelRoutes } from '@/api/dsh';
import { dshIsSetUp } from '@/api/modules';

vi.mock('react-i18next', () => ({ useTranslation: () => ({ t: (key: string) => key }) }));
vi.mock('@/api/dsh', () => ({ getDSHModelRoutes: vi.fn(), createDSHMember: vi.fn(), updateDSHMember: vi.fn() }));
vi.mock('@/api/modules', () => ({ dshIsSetUp: vi.fn() }));
vi.mock('@/lib/supportedCLIs', () => ({ useSupportedCLIs: () => [], cliDisplay: (_s: unknown, _id: string, d: string) => d }));

(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

let root: ReturnType<typeof createRoot> | null = null;
afterEach(() => { act(() => root?.unmount()); document.body.innerHTML = ''; vi.resetAllMocks(); });

async function mount() {
  const el = document.createElement('div');
  document.body.appendChild(el);
  root = createRoot(el);
  await act(async () => { root!.render(<MemoryRouter><DSHMemberEditor member={null} onClose={() => {}} onSaved={() => {}} /></MemoryRouter>); });
  return document.body;
}

// #8 (3090): with DSH not reachable the dialog said so twice and still let you fill and save into a 503.
describe('DSHMemberEditor when DSH is not reachable', () => {
  it('says why once, offers 打开 DSH, and locks the form', async () => {
    vi.mocked(getDSHModelRoutes).mockRejectedValue(new Error('DSH 没在跑'));
    vi.mocked(dshIsSetUp).mockResolvedValue(true);
    const body = await mount();
    const note = body.querySelector('[data-testid="dsh-member-unavailable"]')!;
    expect(note.textContent).toContain('DSH 没在跑');
    expect(note.textContent).toContain('dshManage.openDsh');
    expect(body.textContent!.split('DSH 没在跑').length - 1).toBe(1);
    expect(body.querySelector('input')!.matches(':disabled')).toBe(true);
    expect(body.querySelector<HTMLButtonElement>('button[type="submit"]')!.disabled).toBe(true);
  });

  it('points to the plugins page when DSH is not set up here', async () => {
    vi.mocked(getDSHModelRoutes).mockRejectedValue(new Error('DSH 没在跑'));
    vi.mocked(dshIsSetUp).mockResolvedValue(false);
    const body = await mount();
    const note = body.querySelector('[data-testid="dsh-member-unavailable"]')!;
    expect(note.textContent).toContain('dshManage.notSetUp');
    expect(note.querySelector('a')!.getAttribute('href')).toBe('/plugins');
  });

  it('keeps the form open when DSH answers', async () => {
    vi.mocked(getDSHModelRoutes).mockResolvedValue({ routes: [] } as never);
    const body = await mount();
    expect(body.querySelector('[data-testid="dsh-member-unavailable"]')).toBeNull();
    expect(body.querySelector('input')!.matches(':disabled')).toBe(false);
  });
});
