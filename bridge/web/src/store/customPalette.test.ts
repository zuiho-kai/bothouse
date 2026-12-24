import { beforeEach, describe, expect, it, vi } from 'vitest';
import {
  CUSTOM_PALETTE_KEY,
  PALETTE_PRESETS,
  contrastRatio,
  derivePalette,
  initCustomPalette,
  normalizeHex,
  paletteTokens,
  parseCustomPalette,
  rgbTriplet,
  syncCustomPalette,
  useCustomPaletteStore,
  type CustomPaletteSettings,
} from './customPalette';
import { useThemeStore } from './theme';

const root = () => document.documentElement;
const preset = (id: string) => PALETTE_PRESETS.find((p) => p.id === id)!;
const savedJson = (settings: CustomPaletteSettings) => JSON.stringify({ v: 1, ...settings });

beforeEach(() => {
  vi.restoreAllMocks();
  localStorage.clear();
  document.documentElement.className = '';
  document.documentElement.removeAttribute('style');
  document.documentElement.removeAttribute('data-bh-custom-palette');
  useThemeStore.setState({ theme: 'yellow', resolved: 'light' });
  root().classList.add('theme-yellow');
  initCustomPalette();
});

describe('custom palette colours', () => {
  it('accepts only complete six-digit hex values', () => {
    expect(normalizeHex(' #ffad41 ')).toBe('#FFAD41');
    expect(normalizeHex('FFAD41')).toBe('#FFAD41');
    expect(normalizeHex('#fff')).toBeNull();
    expect(normalizeHex('#GGGGGG')).toBeNull();
    expect(normalizeHex('')).toBeNull();
  });

  it('keeps at least 4.5:1 text contrast for every preset in both schemes', () => {
    for (const p of PALETTE_PRESETS) {
      for (const scheme of ['light', 'dark'] as const) {
        const d = derivePalette(p[scheme]);
        expect(d.minTextContrast, `${p.id}/${scheme}`).toBeGreaterThanOrEqual(4.5);
        expect(contrastRatio(d.ink, d.base), `${p.id}/${scheme} ink on canvas`).toBeGreaterThanOrEqual(4.5);
        expect(contrastRatio(d.onAccent, d.accent), `${p.id}/${scheme} accent fill`).toBeGreaterThanOrEqual(4.5);
        expect(contrastRatio(d.onOwn, d.own), `${p.id}/${scheme} own message`).toBeGreaterThanOrEqual(4.5);
      }
    }
  });

  it('picks readable ink for very light, very dark and mid-grey surfaces', () => {
    for (const surface of ['#FFFFFF', '#F7F7F7', '#000000', '#0A0A0A', '#808080', '#123456']) {
      const d = derivePalette({ accent: surface, chrome: surface, surface, own: surface });
      expect(d.minTextContrast, surface).toBeGreaterThanOrEqual(4.5);
    }
  });

  it('ignores corrupt or foreign stored values', () => {
    expect(parseCustomPalette(null)).toBeNull();
    expect(parseCustomPalette('{')).toBeNull();
    expect(parseCustomPalette(JSON.stringify({ v: 2, enabled: true }))).toBeNull();
    expect(parseCustomPalette(JSON.stringify({ v: 1, enabled: true, light: { accent: 'red' } }))).toBeNull();
    expect(parseCustomPalette(savedJson({ enabled: true, light: preset('iris').light, dark: preset('iris').dark }))).toEqual({ enabled: true, light: preset('iris').light, dark: preset('iris').dark });
  });

  it('has a token for all four areas and uses separate light/dark values', () => {
    const lightTokens = paletteTokens(preset('amber').light);
    const darkTokens = paletteTokens(preset('amber').dark);
    expect(lightTokens['--color-accent']).toBe(rgbTriplet('#FFAD41'));
    expect(darkTokens['--color-accent']).toBe(rgbTriplet('#FFB75B'));
    expect(lightTokens['--ui-own-message']).toBe(rgbTriplet('#FFE4B8'));
    expect(darkTokens['--ui-chrome']).toBe(rgbTriplet('#29241D'));
  });
});

