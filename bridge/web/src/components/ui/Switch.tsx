import { cn } from '@/lib/utils';

export function Switch({
  on,
  busy = false,
  label,
  testId,
  onClick,
}: {
  on: boolean;
  busy?: boolean;
  label: string;
  testId?: string;
  onClick: () => void;
}) {
  return (
    <button
      type="button"
      role="switch"
      data-testid={testId}
      aria-checked={on}
      aria-label={label}
      aria-busy={busy || undefined}
      disabled={busy}
      onClick={onClick}
      className={cn(
        '[--bh-active-transform:scale(0.94)] h-6 w-10 shrink-0 rounded-pill transition-[background-color,transform] duration-base ease-ui-out active:scale-95 motion-reduce:active:scale-100 disabled:opacity-50',
        on ? 'bg-accent' : 'bg-hairline-strong',
      )}
    >
      <span
        className={cn(
          'mx-1 block h-4 w-4 rounded-full bg-surface shadow-sm transition-transform duration-base [transition-timing-function:cubic-bezier(0.34,1.56,0.64,1)] motion-reduce:[transition-timing-function:ease]',
          on ? 'translate-x-4' : 'translate-x-0',
        )}
      />
    </button>
  );
}
