import { create } from 'zustand';
import { useThemeStore } from './theme';

// Optional, browser-local colours on top of the built-in themes. The built-in theme still selects
// which scheme is in use; these overrides only replace tokens for the management UI. No server
// setting here changes roles, permissions or another device.
export type PaletteScheme = 'light' | 'dark';
export type PaletteRole = 'accent' | 'chrome' | 'surface' | 'own';
export type PaletteColors = Record<PaletteRole, string>;

export interface CustomPaletteSettings {
  enabled: boolean;
  light: PaletteColors;
  dark: PaletteColors;
}

export interface PalettePreset {
  id: string;
  light: PaletteColors;
  dark: PaletteColors;
}

export const PALETTE_ROLES: PaletteRole[] = ['accent', 'chrome', 'surface', 'own'];
export const CUSTOM_PALETTE_KEY = 'cc_custom_palette_v1';

export const PALETTE_PRESETS: PalettePreset[] = [
  {
    id: 'amber',
    light: { accent: '#FFAD41', chrome: '#F7F1E8', surface: '#FFFDFA', own: '#FFE4B8' },
    dark: { accent: '#FFB75B', chrome: '#29241D', surface: '#1D1B18', own: '#593D1D' },
  },
  {
    id: 'seasalt',
    light: { accent: '#3978DF', chrome: '#EAF0FA', surface: '#FBFDFF', own: '#DDEAFF' },
    dark: { accent: '#81B5FF', chrome: '#1F2C40', surface: '#151D29', own: '#204577' },
  },
  {
    id: 'pine',
    light: { accent: '#147966', chrome: '#E6F3EC', surface: '#FBFDFB', own: '#D2EFE2' },
    dark: { accent: '#65D6AF', chrome: '#1E332D', surface: '#14231E', own: '#1E493F' },
  },
  {
    id: 'iris',
    light: { accent: '#7755C8', chrome: '#F0EBFA', surface: '#FDFBFF', own: '#EBE2FF' },
    dark: { accent: '#BAA4FF', chrome: '#2D283D', surface: '#1D1928', own: '#463668' },
  },
  {
    id: 'rose',
    light: { accent: '#BF4767', chrome: '#FAEAEF', surface: '#FFFAFC', own: '#FBD9E3' },
    dark: { accent: '#FF93AD', chrome: '#36242C', surface: '#25191D', own: '#692C41' },
  },
];

const cloneColors = (colors: PaletteColors): PaletteColors => ({ ...colors });
export const clonePaletteSettings = (settings: CustomPaletteSettings): CustomPaletteSettings => ({
  enabled: settings.enabled,
  light: cloneColors(settings.light),
  dark: cloneColors(settings.dark),
});

/** The original built-in colours, used only as the initial draft of the custom editor. */
export function defaultPaletteDraft(): CustomPaletteSettings {
  return { enabled: false, light: cloneColors(PALETTE_PRESETS[0].light), dark: cloneColors(PALETTE_PRESETS[0].dark) };
}

