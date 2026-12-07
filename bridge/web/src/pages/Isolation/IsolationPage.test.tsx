import { act } from 'react';
import { createRoot } from 'react-dom/client';
import { afterEach, describe, expect, it, vi } from 'vitest';
import IsolationPage from './IsolationPage';
import { getIsolationSettings, saveIsolationSettings, type IsolationSettings } from '@/api/isolation';

vi.mock('@/api/isolation', () => ({
  getIsolationSettings: vi.fn(),
  saveIsolationSettings: vi.fn(),
}));
vi.mock('react-i18next', () => ({
  useTranslation: () => ({ t: (k: string) => k, i18n: { language: 'zh', changeLanguage: vi.fn() } }),
}));

(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const containers: HTMLDivElement[] = [];
afterEach(() => {
  containers.splice(0).forEach((c) => c.remove());
  vi.resetAllMocks();
});

const baseState: IsolationSettings = {
  enabled: false,
  rules_path: '/tmp/data/channel_isolation.json',
  rules: [{ channel: 'discord:9001', deny_bots: ['role-b'] }],
  roles: [
    { project: 'role-a', display_name: 'Role A' },
    { project: 'role-b', display_name: 'Role B' },
  ],
  channels: [
    { key: 'discord:9001', name: 'Private', platform: 'discord' },
    { key: 'discord:8001', name: 'General', platform: 'discord' },
  ],
  feature_switch: 'channel_isolation.enabled',
};

async function render() {
  const container = document.createElement('div');
  document.body.append(container);
  containers.push(container);
  const root = createRoot(container);
  await act(async () => {
    root.render(<IsolationPage />);
  });
  await act(async () => {});
  return container;
}

const click = async (el: Element | null) => {
  expect(el).toBeTruthy();
  await act(async () => {
    (el as HTMLElement).click();
  });
  await act(async () => {});
};

const q = (c: HTMLElement, id: string) => c.querySelector(`[data-testid="${id}"]`);

describe('频道隔离页', () => {
  it('renders switch, existing rules, and boundary notice', async () => {
    vi.mocked(getIsolationSettings).mockResolvedValue(baseState);
    const c = await render();
    expect(q(c, 'isolation-enabled-switch')!.getAttribute('aria-checked')).toBe('false');
    expect(q(c, 'isolation-rule-discord:9001')!.textContent).toContain('Private (discord:9001)');
    expect(q(c, 'isolation-boundary')!.textContent).toContain('应用层隔离');
  });

  it('adds a rule, toggles switch, and saves', async () => {
    vi.mocked(getIsolationSettings).mockResolvedValue(baseState);
    vi.mocked(saveIsolationSettings).mockResolvedValue({
      ...baseState,
      enabled: true,
      rules: [
        { channel: 'discord:8001', deny_bots: ['role-a'] },
        { channel: 'discord:9001', deny_bots: ['role-b'] },
      ],
    });
    const c = await render();

    await click(q(c, 'isolation-enabled-switch'));
    const select = q(c, 'isolation-channel-select') as HTMLSelectElement;
    await act(async () => {
      select.value = 'discord:8001';
      select.dispatchEvent(new Event('change', { bubbles: true }));
    });
    await click(q(c, 'isolation-new-role-role-a'));
    await click(q(c, 'isolation-add-rule-btn'));
    await click(q(c, 'isolation-save-btn'));

    expect(saveIsolationSettings).toHaveBeenCalledWith({
      enabled: true,
      rules: [
        { channel: 'discord:8001', deny_bots: ['role-a'] },
        { channel: 'discord:9001', deny_bots: ['role-b'] },
      ],
    });
    expect(q(c, 'isolation-saved')!.textContent).toContain('已保存');
  });
});
