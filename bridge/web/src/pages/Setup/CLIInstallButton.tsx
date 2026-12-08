import { useEffect, useRef, useState } from 'react';
import { Loader2 } from 'lucide-react';
import { Button } from '@/components/ui';
import { getCLIInstall, installCLI, type CLIInstallState } from '@/api/wizard';
import type { WizardTexts } from './texts';

const POLL_MS = 2000; // 来源：与频道页（dsh/collab）安装进度轮询同量级，装 npm 包要几十秒，2 秒一问够

/** 安装: runs the CLI's install line from the bridge's supported list (the channel page's 安装 runs the same line),
 * shows progress, and asks the page to look again when it ended. A failed install says why and shows the command to type. */
export default function CLIInstallButton({ agentType, T, onDone }: { agentType: string; T: WizardTexts; onDone: () => void }) {
  const [job, setJob] = useState<CLIInstallState>({ state: 'idle' });
  const timer = useRef<ReturnType<typeof setInterval> | undefined>(undefined);
  useEffect(() => () => { clearInterval(timer.current); }, []);
  const settle = (r: CLIInstallState) => { setJob(r); if (r.state !== 'running') { clearInterval(timer.current); onDone(); } };
  const poll = () => {
    clearInterval(timer.current);
    timer.current = setInterval(() => { getCLIInstall(agentType).then(settle).catch(() => {}); }, POLL_MS);
  };
  const start = () => {
    setJob({ state: 'running' });
    installCLI(agentType).then((r) => { if (r.state === 'running') { setJob(r); poll(); } else settle(r); })
      .catch((e) => setJob({ state: 'failed', error: e instanceof Error ? e.message : String(e) }));
  };
  const running = job.state === 'running';
  return <>
    <Button size="sm" variant="secondary" className="ml-auto h-6" disabled={running} onClick={start} data-testid={`cli-install-${agentType}`}>
      {running ? <><Loader2 size={12} className="animate-spin" />{T.prereqInstalling}{job.elapsed_s ? ` ${job.elapsed_s}s` : ''}</> : T.prereqInstallBtn}
    </Button>
    {running && job.line && <span className="text-xs text-gray-500 truncate max-w-xs" data-testid={`cli-install-line-${agentType}`}>{job.line}</span>}
    {job.state === 'failed' && <span className="text-xs text-red-500" role="alert">{T.prereqInstallFailed}{job.error && <> {job.error}</>}{job.typed && <> <code>{job.typed}</code></>}</span>}
  </>;
}
