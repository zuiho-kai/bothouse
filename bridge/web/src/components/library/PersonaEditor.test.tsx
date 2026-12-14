import { act } from 'react';
import { createRoot } from 'react-dom/client';
import { afterEach, describe, expect, it, vi } from 'vitest';
import { AvatarChoice } from './PersonaEditor';
import type { Library } from '@/api/library';

vi.mock('@/lib/avatarMap', () => ({ resolveRoleAvatar: () => undefined, useAvatarStyle: () => 'default' }));

(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

let root: ReturnType<typeof createRoot> | null = null;
afterEach(() => { act(() => root?.unmount()); document.body.innerHTML = ''; });

// #17 (3090): with the persona name still empty every choice read as「?」.
describe('AvatarChoice', () => {
  it('names every choice and falls back to the picture name, not the empty persona name', async () => {
    const lib = { personas: [], packs: [], avatars: [{ slug: 'orange', url: '/a/orange.png', pack: 'default' }, { slug: 'whale', url: '/a/whale.png', pack: 'default' }] } as Library;
    const T = { avatar: '头像', noAvatar: '不用头像（显示首字）', upload: '上传头像' } as never;
    const el = document.createElement('div');
    document.body.appendChild(el);
    root = createRoot(el);
    await act(async () => { root!.render(<AvatarChoice lib={lib} value="" onChange={() => {}} name="" lang="zh" T={T} onUploaded={() => {}} />); });
    const labels = [...el.querySelectorAll('[data-testid="avatar-choice"] button')].map((b) => b.getAttribute('aria-label'));
    expect(labels).toEqual(['不用头像（显示首字）', 'orange', 'whale', '上传头像']);
    expect(el.querySelector('[data-testid="avatar-opt-whale"]')!.textContent).toBe('w');
  });
});
