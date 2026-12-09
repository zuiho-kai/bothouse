import api from './client';

/** offered: no role yet and no DSH, so the wizard offers 直接在这里用; first_run: not picked yet either (#2590). */
export interface ChannelPageOffer { offered: boolean; first_run: boolean }

// async: a failed call (an older bridge) is a rejection for the caller's catch.
export const getChannelPage = async () => api.get<ChannelPageOffer>('/setup/channel-page');
export const openChannelPage = async () => api.post<{ url: string }>('/setup/channel-page', {});
