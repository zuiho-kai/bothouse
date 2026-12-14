import { act } from 'react';
import { createRoot } from 'react-dom/client';
import { MemoryRouter } from 'react-router-dom';
import { afterEach, describe, expect, it, vi } from 'vitest';
import SetupWizard from './SetupWizard';
import { wizardTexts } from './texts';

const mocks = vi.hoisted(() => ({
  fresh: true,
  clis: [] as Array<{ agent_type: string; label: string; supported: boolean; login: string; version?: string }>,
  supported: [
    { agent_type: 'claudecode', label: 'Claude Code', display: 'Claude Code', bins: ['claude'], install: 'npm i -g @anthropic-ai/claude-code', login: 'claude' },
    { agent_type: 'codex', label: 'Codex', display: 'Codex CLI', bins: ['codex'], install: 'npm i -g @openai/codex', login: 'codex login' },
    { agent_type: 'dsh', label: 'DSH (DeepSeek Harness)', display: 'DSH CLI', bins: ['dsh'], install: 'npm i -g @deepseek-ai/dsh@latest', login: 'dsh' },
    { agent_type: 'iflow', label: 'iFlow', display: 'iFlow', bins: ['iflow'], install: 'npm i -g @iflow-ai/iflow-cli', login: '' },
  ],
  saveDSHApi: vi.fn(async () => ({ mode: 'official', login: 'logged_in' })),
  loginCLI: vi.fn(async () => ({ state: 'logged_in' })),
}));

vi.stubGlobal('localStorage', { getItem: () => null, setItem: () => {}, removeItem: () => {} });
vi.mock('react-i18next', () => ({ useTranslation: () => ({ t: (k: string) => k, i18n: { language: 'zh', changeLanguage: vi.fn() } }) }));
vi.mock('@/components/library', () => ({ useLibrary: () => ({ lib: { personas: [] }, reload: vi.fn() }), PersonaLibrary: () => null }));
vi.mock('@/api/channelPage', () => ({
  getChannelPage: async () => ({ offered: true, fresh: mocks.fresh, first_run: mocks.fresh }),
  openChannelPage: vi.fn(async () => ({ url: '/dsh/collab' })),
}));
vi.mock('@/api/wizard', async (original) => ({
  ...await original<object>(),
  getSetupState: async () => ({ projects: mocks.fresh ? [] : ['main'], project_display_names: mocks.fresh ? [] : ['Main'], setup: {}, gate_enabled: false }),
  getCLIs: async () => ({ clis: mocks.clis, supported: mocks.supported }),
  getMatrix: async () => ({ vendors: [], matrix: [] }),
  getExistingBots: async () => ({ bots: [] }),
  saveDSHApi: mocks.saveDSHApi,
  loginCLI: mocks.loginCLI,
  getCLILogin: vi.fn(async () => ({ state: 'logged_in' })),
}));

(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
let root: ReturnType<typeof createRoot> | undefined;
let container: HTMLDivElement;

afterEach(() => {
  act(() => root?.unmount());
  container?.remove();
  mocks.fresh = true;
  mocks.clis = [];
  mocks.saveDSHApi.mockClear();
  mocks.loginCLI.mockClear();
});

const mount = async (entry = '/setup') => {
  container = document.createElement('div');
  document.body.append(container);
  root = createRoot(container);
  await act(async () => root!.render(<MemoryRouter initialEntries={[entry]}><SetupWizard /></MemoryRouter>));
};

describe('SetupWizard #3128 pack', () => {
  it('#3092 & #3095: revisit lands on Add Platform with platform cards at top, QQ folded, CLI list collapsed, and iFlow hidden', async () => {
    mocks.fresh = false;
    mocks.clis = [{ agent_type: 'codex', label: 'Codex', supported: true, login: 'logged_in' }];
    await mount('/setup');
    expect(container.querySelector('h1')?.textContent).toBe('添加平台');
    expect(container.querySelector('.setup-steps')).toBeNull();
    expect(container.querySelector('.setup-welcome')).toBeNull();
    const discord = container.querySelector('[data-testid="platform-discord"]')!;
    const cliDetails = container.querySelector<HTMLDetailsElement>('[data-testid="cli-prereq-details"]')!;
    const adv = container.querySelector<HTMLDetailsElement>('[data-testid="platform-advanced"]')!;
    expect(cliDetails.open).toBe(false);
    expect(adv.open).toBe(false);
    expect(discord.compareDocumentPosition(cliDetails) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    expect(container.querySelector('[data-testid="cli-prereq-iflow"]')).toBeNull();
  });

  it('#3093: DSH CLI uses API key connection form and Codex offers one-click login', async () => {
    mocks.clis = [
      { agent_type: 'dsh', label: 'DSH (DeepSeek Harness)', supported: true, login: 'not_logged_in' },
      { agent_type: 'codex', label: 'Codex', supported: true, login: 'not_logged_in' },
    ];
    await mount('/setup');
    const dshRow = container.querySelector('[data-testid="cli-prereq-dsh"]')!;
    expect(dshRow.textContent).toContain('还没接 API');
    expect(dshRow.textContent).not.toContain('在终端运行并登录：dsh');

    await act(async () => container.querySelector<HTMLButtonElement>('[data-testid="cli-dsh-api-btn"]')!.click());
    const keyInput = container.querySelector<HTMLInputElement>('[data-testid="cli-dsh-api-key"]')!;
    await act(async () => {
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!.call(keyInput, 'sk-test-123');
      keyInput.dispatchEvent(new Event('input', { bubbles: true }));
    });
    await act(async () => container.querySelector<HTMLButtonElement>('[data-testid="cli-dsh-api-save"]')!.click());
    expect(mocks.saveDSHApi).toHaveBeenCalledWith({ mode: 'official', api_key: 'sk-test-123' });

    await act(async () => container.querySelector<HTMLButtonElement>('[data-testid="cli-login-codex"]')!.click());
    expect(mocks.loginCLI).toHaveBeenCalledWith('codex');
  });

  it('#3094: replaces internal jargon in zh/en/ja wizard copy', () => {
    for (const lang of ['zh', 'en', 'ja']) {
      const t = wizardTexts(lang);
      expect(t.discordDesc).not.toMatch(/一主多 sub|Main \+ subs|gate/i);
      expect(t.steps.join(' ')).not.toMatch(/主角色|判断模型|Primary role|Judge model|メインロール|判定モデル/);
      expect(t.manualOther).not.toMatch(/其他平台（手动）|Other platforms \(manual\)|その他のプラットフォーム（手動）/);
    }
  });
});
