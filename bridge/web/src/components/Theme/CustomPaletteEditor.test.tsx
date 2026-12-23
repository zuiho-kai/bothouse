import { act } from 'react';
import { createRoot, type Root } from 'react-dom/client';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import CustomPaletteEditor from './CustomPaletteEditor';
import { CUSTOM_PALETTE_KEY, PALETTE_PRESETS, initCustomPalette, paletteTokens, useCustomPaletteStore } from '@/store/customPalette';
import { useThemeStore } from '@/store/theme';

vi.mock('react-i18next', () => ({
  useTranslation: () => ({
    t: (key: string, opts?: Record<string, string>) => key + (opts?.scheme ? ':' + opts.scheme : '') + (opts?.label ? ':' + opts.label : '') + (opts?.ratio ? ':' + opts.ratio : ''),
  }),
}));

(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

let root: Root | undefined;
let container: HTMLDivElement;

beforeEach(() => {
  vi.restoreAllMocks();
  localStorage.clear();
  document.documentElement.className = '';
  document.documentElement.removeAttribute('style');
  useThemeStore.setState({ theme: 'yellow', resolved: 'light' });
  document.documentElement.classList.add('theme-yellow');
  initCustomPalette();
  container = document.createElement('div');
  document.body.append(container);
  root = createRoot(container);
  act(() => root!.render(<CustomPaletteEditor />));
});

afterEach(() => {
  act(() => root?.unmount());
  container.remove();
});

const button = (text: string) => [...container.querySelectorAll('button')].find((b) => b.textContent?.includes(text));
const field = (role: string) => container.querySelector<HTMLElement>(`[data-palette-field="${role}"]`)!;
const textInput = (role: string) => field(role).querySelector<HTMLInputElement>('input[type="text"]')!;
const setText = async (el: HTMLInputElement, value: string) => {
  await act(async () => {
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!.call(el, value);
    el.dispatchEvent(new Event('input', { bubbles: true }));
  });
};

describe('custom palette editor', () => {
  it('enables a preset, previews it immediately and saves it', async () => {
    const toggle = container.querySelector<HTMLInputElement>('input[role="switch"]')!;
    expect(toggle.checked).toBe(false);
    expect(container.querySelector('[data-testid="palette-contrast"]')).toBeNull();
    await act(async () => toggle.click());
    expect(toggle.checked).toBe(true);
    expect(container.querySelector('[data-testid="palette-contrast"]')).not.toBeNull();
    expect(button('settings.paletteRose')?.getAttribute('aria-pressed')).toBe('false');

    await act(async () => button('settings.paletteRose')!.click());
    const rose = PALETTE_PRESETS.find((p) => p.id === 'rose')!;
    expect(useCustomPaletteStore.getState().light).toEqual(rose.light);
    expect(button('settings.paletteRose')?.getAttribute('aria-pressed')).toBe('true');
    expect(document.documentElement.style.getPropertyValue('--color-accent').trim()).toBe(paletteTokens(rose.light)['--color-accent']);

    await act(async () => button('settings.paletteSave')!.click());
    expect(JSON.parse(localStorage.getItem(CUSTOM_PALETTE_KEY)!).light).toEqual(rose.light);
    expect(useCustomPaletteStore.getState().savedNotice).toBe(true);
    expect(container.textContent).toContain('settings.paletteSaved');
  });

  it('accepts a hex edit, explains invalid text and does not apply it', async () => {
    await act(async () => container.querySelector<HTMLInputElement>('input[role="switch"]')!.click());
    const before = useCustomPaletteStore.getState().light.accent;
    const input = textInput('accent');
    expect(field('accent').textContent).toContain('settings.paletteAccent');
    await setText(input, '#123456');
    expect(useCustomPaletteStore.getState().light.accent).toBe('#123456');
    expect(document.documentElement.style.getPropertyValue('--color-accent').trim()).toBe('18 52 86');

    await setText(input, '#12345');
    expect(input.getAttribute('aria-invalid')).toBe('true');
    expect(container.textContent).toContain('settings.paletteInvalidHex');
    expect(useCustomPaletteStore.getState().light.accent).toBe('#123456');
    expect(document.documentElement.style.getPropertyValue('--color-accent').trim()).toBe('18 52 86');
    expect(before).not.toBe('#123456');
  });

  it('keeps an unsaved edit while toggling the switch and Undo restores the last saved palette', async () => {
    await act(async () => container.querySelector<HTMLInputElement>('input[role="switch"]')!.click());
    await setText(textInput('surface'), '#123456');
    const toggle = container.querySelector<HTMLInputElement>('input[role="switch"]')!;
    await act(async () => toggle.click());
    expect(useCustomPaletteStore.getState().enabled).toBe(false);
    expect(useCustomPaletteStore.getState().dirty).toBe(true);
    expect(container.textContent).toContain('settings.paletteDirty');

    await act(async () => toggle.click());
    expect(textInput('surface').value).toBe('#123456');
    await act(async () => button('settings.paletteUndo')!.click());
    expect(useCustomPaletteStore.getState().enabled).toBe(false);
    expect(useCustomPaletteStore.getState().dirty).toBe(false);
    expect(document.documentElement.getAttribute('data-bh-custom-palette')).toBeNull();
  });

  it('reports a storage refusal from the editor', async () => {
    await act(async () => container.querySelector<HTMLInputElement>('input[role="switch"]')!.click());
    vi.spyOn(Storage.prototype, 'setItem').mockImplementation(() => { throw new Error('quota'); });
    await act(async () => button('settings.paletteSave')!.click());
    expect(container.textContent).toContain('settings.paletteSaveFailed');
    expect(useCustomPaletteStore.getState().saveError).toBe(true);
  });
});
