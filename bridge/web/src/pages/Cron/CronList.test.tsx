import { act } from 'react';
import { createRoot } from 'react-dom/client';
import { afterEach, beforeEach, describe, expect, it, vi } from 'vitest';
import CronList from './CronList';
import type { CronJob } from '@/api/cron';
import type { ProactiveSessionTarget, Session } from '@/api/sessions';

const state: {
  jobs: CronJob[];
  sessions: Session[];
  proactiveTargets: ProactiveSessionTarget[];
  created: any[];
  updated: any[];
  updateError?: string;
} = { jobs: [], sessions: [], proactiveTargets: [], created: [], updated: [] };

const dict: Record<string, string> = {
  'cron.add': '添加任务',
  'cron.sessionKey': '会话键',
  'common.cancel': '取消',
  'common.save': '保存',
  'cron.projectRequired': '先选项目。',
  'cron.missingRequired': '还缺：{{fields}}。',
  'cron.missingSeparator': '、',
  'cron.schedule': '执行时间',
  'cron.sessionKeyRequired': '先填会话键：任务需要知道发到哪个会话。',
  'cron.scheduleRequired': '先选执行时间。',
  'cron.taskRequired': '请填提示词或命令其中一项。',
  'cron.editJob': '编辑任务',
  'cron.prompt': '提示词',
  'cron.exec': '命令',
  'cron.role': '执行角色',
  'cron.target': '发送到',
  'cron.system': '系统',
  'cron.disabled': '已停用',
  'cron.enabled': '已启用',
  'cron.enable': '启用',
  'cron.disable': '停用',
  'cron.neverRun': '还没运行',
  'cron.nextRun': '下次运行',
  'cron.nextRunDisabled': '已停用，暂不运行',
  'cron.nextRunUnknown': '调度器启动后计算',
  'cron.showCommand': '查看命令',
  'cron.selectTarget': '选择聊天',
  'cron.noKnownSessions': '还没有已保存聊天，可在下方手填',
  'cron.customSessionKey': '手动输入会话键',
  'cron.projectHint': '到点由哪个角色做事。',
  'cron.sessionKeyHint': '必填。可以直接选择已有聊天；新聊天按 平台:聊天:用户 输入。',
  'cron.selectSessionKey': '平台:聊天:用户',
  'cron.modeHint': '只对这个任务临时调整权限。',
  'cron.silentHint': '静默会隐藏开始和进度消息。',
  'cron.selectSchedule': '选择执行频率',
  'cron.customExpression': '✏ 自定义表达式',
  'cron.freqDailyAt': '每天 {{time}}',
  'cron.freqWeeklyRangeAt': '每{{from}}至{{to}} {{time}}',
  'cron.freqCustom': '自定义频率（{{expr}}）',
  'cron.weekday0': '周日',
  'cron.weekday1': '周一',
  'cron.weekday2': '周二',
  'cron.weekday3': '周三',
  'cron.weekday4': '周四',
  'cron.weekday5': '周五',
  'cron.weekday6': '周六',
  'cron.modeDefault': '跟随项目默认',
  'platformName.qq': 'QQ',
};

const translate = (key: string, fallbackOrOptions?: any) => {
  let text = dict[key] ?? (typeof fallbackOrOptions === 'string' ? fallbackOrOptions : key);
  if (fallbackOrOptions && typeof fallbackOrOptions === 'object') {
    for (const [name, value] of Object.entries(fallbackOrOptions)) {
      text = text.split(`{{${name}}}`).join(String(value));
    }
  }
  return text;
};

vi.mock('react-i18next', () => ({
  useTranslation: () => ({
    t: translate,
    i18n: { language: 'zh', changeLanguage: vi.fn() },
  }),
}));

vi.mock('@/api/cron', async () => {
  const actual = await vi.importActual<typeof import('@/api/cron')>('@/api/cron');
  return {
    ...actual,
    listCronJobs: async () => ({ jobs: state.jobs }),
    createCronJob: async (body: any) => {
      state.created.push(body);
      return { ...body, id: 'new1' };
    },
    updateCronJob: async (id: string, patch: any) => {
      state.updated.push({ id, patch });
      if (state.updateError) throw new Error(state.updateError);
      return { id, ...patch };
    },
    deleteCronJob: vi.fn(),
    triggerCronJob: vi.fn(),
  };
});

vi.mock('@/api/projects', async () => {
  const actual = await vi.importActual<typeof import('@/api/projects')>('@/api/projects');
  return {
    ...actual,
    listProjects: async () => ({
      projects: [
        { name: 'deep', display_name: '肥鱼', agent_type: 'claudecode', platforms: ['qq'], sessions_count: 0, heartbeat_enabled: false },
      ],
    }),
  };
});

vi.mock('@/api/sessions', async () => {
  const actual = await vi.importActual<typeof import('@/api/sessions')>('@/api/sessions');
  return { ...actual, listSessions: async () => ({ sessions: state.sessions, active_keys: {}, proactive_targets: state.proactiveTargets }) };
});

(globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

let root: ReturnType<typeof createRoot> | undefined;
let container: HTMLDivElement;

const session = (over: Partial<Session> = {}): Session => ({
  id: 's1', session_key: 'qq:10001', name: '', platform: 'qq', agent_type: 'claudecode',
  active: true, live: true, created_at: '2026-01-01T00:00:00Z', updated_at: '2026-01-02T00:00:00Z',
  history_count: 0, last_message: null, chat_name: '周报群', user_name: '',
  ...over,
} as Session);

beforeEach(() => {
  state.jobs = [];
  state.sessions = [];
  state.proactiveTargets = [];
  state.created = [];
  state.updated = [];
  state.updateError = undefined;
  localStorage.clear();
});
afterEach(() => {
  act(() => root?.unmount());
  container?.remove();
});

const render = async () => {
  container = document.createElement('div');
  document.body.append(container);
  root = createRoot(container);
  await act(async () => { root!.render(<CronList />); });
  await act(async () => {});
  await act(async () => {});
};

const buttons = (text: string) =>
  [...document.querySelectorAll('button')].filter((b) => b.textContent?.trim() === text) as HTMLButtonElement[];
const button = (text: string) => buttons(text)[0];
/** The modal's own submit button; the page header carries the same label for "open the form". */
const submit = (text: string) => buttons(text)[buttons(text).length - 1];

/** Set a controlled input/textarea's value the way a person typing does. */
const type = async (el: HTMLInputElement | HTMLTextAreaElement, value: string) => {
  const proto = el instanceof HTMLTextAreaElement ? HTMLTextAreaElement.prototype : HTMLInputElement.prototype;
  await act(async () => {
    Object.getOwnPropertyDescriptor(proto, 'value')!.set!.call(el, value);
    el.dispatchEvent(new Event('input', { bubbles: true }));
  });
};

const choose = async (el: HTMLSelectElement, value: string) => {
  await act(async () => {
    el.value = value;
    el.dispatchEvent(new Event('change', { bubbles: true }));
  });
};

const sessionPicker = () => document.querySelector('[data-testid="cron-session-select"]') as HTMLSelectElement | null;
const sessionInput = () => document.querySelector('[data-testid="cron-session-input"]') as HTMLInputElement | null;

/** A job row opens its edit modal on click (the whole card is the button). */
const openFirstJobCard = () => {
  const card = [...document.querySelectorAll('div')].find(el =>
    el.className.includes('cursor-pointer') && el.textContent?.includes('每日早安')) as HTMLElement | undefined;
  if (!card) throw new Error('job card not found');
  card.click();
};

/** Open the add-task modal, pick the only project if needed and the every-minute preset. */
const openForm = async () => {
  await act(async () => { button('添加任务')!.click(); });
  await act(async () => {});
  const selects = [...document.querySelectorAll('select')] as HTMLSelectElement[];
  if (selects[0].value !== 'deep') await choose(selects[0], 'deep');
  await act(async () => {});
  await choose((document.querySelectorAll('select')[1] as HTMLSelectElement), '* * * * *');
};

const job = (over: Partial<CronJob> = {}): CronJob => ({
  id: 'j1', project: 'deep', session_key: 'qq:10001', cron_expr: '0 6 * * *',
  prompt: '早安', exec: '', work_dir: '', description: '每日早安', enabled: true,
  silent: false, mute: false, session_mode: '', mode: '', timeout_mins: null,
  created_at: '2026-11-05T00:00:00Z', last_run: '', next_run: '', system: false, last_error: '',
  ...over,
} as CronJob);

describe('CronList — session target picker keeps manual entry for new chats', () => {
  it('defaults to the active chat, shows a friendly label, and still lets a brand-new chat be typed', async () => {
    state.sessions = [session()];
    await render();
    await openForm();

    const picker = sessionPicker();
    expect(picker).toBeTruthy();
    expect(picker!.value).toBe('qq:10001');
    expect(picker!.selectedOptions[0]?.textContent).toContain('周报群');
    expect(picker!.selectedOptions[0]?.textContent).toContain('QQ');

    await choose(picker!, '__custom_session__');
    const input = sessionInput();
    expect(input).toBeTruthy();
    expect(document.body.textContent).toContain('发送到');

    await type(input!, 'qq:10002');
    await type(document.querySelector('textarea') as HTMLTextAreaElement, '今天要做什么');
    await act(async () => { submit('添加任务').click(); });
    await act(async () => {});

    expect(state.created).toHaveLength(1);
    expect(state.created[0]).toMatchObject({ project: 'deep', session_key: 'qq:10002', cron_expr: '* * * * *' });
  });

  it('prefills a configured proactive target when no chat has been saved yet', async () => {
    state.proactiveTargets = [{ session_key: 'cloud_web:room-1', platform: 'cloud_web' }];
    await render();
    await openForm();

    const picker = sessionPicker();
    expect(picker).toBeTruthy();
    expect(picker!.value).toBe('cloud_web:room-1');
    expect(picker!.selectedOptions[0]?.textContent).toContain('cloud_web:room-1');
    expect(sessionInput()).toBeNull();
  });

  it('keeps submit disabled and lists every missing field on an empty form', async () => {
    await render();
    await openForm();

    expect(submit('添加任务').disabled).toBe(true);
    const missing = document.querySelector('[data-testid="cron-missing"]')?.textContent ?? '';
    // The fixture preselects the only project and a default schedule; prompt and target are empty.
    expect(missing).toBe('还缺：提示词、发送到。');

    await type(document.querySelector('textarea') as HTMLTextAreaElement, '今天要做什么');
    await act(async () => { submit('添加任务').click(); });
    await act(async () => {});

    expect(state.created).toHaveLength(0);
    const after = document.querySelector('[data-testid="cron-missing"]')?.textContent ?? '';
    expect(after).toContain('发送到');
    expect(after).not.toContain('提示词');
    expect((document.querySelector('textarea') as HTMLTextAreaElement).value).toBe('今天要做什么');
  });

  it('shows a friendly target, human frequency, never-run state and next run', async () => {
    state.sessions = [session()];
    const nextRun = '2026-12-13T09:00:00Z';
    state.jobs = [job({ next_run: nextRun })];
    await render();
    expect(document.body.textContent).toContain('每日早安');
    expect(document.body.textContent).toContain('每天 6:00');
    expect(document.body.textContent).toContain('周报群 · QQ');
    expect(document.body.textContent).toContain('还没运行');
    expect(document.body.textContent).toContain(new Date(nextRun).toLocaleString());
    expect(document.body.textContent).not.toContain('1/1/1');
  });

  it('humanizes weekday ranges and hides long shell commands behind details', async () => {
    state.jobs = [job({
      cron_expr: '0 3 * * 1-6', prompt: '', exec: 'rsync -av --delete /very/long/source/path /another/very/long/target/path',
      system: true,
    })];
    await render();
    expect(document.body.textContent).toContain('每周一至周六 3:00');
    expect(document.body.textContent).toContain('系统');
    const details = document.querySelector('details');
    expect(details).toBeTruthy();
    expect(details!.hasAttribute('open')).toBe(false);
    expect(details!.querySelector('summary')?.textContent).toContain('查看命令');
  });

  it('marks disabled jobs in words and keeps the enable switch visible', async () => {
    state.jobs = [job({ enabled: false })];
    await render();
    expect(document.body.textContent).toContain('已停用');
    const toggle = document.querySelector('[role="switch"]') as HTMLButtonElement;
    expect(toggle).toBeTruthy();
    expect(toggle.getAttribute('aria-checked')).toBe('false');
    expect(toggle.className).not.toContain('opacity-0');
    expect(document.body.textContent).toContain('已停用，暂不运行');
  });

  it('shows one state for an enabled job: switch on, 已启用, and no 停用 text beside it', async () => {
    state.jobs = [job({ enabled: true, system: true })];
    await render();
    expect(document.body.textContent).toContain('已启用');
    expect(document.body.textContent).not.toContain('已停用');
    // A visible 「停用」 next to 「已启用」 read as two contradicting states.
    expect(document.body.textContent).not.toContain('停用');
    expect(buttons('停用')).toHaveLength(0);
    expect(document.querySelector('[role="switch"]')?.getAttribute('aria-checked')).toBe('true');
  });
});

describe('CronList — editing keeps the same rules as creating', () => {
  it('trims a pasted key when editing an existing job', async () => {
    state.jobs = [job()];
    await render();
    await act(async () => { openFirstJobCard(); });
    const input = sessionInput();
    expect(input).toBeTruthy();
    expect(input!.value).toBe('qq:10001');
    // 粘贴时前后带空格：写进库里的必须是 trim 过的键，否则调度器会去找名叫 " qq" 的平台。
    await type(input!, '  qq:20002  ');
    await act(async () => { submit('保存').click(); });
    await act(async () => {});
    expect(state.updated).toHaveLength(1);
    expect(state.updated[0].patch.session_key).toBe('qq:20002');
  });

  it('shows a server error inside the modal instead of closing it', async () => {
    state.jobs = [job()];
    state.updateError = 'session_key is required';
    await render();
    await act(async () => { openFirstJobCard(); });
    await type(sessionInput()!, 'qq:30003');
    await act(async () => { submit('保存').click(); });
    await act(async () => {});
    const alert = document.querySelector('[role="alert"]');
    expect(alert?.textContent).toContain('session_key is required');
    // 弹窗还在，输入也还在：不把人填的东西弄丢。
    expect(sessionInput()).toBeTruthy();
  });
});
