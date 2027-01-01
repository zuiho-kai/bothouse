import { afterEach, describe, expect, it } from 'vitest';
import i18n from './index';

afterEach(async () => {
  window.localStorage.removeItem('cc_lang');
  await i18n.changeLanguage('zh');
});

describe('interface language across open panels', () => {
  it('updates an already loaded panel from the latest saved locale', () => {
    window.localStorage.setItem('cc_lang', 'ja');
    // An older event can already be queued by another window.
    window.dispatchEvent(new StorageEvent('storage', { key: 'cc_lang', newValue: 'en', storageArea: window.localStorage }));
    expect(i18n.t('desktop.settings')).toBe('設定');
    expect(document.documentElement.lang).toBe('ja');

    window.localStorage.setItem('cc_lang', 'en');
    window.dispatchEvent(new Event('pageshow'));
    expect(i18n.t('desktop.settings')).toBe('Settings');
  });
});
