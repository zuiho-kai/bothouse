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
      disabled={busy}
      onClick={onClick}
      className={cn(
        'h-6 w-10 shrink-0 rounded-pill transition-colors duration-base ease-ui-standard disabled:opacity-50',
        on ? 'bg-accent' : 'bg-hairline-strong',
      )}
    >
      <span
        className={cn(
          'mx-1 block h-4 w-4 rounded-full bg-surface shadow-sm transition-transform duration-base ease-ui-out',
          on ? 'translate-x-4' : 'translate-x-0',
        )}
      />
    </button>
  );
}
