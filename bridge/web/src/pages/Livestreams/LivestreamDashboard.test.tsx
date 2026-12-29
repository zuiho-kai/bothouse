import { act } from 'react';
import { createRoot } from 'react-dom/client';
import { afterEach, expect, it, vi } from 'vitest';
import api from '@/api/client';
import LivestreamDashboard from './LivestreamDashboard';

vi.mock('react-i18next', () => ({ useTranslation: () => ({ i18n: {language: 'en'}, t: (key: string) => key.split('.').pop() }) }));
afterEach(() => {
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});

it('creates a room without a role and keeps public settings through a platform setup visit before saving', async () => {
  vi.stubGlobal('IS_REACT_ACT_ENVIRONMENT', true);
  const host = document.createElement('div');
  document.body.appendChild(host);
  const root = createRoot(host);
  const room = { name: 'Studio', public_model: '', public_model_port: 0, public_pet: '', public_pet_port: 0, public_topic: '', inputs: [] };
  vi.spyOn(api, 'get').mockResolvedValueOnce({ rooms: [], legacy: [] }).mockResolvedValue({ rooms: [room], legacy: [] });
  const post = vi.spyOn(api, 'post').mockResolvedValue({ restart_required: true });
  const button = (text: string) => Array.from(host.querySelectorAll('button')).find(b => b.textContent === text)!;
  function change(name: string, value: string) {
    act(() => {
      const input = host.querySelector('input[aria-label="' + name + '"]')!;
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!.call(input, value);
      input.dispatchEvent(new Event('input', { bubbles: true }));
    });
  }
  try {
    await act(async () => root.render(<LivestreamDashboard />));
    change('room', 'Studio');
    await act(async () => button('create').click());
    expect(post).toHaveBeenCalledWith('/livestreams/rooms', { action: 'create', name: 'Studio' });
    expect(host.textContent).toContain('Twitch');
    expect(host.textContent).toContain('YouTube Live');
    expect(host.querySelector('select')).toBeNull();
    change('name', 'local-chat');
    change('url', 'https://model.example/custom');
    await act(async () => button('port').click());
    change('stagePort', '65536');
    expect(button('save').disabled).toBe(true);
    change('stagePort', '4400');
    change('pet', 'speaker');
    change('topic', 'Music');
    const youtube = Array.from(host.querySelectorAll('button')).find(b => b.textContent?.includes('YouTube Live'))!;
    await act(async () => youtube.click());
    await act(async () => button('Back').click());
    expect(host.querySelector<HTMLInputElement>('input[aria-label="url"]')?.value).toBe('https://model.example/custom');
    await act(async () => button('save').click());
    expect(post).toHaveBeenLastCalledWith('/livestreams/rooms', {
      action: 'stage', name: 'Studio', public_pet: 'speaker', public_pet_port: 4400, public_pet_url: '',
    });
    await act(async () => button('savePublic').click());
    expect(post).toHaveBeenLastCalledWith('/livestreams/rooms', {
      action: 'public', name: 'Studio', public_model: 'local-chat', public_model_url: 'https://model.example/custom',
      public_topic: 'Music',
    });
    expect(host.textContent).toContain('restartRoom');
  } finally {
    act(() => root.unmount());
    host.remove();
  }
});

it('refreshes only the selected room input and preserves the queue and unsaved settings across polls', async () => {
  vi.stubGlobal('IS_REACT_ACT_ENVIRONMENT', true);
  const host = document.createElement('div');
  document.body.appendChild(host);
  const root = createRoot(host);
  const runtime = {
    state: 'connected', refreshes: 0, received: 1, dropped: 0, replied: 0, failed: 0, merged: 0, capacity: 32,
    pending: [{ kind: 'chat', count: 1, text: 'viewer question' }],
  };
  const room = { name: 'Studio', public_model: 'original', public_pet: 'pet', public_topic: '', inputs: [
    { type: 'twitch', kind: 'twitch_channel', id: '42', disabled: false, runtime },
    { type: 'youtube', kind: 'youtube_video', id: 'video', disabled: true },
  ] };
  const get = vi.spyOn(api, 'get').mockResolvedValue({ rooms: [room], legacy: [] });
  const post = vi.spyOn(api, 'post').mockResolvedValue({});
  try {
    await act(async () => root.render(<LivestreamDashboard />));
    expect(host.textContent).toContain('connected');
    expect(host.textContent).toContain('viewer question');
    const buttons = Array.from(host.querySelectorAll('button')).filter(b => b.textContent?.startsWith('refresh'));
    expect(buttons).toHaveLength(2);
    expect(buttons[1].disabled).toBe(true);
    const name = host.querySelector<HTMLInputElement>('input[aria-label="name"]')!;
    act(() => {
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!.call(name, 'unsaved');
      name.dispatchEvent(new Event('input', { bubbles: true }));
    });
    host.querySelector('details')!.open = true;
    await act(async () => buttons[0].click());
    expect(post).toHaveBeenCalledWith('/livestreams/refresh', { room: 'Studio', kind: 'twitch_channel', id: '42' });
    expect(buttons[0].disabled).toBe(true);
    get.mockResolvedValue({ rooms: [{ ...room, inputs: [
      { ...room.inputs[0], runtime: { ...runtime, refreshes: 1 } }, room.inputs[1],
    ] }], legacy: [] });
    await act(async () => { window.dispatchEvent(new Event('cc:refresh')); });
    expect(buttons[0].disabled).toBe(false);
    expect(host.querySelector('details')!.open).toBe(true);
    expect(host.querySelector<HTMLInputElement>('input[aria-label="name"]')?.value).toBe('unsaved');
  } finally {
    act(() => root.unmount());
    host.remove();
  }
});

