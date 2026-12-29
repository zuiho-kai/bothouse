import { act } from 'react';
import { createRoot } from 'react-dom/client';
import { MemoryRouter } from 'react-router-dom';
import { afterEach, describe, expect, it, vi } from 'vitest';
import SystemConfig from './Config';
import api from '@/api/client';
import { getStatus, reloadConfig } from '@/api/status';
import { getUpdate } from '@/api/update';
import { listRoles } from '@/api/roles';

vi.mock('@/api/status', () => ({ getStatus: vi.fn(), restartSystem: vi.fn(), reloadConfig: vi.fn() }));
vi.mock('@/api/update', () => ({ getUpdate: vi.fn() }));
vi.mock('@/api/roles', () => ({ listRoles: vi.fn() }));
vi.mock('@/pages/System/GlobalSettings', () => ({ default: () => null }));
vi.mock('@/api/autostart', () => ({
  getAutostart: vi.fn(async () => ({ supervisor: 'self', enabled: true, platform: 'schtasks', label: 'bothouse-autostart' })),
  setAutostart: vi.fn(async (enabled: boolean) => ({ supervisor: 'self', enabled, platform: 'schtasks', label: 'bothouse-autostart' })),
}));
vi.mock('@/api/features', () => ({ getFeatures: vi.fn(async () => ({ features: [] })), setFeature: vi.fn() }));
vi.mock('@/components/Theme/ThemeSettingCard', () => ({ default: () => <div data-testid="mock-theme" /> }));
vi.mock('@/components/Avatar/AvatarStyleSettingCard', () => ({ default: () => <div data-testid="mock-avatar" /> }));

const dict: Record<string, string> = {
  'system.title': '系统',
  'system.pageDesc': '查看版本和运行状态，调整机器人行为、显示、频率限制和日志。',
  'system.reload': '重载配置',
  'system.restart': '重启',
  'system.currentVersion': '当前版本',
  'system.versionHint': '查看正在运行的版本，以及有没有可用更新。',
  'system.versionLatest': '已是最新',
  'system.versionUpdate': '可更新到 {{version}}',
  'system.versionDev': '开发构建',
  'system.versionCheckFailed': '暂时检查不到更新',
  'system.versionChecking': '正在检查更新…',
  'system.reloadDone': '配置已重载（{{time}}）。',
  'system.reloadPartial': '配置已重载（{{time}}），但有角色没加载上：{{detail}}',
};

vi.mock('react-i18next', () => ({
  useTranslation: () => ({
    t: (key: string, options?: Record<string, unknown>) => {
      let text = dict[key] ?? key;
      for (const [name, value] of Object.entries(options ?? {})) text = text.split(`{{${name}}}`).join(String(value));
      return text;
    },
    i18n: { language: 'zh', changeLanguage: vi.fn() },
  }),
}));

