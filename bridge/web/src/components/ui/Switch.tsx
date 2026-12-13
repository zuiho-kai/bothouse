import { cn } from '@/lib/utils';

export function Switch({
  on,
  busy = false,
  disabled = false,
  size = 'md',
  label,
  testId,
  onClick,
}: {
  on: boolean;
  busy?: boolean;
  disabled?: boolean;
  size?: 'sm' | 'md';
  label: string;
  testId?: string;
  onClick: () => void;
}) {
  const isSm = size === 'sm';
  return (
    <button
      type="button"
      role="switch"
      data-testid={testId}
      aria-checked={on}
      aria-label={label}
      aria-busy={busy || undefined}
      disabled={disabled || busy}
      onClick={onClick}
      className={cn(
        '[--bh-active-transform:scale(0.94)] shrink-0 rounded-pill transition-[background-color,transform] duration-base ease-ui-out active:scale-95 motion-reduce:active:scale-100 disabled:opacity-50',
        isSm ? 'h-5 w-9' : 'h-6 w-10',
        on ? 'bg-accent' : 'bg-hairline-strong',
      )}
    >
      <span
        className={cn(
          'block rounded-full bg-surface shadow-sm transition-transform duration-base [transition-timing-function:cubic-bezier(0.34,1.56,0.64,1)] motion-reduce:[transition-timing-function:ease]',
          isSm ? 'mx-[3px] h-3.5 w-3.5' : 'mx-1 h-4 w-4',
          on ? (isSm ? 'translate-x-[16px]' : 'translate-x-4') : 'translate-x-0',
        )}
      />
    </button>
  );
}
