import { useEffect, useState } from 'react';

export const INTERACTION_EXIT_MS = 160;

export type PresenceState = 'open' | 'closing' | 'closed';

/**
 * Keeps a closing element mounted for the shared exit transition (--bh-dur-exit in
 * interaction-feedback.css). The open/closed flip is derived during render so an opening
 * element is already in the DOM in the same commit (focus effects measured against it keep
 * working); only the exit window is timed. exitMs = 0 skips the exit window entirely — for
 * navigation-driven closes, where the drawer must be gone before the jump proceeds.
 */
export function usePresence(open: boolean, exitMs = INTERACTION_EXIT_MS): { mounted: boolean; state: PresenceState } {
  const [state, setState] = useState<PresenceState>(open ? 'open' : 'closed');
  const [prevOpen, setPrevOpen] = useState(open);
  if (open !== prevOpen) {
    setPrevOpen(open);
    setState((current) => {
      if (open) return 'open';
      return current === 'open' && exitMs > 0 ? 'closing' : 'closed';
    });
  }

  useEffect(() => {
    if (state !== 'closing') return;
    const timer = window.setTimeout(() => { setState('closed'); }, exitMs);
    return () => { window.clearTimeout(timer); };
  }, [state, exitMs]);

  return { mounted: state !== 'closed', state };
}
