import { useEffect, useState } from 'react';
import { getSupportedCLIs, type SupportedCLI } from '@/api/wizard';

// The CLI list (names, order, install lines) is the bridge's own (core.SupportedCLIs); the channel page reads the
// same list. Pages here only ask for it, so no page keeps a second copy of the names.
let cached: Promise<SupportedCLI[]> | undefined;
export const loadSupportedCLIs = (): Promise<SupportedCLI[]> =>
  (cached ??= getSupportedCLIs().then((r) => r.supported ?? []).catch(() => { cached = undefined; return []; }));

export function useSupportedCLIs(): SupportedCLI[] {
  const [list, setList] = useState<SupportedCLI[]>([]);
  useEffect(() => { let on = true; loadSupportedCLIs().then((l) => { if (on) setList(l); }); return () => { on = false; }; }, []);
  return list;
}

/** Display name by agent type; falls back to the given text while the list is not here (or the type is unknown). */
export const cliDisplay = (list: SupportedCLI[], agentType: string, fallback: string): string =>
  list.find((c) => c.agent_type === agentType)?.display || fallback;