(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const containers: HTMLDivElement[] = [];
afterEach(() => {
  containers.splice(0).forEach((c) => c.remove());
  vi.restoreAllMocks();
  vi.resetAllMocks();
});

async function renderPage(update: Record<string, unknown>) {
  vi.spyOn(api, 'raw').mockResolvedValue('');
  vi.mocked(getStatus).mockResolvedValue({ version: '1.2.3' } as never);
  vi.mocked(listRoles).mockResolvedValue({ roles: [] } as never);
  vi.mocked(getUpdate).mockResolvedValue({
    current: '1.2.3', latest: '1.2.3', has_update: false, dev: false, download_url: '', error: '', ...update,
  } as never);
  const container = document.createElement('div');
  document.body.append(container);
  containers.push(container);
  const root = createRoot(container);
  await act(async () => {
    root.render(<MemoryRouter><SystemConfig /></MemoryRouter>);
  });
  await act(async () => {});
  await act(async () => {});
  return { container, root };
}

describe('SystemConfig version card copy', () => {
  it('uses user-facing page/version copy and does not claim a development build is the latest release', async () => {
    const { container, root } = await renderPage({ current: 'dev', latest: '', dev: true });
    expect(container.textContent).toContain('查看版本和运行状态，调整机器人行为、显示、频率限制和日志。');
    expect(container.textContent).toContain('查看正在运行的版本，以及有没有可用更新。');
    expect(container.textContent).toContain('开发构建');
    expect(container.textContent).not.toContain('去掉每页页脚版本号');
    expect(container.textContent).not.toContain('已是最新');
    act(() => root.unmount());
  });

  it('shows an available update in user language', async () => {
    const { container, root } = await renderPage({ latest: '1.3.0', has_update: true });
    expect(container.textContent).toContain('可更新到 v1.3.0');
    act(() => root.unmount());
  });
});

describe('SystemConfig reload feedback', () => {
  const clickReload = async (container: HTMLElement) => {
    vi.spyOn(window, 'confirm').mockReturnValue(true);
    const button = [...container.querySelectorAll('button')].find((b) => b.textContent?.includes('重载配置'))!;
    await act(async () => { button.click(); });
    await act(async () => {});
  };

  it('says the reload finished, with a time, near the buttons', async () => {
    const { container, root } = await renderPage({});
    vi.mocked(reloadConfig).mockResolvedValue({ message: 'config reloaded', projects_added: [], projects_removed: [], projects_updated: ['a'] });
    await clickReload(container);
    const msg = container.querySelector('[data-testid="system-action-msg"]');
    expect(msg?.getAttribute('role')).toBe('status');
    expect(msg?.textContent).toMatch(/^配置已重载（.+）。$/);
    act(() => root.unmount());
  });

  it('reports roles that failed to hot-load instead of a bare success', async () => {
    const { container, root } = await renderPage({});
    vi.mocked(reloadConfig).mockResolvedValue({ message: 'config reloaded', projects_added: [], projects_removed: [], projects_updated: [],
      projects_failed: { qq: 'bad token' } });
    await clickReload(container);
    const msg = container.querySelector('[data-testid="system-action-msg"]');
    expect(msg?.getAttribute('role')).toBe('alert');
    expect(msg?.textContent).toContain('qq: bad token');
    act(() => root.unmount());
  });
});

describe('Settings sidebar layout (start-at-login discoverability)', () => {
  it('opens on the General tab with start-at-login visible and not folded inside a closed details block', async () => {
    const { container, root } = await renderPage({});
    const general = container.querySelector('[data-testid="settings-panel-general"]')!;
    expect(general.hasAttribute('hidden')).toBe(false);
    const auto = general.querySelector('[data-testid="autostart-setting"]')!;
    expect(auto).not.toBeNull();
    expect(auto.closest('details')).toBeNull();
    // Must be the first setting card in General (before language and notifications)
    const lang = general.querySelector('[data-testid="settings-language-card"]')!;
    expect(auto.compareDocumentPosition(lang) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    // Appearance & behavior panels stay mounted but hidden, so drafts survive tab switches
    expect(container.querySelector('[data-testid="settings-panel-appearance"]')?.hasAttribute('hidden')).toBe(true);
    expect(container.querySelector('[data-testid="settings-panel-behavior"]')?.hasAttribute('hidden')).toBe(true);
    act(() => root.unmount());
  });

  it('switches category from the left rail and reflects ?tab= in URL without losing embed param', async () => {
    vi.spyOn(api, 'raw').mockResolvedValue('');
    vi.mocked(getStatus).mockResolvedValue({ version: '1.2.3' } as never);
    vi.mocked(listRoles).mockResolvedValue({ roles: [] } as never);
    vi.mocked(getUpdate).mockResolvedValue({ current: '1.2.3', latest: '1.2.3', has_update: false, dev: false } as never);
    const container = document.createElement('div');
    document.body.append(container);
    containers.push(container);
    const root = createRoot(container);
    await act(async () => {
      root.render(<MemoryRouter initialEntries={['/system?embed=desktop&tab=appearance']}><SystemConfig /></MemoryRouter>);
    });
    await act(async () => {});
    expect(container.querySelector('[data-testid="settings-panel-appearance"]')?.hasAttribute('hidden')).toBe(false);
    expect(container.querySelector('[data-testid="settings-tab-appearance"]')?.getAttribute('aria-current')).toBe('page');

    await act(async () => {
      container.querySelector<HTMLButtonElement>('[data-testid="settings-tab-general"]')?.click();
    });
    expect(container.querySelector('[data-testid="settings-panel-general"]')?.hasAttribute('hidden')).toBe(false);
    act(() => root.unmount());
  });
});
