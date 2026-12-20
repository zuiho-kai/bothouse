/** 收件箱 page copy; zh and en like the other team pages, English otherwise. */
export interface InboxTexts {
  title: string;
  subtitle: string;
  refresh: string;
  loadFailed: string;
  empty: string;
  emptyVsChat: string;
  kindAsk: string;
  kindPermission: string;
  kindQuestion: string;
  kindResult: string;
  kindException: string;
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
  subtitle: '待你处理的问题、已验收成果和无法自行恢复的异常，都在这里。',
  refresh: '刷新',
  loadFailed: '读取失败',
  empty: '收件箱暂无内容。',
  emptyVsChat: '例如：角色问你要不要继续、任务做完等你验收、出错后自己恢复不了。和角色聊天不在这里，点右上角「对话」。',
  kindAsk: '提问',
  kindPermission: '权限',
  kindQuestion: '选择',
  kindResult: '已验收成果',
  kindException: '无法自行恢复的异常',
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
  subtitle: 'Questions awaiting your response, accepted results, and exceptions that could not be recovered automatically.',
  refresh: 'Refresh',
  loadFailed: 'Could not load',
  empty: 'Your inbox is empty.',
  emptyVsChat: 'For example: a role asks whether to go on, a task waits for your review, or an error it could not recover from. Chatting with roles is not here; use Chat at the top right.',
  kindAsk: 'Question',
  kindPermission: 'Permission',
  kindQuestion: 'Choice',
  kindResult: 'Accepted result',
  kindException: 'Unrecoverable exception',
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
