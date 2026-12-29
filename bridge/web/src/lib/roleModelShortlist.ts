// Per-role model candidates are a browser preference, not a server permission. localStorage is
// already scoped to this Bothouse origin (scheme + host + port), and the project name is the role's
// identity inside that origin. Keep the value a plain list of model IDs: no tokens, URLs or profile
// paths. DSH-managed members never call this helper.
const KEY_PREFIX = 'cc.roleModelShortlist.v1:';

function storage(): Storage | null {
  try {
    return typeof window === 'undefined' ? null : window.localStorage;
  } catch {
    return null;
  }
}

/** The last shortlist saved for this role on this origin, or null when there is no usable one. */
export function readModelShortlist(project: string): string[] | null {
  const store = storage();
  if (!store) return null;
  try {
    const raw = store.getItem(KEY_PREFIX + project);
    if (raw === null) return null;
    const parsed: unknown = JSON.parse(raw);
    if (!Array.isArray(parsed) || parsed.some(item => typeof item !== 'string' || !item.trim())) return null;
    return [...new Set(parsed as string[])];
  } catch {
    // A damaged or unreadable preference falls back to the full list; it never changes the server.
    return null;
  }
}

/** Persist a role's shortlist. Throws when the browser rejects localStorage writes. */
export function writeModelShortlist(project: string, models: string[]): void {
  const store = storage();
  if (!store) throw new Error('localStorage unavailable');
  store.setItem(KEY_PREFIX + project, JSON.stringify(models));
}

/**
 * Models the role's checklist should start with: all advertised models for a new role, otherwise
 * the remembered ones that still exist plus the current default (so it can never be hidden).
 * The Agent owns the order and the exact spelling of IDs.
 */
export function normalizeModelShortlist(catalog: string[], current: string, remembered: string[] | null): string[] {
  const models = [...new Set(catalog.filter(model => typeof model === 'string' && model.trim() !== ''))];
  if (remembered === null) return models;
  const keep = new Set(remembered);
  return models.filter(model => keep.has(model) || model === current);
}
