/**
 * Lightweight persistent offline action queue for the mobile control plane.
 * Stores steer interrupts and approval decisions in localStorage while offline
 * and flushes them FIFO when connectivity returns.
 */

export type OfflineActionKind = 'steer' | 'inbox_answer' | 'memory_approve' | 'memory_reject';

export interface OfflineAction {
  id: string;
  kind: OfflineActionKind;
  createdAt: string;
  label: string;
  payload: Record<string, unknown>;
  lastError?: string;
}

const STORAGE_KEY = 'bothouse_mobile_offline_queue_v1';

export function loadOfflineQueue(storage?: Pick<Storage, 'getItem'>): OfflineAction[] {
  try {
    const store = storage ?? (typeof window !== 'undefined' ? window.localStorage : undefined);
    if (!store || typeof store.getItem !== 'function') return [];
    const raw = store.getItem(STORAGE_KEY);
    if (!raw) return [];
    const parsed = JSON.parse(raw);
    return Array.isArray(parsed) ? parsed : [];
  } catch {
    return [];
  }
}

export function saveOfflineQueue(
  items: OfflineAction[],
  storage?: Pick<Storage, 'setItem'>,
): void {
  try {
    const store = storage ?? (typeof window !== 'undefined' ? window.localStorage : undefined);
    if (!store || typeof store.setItem !== 'function') return;
    store.setItem(STORAGE_KEY, JSON.stringify(items));
  } catch {
    // Ignore storage quota errors in restricted webviews.
  }
}

export function enqueueOfflineAction(
  action: Omit<OfflineAction, 'id' | 'createdAt'>,
  storage?: Pick<Storage, 'getItem' | 'setItem'>,
): OfflineAction[] {
  const next: OfflineAction = {
    ...action,
    id: `oq-${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 8)}`,
    createdAt: new Date().toISOString(),
  };
  const updated = [...loadOfflineQueue(storage), next];
  saveOfflineQueue(updated, storage);
  return updated;
}

export function removeOfflineAction(
  id: string,
  storage?: Pick<Storage, 'getItem' | 'setItem'>,
): OfflineAction[] {
  const updated = loadOfflineQueue(storage).filter((item) => item.id !== id);
  saveOfflineQueue(updated, storage);
  return updated;
}

export interface FlushResult {
  sent: number;
  remaining: OfflineAction[];
}

export async function flushOfflineQueue(
  executor: (action: OfflineAction) => Promise<void>,
  storage?: Pick<Storage, 'getItem' | 'setItem'>,
): Promise<FlushResult> {
  const current = loadOfflineQueue(storage);
  if (current.length === 0) return { sent: 0, remaining: [] };

  let sent = 0;
  const remaining: OfflineAction[] = [];

  for (let i = 0; i < current.length; i++) {
    const item = current[i];
    try {
      await executor(item);
      sent++;
    } catch (err) {
      const msg = err instanceof Error ? err.message : String(err);
      remaining.push({ ...item, lastError: msg });
      // Preserve FIFO order: keep subsequent actions queued if delivery failed.
      for (let j = i + 1; j < current.length; j++) {
        remaining.push(current[j]);
      }
      break;
    }
  }

  saveOfflineQueue(remaining, storage);
  return { sent, remaining };
}

export function isLikelyNetworkError(err: unknown): boolean {
  if (typeof navigator !== 'undefined' && navigator.onLine === false) return true;
  if (!(err instanceof Error)) return false;
  const msg = err.message.toLowerCase();
  return (
    err.name === 'TypeError' ||
    msg.includes('failed to fetch') ||
    msg.includes('network') ||
    msg.includes('offline') ||
    msg.includes('load failed')
  );
}
