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
  subtitle: '所有角色、所有频道里等你回答的提问和等你批准的权限，都在这里。',
  refresh: '刷新',
  loadFailed: '读取失败',
  empty: '没有等你处理的事。',
  kindAsk: '提问',
  kindPermission: '权限',
  kindQuestion: '选择',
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
  subtitle: 'Questions waiting for your answer and permissions waiting for your approval, from every role and channel.',
  refresh: 'Refresh',
  loadFailed: 'Could not load',
  empty: 'Nothing is waiting on you.',
  kindAsk: 'Question',
  kindPermission: 'Permission',
  kindQuestion: 'Choice',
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
