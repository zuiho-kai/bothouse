import { afterEach, expect, it, vi } from 'vitest';
import api from './client';
import { subscribeLivestreams } from './livestreams';

afterEach(() => {
  vi.useRealTimers();
  vi.unstubAllGlobals();
  api.setToken('');
});

it('receives snapshots, reopens a closed stream, and cancels retry on unmount', () => {
  class Stream extends EventTarget {
    static readonly CLOSED = 2;
    static instances: Stream[] = [];
    readyState = 0;
    onerror?: () => void;
    close = vi.fn();
    constructor(public url: string) {
      super();
      Stream.instances.push(this);
    }
    snapshot(data: unknown) {
      this.dispatchEvent(new MessageEvent('snapshot', { data: JSON.stringify(data) }));
    }
  }

  vi.useFakeTimers();
  vi.stubGlobal('EventSource', Stream);
  api.setToken('fixture token');
  const onSnapshot = vi.fn();
  const onDisconnect = vi.fn();
  const close = subscribeLivestreams(onSnapshot, onDisconnect);
  const [first] = Stream.instances;
  expect(new URL(first.url, location.origin).searchParams.get('token')).toBe('fixture token');
  first.snapshot([{ name: 'youtube' }]);
  expect(onSnapshot).toHaveBeenLastCalledWith([{ name: 'youtube' }]);

  first.onerror?.();
  vi.advanceTimersByTime(5000);
  expect(onDisconnect).toHaveBeenCalledOnce();
  expect(Stream.instances).toHaveLength(1);

  first.readyState = Stream.CLOSED;
  first.onerror?.();
  vi.advanceTimersByTime(5000);
  expect(Stream.instances).toHaveLength(2);
  const [, second] = Stream.instances;
  second.snapshot([{ name: 'twitch' }]);
  expect(onSnapshot).toHaveBeenLastCalledWith([{ name: 'twitch' }]);

  second.readyState = Stream.CLOSED;
  second.onerror?.();
  close();
  vi.advanceTimersByTime(5000);
  expect(second.close).toHaveBeenCalledOnce();
  expect(Stream.instances).toHaveLength(2);
});
