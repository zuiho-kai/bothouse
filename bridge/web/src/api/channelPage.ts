import api from './client';

/**
 * offered: no DSH, so the wizard offers 直接在这里用; fresh: no role yet, so it comes preselected;
 * first_run: fresh and not picked yet (#2590); notice: an old user who never used it and did not close the 新功能 notice;
 * running: something serves the channels now (#2703), else the desktop window offers to start the page.
 */
export interface ChannelPageOffer { offered: boolean; fresh?: boolean; first_run: boolean; notice?: boolean; running?: boolean }

// async: a failed call (an older bridge) is a rejection for the caller's catch.
export const getChannelPage = async () => api.get<ChannelPageOffer>('/setup/channel-page');
export const openChannelPage = async () => api.post<{ url: string }>('/setup/channel-page', {});
export const dismissChannelPageNotice = async () => api.post<{ notice: boolean }>('/setup/channel-page', { dismiss: true });
