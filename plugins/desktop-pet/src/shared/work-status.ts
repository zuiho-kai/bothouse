/**
 * 工作状态联动：档位常量与快照解析。
 * 宿主半侧有自包含的实现（DSH 单文件加载约束，宿主不 import 本目录），负责监听 DSH 会话事件
 * 聚合成快照并写进 /state 的 sections.workStatus；本模块只有档位常量与叶子解析。
 * 气泡文案不在代码里：浏览器半侧直接读配置的 events.workStatusTexts。纯函数无副作用，不依赖 React / DOM。
 * @module dsh-pet/src/shared/work-status
 */

import type { MenuText } from '../locales/menu/index.ts';

// Match the shipped phrases so older profiles that copied them also get translated.
const ENGLISH_WORK_LINES = new Map([
  ['正在认真想下一步呢', 'Thinking about the next step.'],
  ['让我整理一下思路~', 'Let me gather my thoughts.'],
  ['正在梳理接下来要做什么', 'Figuring out what to do next.'],
  ['正在处理任务呢', 'Working on the task.'],
  ['这一步正在进行中哦', 'This step is in progress.'],
  ['正在继续干活呢，别打扰我~', 'Still working. Give me a moment.'],
  ['这一步处理好啦，接着看下一步', 'That step is done. On to the next one.'],
  ['搞定一步，继续看看哦~', 'One step done. Let me see what’s next.'],
  ['需要你确认一下呢', 'I need your confirmation.'],
  ['这里要等你看一下哦', 'Waiting for you to take a look.'],
  ['轮到你来决定啦，等你~', 'It’s your turn to decide.'],
  ['这一轮搞定啦，真棒！', 'This round is done!'],
  ['任务完成咯，可以摸鱼啦~', 'Task complete. Time for a break.'],
  ['这一步好像没跑通呢', 'That step didn’t work.'],
  ['刚才的操作遇到点问题哦', 'I ran into a problem.'],
  ['这里卡了一下，再等等你呢', 'I’m stuck here and waiting for you.'],
]);

/** Localize shipped work-status phrases and preserve custom lines. */
export function englishWorkStatusTexts(groups: string[][]): string[][] {
  return groups.map((group) => group.map((line) => ENGLISH_WORK_LINES.get(line) ?? line));
}

const WORK_ACTIVITY_TEXT = {
  research: 'workResearch',
  edit: 'workEdit',
  command: 'workCommand',
  waiting: 'workWaiting',
} as const;
export type WorkActivity = keyof typeof WORK_ACTIVITY_TEXT;

export function readWorkActivity(raw: unknown): WorkActivity | undefined {
  if (typeof raw === 'string' && Object.prototype.hasOwnProperty.call(WORK_ACTIVITY_TEXT, raw))
    return raw as WorkActivity;
}

export function workActivityText(activity: WorkActivity | undefined, text: MenuText): string | undefined {
  return activity ? text[WORK_ACTIVITY_TEXT[activity]] : undefined;
}

/** 工作状态档位（对应 animations.events.workStatus 数组索引，顺序即档位，勿在中间插入新档）。 */
export const WORK_STATUS_STATES = ['thinking', 'working', 'result', 'waiting', 'success', 'error'] as const;
export type WorkStatusState = (typeof WORK_STATUS_STATES)[number];

/** 档位 → workStatus 数组索引（与 events.workStatus 的顺序严格一致）。 */
export const WORK_STATUS_INDEX: Record<WorkStatusState, number> = {
  thinking: 0, // turn/start → 思考
  working: 1, // tool/call → 工作
  result: 2, // tool/result → 整理
  waiting: 3, // approval/asked → 等待
  success: 4, // turn/end completed → 完成
  error: 5, // turn/end error/max-tokens → 出错
};

/** 工作状态快照（= /state 里 sections.workStatus 的 data，与宿主半侧的同构）。
 *  没有 ts：「变了没有」由叶子的 counter 承担；text 不在此——气泡文案由客户端读配置，宿主不生成。 */
export interface WorkStatusSnapshot {
  state: WorkStatusState | null; // null = 空闲
  task: string | null; // 当前任务详情（todo/write 提供，可 null）
  /** 当前展示条目所属会话；空闲 / 外部槽 / 老版本宿主缺该字段时都不出现，气泡因此不可点。 */
  sessionId?: string | null;
  /** bothouse fork：各宠物自己的槽（宿主 POST /work-status?pet=<id>）；写过的宠物只看自己这份。 */
  pets?: Record<string, { state: WorkStatusState | null; task: string | null; activity?: WorkActivity }>;
}

/** 快照解析：档位不认识 → 归一成 null（空闲）；形状非法 → null，消费端跳过这一拍。 */
export function toWorkStatus(raw: unknown): WorkStatusSnapshot | null {
  if (!raw || typeof raw !== 'object') return null;
  const r = raw as { state?: unknown; task?: unknown; sessionId?: unknown };
  const state: WorkStatusState | null =
    r.state === null || (typeof r.state === 'string' && (WORK_STATUS_STATES as readonly string[]).includes(r.state))
      ? (r.state as WorkStatusState | null)
      : null;
  const sessionId =
    typeof r.sessionId === 'string' && r.sessionId !== '' && r.sessionId !== 'unknown' ? r.sessionId : null;
  const snap: WorkStatusSnapshot = { state, task: typeof r.task === 'string' ? r.task : null, sessionId };
  const pets = (raw as { pets?: unknown }).pets;
  if (pets && typeof pets === 'object' && !Array.isArray(pets)) {
    snap.pets = {};
    for (const [id, slot] of Object.entries(pets as Record<string, unknown>)) {
      const one = toWorkStatus(slot);
      if (one) {
        const activity = readWorkActivity((slot as { activity?: unknown }).activity);
        snap.pets[id] = { state: one.state, task: one.task, ...(activity && { activity }) };
      }
    }
  }
  return snap;
}
