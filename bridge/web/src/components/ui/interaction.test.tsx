import { act } from 'react';
import { createRoot } from 'react-dom/client';
import { afterEach, describe, expect, it, vi } from 'vitest';
// @ts-expect-error The project intentionally does not depend on Node type declarations.
import { readFileSync } from 'node:fs';
declare const process: { cwd: () => string };
import { Button } from './Button';
import { Modal } from './Modal';

(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const containers: HTMLDivElement[] = [];
const roots: ReturnType<typeof createRoot>[] = [];
afterEach(() => {
  act(() => roots.splice(0).forEach((root) => root.unmount()));
  containers.splice(0).forEach((container) => container.remove());
  document.querySelectorAll('[role="dialog"]').forEach((node) => node.remove());
  vi.useRealTimers();
});

function mount(node: React.ReactNode) {
  const container = document.createElement('div');
  document.body.append(container);
  containers.push(container);
  const root = createRoot(container);
  roots.push(root);
  return { container, root };
}

describe('shared interaction feedback layer', () => {
  it('defines control states, transitions and async feedback in one stylesheet', () => {
    const css = readFileSync(`${process.cwd()}/../../shared/interaction-feedback.css`, 'utf8');
    for (const marker of [
      '--bh-control-hover-overlay',
      '--bh-control-active-overlay',
      ':focus-visible',
      '[aria-disabled',
      '.bh-motion-popover',
      '.bh-motion-modal',
      '.bh-motion-sheet',
      '.bh-motion-collapse',
      '.bh-spinner',
      '.bh-feedback',
      'prefers-reduced-motion',
    ]) expect(css).toContain(marker);
  });

  it('is loaded by the bridge entry and scoped from the document body', () => {
    expect(readFileSync(`${process.cwd()}/src/main.tsx`, 'utf8')).toContain('shared/interaction-feedback.css');
    expect(readFileSync(`${process.cwd()}/index.html`, 'utf8')).toContain('bh-interaction-scope');
  });

  it('Button uses the shared spinner and exposes its busy state', async () => {
    const { container, root } = mount(<Button loading>Save</Button>);
    await act(async () => { root.render(<Button loading>Save</Button>); });
    const button = container.querySelector('button')!;
    expect(button.getAttribute('aria-busy')).toBe('true');
    expect(button.querySelector('.bh-spinner')).not.toBeNull();
  });

  it('Modal stays mounted in the closing state long enough for the shared exit transition', async () => {
    vi.useFakeTimers();
    const { root } = mount(<Modal open title="dialog" onClose={() => {}}>body</Modal>);
    await act(async () => { root.render(<Modal open title="dialog" onClose={() => {}}>body</Modal>); });
    expect(document.body.querySelector('[role="dialog"]')).not.toBeNull();
    await act(async () => { root.render(<Modal open={false} title="dialog" onClose={() => {}}>body</Modal>); });
    const closing = document.body.querySelector('[role="dialog"]');
    expect(closing).not.toBeNull();
    expect(closing?.getAttribute('data-state')).toBe('closing');
    await act(async () => { vi.advanceTimersByTime(170); });
    expect(document.body.querySelector('[role="dialog"]')).toBeNull();
  });
});
