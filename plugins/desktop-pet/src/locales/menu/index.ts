import en from './en.json' with { type: 'json' };
import zh from './zh.json' with { type: 'json' };
import { resolveLocale, type Language } from '../index.ts';

export const dicts = { zh, en } satisfies Record<Language, Readonly<Record<keyof typeof zh, string>>>;
export type MenuText = Readonly<typeof dicts.zh>;

export function formatMenuKey(text: MenuText, key: string): string {
  return text.shortcutKey.replace('{key}', key.toUpperCase());
}

/** Resolve a saved language or the primary subtag of the system language. */
export function getMenuText(preference?: unknown, systemLanguage = ''): MenuText {
  return dicts[resolveLocale(preference, systemLanguage)];
}
