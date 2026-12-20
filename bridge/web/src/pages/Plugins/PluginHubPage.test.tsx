import { act } from 'react';
import { createRoot } from 'react-dom/client';
import { MemoryRouter } from 'react-router-dom';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import PluginHubPage from './PluginHubPage';
import api from '@/api/client';
import { listRoles } from '@/api/roles';
import { listPlugins, switchPlugin } from '@/api/plugins';
import { cancelShowcasePack, fetchShowcasePack, getPetControl, listInstalledPetPacks, petControlAction, setPetSize } from '@/api/pets';
import { getRoleBindings, saveRoleBindings } from '@/api/roleBindings';
import { subscribeRoleEvents, type RoleState } from '@/api/roleEvents';
vi.mock('@/api/roles', () => ({ listRoles: vi.fn() }));
vi.mock('@/api/plugins', () => ({
  listPlugins: vi.fn(), switchPlugin: vi.fn(), inspectPlugin: vi.fn(), installPlugin: vi.fn(), uninstallPlugin: vi.fn(),
  getPluginConfig: vi.fn(), savePluginConfig: vi.fn(), NON_REGISTRY_CONFIRM: 'non-registry',
}));
vi.mock('@/api/pets', () => ({
  listInstalledPetPacks: vi.fn(), fetchShowcasePack: vi.fn(), cancelShowcasePack: vi.fn(),
  getPetControl: vi.fn(), petControlAction: vi.fn(), setPetSize: vi.fn(),
}));
vi.mock('@/api/roleBindings', () => ({ getRoleBindings: vi.fn(), saveRoleBindings: vi.fn() }));
vi.mock('@/api/roleEvents', () => ({ subscribeRoleEvents: vi.fn() }));
(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
let handlers: Parameters<typeof subscribeRoleEvents>[0];
const close = vi.fn();
let root: ReturnType<typeof createRoot>;
let container: HTMLDivElement;
const bridge: RoleState = { role_key: 'bridge:deep', source: 'bridge', name: 'deep', display_name: '肥鱼', online: true,
  status: 'working', busy_count: 2, lead: true,
  sessions: [{ session_key: 'room1', status: 'working', busy: true }, { session_key: 'room2', status: 'thinking', busy: true }] };
const dsh: RoleState = { ...bridge, role_key: 'dsh:deep', source: 'dsh', status: 'idle', busy_count: 0, sessions: [], lead: false };
const time = '2026-11-09T01:00:00Z';
const action = (id: string) => ({ id, name: id, sources: { webp: 'spritesheet/' + id + '.webp' },
  spritesheet: { frameWidth: 20, frameHeight: 10, columns: 2, frameCount: 4, fps: 12 } });
const packs = { installed: [{ id: 'local-pack', name: '本机占位包', format: 'webp-sprite' as const,
  localPath: '/isolated/pets/local-pack', actionCount: 2, actions: [action('idle'), action('working')] }], baseDir: '/isolated/pets' };
const pluginState = { profile: 'test', profile_dir: '/isolated', can_install: false, writes_allowed: true,
  allow_non_registry: false, registry: 'npm', plugins: [{ name: 'installed-plugin', version: '1.0.0', layer: true, client_only: false, enabled: true, shipped: false }] };
beforeEach(() => {
  vi.resetAllMocks(); api.setToken('test-token');
  vi.mocked(listRoles).mockResolvedValue({ roles: [] });
  vi.mocked(listPlugins).mockResolvedValue(pluginState);
  vi.mocked(listInstalledPetPacks).mockResolvedValue(packs);
  vi.mocked(getPetControl).mockResolvedValue({ state: 'stopped' });
  vi.mocked(petControlAction).mockResolvedValue({ state: 'starting' });
  vi.mocked(setPetSize).mockResolvedValue({ state: 'running', sizes: {} });
  vi.mocked(getRoleBindings).mockResolvedValue({ bindings: { 'bridge:deep': [{ plugin_id: 'dsh-pet', enabled: true, avatar_pack: 'local-pack' }] } });
  vi.mocked(saveRoleBindings).mockImplementation(async bindings => ({ bindings }));
  vi.mocked(subscribeRoleEvents).mockImplementation(callbacks => { handlers = callbacks; return close; });
  container = document.createElement('div'); document.body.appendChild(container); root = createRoot(container);
});
afterEach(() => { act(() => root.unmount()); container.remove(); api.setToken(''); });
async function render() {
  await act(async () => { root.render(<MemoryRouter><PluginHubPage /></MemoryRouter>); });
  await act(async () => handlers.snapshot({ roles: [bridge, dsh], time, dsh: { status: 'running' } }));
}
// 下载确认框挂在 body 上，按 body 找
const find = (id: string) => document.body.querySelector('[data-testid="' + id + '"]') as HTMLElement;
async function click(id: string) { await act(async () => find(id).click()); }
async function select(id: string, value: string) {
  await act(async () => { const e = find(id) as HTMLSelectElement; e.value = value; e.dispatchEvent(new Event('change', { bubbles: true })); });
}
describe('桌宠一键开启（#3091）', () => {
  it('没配形象时点「开启桌宠」先请用户挑形象，点一个缩略图就绑定并开', async () => {
    vi.mocked(getRoleBindings).mockResolvedValue({ bindings: {} });
    await render();
    expect((find('pet-member-select') as HTMLSelectElement).value).toBe('bridge:deep');
    expect(find('pet-skin-longniang')).toBeNull();
    await click('pet-toggle-btn');
    expect(find('pet-skin-longniang')).not.toBeNull();
    expect(petControlAction).not.toHaveBeenCalled();
    expect(find('pet-pick-hint')).not.toBeNull();
    await click('pet-skin-longniang');
    expect(saveRoleBindings).toHaveBeenCalledWith({ 'bridge:deep': [{ plugin_id: 'dsh-pet', enabled: true, avatar_pack: 'longniang' }] });
    expect(petControlAction).toHaveBeenCalledWith('start');
    expect(find('pet-pick-hint')).toBeNull();
  });
  it('已配形象的成员点「开启桌宠」直接开，不再问形象', async () => {
    await render();
    expect(find('pet-pick-hint')).toBeNull();
    await click('pet-toggle-btn');
    expect(petControlAction).toHaveBeenCalledWith('start');
    expect(saveRoleBindings).not.toHaveBeenCalled();
  });
  it('桌宠开着时按钮是「关闭桌宠」，点了就停', async () => {
    vi.mocked(getPetControl).mockResolvedValue({ state: 'running', sizes: { 'bridge:deep': 260 } });
    vi.mocked(petControlAction).mockResolvedValue({ state: 'stopped' });
    await render();
    expect(find('pet-toggle-btn').textContent).toContain('关闭桌宠');
    await click('pet-toggle-btn');
    expect(petControlAction).toHaveBeenCalledWith('stop');
  });
  it('正在启动时按钮禁用并提示首次下载要等', async () => {
    vi.mocked(getPetControl).mockResolvedValue({ state: 'starting' });
    await render();
    expect((find('pet-toggle-btn') as HTMLButtonElement).disabled).toBe(true);
    expect(find('pet-starting-hint').textContent).toContain('第一次启动要下载');
  });
  it('列出全部内置形象缩略图，当前穿的高亮', async () => {
    vi.mocked(getRoleBindings).mockResolvedValue({ bindings: { 'bridge:deep': [{ plugin_id: 'dsh-pet', enabled: true, avatar_pack: 'longniang' }] } });
    await render();
    for (const id of ['maomao', 'maomao-q', 'longniang', 'jingyu', 'caihongmao', 'grok', 'claude', 'gpt', 'deepseek', 'gemini', 'grok-ai']) {
      expect(find('pet-skin-' + id), id).not.toBeNull();
    }
    expect(find('pet-skin-longniang').className).toContain('ring-accent');
    expect(find('pet-skin-maomao').className).not.toContain('ring-accent');
  });
  it('成员默认主角色（lead），下拉里同一成员只出现一次', async () => {
    const claude = { ...bridge, role_key: 'bridge:claude', name: 'claude', display_name: 'Claude', lead: false };
    const deepNoLead = { ...bridge, lead: true };
    await render();
    // dsh:deep 与 bridge:deep 是同一个成员：下拉只有一项 deep，表里没有 dsh 副本行
    const options = Array.from((find('pet-member-select') as HTMLSelectElement).options).map(o => o.value);
    expect(options).toEqual(['bridge:deep']);
    expect(find('role-config-row-dsh:deep')).toBeNull();
    expect(container.textContent).toContain('共 1 个成员');
    await act(async () => handlers.snapshot({ roles: [claude, deepNoLead], time, dsh: { status: 'running' } }));
    expect((find('pet-member-select') as HTMLSelectElement).value).toBe('bridge:deep');
    const text = Array.from((find('pet-member-select') as HTMLSelectElement).options).map(o => o.textContent ?? '');
    expect(text.find(t => t.includes('肥鱼')) ?? '').toContain('主角色');
  });
  it('页面不露 bridge:/dsh: 前缀和英文事件代号', async () => {
    await render();
    const text = container.textContent || '';
    expect(text).not.toContain('bridge:');
    expect(text).not.toContain('dsh:');
    // 模拟器触发后也不露英文代号
    await click('sim-btn-error');
    expect(find('sim-broadcasting-badge').textContent).not.toContain('error');
    expect(find('sim-broadcasting-badge').textContent).toContain('出错');
  });
  it('高级默认折叠，角色表、事件模拟、展台和其他插件都在里面', async () => {
    await render();
    const advanced = find('advanced-section');
    expect(advanced.tagName).toBe('DETAILS');
    expect(advanced.hasAttribute('open')).toBe(false);
    expect(find('unified-simulator').tagName).toBe('DETAILS');
    expect(find('role-plugin-config-section').tagName).toBe('DETAILS');
    expect(advanced.querySelector('[data-testid="role-config-table"]')).not.toBeNull();
    expect(advanced.querySelector('[data-testid="unified-simulator"]')).not.toBeNull();
    expect(advanced.querySelector('[data-testid="pet-showcase-viewport"]')).not.toBeNull();
    expect(advanced.querySelector('[data-testid="dsh-real-plugins-section"]')).not.toBeNull();
    // 常用项在高级之外：开关、成员、形象、大小
    expect(find('pet-panel').closest('details')).toBeNull();
  });
  it('显示大小跟着状态走，拖动后写给桌宠', async () => {
    vi.useFakeTimers();
    vi.mocked(getPetControl).mockResolvedValue({ state: 'running', sizes: { 'bridge:deep': 300 } });
    await render();
    const slider = find('pet-size-slider') as HTMLInputElement;
    expect(slider.disabled).toBe(false);
    expect(find('pet-size-value').textContent).toContain('300');
    await act(async () => {
      // React 对受控 input 有 value tracker：直接赋 .value 会被当成没变化，要用原生 setter 绕过。
      const setter = Object.getOwnPropertyDescriptor(window.HTMLInputElement.prototype, 'value')!.set!;
      setter.call(slider, '340');
      slider.dispatchEvent(new Event('input', { bubbles: true }));
    });
    expect(setPetSize).not.toHaveBeenCalled();
    await act(async () => { vi.advanceTimersByTime(500); });
    expect(setPetSize).toHaveBeenCalledWith('bridge:deep', 340);
    vi.useRealTimers();
  });
  it('桌宠没开时大小滑杆禁用', async () => {
    await render();
    expect((find('pet-size-slider') as HTMLInputElement).disabled).toBe(true);
  });
  it('自定义形象是单独入口：未下载的点了先下载，装好自动用', async () => {
    const showcase = [{ id: 'dsh1', dir: 'pets/dsh1', name: '作者鲸鱼', description: '社区形象', forRole: 'DeepSeek',
      license: '个人非商用', bytes: 1000000, source: 'https://github.com/hunmer/aboutme-pets', installed: false }];
    vi.mocked(listInstalledPetPacks).mockResolvedValue({ ...packs, showcase });
    vi.mocked(fetchShowcasePack).mockResolvedValue({ state: 'downloading', done: 0, total: 1 });
    await render();
    expect(find('pet-custom-section')).toBeNull();
    await click('pet-custom-toggle');
    expect(fetchShowcasePack).not.toHaveBeenCalled();
    // 下载完成后包进已装列表：自动绑定并开桌宠
    vi.mocked(listInstalledPetPacks).mockResolvedValue({ ...packs,
      installed: [...packs.installed, { ...packs.installed[0], id: 'dsh1', name: '作者鲸鱼' }],
      showcase: [{ ...showcase[0], installed: true }] });
    await click('pet-custom-download-dsh1');
    expect(fetchShowcasePack).not.toHaveBeenCalled();
    await click('pet-download-confirm-ok');
    expect(fetchShowcasePack).toHaveBeenCalledWith('dsh1');
    await act(async () => { await vi.waitFor(() => expect(saveRoleBindings).toHaveBeenCalled()); });
    const calls = vi.mocked(saveRoleBindings).mock.calls;
    expect(calls[calls.length - 1][0]['bridge:deep']).toEqual([{ plugin_id: 'dsh-pet', enabled: true, avatar_pack: 'dsh1' }]);
  });
});

describe('plugin page backend integration', () => {
  it('downloads only on click and makes the verified pack selectable after refresh', async () => {
    const showcase = [{ id: 'dsh1', dir: 'pets/dsh1', name: '作者鲸鱼', description: '社区形象', forRole: 'DeepSeek',
      license: '个人非商用；Non-commercial; attribution required', bytes: 1000000,
      source: 'https://github.com/hunmer/aboutme-pets/tree/pinned/pets/dsh1', installed: false }];
    vi.mocked(listInstalledPetPacks).mockResolvedValue({ ...packs, showcase });
    vi.mocked(fetchShowcasePack).mockResolvedValue({ state: 'downloading', done: 0, total: 1 });
    await render();
    expect(fetchShowcasePack).not.toHaveBeenCalled();
    expect(find('showcase-pack-dsh1').textContent).toContain('个人非商用');
    expect(find('showcase-pack-dsh1').querySelector('details')?.open).toBe(false);
    vi.mocked(listInstalledPetPacks).mockResolvedValue({ ...packs,
      installed: [...packs.installed, { ...packs.installed[0], id: 'dsh1', name: '作者鲸鱼' }],
      showcase: [{ ...showcase[0], installed: true }] });
    await click('showcase-download-dsh1');
    await click('pet-download-confirm-ok');
    expect(fetchShowcasePack).toHaveBeenCalledWith('dsh1');
    expect((find('showcase-download-dsh1') as HTMLButtonElement).disabled).toBe(true);
    expect(find('select-pack-bridge:deep').textContent).toContain('作者鲸鱼');
    expect((find('select-pack-bridge:deep') as HTMLSelectElement).value).toBe('local-pack');
  });
  it('shows immediate and background download failures while keeping the current pack', async () => {
    const showcase = [{ id: 'dsh1', dir: 'pets/dsh1', name: '作者鲸鱼', description: '', forRole: 'DeepSeek',
      license: '个人非商用', bytes: 1000000, source: 'https://github.com/hunmer/aboutme-pets', installed: false }];
    vi.mocked(listInstalledPetPacks).mockResolvedValue({ ...packs, showcase });
    vi.mocked(fetchShowcasePack).mockRejectedValue(new Error('HTTP 503'));
    await render(); await click('showcase-download-dsh1'); await click('pet-download-confirm-ok');
    expect(find('showcase-error-dsh1').textContent).toContain('HTTP 503');
    vi.mocked(fetchShowcasePack).mockResolvedValue({ state: 'downloading', done: 0, total: 1 });
    vi.mocked(listInstalledPetPacks).mockResolvedValue({ ...packs,
      showcase: [{ ...showcase[0], fetch: { state: 'failed', done: 1, total: 1, error: 'sha256 校验不对' } }] });
    await click('showcase-download-dsh1'); await click('pet-download-confirm-ok');
    expect(find('showcase-error-dsh1').textContent).toContain('sha256');
    expect((find('select-pack-bridge:deep') as HTMLSelectElement).value).toBe('local-pack');
  });
  it('asks before downloading, shows MB progress and can cancel', async () => {
    const showcase = [{ id: 'dsh1', dir: 'pets/dsh1', name: '作者鲸鱼', description: '', forRole: 'DeepSeek',
      license: '个人非商用', bytes: 256000000, source: 'https://github.com/hunmer/aboutme-pets', installed: false }];
    vi.mocked(listInstalledPetPacks).mockResolvedValue({ ...packs, showcase });
    vi.mocked(cancelShowcasePack).mockResolvedValue({ state: 'canceled', done: 0, total: 343 });
    await render();
    await click('showcase-download-dsh1');
    const dialog = find('pet-download-confirm').textContent;
    expect(dialog).toContain('256 MB');
    expect(dialog).toContain('个人非商用');
    expect(dialog).toContain('hunmer/aboutme-pets');
    await click('pet-download-confirm-cancel');
    expect(fetchShowcasePack).not.toHaveBeenCalled();
    vi.mocked(listInstalledPetPacks).mockResolvedValue({ ...packs, showcase: [{ ...showcase[0],
      fetch: { state: 'downloading', done: 40, total: 343, bytes: 64000000, totalBytes: 256000000 } }] });
    vi.mocked(fetchShowcasePack).mockResolvedValue({ state: 'downloading', done: 0, total: 343 });
    await click('showcase-download-dsh1'); await click('pet-download-confirm-ok');
    expect(find('showcase-download-dsh1').textContent).toContain('64 / 256 MB（25%）');
    await click('showcase-cancel-dsh1');
    expect(cancelShowcasePack).toHaveBeenCalledWith('dsh1');
  });
  it('never reintroduces stale manifest actions after receiving the authoritative table', async () => {
    vi.mocked(listInstalledPetPacks).mockResolvedValue({ ...packs, installed: [{ ...packs.installed[0],
      actions: [action('idle-from-actions')],
      manifest: { idleAnimationId: 'retired', animations: [action('retired')] },
    }] });
    await render();
    await act(async () => handlers.snapshot({ roles: [{ ...bridge, status: 'idle', busy_count: 0, sessions: [] }], time, dsh: { status: 'running' } }));
    const image = decodeURIComponent(find('pet-player-sprite').style.backgroundImage);
    expect(image).toContain('idle-from-actions.webp');
    expect(image).not.toContain('retired.webp');
  });
  it('shows the lead member by default in the showcase, not a hardcoded one', async () => {
    await render();
    const claude = { ...bridge, role_key: 'bridge:claude', name: 'claude', display_name: 'Claude', lead: false };
    await act(async () => handlers.snapshot({ roles: [claude, bridge], time, dsh: { status: 'running' } }));
    expect(find('pet-card-bridge:deep')).not.toBeNull();
    expect(find('pet-card-bridge:claude')).toBeNull();
  });
  it('lists actual installed data, without inventing installed packs or role defaults', async () => {
    await render();
    expect(container.textContent).toContain('installed-plugin');
    expect(listPlugins).toHaveBeenCalledTimes(1);
    // #2739: the installed list is the embedded PluginList section, with its switch and uninstall,
    // and no link to the old /plugins/dsh page or a second card grid.
    expect(find('plugins-page')).not.toBeNull();
    expect(find('plugin-installed-plugin-toggle')).not.toBeNull();
    expect(find('plugin-installed-plugin-uninstall')).not.toBeNull();
    expect(find('dsh-plugin-card-installed-plugin')).toBeNull();
    expect(container.querySelector('a[href="/plugins/dsh"]')).toBeNull();
    expect(container.textContent).not.toContain('接真实');
    expect(find('installed-pack-local-pack')).not.toBeNull(); expect(find('installed-pack-dsh1')).toBeNull();
    expect((find('select-pack-bridge:deep') as HTMLSelectElement).value).toBe('local-pack');
    expect(find('pet-player-sprite')).not.toBeNull();
    expect(find('busy-badge-bridge:deep').textContent).toContain('2 处在忙');
  });
  it('shows a bound builtin skin as a named skin in the advanced table, not as a missing pack', async () => {
    vi.mocked(getRoleBindings).mockResolvedValue({ bindings: { 'bridge:deep': [{ plugin_id: 'dsh-pet', enabled: true, avatar_pack: 'jingyu' }] } });
    await render();
    const sel = find('select-pack-bridge:deep') as HTMLSelectElement;
    expect(sel.value).toBe('jingyu');
    expect(sel.textContent).toContain('内置形象：鲸鱼娘');
    expect(sel.textContent).not.toContain('未安装的形象包：jingyu');
  });
  it('persists unbind, preserves other plugins and stays unbound after remount', async () => {
    const other = { plugin_id: 'installed-plugin', enabled: true };
    vi.mocked(getRoleBindings).mockResolvedValue({ bindings: { 'bridge:deep': [{ plugin_id: 'dsh-pet', enabled: true, avatar_pack: 'local-pack' }, other] } });
    await render(); await select('select-pack-bridge:deep', '');
    expect(saveRoleBindings).toHaveBeenCalledWith({ 'bridge:deep': [other] });
    expect(find('pet-slot-pending-bridge:deep')).not.toBeNull();
    vi.mocked(getRoleBindings).mockResolvedValue({ bindings: { 'bridge:deep': [other] } });
    await act(async () => { root.unmount(); root = createRoot(container); }); await render();
    expect((find('select-pack-bridge:deep') as HTMLSelectElement).value).toBe('');
    expect(find('pet-slot-pending-bridge:deep')).not.toBeNull();
  });
  it('shares saved config between table and card', async () => {
    await render(); await select('select-pack-bridge:deep', '');
    expect(find('pet-player-sprite')).toBeNull();
    await select('select-pack-bridge:deep', 'local-pack');
    expect(find('pet-player-sprite')).not.toBeNull();
  });
  it('disables only this role adapter while preserving its selected pack', async () => {
    await render(); await click('checkbox-plugin-bridge:deep-dsh-pet');
    expect(saveRoleBindings).toHaveBeenCalledWith({ 'bridge:deep': [{ plugin_id: 'dsh-pet', enabled: false, avatar_pack: 'local-pack' }] });
    expect(find('pet-player-sprite')).toBeNull(); expect(switchPlugin).not.toHaveBeenCalled();
  });
  it('keeps previous config and exposes failed saves', async () => {
    await render(); vi.mocked(saveRoleBindings).mockRejectedValueOnce(new Error('disk is full'));
    await select('select-pack-bridge:deep', '');
    expect(container.textContent).toContain('disk is full');
    expect((find('select-pack-bridge:deep') as HTMLSelectElement).value).toBe('local-pack');
  });
  it('disables writes if bindings cannot be read', async () => {
    vi.mocked(getRoleBindings).mockRejectedValue(new Error('corrupt bindings')); await render();
    expect((find('select-pack-bridge:deep') as HTMLSelectElement).disabled).toBe(true);
    expect((find('pet-toggle-btn') as HTMLButtonElement).disabled).toBe(true);
    expect(container.textContent).toContain('角色绑定读取失败'); expect(saveRoleBindings).not.toHaveBeenCalled();
  });
  it('keeps an empty local catalog and shows the load error on failure', async () => {
    vi.mocked(listInstalledPetPacks).mockRejectedValue(new Error('offline')); await render();
    expect(container.textContent).toContain('本机形象包读取失败'); expect(container.textContent).toContain('本地已装形象包 (0)');
    expect(find('showcase-pack-dsh1')).toBeNull();
    expect(find('pet-player-sprite')).toBeNull();
  });
  it('uses aggregate role state when a single session becomes idle', async () => {
    await render();
    await act(async () => handlers.event({ type: 'idle', role_key: bridge.role_key, session_key: 'room1', status: 'idle', time,
      role: { ...bridge, status: 'working', busy_count: 1, sessions: [{ session_key: 'room2', status: 'working', busy: true }] } }));
    expect(find('busy-badge-bridge:deep').textContent).toContain('1 处在忙');
  });
  it('does not show the reconnect banner while the first connection is still opening', async () => {
    vi.mocked(listRoles).mockResolvedValue({ roles: [{ name: 'deep' }] } as never);
    vi.useFakeTimers();
    try {
      await act(async () => { root.render(<MemoryRouter><PluginHubPage /></MemoryRouter>); });
      expect(find('roles-api-error-alert')).toBeNull();
      await act(async () => { vi.advanceTimersByTime(8000); });
      expect(find('roles-api-error-alert')?.textContent).toContain('当前显示最后已知状态');
    } finally { vi.useRealTimers(); }
  });
  it('resubscribes when the browser closes the stream for good, so the reconnect banner can clear', async () => {
    vi.useFakeTimers();
    try {
      await render();
      const calls = vi.mocked(subscribeRoleEvents).mock.calls.length;
      await act(async () => handlers.error(true));
      expect(container.textContent).toContain('当前显示最后已知状态');
      await act(async () => { vi.advanceTimersByTime(5000); });
      expect(vi.mocked(subscribeRoleEvents).mock.calls.length).toBe(calls + 1);
      await act(async () => handlers.snapshot({ roles: [{ ...bridge, status: 'idle', busy_count: 0, sessions: [] }], time, dsh: { status: 'stopped' } }));
      expect(find('roles-api-error-alert')).toBeNull();
    } finally { vi.useRealTimers(); }
  });
  it('clears removed roles, old sessions and old speech on reconnect snapshot', async () => {
    await render();
    await act(async () => handlers.event({ type: 'speech', role_key: bridge.role_key, session_key: 'room1', status: 'idle', time, text: '真实发言', role: bridge }));
    expect(find('bubble-text-bridge:deep').textContent).toBe('真实发言');
    await act(async () => handlers.error(false)); expect(container.textContent).toContain('当前显示最后已知状态');
    await act(async () => handlers.snapshot({ roles: [{ ...bridge, status: 'idle', busy_count: 0, sessions: [] }], time, dsh: { status: 'stopped' } }));
    expect(find('role-config-row-dsh:deep')).toBeNull(); expect(find('busy-badge-bridge:deep')).toBeNull();
    expect(find('bubble-text-bridge:deep').textContent).not.toContain('真实发言');
  });
  it('marks unavailable DSH roles offline', async () => {
    vi.mocked(getRoleBindings).mockResolvedValue({ bindings: {} });
    await render(); await act(async () => handlers.snapshot({ roles: [dsh], time, dsh: { status: 'stopped' } }));
    expect(find('pet-card-dsh:deep').textContent).toContain('已离线');
  });
  it('isolates simulations and restores the latest real state', async () => {
    await render(); await click('sim-btn-error'); expect(find('pet-card-bridge:deep').textContent).toContain('出错');
    await act(async () => handlers.event({ type: 'idle', role_key: bridge.role_key, session_key: '', status: 'idle', time,
      role: { ...bridge, status: 'idle', busy_count: 0, sessions: [] } }));
    expect(find('pet-card-bridge:deep').textContent).toContain('出错'); await click('sim-btn-reset');
    expect(find('pet-card-bridge:deep').textContent).toContain('待机中');
  });
  it('reads the installed list again when the hub refresh is pressed', async () => {
    await render();
    expect(listPlugins).toHaveBeenCalledTimes(1);
    await click('refresh-roles-btn');
    expect(listPlugins).toHaveBeenCalledTimes(2);
  });
  it('closes the event subscription when unmounted', async () => {
    await render(); await act(async () => root.unmount()); expect(close).toHaveBeenCalledTimes(1); root = createRoot(container);
  });
});
