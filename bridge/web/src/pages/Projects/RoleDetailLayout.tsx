import type { ElementType, ReactNode } from 'react';
import { ArrowLeft } from 'lucide-react';
import { useTranslation } from 'react-i18next';
import { Link } from 'react-router-dom';
import { cn } from '@/lib/utils';

export function RoleDetailLayout<T extends string>({ backTo, title, avatar, tabs, tab, onTab, children }: {
  backTo: string;
  title: string;
  avatar?: ReactNode;
  tabs: { key: T; icon: ElementType }[];
  tab: T;
  onTab: (tab: T) => void;
  children: ReactNode;
}) {
  const { t } = useTranslation();

  return <div className="space-y-6 animate-fade-in">
    <div className="flex items-center gap-3">
      <Link to={backTo} aria-label={t('common.back')} className="rounded-lg p-2 text-ink-mute hover:bg-surface-sunken">
        <ArrowLeft size={18} />
      </Link>
      {avatar}
      <h2 className="text-xl font-bold text-ink">{title}</h2>
    </div>
    <div className="flex flex-wrap gap-2">
      {tabs.map(({ key, icon: Icon }) => (
        <button key={key} type="button" onClick={() => onTab(key)} aria-pressed={tab === key}
          className={cn('flex items-center gap-2 rounded-lg px-4 py-2 text-sm font-medium',
            tab === key ? 'bg-gray-900 text-white dark:bg-gray-700' : 'bg-surface-sunken text-ink-soft hover:text-ink')}>
          <Icon size={16} />
          {key === 'providers' ? t('providers.model') : t(`projects.tabs.${key}`)}
        </button>
      ))}
    </div>
    {children}
  </div>;
}
