import { describe, expect, it } from 'vitest';
import { permissionModes } from './permissionModes';

// Codex as the bridge reports it: auto-edit and full-auto are both the "edit" access level.
const codex = {
  default_mode: 'full-auto',
  modes: [
    { key: 'suggest', access: 'ask', name: 'Suggest', name_zh: '建议', desc: 'Read-only sandbox', desc_zh: '只读沙箱' },
    { key: 'auto-edit', access: 'edit', name: 'Auto Edit', name_zh: '自动编辑', desc: 'Alias of Full Auto', desc_zh: '等同于全自动' },
    { key: 'full-auto', access: 'edit', name: 'Full Auto', name_zh: '全自动', desc: 'Workspace-write sandbox', desc_zh: '工作区可写沙箱' },
    { key: 'yolo', access: 'full', name: 'YOLO', name_zh: 'YOLO 模式', desc: 'Bypass all', desc_zh: '跳过所有审批' },
  ],
};

describe('permissionModes', () => {
  it.each(['zh-CN', 'en'])('gives two modes on one access level different names (%s)', (language) => {
    const { options } = permissionModes(codex, language);
    const names = options.map(option => option.name);
    expect(new Set(names).size).toBe(names.length);
  });

  it('names the shared-level Codex modes by their own names in Chinese and English', () => {
    const zh = permissionModes(codex, 'zh-CN', 'auto-edit');
    expect(zh.options.find(o => o.key === 'auto-edit')).toMatchObject({ name: '自动编辑', hint: '等同于全自动' });
    expect(zh.options.find(o => o.key === 'full-auto')).toMatchObject({ name: '全自动', hint: '工作区可写沙箱' });
    expect(zh.selected?.key).toBe('auto-edit');
    const en = permissionModes(codex, 'en');
    expect(en.options.find(o => o.key === 'auto-edit')?.name).toBe('Auto Edit');
    expect(en.options.find(o => o.key === 'full-auto')?.name).toBe('Full Auto');
    expect(en.selected?.key).toBe('full-auto');
  });

  it('keeps the shared access wording for a mode that is alone on its level', () => {
    const zh = permissionModes(codex, 'zh-CN');
    const yolo = zh.options.find(o => o.key === 'yolo');
    expect(yolo?.name).not.toBe('YOLO 模式');
  });

  it('adds the mode key when even the agent names collide', () => {
    const same = { default_mode: 'a', modes: [
      { key: 'a', access: 'edit', name: 'Same', name_zh: '同名', desc: '', desc_zh: '' },
      { key: 'b', access: 'edit', name: 'Same', name_zh: '同名', desc: '', desc_zh: '' },
    ] };
    expect(permissionModes(same, 'zh-CN').options.map(o => o.name)).toEqual(['同名 (a)', '同名 (b)']);
  });
});
