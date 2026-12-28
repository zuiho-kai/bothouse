import { useState } from 'react';
import { useTranslation } from 'react-i18next';
import { controlStage, type Room, type StageAction } from '@/api/livestreams';
import { Button } from '@/components/ui';

type Props = {
  name: string;
  stage: NonNullable<Room['stage']>;
  stale: boolean;
  reload: () => void;
};

export default function LivestreamStage({ name, stage, stale, reload }: Props) {
  const { t } = useTranslation();
  const [busy, setBusy] = useState<StageAction>();
  const [error, setError] = useState(false);
  const [copied, setCopied] = useState('');
  const { state, playing, player_url: url } = stage;

  async function run(action: StageAction) {
    setBusy(action);
    setError(false);
    try {
      await controlStage(name, action);
    } catch {
      setError(true);
    } finally {
      reload();
      setBusy(undefined);
    }
  }

  function button(action: StageAction, label: string, primary = false) {
    return <Button size="sm" variant={primary ? 'primary' : 'secondary'}
      disabled={!!busy || stale} loading={busy === action} onClick={() => run(action)}>
      {t('livestreams.stage.' + label)}
    </Button>;
  }

  return (
    <section className="space-y-3 rounded-control border border-hairline p-4">
      <div className="flex flex-wrap items-center justify-between gap-2">
        <h3 className="font-semibold text-ink">{t('livestreams.stage.title')}</h3>
        <span role="status" className="text-sm text-ink-soft">
          {t('livestreams.stage.' + (stale ? 'unknown' : state))}
          {playing && !stale && ' · ' + t('livestreams.stage.playing')}
        </span>
      </div>
      {stage.problem && <p className="text-sm text-red-600">{t('livestreams.stage.' + stage.problem)}</p>}
      {url && <div className="space-y-2 text-sm">
        <p className="text-ink-soft">{t('livestreams.stage.reconnect')}</p>
        <div className="flex flex-wrap items-center gap-2">
          <a href={url} target="_blank" rel="noreferrer" className="min-w-0 break-all text-accent-text underline">{url}</a>
          <Button size="sm" variant="secondary" onClick={async () => {
            try { await navigator.clipboard.writeText(url); setCopied(url); }
            catch { setCopied('failed'); }
          }}>{t('livestreams.stage.' + (copied === url ? 'copied' : copied === 'failed' ? 'select' : 'copy'))}</Button>
        </div>
      </div>}
      <div className="flex flex-wrap gap-2">
        {(state === 'stopped' || state === 'offline') && button('launch', state === 'offline' ? 'retry' : 'launch', true)}
        {playing ? button('pause', 'pause') : state === 'ready' && button('play', 'play', true)}
        {url && button('restart', 'restart')}
        {(url || state === 'launching') && button('stop', 'stop')}
      </div>
      {error && <p role="alert" className="text-sm text-red-600">{t('livestreams.stage.error')}</p>}
    </section>
  );
}
