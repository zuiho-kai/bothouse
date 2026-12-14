import { afterEach, describe, expect, it, vi } from 'vitest';
import { act } from 'react';
import { createRoot } from 'react-dom/client';
import CLIInstallButton from './CLIInstallButton';
import { wizardTexts } from './texts';

// #2353: the 安装 button shows the bridge's progress line and, when it failed, why and the command to type.
const api = vi.hoisted(() => ({ start: { state: 'running' } as Record<string, unknown>, polls: [] as Record<string, unknown>[] }));
vi.mock('@/api/wizard', () => ({ installCLI: async () => api.start, getCLIInstall: async () => api.polls.shift() ?? { state: 'running' } }));
(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
const T = wizardTexts('zh');
let container: HTMLDivElement; let root: ReturnType<typeof createRoot>;
afterEach(() => { act(() => root.unmount()); container.remove(); vi.useRealTimers(); });

describe('CLIInstallButton', () => {
  it('shows seconds and the newest line while running, then the reason and the typed command on failure', async () => {
    vi.useFakeTimers();
    api.start = { state: 'running', elapsed_s: 0 };
    api.polls = [{ state: 'running', elapsed_s: 4, line: 'npm http fetch GET 200 x' }, { state: 'failed', error: 'npm error code EACCES', typed: 'npm i -g @openai/codex' }];
    const done = vi.fn();
    container = document.createElement('div'); document.body.append(container); root = createRoot(container);
    await act(async () => root.render(<CLIInstallButton agentType="codex" T={T} onDone={done} />));
    await act(async () => container.querySelector<HTMLButtonElement>('[data-testid="cli-install-codex"]')!.click());
    await act(async () => { await vi.advanceTimersByTimeAsync(2100); });
    expect(container.textContent).toContain('4s');
    expect(container.querySelector('[data-testid="cli-install-line-codex"]')?.textContent).toBe('npm http fetch GET 200 x');
    expect(done).not.toHaveBeenCalled();
    await act(async () => { await vi.advanceTimersByTimeAsync(2100); });
    const alert = container.querySelector('[role="alert"]')!.textContent!;
    expect(alert).toContain('EACCES');
    expect(alert).toContain('npm i -g @openai/codex');
    expect(done).toHaveBeenCalledTimes(1);
  });
});
