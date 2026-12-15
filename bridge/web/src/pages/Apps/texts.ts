/** 接入应用 page copy. zh / en / ja follow the library page's rule (Setup/texts.ts
 * libraryTexts): the three languages the panel ships copy for, English otherwise. */

export interface AppTexts {
  title: string
  subtitle: string
  refresh: string
  loading: string
  loadFailed: string
  configuredCount: (n: number) => string
  stateEnabled: string
  stateDisabled: string
  stateMissing: string
  add: string
  addAnother: string
  changeBroadcast: string
  youtubeHint: string
  dshConfigure: string
  usedBy: string
  noProjects: string
  dshOwner: string
  resumeWith: string
  twitchHint: string
}

const zh: AppTexts = {
  title: '聊天平台',
  subtitle: '在这里接入聊天平台或配置 DSH。上方显示已保存的设置，下方显示当前连接。',
  refresh: '刷新',
  loading: '正在读配置…',
  loadFailed: '读不到接入状态',
  configuredCount: (n) => `已接 ${n} 个应用`,
  stateEnabled: '已启用',
  stateDisabled: '已停用',
  stateMissing: '未接入',
  add: '添加',
  addAnother: '再加一个角色',
  changeBroadcast: '更换直播',
  youtubeHint: '将公开直播的聊天接到现有角色的桌宠。',
  dshConfigure: '去配置',
  usedBy: '用在',
  noProjects: '没有角色在用',
  dshOwner: '这里显示 DSH 插件的启用状态',
  resumeWith: '重新打开：',
  twitchHint: '把 Twitch 频道聊天接入角色的桌宠。',
}

const en: AppTexts = {
  title: 'Chat platforms',
  subtitle: 'Connect a chat platform or configure DSH. Saved settings appear first, followed by live connections.',
  refresh: 'Refresh',
  loading: 'Reading config…',
  loadFailed: 'Could not read the app states',
  configuredCount: (n) => `${n} app${n === 1 ? '' : 's'} connected`,
  stateEnabled: 'Enabled',
  stateDisabled: 'Disabled',
  stateMissing: 'Not connected',
  add: 'Add',
  addAnother: 'Add another role',
  changeBroadcast: 'Change broadcast',
  youtubeHint: 'Connect public livestream chat to a role and its desktop pet.',
  dshConfigure: 'Configure',
  usedBy: 'Used by',
  noProjects: 'no role uses it',
  dshOwner: 'Shows whether the DSH plugin is enabled',
  resumeWith: 'Turn it back on with',
  twitchHint: 'Connect Twitch channel chat to a role’s desktop pet.',
}

const ja: AppTexts = {
  title: '接続アプリ',
  subtitle: 'チャット連携や DSH を設定します。上部は保存済みの設定、下部は現在の接続です。',
  refresh: '更新',
  loading: '設定を読み込み中…',
  loadFailed: '接続状態を読めません',
  configuredCount: (n) => `${n} 件接続済み`,
  stateEnabled: '有効',
  stateDisabled: '停止中',
  stateMissing: '未接続',
  add: '追加',
  addAnother: 'ロールを追加',
  changeBroadcast: '配信を変更',
  youtubeHint: '公開ライブ配信のチャットを既存のロールとデスクトップペットに接続します。',
  dshConfigure: '設定へ',
  usedBy: '利用',
  noProjects: '利用中のロールなし',
  dshOwner: 'DSH プラグインの有効状態を表示します',
  resumeWith: '再開するには',
  twitchHint: 'Twitch のチャンネルチャットをロールのデスクトップペットに接続します。',
}

const all: Record<string, AppTexts> = { zh, en, ja }

/** Copy for the 接入应用 page; unknown languages get English. */
export const appTexts = (lang: string): AppTexts => all[(lang || '').toLowerCase().split('-')[0]] ?? en
