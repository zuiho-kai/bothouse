import { act } from 'react';
import { createRoot } from 'react-dom/client';
import { MemoryRouter } from 'react-router-dom';
import { afterEach, describe, expect, it, vi } from 'vitest';
import SettingsHomeCards from './SettingsHomeCards';
import { LanguageSettingsCard, NotificationsSettingsCard } from './PreferenceCards';
import i18n from '@/i18n';
import { getFeatures, setFeature } from '@/api/features';

vi.mock('@/api/features', () => ({ getFeatures: vi.fn(), setFeature: vi.fn() }));

(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const containers: HTMLDivElement[] = [];
afterEach(async () => {
  window.localStorage.removeItem('cc_lang');
  await i18n.changeLanguage('zh');
  containers.splice(0).forEach((c) => c.remove());
  vi.clearAllMocks();
});

const FEATURES = [
  { key: 'cron.silent', scope: 'global', on: true, default: false, name: '定时任务开始时不通知', name_en: 'Quiet cron start', desc: '', desc_en: '' },
  { key: 'proactive.enabled', scope: 'global', on: true, default: false, name: '主动消息控量', name_en: 'Proactive control', desc: '控量说明', desc_en: '' },
  { key: 'unrelated.key', scope: 'global', on: false, default: false, name: '其他开关', name_en: 'Other', desc: '', desc_en: '' },
];

describe('Settings business shortcuts and preference cards', () => {
  it('keeps models, roles, chat platforms and feature switches as business shortcuts', async () => {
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

    expect(container.querySelector('[data-testid="settings-entry-models"]')?.getAttribute('href')).toBe('/providers?embed=desktop');
    expect(container.querySelector('[data-testid="settings-entry-roles"]')?.getAttribute('href')).toBe('/roles?embed=desktop');
    expect(container.querySelector('[data-testid="settings-entry-apps"]')?.getAttribute('href')).toBe('/apps?embed=desktop');
    expect(container.querySelector('[data-testid="settings-entry-features"]')?.getAttribute('href')).toBe('/features?embed=desktop');
    act(() => root.unmount());
  });

  it('language and notification cards keep working and preserving switch behavior', async () => {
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
          <LanguageSettingsCard />
          <NotificationsSettingsCard isEmbed />
        </MemoryRouter>,
      );
    });
    await act(async () => {});
    await act(async () => {});
    expect(container.querySelector('[data-testid="settings-language-card"]')).not.toBeNull();
    expect(container.querySelector('[data-testid="settings-notifications-card"]')).not.toBeNull();
    expect(container.querySelector('[data-testid="notify-row-unrelated.key"]')).toBeNull();

    container.querySelector<HTMLButtonElement>('[data-testid="ui-lang-en"]')?.click();
    await act(async () => {});
    expect(container.querySelector('[data-testid="settings-language-card"] h3')?.textContent).toBe('Interface language');
    expect(container.querySelector('[data-testid="notify-row-cron.silent"]')?.textContent).toContain('Notify when scheduled tasks start');

    const cronSwitch = container.querySelector<HTMLButtonElement>('[data-testid="notify-row-cron.silent"] button[role="switch"]')!;
    await act(async () => { cronSwitch.click(); });
    expect(setFeature).toHaveBeenCalledWith({ key: 'cron.silent', on: false });

    container.querySelector<HTMLButtonElement>('[data-testid="ui-lang-es"]')?.click();
    await act(async () => {});
    expect(container.querySelector('[data-testid="settings-language-card"] h3')?.textContent).toBe('Idioma de la interfaz');
    expect(container.querySelector('[data-testid="settings-notifications-saved"]')?.textContent).toBe('Guardado');
    act(() => root.unmount());
  });
});
