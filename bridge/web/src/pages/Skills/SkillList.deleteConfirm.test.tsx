import { act } from 'react';
import { createRoot } from 'react-dom/client';
import { expect, it, vi } from 'vitest';
import i18n from '@/i18n';
import SkillList from './SkillList';

vi.mock('@/api/dsh', () => ({ listDSHMembers: async () => ({ members: [] }) }));
vi.mock('@/api/projects', async (importOriginal) => ({
  ...await importOriginal<typeof import('@/api/projects')>(),
  listProjects: async () => ({ projects: [] }),
}));
vi.mock('@/api/skills', () => ({
  listSkills: async () => ({
    projects: [{ project: 'demo', agent_type: 'codex', dirs: [], skills: [] }],
    managed_skills: [{ name: 'my-skill', version: 1 }],
    pending_skills: [],
  }),
}));

it('includes the skill name in the English delete confirmation', async () => {
  vi.stubGlobal('IS_REACT_ACT_ENVIRONMENT', true);
  const language = i18n.language;
  const confirm = vi.spyOn(window, 'confirm').mockReturnValue(false);
  const container = document.createElement('div');
  const root = createRoot(container);
  try {
    await i18n.changeLanguage('en');
    await act(async () => { root.render(<SkillList />); });
    const button = container.querySelector<HTMLButtonElement>('button[aria-label="Delete"]');
    expect(button).not.toBeNull();
    act(() => { button!.click(); });
    expect(confirm).toHaveBeenCalledWith('Delete my-skill?');
  } finally {
    act(() => { root.unmount(); });
    confirm.mockRestore();
    vi.unstubAllGlobals();
    await i18n.changeLanguage(language);
  }
});
