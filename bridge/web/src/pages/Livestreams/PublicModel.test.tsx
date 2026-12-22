import { act } from 'react';
import { createRoot } from 'react-dom/client';
import { afterEach, expect, it, vi } from 'vitest';
import api from '@/api/client';
import type { LivestreamRoom } from '@/api/modules';
import PublicModel from './PublicModel';

vi.mock('react-i18next', () => ({ useTranslation: () => ({ t: (key: string) => key.split('.').pop() }) }));

const room: LivestreamRoom = { project: 'host', agent: 'fixture', disabled: false, kind: 'twitch_channel', id: '42' };

afterEach(() => {
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});

async function render(props: LivestreamRoom) {
  vi.stubGlobal('IS_REACT_ACT_ENVIRONMENT', true);
  const host = document.createElement('div');
  const root = createRoot(host);
  await act(async () => root.render(<PublicModel room={props} />));
  const button = (text: string) => Array.from(host.querySelectorAll('button')).find(b => b.textContent === text)!;
  const input = (name: string) => host.querySelector<HTMLInputElement>('input[aria-label="' + name + '"]')!;
  const change = (name: string, value: string) => act(() => {
    const field = input(name);
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, 'value')!.set!.call(field, value);
    field.dispatchEvent(new Event('input', { bubbles: true }));
  });
  return { host, input, button, change, click: (name: string) => act(async () => button(name).click()), close: () => act(() => root.unmount()) };
}

it('discovers local models and tests one without saving or broadcasting', async () => {
  const post = vi.spyOn(api, 'post').mockResolvedValueOnce({ models: ['qwen2.5:1.5b'] }).mockResolvedValueOnce({ reply: 'Welcome!' });
  const ui = await render(room);
  try {
    expect(ui.input('port').value).toBe('11434');
    expect(ui.button('save').disabled).toBe(true);
    await ui.click('catalog');
    await ui.click('qwen2.5:1.5b');
    await ui.click('test');
    expect(ui.host.textContent).toContain('Welcome!');
    expect(post.mock.calls).toEqual([
      ['/livestreams/model', { action: 'catalog', port: 11434 }],
      ['/livestreams/model', { action: 'test', model: 'qwen2.5:1.5b', port: 11434 }],
    ]);
    ui.change('port', '65536');
    expect(ui.button('catalog').disabled).toBe(true);
    expect(ui.button('test').disabled).toBe(true);
    expect(ui.host.textContent).not.toContain('Welcome!');
  } finally {
    ui.close();
  }
});

it('retains manual settings while offline and saves only the selected YouTube room', async () => {
  const post = vi.spyOn(api, 'post').mockRejectedValueOnce(new Error('offline')).mockResolvedValueOnce({ restart_required: true });
  const ui = await render({ ...room, kind: 'youtube_video', public_model: 'saved', public_model_port: 8080 });
  try {
    await ui.click('catalog');
    expect(ui.host.textContent).toContain('catalogError');
    expect(ui.input('name').value).toBe('saved');
    expect(ui.input('port').value).toBe('8080');
    ui.change('name', '   ');
    expect(ui.button('save').disabled).toBe(true);
    ui.change('name', 'manual');
    await ui.click('save');
    expect(post).toHaveBeenLastCalledWith('/livestreams/model', {
      action: 'save', project: 'host', kind: 'youtube_video', id: '42', model: 'manual', port: 8080,
    });
    expect(ui.host.textContent).toContain('restart');
    expect(ui.input('name').value).toBe('manual');
  } finally {
    ui.close();
  }
});
