import i18n from 'i18next';
import { initReactI18next } from 'react-i18next';
import en from './locales/en.json';
import zh from './locales/zh.json';
import zhTW from './locales/zh-TW.json';
import ja from './locales/ja.json';
import es from './locales/es.json';
import ko from './locales/ko.json';
import ru from './locales/ru.json';
import { readInterfaceLanguage, subscribeInterfaceLanguage } from '../../../../shared/interfaceLanguage';

const defaultLanguage = 'zh';

i18n.use(initReactI18next).init({
  resources: {
    en: { translation: en },
    zh: { translation: zh },
    'zh-TW': { translation: zhTW },
    ja: { translation: ja },
    es: { translation: es },
    ko: { translation: ko },
    ru: { translation: ru },
  },
  lng: readInterfaceLanguage() ?? defaultLanguage,
  fallbackLng: 'zh',
  interpolation: { escapeValue: false },
});

// index.html 写死 lang="en"：跟着界面语言同步，读屏按对的语言念，原生日期框（Firefox 等）按界面语言排日期格式（#21）。
const syncLang = (lng: string) => { if (typeof document !== 'undefined') document.documentElement.lang = lng; };
syncLang(i18n.language);
i18n.on('languageChanged', syncLang);

subscribeInterfaceLanguage(() => {
  const language = readInterfaceLanguage() ?? defaultLanguage;
  if (i18n.language !== language) void i18n.changeLanguage(language);
});

export default i18n;
