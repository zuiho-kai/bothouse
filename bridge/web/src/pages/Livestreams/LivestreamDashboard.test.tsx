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
    expect(button('savePublic').disabled).toBe(false);
    change('stagePort', '65536');
    expect(button('savePublic').disabled).toBe(true);
    change('stagePort', '4400');
    change('pet', 'speaker');
    change('topic', 'Music');
    const youtube = Array.from(host.querySelectorAll('button')).find(b => b.textContent?.includes('YouTube Live'))!;
    await act(async () => youtube.click());
    await act(async () => button('Back').click());
    expect(host.querySelector<HTMLInputElement>('input[aria-label="url"]')?.value).toBe('https://model.example/custom');
    await act(async () => button('savePublic').click());
    expect(post).toHaveBeenLastCalledWith('/livestreams/rooms', {
      action: 'public', name: 'Studio', public_model: 'local-chat', public_model_url: 'https://model.example/custom',
      public_pet: 'speaker', public_pet_port: 4400, public_topic: 'Music',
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

it('only controls the selected managed stage and requires a player before starting playback', async () => {
  vi.stubGlobal('IS_REACT_ACT_ENVIRONMENT', true);
  const host = document.createElement('div');
  const root = createRoot(host);
  const stage = { state: 'stopped', playing: false, player_url: '' };
  vi.spyOn(api, 'get').mockImplementation(async () => ({ rooms: [
    { name: 'Manual', public_model: '', public_topic: '', public_pet_port: 4567, inputs: [] },
    { name: 'Studio', public_model: '', public_topic: '', stage: { ...stage }, inputs: [] },
  ], legacy: [] }));
  const post = vi.spyOn(api, 'post').mockResolvedValue({});
  const button = (label: string) => Array.from(host.querySelectorAll('button')).find(b => b.textContent === label);
  try {
    await act(async () => root.render(<LivestreamDashboard />));
    expect(button('launch')).toBeUndefined();
    await act(async () => button('Studio')!.click());
    expect(post).not.toHaveBeenCalled();
    stage.state = 'waiting';
    stage.player_url = 'http://127.0.0.1:4001/session/live?pets=main';
    await act(async () => button('launch')!.click());
    expect(post).toHaveBeenCalledWith('/livestreams/rooms', { action: 'launch', name: 'Studio' });
    expect(button('play')).toBeUndefined();
    expect(host.querySelector('a')?.href).toBe(stage.player_url);
    stage.state = 'ready';
    await act(async () => { window.dispatchEvent(new Event('cc:refresh')); });
    stage.playing = true;
    await act(async () => button('play')!.click());
    expect(post).toHaveBeenLastCalledWith('/livestreams/rooms', { action: 'play', name: 'Studio' });
    expect(button('pause')).toBeDefined();
    await act(async () => button('stop')!.click());
    expect(post).toHaveBeenLastCalledWith('/livestreams/rooms', { action: 'stop', name: 'Studio' });
  } finally {
    act(() => root.unmount());
  }
});
