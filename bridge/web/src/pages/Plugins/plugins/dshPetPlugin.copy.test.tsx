import { act } from 'react';
import { createRoot } from 'react-dom/client';
import { afterEach, describe, expect, it } from 'vitest';
import { dshPetPlugin } from './dshPetPlugin';
import type { ExtendedRoleInfo } from '../pluginInterface';
import type { InstalledPetPack } from '@/api/pets';

(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

let root: ReturnType<typeof createRoot> | undefined;
let container: HTMLDivElement | undefined;

afterEach(() => {
  act(() => root?.unmount());
  root = undefined;
  container?.remove();
  container = undefined;
});

const role: ExtendedRoleInfo = {
  name: 'deep', display_name: '肥鱼', agent_type: 'codex', model: '', online: true,
  busy: false, current_task: '', paused: false, platforms: [], sessions_count: 0,
  source: 'bridge', active_sessions: [], lead: true,
};

const idleAction = {
  id: 'idle', category: '待机', sources: { webp: 'sheet.png' },
  spritesheet: { frameWidth: 2, frameHeight: 2, columns: 2, frameCount: 2, fps: 1 },
};

const pack: InstalledPetPack = {
  id: 'local-pack', name: '本机占位包', format: 'webp-sprite', localPath: '/isolated/pets/local-pack',
  actionCount: 1, actions: [idleAction],
};

async function renderPetView(bound = false) {
  container = document.createElement('div');
  document.body.appendChild(container);
  root = createRoot(container);
  await act(async () => {
    root!.render(<>{dshPetPlugin.render({
      events: {}, roles: [role], isSimulated: false,
      roleBindings: bound ? { 'bridge:deep': [{ plugin_id: 'dsh-pet', enabled: true, avatar_pack: 'local-pack' }] } : {},
      petPacks: [pack], petShowcase: [],
    })}</>);
  });
  return container.textContent || '';
}

describe('桌宠高级区文案', () => {
  it('动作名是事件代号时显示成中文状态', async () => {
    const text = await renderPetView(true);

    expect(text).toContain('动作：待机中');
    expect(text).not.toContain('动作：idle');
  });

  it('用成员能看懂的话说明预览和形象包，不露内部字段', async () => {
    const text = await renderPetView();

    expect(text).toContain('桌宠预览与形象包');
    expect(text).toContain('还没选形象');
    expect(text).toContain('本地已装形象包 (1)');
    expect(text).toContain('可以使用');
    expect(text).toContain('形象包说明');

    for (const jargon of [
      '形象包适配模式', '形象包适配管理', '适配规范', '适配就绪', '形象待接入',
      '按优先级合并', '安装路径', 'ID:', 'webp-sprite', 'WebP 精灵图', 'roleKey', '(null)', 'model',
    ]) {
      expect(text).not.toContain(jargon);
    }
  });
});
