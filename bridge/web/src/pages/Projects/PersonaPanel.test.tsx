import { act } from 'react';
import { createRoot, type Root } from 'react-dom/client';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { ApiError } from '@/api/client';
import { getProjectPersona, saveProjectPersona } from '@/api/wizard';
import PersonaPanel from './PersonaPanel';

vi.mock('react-i18next', () => ({ useTranslation: () => ({ i18n: { language: 'zh' } }) }));
vi.mock('@/api/wizard', () => ({
  getProjectPersona: vi.fn(), saveProjectPersona: vi.fn(),
  getPersonas: vi.fn().mockResolvedValue({ presets: [] }),
}));

(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
let el: HTMLDivElement;
let root: Root;
beforeEach(() => {
  el = document.createElement('div');
  root = createRoot(el);
  vi.clearAllMocks();
});
afterEach(async () => { await act(() => root.unmount()); });

it('explains an unsupported instruction file without offering editing controls', async () => {
  vi.mocked(getProjectPersona).mockRejectedValue(new ApiError('this agent has no instruction file', 400));
  await act(async () => root.render(<PersonaPanel project="harbor" />));
  expect(el.textContent).toContain('当前引擎未向面板提供可编辑的人设文件');
  expect(el.querySelector('textarea, button')).toBeNull();
  expect(el.textContent).not.toContain('下一轮对话生效');
});

it('keeps unrelated read errors distinct and preserves the original explanation', async () => {
  vi.mocked(getProjectPersona).mockRejectedValue(new ApiError('temporary read error', 500));
  await act(async () => root.render(<PersonaPanel project="harbor" />));
  expect(el.textContent).toContain('temporary read error');
  expect(el.querySelector('[data-testid="persona-save"]')).toBeNull();
});

it('allows saving an empty file when the project exposes its path', async () => {
  vi.mocked(getProjectPersona).mockResolvedValue({ path: '/project/persona.md', content: '', exists: false });
  vi.mocked(saveProjectPersona).mockResolvedValue({ path: '/project/persona.md', saved: true });
  await act(async () => root.render(<PersonaPanel project="supported" />));
  expect(el.querySelector('textarea')).not.toBeNull();
  await act(async () => el.querySelector<HTMLButtonElement>('[data-testid="persona-save"]')!.click());
  expect(saveProjectPersona).toHaveBeenCalledWith('supported', '');
});
