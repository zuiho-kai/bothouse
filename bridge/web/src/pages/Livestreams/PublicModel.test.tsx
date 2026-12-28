import { act } from 'react';
import { createRoot } from 'react-dom/client';
import { afterEach, expect, it, vi } from 'vitest';
import api from '@/api/client';
import type { Room } from '@/api/livestreams';
import PublicModel from './PublicModel';

vi.mock('react-i18next', () => ({ useTranslation: () => ({ t: (key: string) => key.split('.').pop() }) }));

const room: Room = { name: 'host', public_model: '', public_model_port: 11434, public_pet: 'main', public_pet_port: 9876, public_topic: '', inputs: [] };

afterEach(() => {
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});

async function render(props: Room) {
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

it('tests a full URL and masked headers without first saving or querying a catalog', async () => {
  const post = vi.spyOn(api, 'post').mockResolvedValue({ status: 'ready' });
  const ui = await render(room);
  try {
    expect(ui.input('url').value).toBe('http://127.0.0.1:11434/v1/chat/completions');
    expect(ui.button('savePublic').disabled).toBe(true);
    expect(ui.button('catalog')).toBeUndefined();
    const url = 'https://gateway.example:8443/chat?version=1';
    ui.change('url', url);
    ui.change('name', 'chat');
    await ui.click('add');
    ui.change('header', 'Authorization');
    expect(ui.input('value').type).toBe('password');
    ui.change('value', 'Bearer fixture');
    await ui.click('test');
    expect(ui.host.textContent).toContain('connected');
    expect(post.mock.calls).toEqual([['/livestreams/rooms', {
      action: 'test', name: 'host', public_model: 'chat', public_model_url: url,
      public_model_headers: { Authorization: 'Bearer fixture' },
    }]]);
    ui.change('header', 'Host');
    expect(ui.button('test').disabled).toBe(true);
    expect(ui.host.textContent).not.toContain('connected');
    ui.change('header', 'X-Key');
    ui.change('url', 'file:///bad');
    expect(ui.button('savePublic').disabled).toBe(true);
    expect(ui.button('test').disabled).toBe(true);
  } finally { ui.close(); }
});

it('retains a port-only room and saves manual settings when the model is offline', async () => {
  const post = vi.spyOn(api, 'post').mockResolvedValueOnce({ status: 'unavailable' }).mockResolvedValueOnce({ restart_required: true });
  const ui = await render({ ...room, public_model: 'saved', public_model_port: 8080 });
  try {
    await ui.click('test');
    expect(ui.host.textContent).toContain('testError');
    expect(ui.input('name').value).toBe('saved');
    expect(ui.input('url').value).toBe('http://127.0.0.1:8080/v1/chat/completions');
    ui.change('name', '   ');
    expect(ui.button('savePublic').disabled).toBe(true);
    ui.change('name', 'manual');
    await ui.click('savePublic');
    expect(post).toHaveBeenLastCalledWith('/livestreams/rooms', {
      action: 'public', name: 'host', public_model: 'manual', public_model_url: 'http://127.0.0.1:8080/v1/chat/completions',
      public_pet: 'main', public_pet_port: 9876, public_topic: '',
    });
    expect(ui.host.textContent).toContain('restartRoom');
  } finally { ui.close(); }
});

it('allows clearing saved headers without displaying their values', async () => {
  const post = vi.spyOn(api, 'post').mockResolvedValue({ restart_required: true });
  const ui = await render({ ...room, public_model: 'chat', public_model_url: 'https://gateway.example/chat', has_model_headers: true });
  try {
    expect(ui.host.textContent).toContain('savedHeaders');
    expect(ui.input('value')).toBeNull();
    ui.change('url', 'https://other.example/chat');
    expect(ui.host.textContent).toContain('changedURL');
    ui.change('url', 'https://gateway.example/chat');
    await ui.click('clear');
    await ui.click('savePublic');
    expect(post).toHaveBeenCalledWith('/livestreams/rooms', expect.objectContaining({ public_model_headers: {} }));
  } finally { ui.close(); }
});
