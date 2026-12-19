import { useEffect, useState } from 'react';
import { getStatus } from '@/api/status';
import { buildInfoTitle, cn, versionTag } from '@/lib/utils';
import type { SystemStatus } from '@/api/status';

const link = cn(
  'rounded transition-colors duration-base ease-ui-out hover:text-accent-text',
  'focus-visible:outline-none focus-visible:ring-2 focus-visible:ring-accent-text focus-visible:ring-offset-2 focus-visible:ring-offset-canvas',
);

export default function Footer() {
  const [status, setStatus] = useState<Pick<SystemStatus, 'version' | 'commit' | 'build_time'> | null>(null);
  const version = status?.version || '';

  useEffect(() => {
    getStatus().then(setStatus).catch(() => {});
  }, []);

  const year = new Date().getFullYear();

  return (
    <footer className="mt-4 shrink-0 select-none pb-1 pt-3 text-center text-xs text-ink-mute">
      <span>© {year} bothouse</span>
      {version && <span className="mx-1.5 opacity-60">·</span>}
      {version && <span className="tabular-nums" title={buildInfoTitle(status?.commit, status?.build_time)}>{versionTag(version, status?.commit)}</span>}
      <span className="mx-1.5 opacity-60">·</span>
      <a
        href="https://github.com/zuiho-kai/bothouse"
        target="_blank"
        rel="noopener noreferrer"
        className={link}
      >
        GitHub
      </a>
      <span className="mx-1.5 opacity-60">·</span>
      {/* 项目署名 */}
      <a
        href="https://github.com/zuiho-kai/bothouse"
        target="_blank"
        rel="noopener noreferrer"
        className={link}
      >
        Built on bothouse
      </a>
    </footer>
  );
}
