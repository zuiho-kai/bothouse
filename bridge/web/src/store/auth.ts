import { create } from 'zustand';
import { api } from '@/api/client';
import { proxySignsRequests } from '@/lib/basePath';

interface AuthState {
  token: string;
  isAuthenticated: boolean;
  login: (token: string) => void;
  logout: () => void;
  init: () => void;
}

export const useAuthStore = create<AuthState>((set) => ({
  token: '',
  isAuthenticated: false,
  login: (token: string) => {
    api.setToken(token);
    localStorage.setItem('cc_token', token);
    set({ token, isAuthenticated: true });
  },
  logout: () => {
    api.setToken('');
    localStorage.removeItem('cc_token');
    localStorage.removeItem('cc_server_url');
    set({ token: '', isAuthenticated: false });
  },
  init: () => {
    // Behind a signing proxy the page holds no token; the proxy adds it server-side.
    if (proxySignsRequests()) {
      set({ token: '', isAuthenticated: true });
      return;
    }
    const token = localStorage.getItem('cc_token') || '';
    if (token) {
      api.setToken(token);
      set({ token, isAuthenticated: true });
    }
  },
}));
