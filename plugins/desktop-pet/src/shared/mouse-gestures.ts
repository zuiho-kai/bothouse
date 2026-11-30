/** 桌面和网页共用的鼠标手势。每只宠物各记自己的停留、轻点与快甩冷却。 */
import head from '../../assets/roles/head-region.json' with { type: 'json' };
import { HIT_BOX } from './constants.ts';
import type { DragSample } from './physics.ts';
import type { Animations } from './types.ts';

export type PetRegion = 'head' | 'body' | null;
export type TapReaction = 'pat' | 'poke';

const bodyWidth = HIT_BOX.x1 - HIT_BOX.x0;
const bodyHeight = HIT_BOX.y1 - HIT_BOX.y0;

/** 原画的发顶略高于身体框。只补中间的头顶，让两侧的透明余量继续穿透。 */
export const PET_CROWN_STYLE = {
  position: 'absolute',
  left: ((head.x0 - HIT_BOX.x0) / bodyWidth) * 100 + '%',
  width: ((head.x1 - head.x0) / bodyWidth) * 100 + '%',
  bottom: '100%',
  height: ((HIT_BOX.y0 - head.y0) / bodyHeight) * 100 + '%',
} as const;

/** 两端传身体框内的相对坐标。换回 640×360 原画后按发际与眼睛的位置分区。 */
export function petHitRegion(x: number, y: number, width: number, height: number): PetRegion {
  const stageX = HIT_BOX.x0 + (x / width) * bodyWidth;
  const stageY = HIT_BOX.y0 + (y / height) * bodyHeight;
  if (stageX >= head.x0 && stageX < head.x1 && stageY >= head.y0 && stageY < head.y1) return 'head';
  return x >= 0 && x < width && y >= 0 && y < height ? 'body' : null;
}

/** 只从本宠物声明的素材取动作。自定义素材包缺相应动作时保留普通点击。 */
export function mouseReactionAnim(
  animations: Pick<Animations, 'clicks' | 'categories'>,
  reaction: TapReaction,
): string | undefined {
  const names = reaction === 'pat' ? ['点击回应-开心跃动', 'happy'] : ['被吓一跳', 'surprise'];
  return names.find(
    (name) =>
      animations.clicks.includes(name) || animations.categories.some((category) => category.actions.includes(name)),
  );
}

const HOVER_MS = 400;
const TAP_MS = 300;
const SPEED_WINDOW_MS = 80;
const FLING_PX_PER_SECOND = 750;
const FLING_COOLDOWN_MS = 800;

interface MouseActions {
  reactionAnim(reaction: TapReaction): string | undefined;
  playReaction(name: string): void;
  playSingle(): void;
  playPokeSound(): void;
}

export function createMouseGestures(actions: MouseActions) {
  let overHead = false;
  let hoverTimer: ReturnType<typeof setTimeout> | undefined;
  let singleTimer: ReturnType<typeof setTimeout> | undefined;
  let playing: string | undefined;
  let down: DragSample | undefined;
  let downRegion: PetRegion = null;
  let lastBodyTap = -Infinity;
  let bodyTapCount = 0;
  let lastFling = -Infinity;
  let flung = false;
  function play(name: string): void {
    playing = name;
    actions.playReaction(name);
  }
  return {
    /** 松手前仍在播放的手势片段，由实际视频的 ended 消费。 */
    get playing() {
      return playing;
    },
    play,

    hover(head: boolean): void {
      if (head === overHead) return;
      overHead = head;
      clearTimeout(hoverTimer);
      if (head)
        hoverTimer = setTimeout(() => {
          const name = actions.reactionAnim('pat');
          if (name) play(name);
        }, HOVER_MS);
    },

    cancel(): void {
      this.hover(false);
      clearTimeout(singleTimer);
      lastBodyTap = -Infinity;
      down = undefined;
    },

    press(region: PetRegion, x: number, y: number, now: number): void {
      this.hover(false);
      clearTimeout(singleTimer);
      downRegion = region;
      down = region ? { x, y, t: now } : undefined;
      flung = false;
      if (region !== 'body' || now - lastBodyTap > TAP_MS) playing = undefined;
      if (region !== 'body') lastBodyTap = -Infinity;
    },

    tap(region: PetRegion, now: number): void {
      const press = down;
      down = undefined;
      const light = press && region !== null && region === downRegion && now - press.t <= TAP_MS;
      const name = light ? actions.reactionAnim(region === 'head' ? 'pat' : 'poke') : undefined;
      if (!press || !name) {
        lastBodyTap = -Infinity;
        actions.playSingle();
        return;
      }
      if (region === 'head') {
        overHead = true; // 轻点已经回应，同一次停留不再回复一次。
        play(name);
        return;
      }
      bodyTapCount = press.t - lastBodyTap <= TAP_MS ? bodyTapCount + 1 : 1;
      lastBodyTap = now;
      if (bodyTapCount === 1) {
        // 等到能确定是单击才选普通点击动画，避免连点先闪开心。
        singleTimer = setTimeout(() => {
          lastBodyTap = -Infinity;
          if (actions.reactionAnim('poke')) actions.playSingle();
        }, TAP_MS);
      } else if (bodyTapCount === 2) {
        play(name);
        actions.playPokeSound();
      }
    },

    /** 用近期指针的实际 CSS 像素位移判速；松手物理的增益、弹力和轨迹均独立。 */
    fling(trail: readonly DragSample[], sling: boolean): boolean {
      if (downRegion !== null) playing = undefined;
      downRegion = null;
      lastBodyTap = -Infinity;
      if (!down || sling || flung) return false;
      const end = trail[trail.length - 1];
      const cutoff = end.t - SPEED_WINDOW_MS;
      const start = down.t >= cutoff ? down : trail.find((sample) => sample.t >= cutoff)!;
      // 单个亚帧的抖动不能当成快甩，仍允许一次很快的大幅移动。
      const dt = Math.max(16, end.t - start.t);
      if (Math.hypot(end.x - start.x, end.y - start.y) * 1000 < FLING_PX_PER_SECOND * dt) return false;
      flung = true;
      if (end.t - lastFling < FLING_COOLDOWN_MS) return false;
      lastFling = end.t;
      return true;
    },

    /** 名字取自实际播完的视频，迟到的上一段不能把刚点播的反应清掉。 */
    finish(name: string): boolean {
      if (playing !== name) return false;
      playing = undefined;
      return true;
    },
  };
}
