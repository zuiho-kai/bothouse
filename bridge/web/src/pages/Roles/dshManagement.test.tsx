import { act } from 'react';
import { createRoot, type Root } from 'react-dom/client';
import { MemoryRouter, Route, Routes } from 'react-router-dom';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import RoleList from './RoleList';
import RoleSettings from './RoleSettings';
import DSHAdd from '@/pages/Setup/DSHAdd';
import type { DSHManagedMember, DSHModelRoute } from '@/api/dsh';
// @ts-expect-error The project intentionally does not depend on Node type declarations.
import { readFileSync } from 'node:fs';
declare const process: { env: Record<string, string | undefined> };

const mocks = vi.hoisted(() => ({ roles: vi.fn(), members: vi.fn(), routes: vi.fn(), create: vi.fn(), update: vi.fn(), remove: vi.fn(), status: vi.fn() }));
vi.mock('react-i18next', () => ({ useTranslation: () => ({ t: (key: string, fallback?: unknown) => typeof fallback === 'string' ? fallback : key }) }));
vi.mock('@/api/roles', () => ({ listRoles: mocks.roles, getRoleQuotas: async () => ({ roles: {}, members: {} }), restartRole: vi.fn(), setRolePaused: vi.fn() }));
vi.mock('@/api/dsh', () => ({ listDSHMembers: mocks.members, getDSHModelRoutes: mocks.routes, createDSHMember: mocks.create, updateDSHMember: mocks.update, deleteDSHMember: mocks.remove, getDSHSummary: vi.fn(async () => { throw new Error('x'); }), dshStatus: () => 'running', connectedSources: () => [] }));
vi.mock('@/api/wizard', async original => ({ ...await original<object>(), getDSHStatus: mocks.status }));
vi.mock('@/pages/Setup/DSHSetup', () => ({ default: () => <div>INSTALL WIZARD</div> }));
(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
let root: Root; let container: HTMLDivElement;
const role = (id: string) => ({ name: `dsh:${id}`, display_name: id, agent_type: 'dsh', model: '', online: true, busy: false, current_task: '', paused: false, platforms: [], sessions_count: 0, source: 'dsh' });
const member = (id: string, source: 'ui' | 'external' = 'ui') => ({ id, name: id, source, can_edit: source === 'ui', can_delete: source === 'ui', persona: '', cli: null, model: null, cliConfig: null, apply: { timing: 'next_turn', status: 'not_configured' } });
const flush = async () => { await act(async () => {}); };
async function render(node: React.ReactNode) {
  container = document.createElement('div');
  document.body.append(container);
  root = createRoot(container);
  await act(async () => root.render(<MemoryRouter initialEntries={['/roles?embed=desktop']}>
    <Routes>
      <Route path="/roles" element={node} />
      <Route path="/roles/:source/:name" element={<RoleSettings />} />
    </Routes>
  </MemoryRouter>));
  await flush();
}
async function clickText(text: string, within: ParentNode = document) { const el = [...within.querySelectorAll('button')].find(e => e.textContent === text); expect(el, text).toBeTruthy(); await act(async () => el!.click()); }
async function openSettings(card = container.querySelector('article')!) {
  const link = card.querySelector<HTMLAnchorElement>('a[href^="/roles/dsh/"]')!;
  expect(link.getAttribute('href')).toMatch(/\?embed=desktop$/);
  await act(async () => link.click());
  await clickText('projects.tabs.settings');
}
async function change(el: HTMLInputElement | HTMLSelectElement | HTMLTextAreaElement, value: string) { await act(async () => { const proto = el instanceof HTMLSelectElement ? HTMLSelectElement.prototype : el instanceof HTMLTextAreaElement ? HTMLTextAreaElement.prototype : HTMLInputElement.prototype; Object.getOwnPropertyDescriptor(proto, 'value')!.set!.call(el, value); el.dispatchEvent(new Event(el instanceof HTMLSelectElement ? 'change' : 'input', { bubbles: true })); }); }
function select(label: string) { return [...document.querySelectorAll('label')].find(x => x.textContent?.startsWith(label))!.querySelector('select')!; }
beforeEach(() => {
  vi.clearAllMocks();
  mocks.roles.mockResolvedValue({ roles: [role('managed'), role('external')], dsh: { status: 'running' } });
  mocks.members.mockResolvedValue({ members: [member('managed'), member('external', 'external')] });
  mocks.routes.mockResolvedValue({ routes: [{ provider: 'relay', name: 'Relay', models: [{ id: 'native', name: 'Native' }] }] });
  mocks.create.mockResolvedValue({ member: member('new') }); mocks.update.mockResolvedValue({ member: member('managed') }); mocks.remove.mockResolvedValue({ id: 'managed' });
  mocks.status.mockResolvedValue({ found: true, plugin_installed: true });
});

const contractPath = process.env.BOTHOUSE_MEMBER_CONTRACT_IN;
const contractTest = contractPath ? it : it.skip;
contractTest('uses Go member and route fixtures while a Codex member keeps its local configuration', async () => {
  const fixture = JSON.parse(readFileSync(contractPath!, 'utf8')) as {
    members: { members: DSHManagedMember[] }; routes: { routes: DSHModelRoute[] };
  };
  const editable = fixture.members.members.find(m => m.source === 'ui' && m.can_edit);
  const route = fixture.routes.routes.find(r => !r.error && r.models.length);
  expect(editable, 'fixture needs an editable member').toBeTruthy();
  expect(route, 'fixture needs an available native model').toBeTruthy();
  mocks.members.mockResolvedValue(fixture.members);
  mocks.roles.mockResolvedValue({ roles: fixture.members.members.map(m => role(m.id)), dsh: { status: 'running' } });
  mocks.routes.mockResolvedValue(fixture.routes);
  await render(<RoleList />);
  const card = [...container.querySelectorAll('article')].find(c => c.textContent?.includes(editable!.id));
  expect(card).toBeTruthy(); await openSettings(card!); await clickText('dshManage.edit');
  expect(document.querySelector<HTMLInputElement>('input[aria-label="dshManage.name"]')!.value).toBe(editable!.name);
  await change(select('dshManage.type'), '');
  await change(select('dshManage.provider'), route!.provider); await change(select('dshManage.model'), route!.models[0].id);
  await clickText('common.save');
  expect(mocks.update).toHaveBeenCalledWith(editable!.id, expect.objectContaining({ model: { provider: route!.provider, model: route!.models[0].id } }));
  await act(async () => document.querySelector<HTMLAnchorElement>('a[aria-label="common.back"]')!.click());
  await act(async () => document.querySelector<HTMLButtonElement>('[data-testid="roles-add"]')!.click());
  await act(async () => document.querySelector<HTMLButtonElement>('[data-testid="roles-add-dsh"]')!.click());
  await change(document.querySelector<HTMLInputElement>('input[aria-label="dshManage.name"]')!, 'contract-codex');
  await change(select('dshManage.type'), 'codex'); await flush();
  await clickText('common.save');
  expect(mocks.create).toHaveBeenCalledWith({ name: 'contract-codex', persona: '', cli: 'codex' });
});
afterEach(() => { act(() => root?.unmount()); container?.remove(); vi.useRealTimers(); });

describe('DSH member management', () => {
  it.each(['dsh', 'antigravity', 'gemini', 'kimi'])('preserves the displayed CLI type when editing a %s member', async cli => {
    mocks.members.mockResolvedValue({ members: [{ ...member('managed'), cli }] });
    await render(<RoleList />); await openSettings();
    await clickText('dshManage.edit');
    expect(select('dshManage.type').value).toBe(cli);
    await clickText('common.save');
    expect(mocks.update).toHaveBeenCalledWith('managed', expect.objectContaining({ cli }));
  });
  it('offers antigravity and dsh choices', async () => {
    await render(<DSHAdd lang="en" onBack={() => {}} />);
    const typeSelect = select('dshManage.type');
    expect([...typeSelect.options].map(o => o.value)).toEqual(['', 'dsh', 'codex', 'claude', 'antigravity']);
    await change(document.querySelector<HTMLInputElement>('input[aria-label="dshManage.name"]')!, 'agy');
    await change(typeSelect, 'antigravity');
    expect(document.body.textContent).toContain('dshManage.cliHint');
    await clickText('common.save');
    expect(mocks.create).toHaveBeenCalledWith({ name: 'agy', persona: '', cli: 'antigravity' });
  });
  it('shows the inherited DSH CLI model when the host model catalog is empty', async () => {
    mocks.routes.mockResolvedValue({ routes: [], default_route: { source: 'dsh_cli', model: 'relay-model' } });
    await render(<DSHAdd lang="en" onBack={() => {}} />);
    expect(select('dshManage.provider').selectedOptions[0].textContent).toBe('dshManage.inheritedDSHModel');
    expect(document.body.textContent).not.toContain('dshManage.noRoutes');
  });
  it('explains blocked saves and opens API setup from an empty DSH catalog', async () => {
    mocks.routes.mockResolvedValue({ routes: [] });
    await render(<DSHAdd lang="en" onBack={() => {}} />);
    expect(document.body.textContent).toContain('dshManage.nameRequired');
    expect(document.querySelector<HTMLButtonElement>('button[type="submit"]')?.disabled).toBe(true);
    await clickText('dshManage.connectAPI');
    expect(document.querySelector('[aria-label="dshManage.connectAPI"] input[type="password"]')).not.toBeNull();
    await clickText('common.cancel');
    expect(document.body.textContent).toContain('dshManage.nameRequired');
  });
  it('shows saved Codex settings separately from the current model and labels the native route', async () => {
    mocks.members.mockResolvedValue({ members: [
      { ...member('managed'), cli: 'codex', cliConfig: { model: 'saved-model', reasoningEffort: 'high' }, apply: { timing: 'next_turn', status: 'pending' } },
      { ...member('native'), model: { provider: 'relay', model: 'native-model' } },
    ] });
    mocks.roles.mockResolvedValue({ roles: [role('managed'), role('native')], dsh: { status: 'running' } });
    await render(<RoleList />);
    const cards = [...container.querySelectorAll('article')];
    expect(cards[0].textContent).not.toContain('未知');
    expect(cards[0].textContent).toContain('dshManage.savedConfigNextTurn');
    expect(cards[0].textContent).toContain('dshManage.model: saved-model');
    expect(cards[0].textContent).toContain('dshManage.effort: high');
    expect(cards[0].textContent).toContain('dshManage.apply_pending');
    expect(cards[1].textContent).toContain('dshManage.savedRoute');
    expect(cards[1].textContent).toContain('dshManage.provider: relay');
    expect(cards[1].textContent).toContain('dshManage.model: native-model');
  });
  it('limits edit and delete to roster members, patches the stable id and deletes only after confirmation', async () => {
    await render(<RoleList />);
    const cards = [...container.querySelectorAll('article')];
    expect(cards[0].textContent).not.toContain('dshManage.edit');
    await openSettings(cards[1]);
    expect(container.textContent).toContain('dshManage.readOnly');
    expect(container.textContent).not.toContain('dshManage.edit');
    await act(async () => document.querySelector<HTMLAnchorElement>('a[aria-label="common.back"]')!.click());
    await openSettings();
    await clickText('dshManage.edit');
    await change(document.querySelector<HTMLInputElement>('input[aria-label="dshManage.name"]')!, 'renamed');
    await clickText('common.save');
    expect(mocks.update).toHaveBeenCalledWith('managed', expect.objectContaining({ name: 'renamed', cli: null, model: null }));
    await clickText('dshManage.delete'); expect(mocks.remove).not.toHaveBeenCalled();
    await clickText('dshManage.delete', document.querySelector('[role=dialog]')!); expect(mocks.remove).toHaveBeenCalledWith('managed');
  });
  it('adds through the installed path with a selected native route without invoking setup', async () => {
    await render(<DSHAdd lang="en" onBack={() => {}} />);
    expect(container.textContent).not.toContain('INSTALL WIZARD');
    await change(document.querySelector<HTMLInputElement>('input[aria-label="dshManage.name"]')!, 'new');
    await change(select('dshManage.provider'), 'relay'); await change(select('dshManage.model'), 'native');
    await clickText('common.save');
    expect(mocks.create).toHaveBeenCalledWith(expect.objectContaining({ name: 'new', cli: null, model: { provider: 'relay', model: 'native' } }));
  });
  it('edits the chat persona from the role details and links to chat for read-only members', async () => {
    const managed = { ...member('managed'), persona: 'Chat persona' };
    mocks.members.mockResolvedValue({ members: [managed, member('external', 'external')] });
    mocks.update.mockResolvedValue({ member: { ...managed, persona: 'Updated persona' } });
    await render(<RoleList />);
    await openSettings();
    await clickText('projects.tabs.persona');
    const editor = container.querySelector<HTMLTextAreaElement>('[data-testid="persona-editor"]')!;
    expect(editor.value).toBe('Chat persona');
    await change(editor, 'Updated persona');
    await clickText('common.save');
    expect(mocks.update).toHaveBeenCalledWith('managed', { persona: 'Updated persona' });
    await clickText('projects.tabs.settings');
    await clickText('dshManage.edit');
    expect(document.querySelector<HTMLTextAreaElement>('textarea[aria-label="dshManage.persona"]')?.value).toBe('Updated persona');
    await clickText('common.cancel', document.querySelector('[role="dialog"]')!);
    await act(async () => container.querySelector<HTMLAnchorElement>('a[aria-label="common.back"]')!.click());
    await openSettings(container.querySelectorAll('article')[1]);
    await clickText('projects.tabs.persona');
    expect(container.querySelector('textarea')).toBeNull();
    expect(container.querySelector('a[href="/desktop?page=channels"]')).not.toBeNull();
  });
  it('opens the native model field when editing an existing DSH member and saves the selected route', async () => {
    await render(<RoleList />);
    await openSettings();
    await clickText('dshManage.edit');
    expect(select('dshManage.model').disabled).toBe(true);
    expect(select('dshManage.model').selectedOptions[0].textContent).toBe('dshManage.defaultRoute');
    await change(select('dshManage.provider'), 'relay');
    expect(select('dshManage.model').disabled).toBe(false);
    await change(select('dshManage.model'), 'native');
    await clickText('common.save');
    expect(mocks.update).toHaveBeenCalledWith('managed', expect.objectContaining({ model: { provider: 'relay', model: 'native' } }));
  });
  // #2846: the Codex model and effort probe (/dsh/cli-options) is retired; Codex runs with its own local
  // configuration, so the form offers no selectors that always fail and sends no cliConfig.
  it('adds Codex with its local configuration and no model or effort selectors', async () => {
    await render(<DSHAdd lang="en" onBack={() => {}} />);
    await change(document.querySelector<HTMLInputElement>('input[aria-label="dshManage.name"]')!, 'coder');
    await change(select('dshManage.type'), 'codex'); await flush();
    expect(document.querySelectorAll('select')).toHaveLength(1);
    expect(document.body.textContent).toContain('dshManage.cliHint');
    expect(document.querySelector('[role="alert"]')).toBeNull();
    await clickText('common.save');
    expect(mocks.create).toHaveBeenCalledWith({ name: 'coder', persona: '', cli: 'codex' });
  });
  it('keeps the saved Codex configuration when only the persona changes', async () => {
    mocks.members.mockResolvedValue({ members: [{ ...member('managed'), cli: 'codex', cliConfig: { model: 'saved-model', reasoningEffort: 'high' } }] });
    await render(<RoleList />);
    await openSettings();
    await clickText('dshManage.edit');
    await change(document.querySelector<HTMLTextAreaElement>('textarea[aria-label="dshManage.persona"]')!, 'Updated persona');
    await clickText('common.save');
    expect(mocks.update).toHaveBeenCalledWith('managed', { name: 'managed', persona: 'Updated persona', cli: 'codex' });
  });
  it('shows route and duplicate-name errors without closing the draft', async () => {
    mocks.routes.mockResolvedValue({ routes: [{ provider: 'broken', name: 'Broken', models: [], error: 'route failed' }] });
    mocks.create.mockRejectedValue(new Error('name conflict'));
    await render(<DSHAdd lang="en" onBack={() => {}} />);
    expect(document.body.textContent).toContain('route failed');
    const input = document.querySelector<HTMLInputElement>('input[aria-label="dshManage.name"]')!;
    await change(input, 'duplicate'); await clickText('common.save');
    expect(document.body.textContent).toContain('name conflict'); expect(input.value).toBe('duplicate');
  });
  it('keeps the settings draft through background refresh', async () => {
    await render(<RoleList />); await openSettings(); await clickText('dshManage.edit');
    const input = document.querySelector<HTMLInputElement>('input[aria-label="dshManage.name"]')!;
    await change(input, 'draft');
    await act(async () => window.dispatchEvent(new Event('cc:refresh')));
    expect(input.value).toBe('draft');
  });
  it('ignores an older role list response', async () => {
    await render(<RoleList />);
    let resolve!: (x: unknown) => void;
    mocks.roles.mockImplementationOnce(() => new Promise(r => { resolve = r; })).mockResolvedValueOnce({ roles: [role('latest')], dsh: { status: 'running' } });
    await act(async () => window.dispatchEvent(new Event('cc:refresh')));
    await act(async () => window.dispatchEvent(new Event('cc:refresh')));
    await act(async () => resolve({ roles: [role('stale')], dsh: { status: 'running' } }));
    expect(container.textContent).toContain('latest'); expect(container.textContent).not.toContain('stale');
  });
  it('pauses periodic refresh while hidden and refreshes when visible', async () => {
    vi.useFakeTimers(); await render(<RoleList />); const n = mocks.roles.mock.calls.length;
    Object.defineProperty(document, 'visibilityState', { configurable: true, value: 'hidden' });
    await act(async () => { vi.advanceTimersByTime(30000); }); expect(mocks.roles).toHaveBeenCalledTimes(n);
    Object.defineProperty(document, 'visibilityState', { configurable: true, value: 'visible' });
    await act(async () => document.dispatchEvent(new Event('visibilitychange'))); expect(mocks.roles).toHaveBeenCalledTimes(n + 1);
  });
  it('keeps the empty state during a background refresh and cleans up polling', async () => {
    vi.useFakeTimers(); mocks.roles.mockResolvedValue({ roles: [], dsh: { status: 'running' } }); mocks.members.mockResolvedValue({ members: [] });
    await render(<RoleList />); expect(container.textContent).toContain('暂无角色配置');
    mocks.roles.mockImplementationOnce(() => new Promise(() => {}));
    await act(async () => window.dispatchEvent(new Event('cc:refresh')));
    expect(container.textContent).toContain('暂无角色配置'); expect(container.querySelector('.animate-pulse')).toBeNull();
    act(() => root.unmount()); const n = mocks.roles.mock.calls.length;
    await act(async () => { vi.advanceTimersByTime(30000); }); expect(mocks.roles).toHaveBeenCalledTimes(n);
    root = undefined as unknown as Root;
  });
});
