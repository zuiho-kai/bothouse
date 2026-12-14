import type { Animations } from './types.ts';

export interface LiveActor {
  id: string;
  assetRoot: string;
  animations: Animations;
}

export type LiveEvent =
  | { type: 'start'; actor: LiveActor }
  | { type: 'say'; text: string; audio: string }
  | { type: 'transition'; text: string }
  | { type: 'interrupt' | 'stop' };