describe('custom palette store and document', () => {
  it('previews immediately and edits light and dark independently', () => {
    useCustomPaletteStore.getState().setEnabled(true);
    useCustomPaletteStore.getState().setColor('light', 'accent', '#3978DF');
    expect(root().getAttribute('data-bh-custom-palette')).toBe('');
    expect(root().style.getPropertyValue('--color-accent').trim()).toBe(rgbTriplet('#3978DF'));
    expect(root().classList.contains('dark')).toBe(false);

    useCustomPaletteStore.getState().setColor('dark', 'accent', '#FF93AD');
    expect(root().style.getPropertyValue('--color-accent').trim()).toBe(rgbTriplet('#3978DF'));

    useThemeStore.getState().setTheme('dark');
    expect(root().style.getPropertyValue('--color-accent').trim()).toBe(rgbTriplet('#FF93AD'));
    expect(useCustomPaletteStore.getState().light.accent).toBe('#3978DF');
    expect(useCustomPaletteStore.getState().dark.accent).toBe('#FF93AD');
  });

  it('applies a preset only to the scheme currently being edited', () => {
    useCustomPaletteStore.getState().setEnabled(true);
    useCustomPaletteStore.getState().applyPreset('rose');
    expect(useCustomPaletteStore.getState().light).toEqual(preset('rose').light);
    expect(useCustomPaletteStore.getState().dark).toEqual(preset('amber').dark);

    useThemeStore.getState().setTheme('dark');
    useCustomPaletteStore.getState().applyPreset('pine');
    expect(useCustomPaletteStore.getState().dark).toEqual(preset('pine').dark);
    expect(root().style.getPropertyValue('--color-accent').trim()).toBe(rgbTriplet('#65D6AF'));
  });

  it('lets the chosen background drive the dark utility class and restores built-ins when disabled', () => {
    useCustomPaletteStore.getState().setEnabled(true);
    useCustomPaletteStore.getState().setColor('light', 'surface', '#111111');
    expect(root().classList.contains('dark')).toBe(true);
    expect(root().classList.contains('theme-yellow')).toBe(false);
    useCustomPaletteStore.getState().setColor('light', 'surface', '#FFFFFF');
    expect(root().classList.contains('dark')).toBe(false);

    useCustomPaletteStore.getState().setEnabled(false);
    expect(root().getAttribute('data-bh-custom-palette')).toBeNull();
    expect(root().classList.contains('theme-yellow')).toBe(true);
    expect(root().style.getPropertyValue('--color-accent')).toBe('');
  });

  it('saves, reloads, undoes, and resets the draft to the built-in defaults', () => {
    useCustomPaletteStore.getState().setEnabled(true);
    useCustomPaletteStore.getState().setColor('light', 'accent', '#123456');
    expect(useCustomPaletteStore.getState().dirty).toBe(true);
    useCustomPaletteStore.getState().save();
    expect(useCustomPaletteStore.getState().savedNotice).toBe(true);
    expect(JSON.parse(localStorage.getItem(CUSTOM_PALETTE_KEY)!).light.accent).toBe('#123456');

    useCustomPaletteStore.getState().setColor('light', 'accent', '#ABCDEF');
    expect(useCustomPaletteStore.getState().dirty).toBe(true);
    useCustomPaletteStore.getState().undo();
    expect(useCustomPaletteStore.getState().light.accent).toBe('#123456');
    expect(useCustomPaletteStore.getState().dirty).toBe(false);

    useCustomPaletteStore.getState().reset();
    expect(useCustomPaletteStore.getState().enabled).toBe(false);
    expect(useCustomPaletteStore.getState().dirty).toBe(true);
    expect(root().getAttribute('data-bh-custom-palette')).toBeNull();
    useCustomPaletteStore.getState().save();
    expect(JSON.parse(localStorage.getItem(CUSTOM_PALETTE_KEY)!).enabled).toBe(false);

    useCustomPaletteStore.getState().init();
    expect(useCustomPaletteStore.getState().enabled).toBe(false);
    expect(useCustomPaletteStore.getState().dirty).toBe(false);
  });

  it('loads a saved enabled palette and applies it on init', () => {
    localStorage.setItem(CUSTOM_PALETTE_KEY, savedJson({ enabled: true, light: preset('seasalt').light, dark: preset('rose').dark }));
    useCustomPaletteStore.getState().init();
    expect(useCustomPaletteStore.getState().enabled).toBe(true);
    expect(root().getAttribute('data-bh-custom-palette')).toBe('');
    expect(root().style.getPropertyValue('--color-accent').trim()).toBe(rgbTriplet('#3978DF'));
    expect(root().style.getPropertyValue('--ui-own-message').trim()).toBe(rgbTriplet('#DDEAFF'));
    useThemeStore.getState().setTheme('dark');
    expect(root().style.getPropertyValue('--color-accent').trim()).toBe(rgbTriplet('#FF93AD'));
  });

  it('does not claim a save when local storage refuses to write', () => {
    useCustomPaletteStore.getState().setEnabled(true);
    useCustomPaletteStore.getState().setColor('light', 'accent', '#123456');
    vi.spyOn(Storage.prototype, 'setItem').mockImplementation(() => { throw new Error('quota'); });
    useCustomPaletteStore.getState().save();
    expect(useCustomPaletteStore.getState().saveError).toBe(true);
    expect(useCustomPaletteStore.getState().savedNotice).toBe(false);
    expect(useCustomPaletteStore.getState().dirty).toBe(true);
    expect(localStorage.getItem(CUSTOM_PALETTE_KEY)).toBeNull();
  });

  it('reapplies when the built-in theme changes without losing the saved palette', () => {
    useCustomPaletteStore.getState().setEnabled(true);
    useThemeStore.getState().setTheme('light');
    expect(root().getAttribute('data-bh-custom-palette')).toBe('');
    syncCustomPalette();
    expect(useCustomPaletteStore.getState().enabled).toBe(true);
  });
});
