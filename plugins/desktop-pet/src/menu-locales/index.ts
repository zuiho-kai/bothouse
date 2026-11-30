import en from './en.json' with { type: 'json' };
import zh from './zh.json' with { type: 'json' };

export const dicts = { zh, en } satisfies Record<string, Readonly<Record<keyof typeof zh, string>>>;
export type MenuText = Readonly<typeof dicts.zh>;
type Language = keyof typeof dicts;
export type MenuLocale = 'system' | Language;

const languageNames: Record<Language, string> = { en: 'English', zh: '中文' };
export const menuLanguageOptions = [
  { value: 'system', label: 'System / 跟随系统' },
  ...Object.entries(languageNames).map(([value, label]) => ({ value, label })),
];

export function isMenuLocale(value: unknown): value is MenuLocale {
  return value === 'system' || (typeof value === 'string' && isMenuLanguage(value));
}

export function formatMenuKey(text: MenuText, key: string): string {
  return text.shortcutKey.replace('{key}', key.toUpperCase());
}

/** Resolve a saved language or the primary subtag of the system language. */
export function getMenuText(preference?: unknown, systemLanguage = ''): MenuText {
  const system = systemLanguage.toLowerCase().split(/[-_]/, 1)[0];
  const locale = typeof preference === 'string' && isMenuLanguage(preference) ? preference : system;
  return isMenuLanguage(locale) ? dicts[locale] : dicts.en;
}

function isMenuLanguage(value: string): value is Language {
  return Object.prototype.hasOwnProperty.call(dicts, value);
}
