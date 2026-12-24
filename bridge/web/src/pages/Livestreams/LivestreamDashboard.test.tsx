import { act } from 'react';
import { createRoot } from 'react-dom/client';
import { afterEach, expect, it, vi } from 'vitest';
import api from '@/api/client';
import LivestreamDashboard from './LivestreamDashboard';

vi.mock('react-i18next', () => ({ useTranslation: () => ({ i18n: {language: 'en'}, t: (key: string) => key.split('.').pop() }) }));
vi.mock('@/api/livestreams', async importOriginal => ({
  ...await importOriginal<typeof import('@/api/livestreams')>(),
  subscribeLivestreams: () => () => {},
}));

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
  vi.spyOn(api, 'get').mockResolvedValueOnce({ rooms: [] }).mockResolvedValue({ rooms: [room] });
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
