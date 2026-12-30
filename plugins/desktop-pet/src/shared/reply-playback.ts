export type ReplyDestination = 'live' | 'desktop';

export interface DesktopReplyPresentation {
  voiceTo?: 'desktop' | 'web';
  duration?: number;
  anim?: boolean;
  image?: string;
  url?: string;
  replyDetails?: string;
  replyTo?: string;
}

export type DesktopReplyInput = { text: string } & DesktopReplyPresentation;
export interface ReplyPlaybackInput {
  turn?: string;
  pet: string;
  destination: ReplyDestination;
  text: string;
  presentation?: DesktopReplyPresentation;
}
export type DesktopReplyEnqueue = (
  pet: string,
  reply: DesktopReplyInput,
) => { ok: true } | { ok: false; error: 'no-output' | 'reply-queue-full' | 'stale-turn' };

export interface ReplyPlaybackCue {
  type: 'say';
  id: string;
  pet: string;
  text: string;
  ack: string;
  audio?: string;
  presentation?: DesktopReplyPresentation;
}

export interface ReplyPlaybackStatus {
  type: 'reply-status';
  id: string;
  status: 'played' | 'failed' | 'expired' | 'interrupted';
  reason?: string;
}

export type MirrorPose = 'think' | 'talk' | 'idle';
export type DesktopReplyEvent =
  | { type: 'mirror'; pose: MirrorPose }
  | { type: 'ready'; pet: string }
  | { type: 'interrupt' }
  | ReplyPlaybackCue
  | ReplyPlaybackStatus;
