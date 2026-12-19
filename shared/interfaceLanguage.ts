// The panel and its same-origin desktop frames use the same saved interface language.
const KEY = 'cc_lang';
const LANGUAGES = new Set(['zh', 'zh-TW', 'en', 'ja', 'ko', 'es', 'ru']);

export function readInterfaceLanguage(): string | undefined {
  try {
    const language = window.localStorage.getItem(KEY);
    if (language && LANGUAGES.has(language)) return language;
  } catch {
    // The current page can still use its default language if storage is unavailable.
  }
}

export function saveInterfaceLanguage(language: string): void {
  try {
    window.localStorage.setItem(KEY, language);
  } catch {
    // The current page has already applied the choice.
  }
}

export function subscribeInterfaceLanguage(refresh: () => void): () => void {
  const onStorage = (event: StorageEvent) => {
    if (event.key === KEY || event.key === null) refresh();
  };
  window.addEventListener('storage', onStorage);
  // A restored document might have missed storage changes while it was frozen.
  window.addEventListener('pageshow', refresh);
  return () => {
    window.removeEventListener('storage', onStorage);
    window.removeEventListener('pageshow', refresh);
  };
}
