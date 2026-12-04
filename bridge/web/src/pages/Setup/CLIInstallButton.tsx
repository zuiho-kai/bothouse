import { useEffect, useRef, useState } from 'react';
import { Loader2 } from 'lucide-react';
import { Button } from '@/components/ui';
import { getCLIInstall, installCLI } from '@/api/wizard';
import type { WizardTexts } from './texts';

const POLL_MS = 2000; // 来源：与频道页（dsh/collab）安装进度轮询同量级，装 npm 包要几十秒，2 秒一问够

/** 安装: runs the CLI's install line from the bridge's supported list (the channel page's 安装 runs the same line),
 * shows progress, and asks the page to look again when it ended. A failed install keeps the command to type. */
export default function CLIInstallButton({ agentType, T, onDone }: { agentType: string; T: WizardTexts; onDone: () => void }) {
  const [state, setState] = useState<'idle' | 'running' | 'failed'>('idle');
  const timer = useRef<ReturnType<typeof setInterval> | undefined>(undefined);
  useEffect(() => () => { clearInterval(timer.current); }, []);
  const poll = () => {
    clearInterval(timer.current);
    timer.current = setInterval(() => {
      getCLIInstall(agentType).then((r) => {
        if (r.state === 'running') return;
        clearInterval(timer.current);
        setState(r.state === 'failed' ? 'failed' : 'idle');
        onDone();
      }).catch(() => {});
    }, POLL_MS);
  };
  const start = () => {
    setState('running');
    installCLI(agentType).then((r) => { if (r.state === 'running') poll(); else { setState(r.state === 'failed' ? 'failed' : 'idle'); onDone(); } })
      .catch(() => setState('failed'));
  };
  return <>
    <Button size="sm" variant="secondary" disabled={state === 'running'} onClick={start} data-testid={`cli-install-${agentType}`}>
      {state === 'running' ? <><Loader2 size={12} className="animate-spin" />{T.prereqInstalling}</> : T.prereqInstallBtn}
    </Button>
    {state === 'failed' && <span className="text-xs text-red-500" role="alert">{T.prereqInstallFailed}</span>}
  </>;
}
