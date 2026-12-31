import { act } from 'react';
import { createRoot, type Root } from 'react-dom/client';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import { ProjectModelControl } from './ProjectModelControl';
import { useProjectModels } from '@/lib/useProjectModels';
import { readModelShortlist } from '@/lib/roleModelShortlist';

const mocks = vi.hoisted(() => ({ listModels: vi.fn(), setModel: vi.fn() }));

vi.mock('@/api/providers', () => ({ listModels: mocks.listModels, setModel: mocks.setModel }));
vi.mock('react-i18next', () => ({
  useTranslation: () => ({
    t: (key: string, fallback?: string, vars?: Record<string, unknown>) =>
      (fallback ?? key).replace(/\{\{(\w+)\}\}/g, (match, name: string) =>
        vars && name in vars ? String(vars[name]) : match),
    i18n: { language: 'zh', changeLanguage: vi.fn() },
  }),
}));

(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

let backend: { models: string[]; current: string };
let onSaved: ReturnType<typeof vi.fn>;
let root: Root | undefined;
let container: HTMLDivElement | undefined;

function Harness({ project = 'coder' }: { project?: string }) {
  const controller = useProjectModels(project);
  return <ProjectModelControl controller={controller} roleName="开发角色" sessionModel="gpt-4.1-mini" onSaved={onSaved} />;
}

beforeEach(() => {
  vi.clearAllMocks();
  localStorage.clear();
  backend = { models: ['gpt-4.1-mini', 'gpt-4.1', 'gpt-4.1-pro'], current: 'gpt-4.1-mini' };
  mocks.listModels.mockImplementation(async () => ({ models: [...backend.models], current: backend.current }));
  mocks.setModel.mockImplementation(async (_project: string, model: string) => {
    backend.current = model;
    return { model, message: 'model updated' };
  });
  onSaved = vi.fn();
});

afterEach(() => {
  act(() => root?.unmount());
  container?.remove();
  root = undefined;
  container = undefined;
  vi.restoreAllMocks();
  document.body.innerHTML = '';
});

const mount = async (project = 'coder') => {
  container = document.createElement('div');
  document.body.append(container);
  root = createRoot(container);
  await act(async () => root!.render(<Harness project={project} />));
  await act(async () => {});
};

const button = (text: string, within: ParentNode = container!) =>
  [...within.querySelectorAll<HTMLButtonElement>('button')].find(el => el.textContent?.trim() === text);
const checkbox = (model: string) =>
  container!.querySelector<HTMLInputElement>(`input[type="checkbox"][aria-label="候选模型 ${model}"]`)!;
const radio = (model: string) =>
  container!.querySelector<HTMLInputElement>(`input[type="radio"][aria-label="设默认 ${model}"]`)!;
const visibleModels = () =>
  [...container!.querySelectorAll<HTMLElement>('[data-model]')].map(row => row.dataset.model);

const click = async (element: Element | null | undefined) => {
  expect(element).toBeTruthy();
  await act(async () => { (element as HTMLElement).click(); });
};

describe('project model shortlist', () => {
  it('saves candidates per role locally without changing the default or calling setModel', async () => {
    await mount();
    expect(mocks.listModels).toHaveBeenCalledWith('coder');
    expect([...container!.querySelectorAll<HTMLInputElement>('input[type="checkbox"]')].every(c => c.checked)).toBe(true);
    expect(button('保存候选')?.disabled).toBe(true);

    await click(checkbox('gpt-4.1'));
    expect(button('保存候选')?.disabled).toBe(false);
    await click(button('保存候选'));

    expect(mocks.setModel).not.toHaveBeenCalled();
    expect(mocks.listModels).toHaveBeenCalledTimes(1);
    expect(onSaved).not.toHaveBeenCalled();
    expect(readModelShortlist('coder')).toEqual(['gpt-4.1-mini', 'gpt-4.1-pro']);
    expect(container!.textContent).toContain('已保存本机候选，默认模型未变');

    await click(button('我的候选'));
    expect(visibleModels()).toEqual(['gpt-4.1-mini', 'gpt-4.1-pro']);
    await click(button('我的候选'));
    expect(visibleModels()).toEqual(backend.models);

    act(() => root!.unmount());
    container!.remove();
    root = undefined;
    container = undefined;
    await mount();
    expect(checkbox('gpt-4.1').checked).toBe(false);
    expect(checkbox('gpt-4.1-pro').checked).toBe(true);

    act(() => root!.unmount());
    container!.remove();
    root = undefined;
    container = undefined;
    await mount('writer');
    expect([...container!.querySelectorAll<HTMLInputElement>('input[type="checkbox"]')].every(c => c.checked)).toBe(true);
    expect(readModelShortlist('writer')).toBeNull();
  });

  it('will not uncheck the chosen default until another default is selected', async () => {
    await mount();
    expect(checkbox('gpt-4.1-mini').checked).toBe(true);
    expect(radio('gpt-4.1-mini').checked).toBe(true);

    await click(checkbox('gpt-4.1-mini'));
    expect(checkbox('gpt-4.1-mini').checked).toBe(true);
    expect(container!.textContent).toContain('请先选择另一个默认模型');
    expect(button('保存候选')?.disabled).toBe(true);

    await click(radio('gpt-4.1'));
    await click(checkbox('gpt-4.1-mini'));
    expect(checkbox('gpt-4.1-mini').checked).toBe(false);
    expect(button('保存并更换默认')?.disabled).toBe(false);
  });

  it('confirms the exact swap, posts once, and verifies it with a fresh read', async () => {
    await mount();
    await click(radio('gpt-4.1'));
    await click(button('保存并更换默认'));

    expect(mocks.setModel).not.toHaveBeenCalled();
    expect(mocks.listModels).toHaveBeenCalledTimes(2);
    const dialog = container!.querySelector<HTMLElement>('[role="alertdialog"]')!;
    expect(dialog).toBeTruthy();
    expect(dialog.textContent).toContain('开发角色');
    expect(dialog.textContent).toContain('gpt-4.1-mini');
    expect(dialog.textContent).toContain('gpt-4.1');
    expect(button('保存并更换默认')).toBeUndefined();

    const confirm = button('确认更换', dialog)!;
    await act(async () => { confirm.click(); confirm.click(); });
    expect(mocks.setModel).toHaveBeenCalledTimes(1);
    expect(mocks.setModel).toHaveBeenCalledWith('coder', 'gpt-4.1');
    expect(mocks.listModels.mock.calls.length).toBeGreaterThanOrEqual(4);
    expect(container!.textContent).toContain('已从 Bothouse 读回并确认新默认');
    expect(onSaved).toHaveBeenCalledTimes(1);
    expect(container!.textContent).toContain('当前默认');
    expect(container!.textContent).toContain('gpt-4.1-mini');
    expect(button('保存候选')?.disabled).toBe(true);
  });

  it('cancel keeps the draft and sends no POST; saving again applies the reviewed change', async () => {
    await mount();
    await click(radio('gpt-4.1'));
    await click(button('保存并更换默认'));
    expect(container!.querySelector('[role="alertdialog"]')).not.toBeNull();

    await click(button('取消'));
    expect(container!.querySelector('[role="alertdialog"]')).toBeNull();
    expect(mocks.setModel).not.toHaveBeenCalled();
    expect(radio('gpt-4.1').checked).toBe(true);
    expect(button('保存并更换默认')?.disabled).toBe(false);
    expect(container!.textContent).toContain('已取消更换，仍保留草稿');

    await click(button('保存并更换默认'));
    await click(button('确认更换'));
    expect(mocks.setModel).toHaveBeenCalledWith('coder', 'gpt-4.1');
    expect(mocks.setModel).toHaveBeenCalledTimes(1);
  });

  it('stops before confirmation when the catalog or default changed', async () => {
    await mount();
    await click(radio('gpt-4.1'));
    backend.current = 'gpt-4.1-pro';

    await click(button('保存并更换默认'));
    expect(mocks.setModel).not.toHaveBeenCalled();
    expect(container!.querySelector('[role="alertdialog"]')).toBeNull();
    expect(container!.textContent).toContain('候选模型或默认值已变化');
    expect(radio('gpt-4.1-pro').checked).toBe(true);
  });

  it('stops on confirmation when the default changed after the review started', async () => {
    await mount();
    await click(radio('gpt-4.1'));
    await click(button('保存并更换默认'));
    expect(container!.querySelector('[role="alertdialog"]')).not.toBeNull();
    backend.current = 'gpt-4.1-pro';

    await click(button('确认更换'));
    expect(mocks.setModel).not.toHaveBeenCalled();
    expect(container!.querySelector('[role="alertdialog"]')).toBeNull();
    expect(container!.textContent).toContain('候选模型或默认值已变化');
    expect(radio('gpt-4.1-pro').checked).toBe(true);
  });

  it('reports an unconfirmed write when the read-back disagrees and never retries by itself', async () => {
    await mount();
    await click(radio('gpt-4.1'));
    await click(button('保存并更换默认'));
    mocks.setModel.mockImplementation(async (_project: string, model: string) => ({ model, message: 'model updated' }));

    await click(button('确认更换'));
    expect(mocks.setModel).toHaveBeenCalledTimes(1);
    expect(container!.textContent).toContain('未能确认默认模型是否已更改');
    expect(container!.textContent).not.toContain('已从 Bothouse 读回并确认新默认');
    expect(onSaved).not.toHaveBeenCalled();
    expect(readModelShortlist('coder')).toBeNull();

    await act(async () => { await Promise.resolve(); });
    expect(mocks.setModel).toHaveBeenCalledTimes(1);

    await click(button('重新读取模型'));
    expect(radio('gpt-4.1-mini').checked).toBe(true);
    expect(container!.textContent).not.toContain('未能确认默认模型是否已更改');
  });

  it('reports a local-storage failure instead of claiming the candidates were saved', async () => {
    await mount();
    await click(checkbox('gpt-4.1'));
    vi.spyOn(Storage.prototype, 'setItem').mockImplementation(() => { throw new Error('quota exceeded'); });

    await click(button('保存候选'));
    expect(mocks.setModel).not.toHaveBeenCalled();
    expect(container!.textContent).toContain('无法保存本机候选');
    expect(container!.textContent).not.toContain('已保存本机候选');
    expect(readModelShortlist('coder')).toBeNull();
  });

  it('keeps the draft after a local-save failure that follows a confirmed default change', async () => {
    await mount();
    await click(checkbox('gpt-4.1-pro'));
    await click(radio('gpt-4.1'));
    await click(button('保存并更换默认'));
    const spy = vi.spyOn(Storage.prototype, 'setItem').mockImplementationOnce(() => { throw new Error('quota exceeded'); });

    await click(button('确认更换'));
    expect(mocks.setModel).toHaveBeenCalledTimes(1);
    expect(onSaved).toHaveBeenCalledTimes(1);
    expect(container!.textContent).toContain('Bothouse 已确认新默认，但本机候选未能保存');
    expect(container!.textContent).not.toContain('已从 Bothouse 读回并确认新默认');
    expect(readModelShortlist('coder')).toBeNull();
    expect(button('保存候选')?.disabled).toBe(false);

    spy.mockRestore();
    await click(button('保存候选'));
    expect(mocks.setModel).toHaveBeenCalledTimes(1);
    expect(readModelShortlist('coder')).toEqual(['gpt-4.1-mini', 'gpt-4.1']);
    expect(container!.textContent).toContain('已保存本机候选，默认模型未变');
  });

  it('requires an explicit default when the current default is no longer advertised', async () => {
    backend = { models: ['gpt-4.1', 'gpt-4.1-pro'], current: 'retired-model' };
    await mount();
    expect(container!.textContent).toContain('当前默认不在 Agent 返回的清单中');
    expect(radio('gpt-4.1').checked).toBe(false);
    expect(button('保存候选')?.disabled).toBe(true);

    await click(radio('gpt-4.1'));
    expect(button('保存并更换默认')?.disabled).toBe(false);
    await click(button('保存并更换默认'));
    await click(button('确认更换'));
    expect(mocks.setModel).toHaveBeenCalledWith('coder', 'gpt-4.1');
    expect(container!.textContent).toContain('已从 Bothouse 读回并确认新默认');
  });

  it('shows an empty list and recovers after reloading models', async () => {
    backend = { models: [], current: '' };
    await mount();
    expect(container!.textContent).toContain('projects.modelListEmpty');

    backend = { models: ['gpt-4.1'], current: 'gpt-4.1' };
    await click(button('重新读取模型'));
    expect(radio('gpt-4.1').checked).toBe(true);
    expect(container!.textContent).not.toContain('projects.modelListEmpty');
  });

  it('asks the server for a fresh catalog, shows progress and reports the reloaded count', async () => {
    await mount();
    expect(mocks.listModels).toHaveBeenCalledWith('coder');
    let finish!: (result: { models: string[]; current: string }) => void;
    mocks.listModels.mockImplementationOnce((_project: string, options?: { refresh?: boolean }) => {
      expect(options).toEqual({ refresh: true });
      return new Promise(resolve => { finish = resolve; });
    });

    await click(button('重新读取模型'));
    expect(button('正在重新读取…')?.disabled).toBe(true);
    expect(container!.textContent).toContain('正在重新读取…');
    // The picker stays usable-looking while the fresh handshake runs; it is not emptied first.
    expect(visibleModels()).toEqual(backend.models);

    await act(async () => finish({ models: ['gpt-4.1-mini', 'gpt-4.1', 'gpt-4.1-pro', 'gpt-new'], current: 'gpt-4.1-mini' }));
    await act(async () => {});
    expect(checkbox('gpt-new').checked).toBe(true);
    expect(container!.textContent).toContain('已从引擎重新读取模型（共 4 个）');
    expect(button('重新读取模型')?.disabled).toBe(false);
  });

  it('reports a failed refresh and keeps showing the previous list', async () => {
    await mount();
    mocks.listModels.mockRejectedValueOnce(new Error('handshake timed out'));

    await click(button('重新读取模型'));
    await act(async () => {});
    expect(container!.textContent).toContain('重新读取模型失败：handshake timed out');
    expect(visibleModels()).toEqual(backend.models);
    expect(button('重新读取模型')?.disabled).toBe(false);
  });

  it('ignores a late model-list response after switching roles', async () => {
    let finishCoder!: (result: { models: string[]; current: string }) => void;
    mocks.listModels.mockImplementation((name: string) => name === 'coder'
      ? new Promise(resolve => { finishCoder = resolve; })
      : Promise.resolve({ models: ['writer-model'], current: 'writer-model' }));
    container = document.createElement('div');
    document.body.append(container);
    root = createRoot(container);
    await act(async () => root!.render(<Harness project="coder" />));
    await act(async () => root!.render(<Harness project="writer" />));
    await act(async () => {});
    expect(radio('writer-model').checked).toBe(true);

    await act(async () => finishCoder({ models: ['coder-model'], current: 'coder-model' }));
    expect(radio('writer-model').checked).toBe(true);
    expect(container.querySelector('[data-model="coder-model"]')).toBeNull();
    expect(container.textContent).toContain('writer-model');
    expect(container.textContent).not.toContain('coder-model');
  });
});
