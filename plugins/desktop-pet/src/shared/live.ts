import type { Animations } from './types.ts';

export interface LiveActor {
  id: string;
  assetRoot: string;
  animations: Animations;
}

export type LiveEvent =
  | { type: 'start'; actor: LiveActor }
  | { type: 'say'; id: string; text: string; audio: string; ack: string }
  | { type: 'reply-status'; id: string; status: 'played' | 'failed' | 'expired' | 'interrupted'; reason?: string }
  | { type: 'transition'; text: string }
  | { type: 'interrupt' | 'stop' };
