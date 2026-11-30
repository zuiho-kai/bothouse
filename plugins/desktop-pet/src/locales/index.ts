const languageNames = { en: 'English', zh: '中文' } as const;

export type Language = keyof typeof languageNames;
export type LocalePreference = 'system' | Language;

export const languageOptions = Object.entries(languageNames).map(([value, label]) => ({ value, label }));

export function isLocalePreference(value: unknown): value is LocalePreference {
  return value === 'system' || (typeof value === 'string' && isLanguage(value));
}

/** Resolve an explicit preference or the primary language of the current surface. */
export function resolveLocale(preference?: unknown, systemLanguage = ''): Language {
  if (typeof preference === 'string' && isLanguage(preference)) return preference;
  const primary = systemLanguage.split(/[,;]/, 1)[0].trim();
  const system = primary.toLowerCase().split(/[-_]/, 1)[0];
  return isLanguage(system) ? system : 'en';
}

function isLanguage(value: string): value is Language {
  return Object.prototype.hasOwnProperty.call(languageNames, value);
}