it('discovers a moving stage, launches only on request and hides stale player links', async () => {
  vi.stubGlobal('IS_REACT_ACT_ENVIRONMENT', true);
  const host = document.createElement('div');
  const root = createRoot(host);
  const room = { name: 'Studio', public_model: 'chat', public_pet: 'main', public_pet_port: 0, public_topic: '', inputs: [] };
  const get = vi.spyOn(api, 'get').mockResolvedValue({ rooms: [room], legacy: [] });
  const post = vi.spyOn(api, 'post').mockResolvedValue({});
  const refresh = () => act(async () => { window.dispatchEvent(new Event('cc:refresh')); });
  const click = (text: string) => act(async () => Array.from(host.querySelectorAll('button')).find(b => b.textContent === text)!.click());
  try {
    await act(async () => root.render(<LivestreamDashboard />));
    expect(host.textContent).toContain('stopped');
    expect(post).not.toHaveBeenCalled();
    get.mockResolvedValue({ rooms: [{ ...room, stage: {state: 'starting'} }], legacy: [] });
    await click('launch');
    expect(post).toHaveBeenCalledWith('/livestreams/rooms', { name: 'Studio', action: 'start-stage' });
    expect(host.textContent).toContain('starting');
    for (const [state, port, hostname] of [['waiting', 3081, 'localhost'], ['ready', 3092, '127.0.0.1']] as const) {
      vi.stubGlobal('location', new URL('http://' + hostname + ':9820/livestreams'));
      const player_url = 'http://127.0.0.1:' + port + '/live?pet=main';
      get.mockResolvedValue({ rooms: [{ ...room, stage: {state, port, player_url} }], legacy: [] });
      await refresh();
      expect(host.textContent).toContain(state);
      expect(host.textContent).toContain(String(port));
      expect(host.querySelector('a')?.href).toBe('http://' + hostname + ':' + port + '/live?pet=main');
      expect(host.querySelector('input[aria-label="stagePort"]')).toBeNull();
    }
    expect(post).toHaveBeenCalledTimes(1);
    await click('stop');
    expect(post).toHaveBeenLastCalledWith('/livestreams/rooms', { name: 'Studio', action: 'stop-stage' });
    get.mockRejectedValueOnce(new Error('offline'));
    await refresh();
    expect(host.textContent).toContain('unknown');
    expect(host.querySelector('a')).toBeNull();
    expect(host.textContent).not.toContain('3092');
  } finally { act(() => root.unmount()); }
});

it('saves a hosted pet independently and keeps the remote player hostname', async () => {
  vi.stubGlobal('IS_REACT_ACT_ENVIRONMENT', true);
  vi.stubGlobal('location', new URL('http://localhost:9820/livestreams'));
  const host = document.createElement('div');
  const root = createRoot(host);
  const room = { name: 'Studio', public_pet: 'main', public_pet_port: 0, public_model: '', public_topic: '', inputs: [] };
  const get = vi.spyOn(api, 'get').mockResolvedValue({ rooms: [room], legacy: [] });
  const post = vi.spyOn(api, 'post').mockResolvedValue({});
  const button = (key: string) => Array.from(host.querySelectorAll('button')).find(b => b.textContent === key);
  const input = (key: string) => host.querySelector<HTMLInputElement>('input[aria-label="' + key + '"]')!;
  const change = (key: string, value: string) => act(() => {
    const field = input(key);
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!.call(field, value);
    field.dispatchEvent(new Event('input', { bubbles: true }));
  });
  try {
    await act(async () => root.render(<LivestreamDashboard />));
    await act(async () => button('url')!.click());
    const endpoint = 'https://stage.example:8443';
    change('endpoint', 'https://user@stage.example/live');
    expect(button('save')?.disabled).toBe(true);
    change('endpoint', endpoint + '/unrelated');
    expect(button('save')?.disabled).toBe(true);
    const player_url = endpoint + '/live?pet=host';
    change('endpoint', player_url);
    expect(input('pet').value).toBe('host');
    expect(input('token').type).toBe('password');
    change('token', 'fixture');
    get.mockResolvedValue({ rooms: [{ ...room, public_pet: 'host', public_pet_url: endpoint, has_pet_token: true,
      stage: { state: 'ready', player_url } }], legacy: [] });
    await act(async () => button('save')!.click());
    expect(post.mock.calls).toEqual([['/livestreams/rooms', { action: 'stage', name: 'Studio',
      public_pet: 'host', public_pet_port: 0, public_pet_url: endpoint, public_pet_token: 'fixture' }]]);
    expect(host.querySelector('a')?.href).toBe(player_url);
    expect(input('token').value).toBe('');
    expect(button('stop')).toBeUndefined();
    expect(button('launch')).toBeUndefined();
    await act(async () => button('managed')!.click());
    await act(async () => button('save')!.click());
    expect(post).toHaveBeenLastCalledWith('/livestreams/rooms', { action: 'stage', name: 'Studio',
      public_pet: 'host', public_pet_port: 0, public_pet_url: '' });
  } finally { act(() => root.unmount()); }
});
