import { act } from 'react';
import { createRoot } from 'react-dom/client';
import { MemoryRouter } from 'react-router-dom';
import { afterEach, describe, expect, it, vi } from 'vitest';
import SettingsHomeCards from './SettingsHomeCards';
import { getFeatures, setFeature } from '@/api/features';

const changeLanguage = vi.fn();
vi.mock('@/api/features', () => ({ getFeatures: vi.fn(), setFeature: vi.fn() }));
vi.mock('react-i18next', () => ({
  useTranslation: () => ({
    t: (key: string) => key,
    i18n: { language: 'zh', changeLanguage },
  }),
}));

(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const containers: HTMLDivElement[] = [];
afterEach(() => {
  containers.splice(0).forEach((c) => c.remove());
  vi.clearAllMocks();
});

const FEATURES = [
  { key: 'cron.silent', scope: 'global', on: true, default: false, name: '定时任务开始时不通知', name_en: 'Quiet cron start', desc: '', desc_en: '' },
  { key: 'proactive.enabled', scope: 'global', on: true, default: false, name: '主动消息控量', name_en: 'Proactive control', desc: '控量说明', desc_en: '' },
  { key: 'unrelated.key', scope: 'global', on: false, default: false, name: '其他开关', name_en: 'Other', desc: '', desc_en: '' },
];

describe('SettingsHomeCards (#3112)', () => {
  it('exposes appearance, language, notifications, models, and chat platforms as first-class entries', async () => {
    vi.mocked(getFeatures).mockResolvedValue({ features: FEATURES } as never);
    vi.mocked(setFeature).mockResolvedValue({
      features: [{ ...FEATURES[0], on: false }, FEATURES[1]],
      restart_required: false,
    } as never);

    const container = document.createElement('div');
    document.body.append(container);
    containers.push(container);
    const root = createRoot(container);

    await act(async () => {
      root.render(
        <MemoryRouter>
          <SettingsHomeCards isEmbed />
        </MemoryRouter>,
      );
    });
    await act(async () => {});

    const entries = container.querySelector('[data-testid="settings-home-entries"]')!;
    expect(entries.textContent).toContain('外观');
    expect(entries.textContent).toContain('语言');
    expect(entries.textContent).toContain('通知');
    expect(entries.textContent).toContain('模型');
    expect(entries.textContent).toContain('聊天平台');
    expect(container.querySelector('[data-testid="settings-entry-models"]')?.getAttribute('href')).toBe('/providers?embed=desktop');
    expect(container.querySelector('[data-testid="settings-entry-apps"]')?.getAttribute('href')).toBe('/apps?embed=desktop');
    expect(container.querySelector('[data-testid="theme-setting"]')).not.toBeNull();
    expect(container.querySelector('[data-testid="settings-language-card"]')).not.toBeNull();
    expect(container.querySelector('[data-testid="settings-notifications-card"]')).not.toBeNull();
    expect(container.querySelector('[data-testid="notify-row-unrelated.key"]')).toBeNull();

    // Language switch updates i18n directly from Settings Home.
    await act(async () => {
      container.querySelector<HTMLButtonElement>('[data-testid="ui-lang-en"]')?.click();
    });
    expect(changeLanguage).toHaveBeenCalledWith('en');

    // cron.silent=true means "notify on start" switch is OFF; clicking turns silent off.
    const cronSwitch = container.querySelector<HTMLButtonElement>('[data-testid="notify-row-cron.silent"] button[role="switch"]')!;
    expect(cronSwitch.getAttribute('aria-checked')).toBe('false');
    await act(async () => {
      cronSwitch.click();
    });
    expect(setFeature).toHaveBeenCalledWith({ key: 'cron.silent', on: false });

    act(() => root.unmount());
  });
});