const HEX6 = /^#?[0-9a-fA-F]{6}$/;
export function normalizeHex(value: string): string | null {
  const raw = value.trim();
  if (!HEX6.test(raw)) return null;
  return ('#' + raw.replace(/^#/, '')).toUpperCase();
}

const sameColors = (a: PaletteColors, b: PaletteColors) => PALETTE_ROLES.every((role) => a[role] === b[role]);
export function samePaletteSettings(a: CustomPaletteSettings, b: CustomPaletteSettings): boolean {
  return a.enabled === b.enabled && sameColors(a.light, b.light) && sameColors(a.dark, b.dark);
}

function parseColors(value: unknown): PaletteColors | null {
  if (!value || typeof value !== 'object') return null;
  const record = value as Record<string, unknown>;
  const colors = {} as PaletteColors;
  for (const role of PALETTE_ROLES) {
    const normalized = typeof record[role] === 'string' ? normalizeHex(record[role]) : null;
    if (!normalized) return null;
    colors[role] = normalized;
  }
  return colors;
}

/** Read only our own versioned, fixed-field shape; a corrupt/foreign value is ignored. */
export function parseCustomPalette(raw: string | null): CustomPaletteSettings | null {
  if (!raw) return null;
  try {
    const data = JSON.parse(raw) as { v?: unknown; enabled?: unknown; light?: unknown; dark?: unknown };
    if (!data || data.v !== 1 || typeof data.enabled !== 'boolean') return null;
    const light = parseColors(data.light);
    const dark = parseColors(data.dark);
    if (!light || !dark) return null;
    return { enabled: data.enabled, light, dark };
  } catch {
    return null;
  }
}

function loadSaved(): CustomPaletteSettings {
  try {
    return parseCustomPalette(localStorage.getItem(CUSTOM_PALETTE_KEY)) ?? defaultPaletteDraft();
  } catch {
    return defaultPaletteDraft();
  }
}

// ---- colour math: WCAG relative luminance / contrast, no external dependency --------------------
function rgb(hex: string): [number, number, number] {
  const raw = hex.replace(/^#/, '');
  return [parseInt(raw.slice(0, 2), 16), parseInt(raw.slice(2, 4), 16), parseInt(raw.slice(4, 6), 16)];
}
const toHex = (channels: number[]) => '#' + channels.map((v) => Math.max(0, Math.min(255, Math.round(v))).toString(16).padStart(2, '0')).join('').toUpperCase();
export const rgbTriplet = (hex: string): string => rgb(hex).join(' ');
const luminance = (hex: string): number => {
  const lin = (v: number) => {
    const x = v / 255;
    return x <= 0.04045 ? x / 12.92 : ((x + 0.055) / 1.055) ** 2.4;
  };
  const [r, g, b] = rgb(hex).map(lin);
  return 0.2126 * r + 0.7152 * g + 0.0722 * b;
};
export function contrastRatio(a: string, b: string): number {
  const x = luminance(a);
  const y = luminance(b);
  return (Math.max(x, y) + 0.05) / (Math.min(x, y) + 0.05);
}
/** Linear sRGB mix; `toward` fraction t=1 returns b. */
export function mixColors(a: string, b: string, t: number): string {
  const ca = rgb(a);
  const cb = rgb(b);
  return toHex(ca.map((value, i) => value + (cb[i] - value) * t));
}
const minContrast = (color: string, backgrounds: string[]): number => Math.min(...backgrounds.map((bg) => contrastRatio(color, bg)));

/** Pick a readable foreground for a fill. For every opaque sRGB fill either black or white clears 4.5. */
export function readableInk(fill: string): string {
  const dark = '#1C2026';
  const light = '#FBFBFF';
  const d = contrastRatio(dark, fill);
  const l = contrastRatio(light, fill);
  const best = d >= l ? dark : light;
  if (Math.max(d, l) >= 4.5) return best;
  return contrastRatio('#000000', fill) >= contrastRatio('#FFFFFF', fill) ? '#000000' : '#FFFFFF';
}

/** Move a colour toward black or white until it clears `minimum` on every background. */
export function ensureContrast(color: string, backgrounds: string[], minimum = 4.5): string {
  if (minContrast(color, backgrounds) >= minimum) return color;
  for (const pole of ['#000000', '#FFFFFF']) {
    for (let step = 1; step <= 100; step++) {
      const candidate = mixColors(color, pole, step / 100);
      if (minContrast(candidate, backgrounds) >= minimum) return candidate;
    }
  }
  return readableInk(backgrounds[0]);
}

export interface DerivedPalette {
  base: string;
  tint: string;
  chrome: string;
  surface: string;
  raised: string;
  sunken: string;
  ink: string;
  inkSoft: string;
  inkMute: string;
  hairline: string;
  hairlineStrong: string;
  accent: string;
  accentDim: string;
  accentText: string;
  accentTextDim: string;
  accentWash: string;
  onAccent: string;
  own: string;
  onOwn: string;
  /** Whether the effective scheme should use dark utility variants (light ink on a dark base). */
  darkLike: boolean;
  /** Lowest text/icon contrast of the derived tokens against the surfaces they sit on. */
  minTextContrast: number;
}

export function derivePalette(colors: PaletteColors): DerivedPalette {
  const accent = normalizeHex(colors.accent) ?? '#7755C8';
  const chrome = normalizeHex(colors.chrome) ?? '#F2F2F2';
  const base = normalizeHex(colors.surface) ?? '#FFFFFF';
  const own = normalizeHex(colors.own) ?? '#EEEEEE';
  // The chosen background decides the text direction. Surfaces then move AWAY from that ink so the
  // lightest/darkest cases never collapse a foreground token below 4.5:1. Normal dark palettes keep
  // the existing "cards slightly lighter than the canvas" hierarchy; a mid-toned canvas switches to
  // dark ink and lightens its cards instead of making an impossible grey-on-grey pair.
  const baseInk = readableInk(base);
  const darkText = luminance(baseInk) < 0.5;
  const comfortable = contrastRatio(baseInk, base) >= 7;
  let tint: string;
  let surface: string;
  let raised: string;
  let sunken: string;
  if (darkText) {
    tint = mixColors(base, '#FFFFFF', 0.28);
    surface = mixColors(base, '#FFFFFF', 0.55);
    raised = mixColors(base, '#FFFFFF', 0.75);
    sunken = comfortable ? mixColors(base, '#000000', 0.07) : mixColors(base, '#FFFFFF', 0.04);
  } else if (comfortable) {
    tint = mixColors(base, '#FFFFFF', 0.025);
    surface = mixColors(base, '#FFFFFF', 0.055);
    raised = mixColors(base, '#FFFFFF', 0.09);
    sunken = mixColors(base, '#000000', 0.2);
  } else {
    tint = mixColors(base, '#000000', 0.02);
    surface = mixColors(base, '#000000', 0.05);
    raised = mixColors(base, '#000000', 0.08);
    sunken = mixColors(base, '#000000', 0.15);
  }
  const surfaces = [base, tint, surface, raised, sunken];
  const accentWash = mixColors(surface, accent, 0.15);
  const ink = ensureContrast(baseInk, [...surfaces, accentWash]);
  const inkSoft = ensureContrast(mixColors(base, ink, 0.72), [...surfaces, accentWash]);
  const inkMute = ensureContrast(mixColors(base, ink, 0.6), [...surfaces, accentWash]);
  const onAccent = readableInk(accent);
  // Hover state: move away from the ink on the fill, never toward it, so a dark ink stays readable.
  const accentDim = ensureContrast(mixColors(accent, luminance(onAccent) < 0.5 ? '#FFFFFF' : '#000000', 0.14), [onAccent], 4.5);
  const accentText = ensureContrast(accent, [...surfaces, accentWash]);
  const accentTextDim = mixColors(accentText, ink, 0.18);
  const onOwn = ensureContrast(readableInk(own), [own]);
  const hairline = mixColors(surface, ink, 0.14);
  const hairlineStrong = mixColors(surface, ink, 0.24);
  const minTextContrast = Math.min(
    ...surfaces.flatMap((bg) => [contrastRatio(ink, bg), contrastRatio(inkSoft, bg), contrastRatio(inkMute, bg)]),
    ...[...surfaces, accentWash].map((bg) => contrastRatio(accentText, bg)),
    contrastRatio(onAccent, accent),
    contrastRatio(onAccent, accentDim),
    contrastRatio(onOwn, own),
  );
  return { base, tint, chrome, surface, raised, sunken, ink, inkSoft, inkMute, hairline, hairlineStrong, accent, accentDim, accentText, accentTextDim, accentWash, onAccent, own, onOwn, darkLike: luminance(ink) >= 0.5, minTextContrast };
}

export const PALETTE_TOKEN_NAMES = [
  '--ui-canvas', '--ui-canvas-tint', '--ui-chrome', '--ui-surface', '--ui-surface-raised',
  '--ui-surface-sunken', '--ui-ink', '--ui-ink-soft', '--ui-ink-mute', '--ui-hairline',
  '--ui-hairline-strong', '--ui-accent-wash', '--ui-bokeh', '--color-accent', '--color-accent-dim',
  '--color-accent-text', '--color-accent-text-dim', '--ui-on-accent', '--ui-own-message', '--ui-on-own',
] as const;

export function paletteTokens(colors: PaletteColors): Record<string, string> {
  const d = derivePalette(colors);
  const hexes: Record<string, string> = {
    '--ui-canvas': d.base,
    '--ui-canvas-tint': d.tint,
    '--ui-chrome': d.chrome,
    '--ui-surface': d.surface,
    '--ui-surface-raised': d.raised,
    '--ui-surface-sunken': d.sunken,
    '--ui-ink': d.ink,
    '--ui-ink-soft': d.inkSoft,
    '--ui-ink-mute': d.inkMute,
    '--ui-hairline': d.hairline,
    '--ui-hairline-strong': d.hairlineStrong,
    '--ui-accent-wash': d.accentWash,
    '--ui-bokeh': d.accent,
    '--color-accent': d.accent,
    '--color-accent-dim': d.accentDim,
    '--color-accent-text': d.accentText,
    '--color-accent-text-dim': d.accentTextDim,
    '--ui-on-accent': d.onAccent,
    '--ui-own-message': d.own,
    '--ui-on-own': d.onOwn,
  };
  return Object.fromEntries(Object.entries(hexes).map(([name, hex]) => [name, rgbTriplet(hex)]));
}

/**
 * Apply the optional overrides to this document. Built-in classes are restored from the theme
 * store when custom colours are off; when on, `dark` follows the chosen surface luminance so
 * light/dark utility variants and the derived ink agree even for an unusual pick.
 */
export function syncCustomPalette(): void {
  if (typeof document === 'undefined') return;
  const state = useCustomPaletteStore.getState();
  const theme = useThemeStore.getState();
  const root = document.documentElement;
  if (!state.enabled) {
    root.removeAttribute('data-bh-custom-palette');
    for (const name of PALETTE_TOKEN_NAMES) root.style.removeProperty(name);
    root.style.removeProperty('color-scheme');
    root.classList.toggle('dark', theme.resolved === 'dark');
    root.classList.toggle('theme-yellow', theme.theme === 'yellow');
    return;
  }
  const colors = state[theme.resolved];
  const derived = derivePalette(colors);
  const darkLike = derived.darkLike;
  root.setAttribute('data-bh-custom-palette', '');
  root.classList.remove('theme-yellow');
  root.classList.toggle('dark', darkLike);
  root.style.colorScheme = darkLike ? 'dark' : 'light';
  for (const [name, value] of Object.entries(paletteTokens(colors))) root.style.setProperty(name, value);
}

interface CustomPaletteState extends CustomPaletteSettings {
  saved: CustomPaletteSettings;
  dirty: boolean;
  saveError: boolean;
  savedNotice: boolean;
  init: () => void;
  setEnabled: (enabled: boolean) => void;
  setColor: (scheme: PaletteScheme, role: PaletteRole, value: string) => void;
  applyPreset: (id: string) => void;
  undo: () => void;
  reset: () => void;
  save: () => void;
}

const draftOf = (state: CustomPaletteSettings): CustomPaletteSettings => clonePaletteSettings(state);

export const useCustomPaletteStore = create<CustomPaletteState>((set, get) => ({
  ...defaultPaletteDraft(),
  saved: defaultPaletteDraft(),
  dirty: false,
  saveError: false,
  savedNotice: false,
  init: () => {
    const saved = loadSaved();
    set({ ...draftOf(saved), saved: draftOf(saved), dirty: false, saveError: false, savedNotice: false });
    syncCustomPalette();
  },
  setEnabled: (enabled) => {
    const state = get();
    const draft = { enabled, light: state.light, dark: state.dark };
    set({ enabled, dirty: !samePaletteSettings(draft, state.saved), saveError: false, savedNotice: false });
    syncCustomPalette();
  },
  setColor: (scheme, role, value) => {
    const hex = normalizeHex(value);
    if (!hex) return;
    const state = get();
    const next = { enabled: state.enabled, light: state.light, dark: state.dark };
    next[scheme] = { ...state[scheme], [role]: hex };
    set({ ...next, dirty: !samePaletteSettings(next, state.saved), saveError: false, savedNotice: false });
    syncCustomPalette();
  },
  applyPreset: (id) => {
    const preset = PALETTE_PRESETS.find((p) => p.id === id);
    if (!preset) return;
    const state = get();
    const scheme = useThemeStore.getState().resolved;
    const next = { enabled: state.enabled, light: state.light, dark: state.dark };
    next[scheme] = cloneColors(preset[scheme]);
    set({ ...next, dirty: !samePaletteSettings(next, state.saved), saveError: false, savedNotice: false });
    syncCustomPalette();
  },
  undo: () => {
    const saved = get().saved;
    set({ ...draftOf(saved), saved: draftOf(saved), dirty: false, saveError: false, savedNotice: false });
    syncCustomPalette();
  },
  reset: () => {
    const draft = defaultPaletteDraft();
    set({ ...draft, dirty: !samePaletteSettings(draft, get().saved), saveError: false, savedNotice: false });
    syncCustomPalette();
  },
  save: () => {
    const state = get();
    const draft: CustomPaletteSettings = { enabled: state.enabled, light: cloneColors(state.light), dark: cloneColors(state.dark) };
    try {
      localStorage.setItem(CUSTOM_PALETTE_KEY, JSON.stringify({ v: 1, ...draft }));
      set({ saved: draftOf(draft), dirty: false, saveError: false, savedNotice: true });
    } catch {
      set({ saveError: true, savedNotice: false });
    }
  },
}));

let subscribed = false;
/** Call once at app startup after the built-in theme is initialised. */
export function initCustomPalette(): void {
  if (!subscribed) {
    useThemeStore.subscribe(() => syncCustomPalette());
    subscribed = true;
  }
  useCustomPaletteStore.getState().init();
}
