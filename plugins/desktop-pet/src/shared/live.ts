import type { Animations } from './types.ts';
import type { ReplyPlaybackCue, ReplyPlaybackStatus } from './reply-playback.ts';

export interface LiveActor {
  id: string;
  assetRoot: string;
  animations: Animations;
}

export type LiveEvent =
  | { type: 'start'; actor: LiveActor }
  | (ReplyPlaybackCue & { audio: string })
  | ReplyPlaybackStatus
  | { type: 'transition'; text: string }
  | { type: 'interrupt' | 'stop' };
