import { useEffect, useState } from 'react';
import { useTranslation } from 'react-i18next';
import { Card, Switch } from '@/components/ui';
import { getAutostart, setAutostart, type AutostartState } from '@/api/autostart';

export default function AutostartSettingCard() {
  const { t } = useTranslation();
  const [state, setState] = useState<AutostartState | null>(null);
  const [busy, setBusy] = useState(false);
  const [err, setErr] = useState('');

  useEffect(() => {
    getAutostart().then(setState).catch((e) => setErr(e?.message || 'Error'));
  }, []);

  const self = state?.supervisor === 'self';
  const on = !!state?.enabled && self;

  const toggle = async () => {
    if (!self || busy) return;
    setBusy(true);
    setErr('');
    try {
      setState(await setAutostart(!on));
    } catch (e: any) {
      setErr(e?.message || 'Error');
    } finally {
      setBusy(false);
    }
  };

  let hint = t('autostart.hint');
  let badge = '';
  if (state?.supervisor === 'external') {
    badge = t('autostart.external');
    hint = t('autostart.externalHint', { label: state.label || '?' });
  } else if (state?.supervisor === 'none') {
    badge = t('autostart.none');
    hint = t('autostart.noneHint');
  }

  return (
    <Card>
      <div className="flex items-center justify-between max-w-lg" data-testid="autostart-setting">
        <div>
          <label className="text-sm font-medium text-gray-700 dark:text-gray-300">
            {t('autostart.title')}
            {badge && <span className="ml-2 text-[11px] font-normal px-1.5 py-0.5 rounded bg-gray-100 dark:bg-gray-800 text-gray-500">{badge}</span>}
          </label>
          <p className="text-[11px] text-gray-400 mt-0.5">{hint}</p>
          {err && <p className="text-[11px] text-red-500 mt-0.5">{t('autostart.error', { msg: err })}</p>}
        </div>
        <Switch
          on={on}
          busy={busy}
          disabled={!self}
          label={t('autostart.title')}
          testId="autostart-switch"
          onClick={toggle}
        />
      </div>
    </Card>
  );
}
