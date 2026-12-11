import { useState, useEffect, useRef } from 'react';
import { withBase } from '@/lib/basePath';
import { useNavigate, useSearchParams } from 'react-router-dom';
import { useTranslation } from 'react-i18next';
import { Zap, AlertCircle, Languages } from 'lucide-react';
import { useAuthStore } from '@/store/auth';
import { useThemeStore, NEXT_THEME } from '@/store/theme';
import { THEME_ICONS } from '@/components/Theme/themeIcons';
import { api } from '@/api/client';
import { Button, Input } from '@/components/ui';
import { getStatus, getVersion } from '@/api/status';
import { initialServerUrl } from '@/lib/serverUrl';
import { sameSitePath, dshHandoffUrl } from '@/lib/nextPath';

const languages = [
  { code: 'en', label: 'EN' },
  { code: 'zh', label: '中' },
  { code: 'zh-TW', label: '繁' },
  { code: 'ja', label: '日' },
  { code: 'ko', label: '한' },
  { code: 'es', label: 'ES' },
  { code: 'ru', label: 'RU' },
];

export default function Login() {
  const { t, i18n } = useTranslation();
  const navigate = useNavigate();
  const [searchParams] = useSearchParams();
  const loginStore = useAuthStore((s) => s.login);
  const { theme, setTheme } = useThemeStore();
  const [token, setToken] = useState('');
  const [serverUrl, setServerUrl] = useState(initialServerUrl);
  const [error, setError] = useState('');
  const [loading, setLoading] = useState(false);
  const [version, setVersion] = useState('');
  const autoLoginAttempted = useRef(false);

  useEffect(() => {
    let active = true;
    getVersion().then(({ version }) => {
      if (active) setVersion(version);
    }).catch(() => { /* Older servers may not expose a public version. */ });
    return () => { active = false; };
  }, []);

  useEffect(() => {
    if (autoLoginAttempted.current) return;
    const qToken = searchParams.get('token');
    if (!qToken) return;
    autoLoginAttempted.current = true;

    (async () => {
      setLoading(true);
      try {
        api.setToken(qToken);
        await getStatus();
        loginStore(qToken);
        // App's /login route sends an authenticated user on to ?next= (AfterLogin).
      } catch {
        setToken(qToken);
        setError(t('login.invalidToken'));
        api.setToken('');
      } finally {
        setLoading(false);
      }
    })();
  }, [searchParams, loginStore, navigate, t]);

  const handleSubmit = async (e: React.FormEvent) => {
    e.preventDefault();
    if (!token.trim()) return;
    setLoading(true);
    setError('');
    try {
      api.setToken(token.trim());
      await getStatus();
      loginStore(token.trim(), serverUrl.trim());
      // Same target the /login route picks for a token link: `next` when it is a same-site path.
      const handoff = dshHandoffUrl(searchParams.get('next'), token.trim());
      if (handoff) window.location.assign(handoff);
      else navigate(sameSitePath(searchParams.get('next')));
    } catch {
      setError(t('login.invalidToken'));
      api.setToken('');
    } finally {
      setLoading(false);
    }
  };

  const ThemeIcon = THEME_ICONS[theme];

  return (
    <div className="min-h-screen flex items-center justify-center bg-gradient-to-b from-gray-100 to-white yellow:from-cream-100 yellow:to-cream-50 dark:from-gray-950 dark:to-gray-900 p-4">
      {/* Top right controls */}
      <div className="fixed top-4 right-4 flex items-center gap-2">
        <div className="flex bg-white/80 dark:bg-gray-800/80 backdrop-blur rounded-lg border border-gray-200 dark:border-gray-700 overflow-hidden">
          {languages.map(l => (
            <button
              key={l.code}
              onClick={() => { i18n.changeLanguage(l.code); localStorage.setItem('cc_lang', l.code); }}
              className={`px-2.5 py-1.5 text-xs font-medium transition-colors ${
                i18n.language === l.code
                  ? 'bg-accent/20 text-accent'
                  : 'text-gray-500 dark:text-gray-400 hover:text-gray-700 dark:hover:text-gray-200'
              }`}
            >
              {l.label}
            </button>
          ))}
        </div>
        <button
          onClick={() => setTheme(NEXT_THEME[theme])}
          aria-label={t('theme.toggle')} title={t(`theme.${theme}`)}
          className="p-2 rounded-lg bg-white/80 dark:bg-gray-800/80 backdrop-blur border border-gray-200 dark:border-gray-700 text-gray-500 dark:text-gray-400 hover:text-gray-700 dark:hover:text-gray-200 transition-colors"
        >
          <ThemeIcon size={16} />
        </button>
      </div>

      <div className="w-full max-w-md animate-fade-in">
        <div className="bg-white/90 dark:bg-[rgba(15,15,20,0.9)] backdrop-blur-xl border border-gray-200/50 dark:border-gray-800 rounded-2xl shadow-2xl shadow-black/10 dark:shadow-black/40 p-8">
          {/* Logo */}
          <div className="flex justify-center mb-6">
            <img src={withBase('/favicon.svg')} alt="bothouse" className="w-14 h-14 rounded-2xl shadow-lg" />
          </div>
          
          <h1 className="text-2xl font-bold text-center text-gray-900 dark:text-white mb-1">{t('login.title')}</h1>
          <p className="text-sm text-center text-gray-500 dark:text-gray-400 mb-8">{t('login.subtitle')}</p>

          {error && (
            <div className="bh-feedback mb-4 flex items-center gap-2 rounded-lg border border-red-200 bg-red-50 px-4 py-3 dark:border-red-800/50 dark:bg-red-900/20" data-tone="error" role="alert">
              <AlertCircle size={16} className="flex-none" aria-hidden />
              {error}
            </div>
          )}

          <form onSubmit={handleSubmit} className="space-y-4">
            <Input
              label={t('login.token')}
              type="password"
              value={token}
              onChange={(e) => setToken(e.target.value)}
              placeholder="mgmt-secret-xxx"
              disabled={loading}
              autoFocus
            />
            <Input
              label={<>{t('login.serverUrl')} <span className="font-normal text-ink-mute">({t('common.optional')})</span></>}
              type="text"
              value={serverUrl}
              onChange={(e) => setServerUrl(e.target.value)}
              placeholder={window.location.origin}
              disabled={loading}
            />
            <Button type="submit" size="lg" loading={loading} disabled={!token.trim()} className="w-full">
              {!loading && <Zap size={16} />}
              {t('login.connect')}
            </Button>
          </form>
          {version && (
            <p className="mt-6 text-xs text-center text-gray-400 dark:text-gray-500" data-testid="login-version">
              bothouse {version}
            </p>
          )}
        </div>
      </div>
    </div>
  );
}
