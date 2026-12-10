import { act } from 'react';
import { createRoot } from 'react-dom/client';
import { MemoryRouter } from 'react-router-dom';
import { afterEach, describe, expect, it, vi } from 'vitest';
import SetupWizard from './SetupWizard';
import { wizardTexts } from './texts';
import type { WizardRequest } from '@/api/wizard';

// the finish page's 重启生效 swallowed a failed restart and still said 已发出重启
const restart = vi.hoisted(() => ({ fn: vi.fn() }));
vi.stubGlobal('localStorage', { getItem: () => null, setItem: () => {}, removeItem: () => {} });
vi.mock('react-i18next', () => ({ useTranslation: () => ({ t: (k: string) => k, i18n: { language: 'zh', changeLanguage: vi.fn() } }) }));
vi.mock('@/components/library', () => ({ useLibrary: () => ({ lib: { personas: [] }, reload: vi.fn() }), PersonaLibrary: () => null }));
vi.mock('@/api/status', async (original) => ({ ...await original<object>(), restartSystem: restart.fn }));
vi.mock('@/api/wizard', async (original) => ({
  ...await original<object>(),
  getSetupState: async () => ({ projects: [], project_display_names: [], setup: {}, gate_enabled: false }),
  getCLIs: async () => ({ clis: [{ agent_type: 'codex', label: 'Codex', supported: true, login: 'logged_in' }] }),
  getMatrix: async () => ({ vendors: [], matrix: [] }),
  getExistingBots: async () => ({ bots: [] }),
  getLocalHub: async () => ({ running: true, token_known: true, url: 'http://fixture.invalid', managed: true }),
  applyWizard: async (req: WizardRequest) => ({ ok: true, dry_run: !!req.dry_run, saved: !req.dry_run, steps: [], roles: [], jev_ok: false, jev_hint: '',
    restart_required: !req.dry_run }),
}));
(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
let root: ReturnType<typeof createRoot> | undefined;
let container: HTMLDivElement;
afterEach(() => { act(() => root?.unmount()); container?.remove(); restart.fn.mockReset(); });
const T = wizardTexts('zh');
const $ = <E extends Element = HTMLElement>(s: string) => container.querySelector<E>(s);
const button = (text: string) => [...container.querySelectorAll('button')].find((b) => b.textContent === text)!;

describe('restart on the wizard finish page', () => {
  it('shows a failed restart and lets the user retry', async () => {
    container = document.createElement('div'); document.body.append(container); root = createRoot(container);
    await act(async () => root!.render(<MemoryRouter initialEntries={['/setup?add=1&platform=cloud_web']}><SetupWizard /></MemoryRouter>));
    for (let i = 0; i < 4; i++) await act(async () => button(T.next).click()); // platform → hub → CLI → roles → review
    await act(async () => button(T.save).click());

    restart.fn.mockRejectedValueOnce(new Error('bridge not reachable'));
    await act(async () => $<HTMLButtonElement>('[data-testid="wizard-restart"]')!.click());
    expect($('[data-testid="wizard-restart-error"]')?.textContent).toBe('bridge not reachable');
    const btn = $<HTMLButtonElement>('[data-testid="wizard-restart"]')!;
    expect(btn.textContent).toBe(T.restart);
    expect(btn.disabled).toBe(false);

    restart.fn.mockResolvedValueOnce({});
    await act(async () => btn.click());
    expect($('[data-testid="wizard-restart-error"]')).toBeNull();
    expect(btn.textContent).toBe(T.restarted);
    expect(btn.disabled).toBe(true);
  });
});
