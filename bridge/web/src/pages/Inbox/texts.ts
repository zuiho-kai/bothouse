/** 收件箱 page copy; zh and en like the other team pages, English otherwise. */
export interface InboxTexts {
  title: string;
  subtitle: string;
  refresh: string;
  loadFailed: string;
  empty: string;
  kindAsk: string;
  kindPermission: string;
  kindQuestion: string;
  kindResult: string;
  kindException: string;
  catAll: string;
  catApproval: string;
  catReview: string;
  catRateLimit: string;
  catBudget: string;
  noBulkClearHint: string;
  shortcutHint: string;
  nextNeedsYou: string;
  archive: string;
  archived: string;
  closeDrawer: string;
  progressHeading: string;
  staleTag: string;
  switchBackup: string;
  switchBackupDone: string;
  resultsGroup: (count: number) => string;
  showResults: string;
  hideResults: string;
  pending: (count: number) => string;
  owner: (who: string) => string;
  openTask: string;
  answerLabel: string;
  answerPlaceholder: string;
  send: string;
  answered: string;
  allow: string;
  deny: string;
  gone: string;
  failed: (msg: string) => string;
  from: (who: string) => string;
}

const zh: InboxTexts = {
  title: '收件箱',
  subtitle: '仅保留需要你拍板的 4 类事项（等审批 / 复审完毕 / 限流停摆 / 触及预算），运行中噪音默认过滤。',
  refresh: '刷新',
  loadFailed: '读取失败',
  empty: '收件箱暂无内容。',
  kindAsk: '提问',
  kindPermission: '权限',
  kindQuestion: '选择',
  kindResult: '已验收成果',
  kindException: '无法自行恢复的异常',
  catAll: '全部待决策',
  catApproval: '等审批',
  catReview: '复审完毕',
  catRateLimit: '限流停摆',
  catBudget: '触及预算',
  noBulkClearHint: '未处理项禁止一键清空，请在右侧抽屉逐条放行、答复或显式归档。',
  shortcutHint: '⌘⇧U / Ctrl+Shift+U 跳下一条',
  nextNeedsYou: '下一条待决策',
  archive: '归档此项',
  archived: '已归档',
  closeDrawer: '关闭抽屉',
  progressHeading: '运行中进度（单条原地覆写）',
  staleTag: '心跳超时 · stale',
  switchBackup: '切同厂商备用号继续',
  switchBackupDone: '已切换同厂商备用号并继续',
  resultsGroup: (count) => `已验收成果 ${count} 项`,
  showResults: '展开看历史',
  hideResults: '收起',
  pending: (count) => `待你回答或批准的问题共 ${count} 项`,
  owner: (who) => `负责人 ${who}`,
  openTask: '回到事项',
  answerLabel: '你的答复',
  answerPlaceholder: '写下答复，发出后任务会接着跑',
  send: '发送答复',
  answered: '已答复',
  allow: '批准',
  deny: '拒绝',
  gone: '这件已经处理过了。',
  failed: (msg) => `没发出去：${msg}`,
  from: (who) => `来自 ${who}`,
};

const en: InboxTexts = {
  title: 'Inbox',
  subtitle: 'Needs You queue: only approvals, review signoffs, rate-limit stalls, and budget hits. Running noise is filtered out.',
  refresh: 'Refresh',
  loadFailed: 'Could not load',
  empty: 'Your inbox is empty.',
  kindAsk: 'Question',
  kindPermission: 'Permission',
  kindQuestion: 'Choice',
  kindResult: 'Accepted result',
  kindException: 'Unrecoverable exception',
  catAll: 'All Needs You',
  catApproval: 'Approval',
  catReview: 'Review Ready',
  catRateLimit: 'Rate Limited',
  catBudget: 'Budget Hit',
  noBulkClearHint: 'Bulk clear-all is disabled for unhandled items. Act on or archive each item explicitly.',
  shortcutHint: '⌘⇧U / Ctrl+Shift+U next',
  nextNeedsYou: 'Next Needs You',
  archive: 'Archive item',
  archived: 'Archived',
  closeDrawer: 'Close drawer',
  progressHeading: 'Active progress (live in-place)',
  staleTag: 'Stale',
  switchBackup: 'Switch same-vendor backup & continue',
  switchBackupDone: 'Switched to backup account',
  resultsGroup: (count) => `Accepted results (${count})`,
  showResults: 'Show history',
  hideResults: 'Collapse',
  pending: (count) => `${count} awaiting your answer or approval`,
  owner: (who) => `Owner ${who}`,
  openTask: 'Back to task',
  answerLabel: 'Your answer',
  answerPlaceholder: 'Write an answer; the task carries on once it is sent',
  send: 'Send answer',
  answered: 'Answered',
  allow: 'Approve',
  deny: 'Deny',
  gone: 'This one was already handled.',
  failed: (msg) => `Not sent: ${msg}`,
  from: (who) => `from ${who}`,
};

const all: Record<string, InboxTexts> = { zh, en };

export const inboxTexts = (lang: string): InboxTexts => all[(lang || '').toLowerCase().split('-')[0]] ?? en;
