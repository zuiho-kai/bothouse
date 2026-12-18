export type ReplyDestination = 'live' | 'desktop';

export interface ReplyPlaybackCue {
  type: 'say';
  id: string;
  text: string;
  ack: string;
  audio?: string;
}

export interface ReplyPlaybackStatus {
  type: 'reply-status';
  id: string;
  status: 'played' | 'failed' | 'expired' | 'interrupted';
  reason?: string;
}

export type DesktopReplyEvent =
  { type: 'ready'; pet: string } | { type: 'interrupt' } | ReplyPlaybackCue | ReplyPlaybackStatus;
