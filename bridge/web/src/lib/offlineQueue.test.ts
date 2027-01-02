import { describe, expect, it } from 'vitest';
import {
  enqueueOfflineAction,
  flushOfflineQueue,
  loadOfflineQueue,
  removeOfflineAction,
} from './offlineQueue';

function createMemoryStorage() {
  const map = new Map<string, string>();
  return {
    getItem: (k: string) => map.get(k) ?? null,
    setItem: (k: string, v: string) => {
      map.set(k, v);
    },
  };
}

describe('offlineQueue', () => {
  it('enqueues and flushes actions in FIFO order', async () => {
    const storage = createMemoryStorage();
    enqueueOfflineAction({ kind: 'steer', label: 'First', payload: { message: 'one' } }, storage);
    enqueueOfflineAction({ kind: 'inbox_answer', label: 'Second', payload: { id: 'perm:1', decision: 'allow' } }, storage);

    expect(loadOfflineQueue(storage)).toHaveLength(2);

    const executed: string[] = [];
    const res = await flushOfflineQueue(async (action) => {
      executed.push(action.label);
    }, storage);

    expect(res.sent).toBe(2);
    expect(res.remaining).toHaveLength(0);
    expect(executed).toEqual(['First', 'Second']);
    expect(loadOfflineQueue(storage)).toHaveLength(0);
  });

  it('halts FIFO flush on error and preserves remaining items', async () => {
    const storage = createMemoryStorage();
    enqueueOfflineAction({ kind: 'steer', label: 'One', payload: { n: 1 } }, storage);
    enqueueOfflineAction({ kind: 'steer', label: 'Two', payload: { n: 2 } }, storage);
    enqueueOfflineAction({ kind: 'steer', label: 'Three', payload: { n: 3 } }, storage);

    const res = await flushOfflineQueue(async (action) => {
      if (action.label === 'Two') throw new Error('network down');
    }, storage);

    expect(res.sent).toBe(1);
    expect(res.remaining.map((x) => x.label)).toEqual(['Two', 'Three']);
    expect(res.remaining[0].lastError).toBe('network down');

    const afterRemove = removeOfflineAction(res.remaining[0].id, storage);
    expect(afterRemove.map((x) => x.label)).toEqual(['Three']);
  });
});
