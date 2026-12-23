import React from 'react';
import ReactDOM from 'react-dom/client';
import { BrowserRouter } from 'react-router-dom';
import '../../../shared/interaction-feedback.css';
import App from './App';
import './index.css';
import './i18n';
import { useAuthStore } from './store/auth';
import { useThemeStore, watchSystemTheme } from './store/theme';
import { initCustomPalette } from './store/customPalette';
import { api } from './api/client';
import { BASE_PATH } from './lib/basePath';

useAuthStore.getState().init();
useThemeStore.getState().init();
const stopWatchingTheme = watchSystemTheme();
initCustomPalette();
if (import.meta.hot) import.meta.hot.dispose(stopWatchingTheme);

api.setOnUnauthorized(() => {
  useAuthStore.getState().logout();
});

ReactDOM.createRoot(document.getElementById('root')!).render(
  <React.StrictMode>
    <BrowserRouter basename={BASE_PATH || undefined}>
      <App />
    </BrowserRouter>
  </React.StrictMode>,
);
