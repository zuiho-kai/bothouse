import { Link, useSearchParams } from 'react-router-dom';
import { useTranslation } from 'react-i18next';

export function OpenChannels() {
  const { t } = useTranslation();
  const [params] = useSearchParams();
  const className = 'mt-3 inline-flex rounded-control bg-accent-wash px-3 py-1.5 text-sm font-medium text-accent-text hover:bg-accent/15 focus-visible:outline focus-visible:outline-2 focus-visible:outline-offset-2';
  const label = t('desktop.channels', '对话');
  if (params.get('embed') === 'desktop' && window.parent !== window) {
    return <button type="button" className={className} onClick={() => window.parent.postMessage({ type: 'bothouse:open-page', page: 'channels' }, window.location.origin)}>{label}</button>;
  }
  return <Link to="/chat" className={className}>{label}</Link>;
}
