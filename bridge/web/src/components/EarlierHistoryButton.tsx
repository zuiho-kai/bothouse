import { useTranslation } from 'react-i18next';
import { Button } from '@/components/ui';

export function EarlierHistoryButton({ status, load }: { status: 'idle' | 'loading' | 'error'; load: () => void }) {
  const { t } = useTranslation();
  return (
    <div className="flex justify-center">
      <Button type="button" variant="secondary" size="sm" loading={status === 'loading'} onClick={load}>
        {status === 'error' ? t('sessions.retryEarlier') : t('sessions.loadEarlier')}
      </Button>
    </div>
  );
}
