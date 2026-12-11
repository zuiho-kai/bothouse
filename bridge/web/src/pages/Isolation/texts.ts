export interface IsolationTexts {
  title: string;
  subtitle: string;
  refresh: string;
  loading: string;
  loadFailed: string;
  switchHint: string;
  switchLabel: string;
  statusOn: string;
  statusOff: string;
  openFeatures: string;
  rulesTitle: string;
  rulesHint: string;
  emptyRules: string;
  addTitle: string;
  channelPlaceholder: string;
  knownChannelsLabel: string;
  customChannelOption: string;
  allRoles: string;
  customRolePlaceholder: string;
  addCustomRole: string;
  addRule: string;
  removeRule: string;
  save: string;
  saving: string;
  saved: string;
  saveFailed: string;
  reloadError: string;
  nothingChanged: string;
  validationNeedChannel: string;
  validationNeedRole: string;
  validationDuplicate: string;
  boundaryTitle: string;
  boundaryCovers: string;
  boundaryLimits: string;
  rulesFileLabel: string;
}

const zh: IsolationTexts = {
  title: '频道隔离',
  subtitle: '按频道屏蔽指定角色访问记忆、历史会话、任务板同步、知识库整理与跨频道上下文。',
  refresh: '重新读取',
  loading: '正在读取隔离配置…',
  loadFailed: '读取隔离配置失败',
  switchHint: '总开关在功能开关页（channel_isolation.enabled），默认关。关着时下面的规则不生效。',
  switchLabel: '频道记忆与上下文隔离',
  statusOn: '已开',
  statusOff: '已关',
  openFeatures: '去功能开关页开关',
  rulesTitle: '隔离规则',
  rulesHint: '为需要保密的频道选择不允许访问的角色（选「*」表示屏蔽所有角色；复用绑定到该频道的共享工作区在对应时间窗内也会一并隔离）。',
  emptyRules: '还没有配置任何频道隔离规则。',
  addTitle: '新增频道规则',
  channelPlaceholder: '输入频道标识，例如 discord:1234567890',
  knownChannelsLabel: '选择已知频道或手动填写',
  customChannelOption: '手动输入频道标识…',
  allRoles: '所有角色（*）',
  customRolePlaceholder: '或输入其他角色 ID，回车添加',
  addCustomRole: '添加角色',
  addRule: '加入规则列表',
  removeRule: '移除',
  save: '保存设置',
  saving: '保存中…',
  saved: '已保存并生效。',
  saveFailed: '保存失败',
  reloadError: '配置已保存，但重载运行中角色时出错：',
  nothingChanged: '没有未保存的改动。',
  validationNeedChannel: '请先填写或选择一个频道标识（例如 discord:123456）。',
  validationNeedRole: '请至少选择一个要屏蔽的角色。',
  validationDuplicate: '该频道已存在规则，请直接在上方修改。',
  boundaryTitle: '隔离范围与安全边界',
  boundaryCovers: '已覆盖：桥接回合准入与排队、/api/v1/history、sessions list/show、ctx（.scope 侧车）、发言与纠偏记录、团队状态与主角色交接、任务论坛入站、gate 路由与记忆推送、反思与评分、任务板、lead 回溯/日志检索/转交、peek 与 wiki 导出/导入/人物提取。',
  boundaryLimits: '边界限制：本功能属于应用层隔离，不会阻止同一操作系统账号下拥有无限制命令行/读盘权限的 Agent 直接读取磁盘文件；如需强文件系统隔离，请配合独立 OS 账号（如 bothouse guard）或容器运行；开启前已写入外部系统的历史内容不会自动回溯清除。',
  rulesFileLabel: '规则文件',
};

const en: IsolationTexts = {
  title: 'Channel isolation',
  subtitle: 'Block selected roles from accessing a channel’s memory, session history, task sync, wiki ingest/export, and cross-channel context.',
  refresh: 'Reload',
  loading: 'Loading isolation settings…',
  loadFailed: 'Could not load isolation settings',
  switchHint: 'The master switch is on the Feature switches page (channel_isolation.enabled), off by default. While it is off, the rules below do nothing.',
  switchLabel: 'Channel memory & context isolation',
  statusOn: 'On',
  statusOff: 'Off',
  openFeatures: 'Turn on/off in Feature switches',
  rulesTitle: 'Channel rules',
  rulesHint: 'Pick which roles are denied access per channel ("*" denies all roles; pooled workspaces serving an isolated channel are also isolated during their active window).',
  emptyRules: 'No channel isolation rules configured yet.',
  addTitle: 'Add channel rule',
  channelPlaceholder: 'Enter channel key, e.g. discord:1234567890',
  knownChannelsLabel: 'Pick a known channel or enter manually',
  customChannelOption: 'Enter channel key manually…',
  allRoles: 'All roles (*)',
  customRolePlaceholder: 'Or type a role ID and press Enter',
  addCustomRole: 'Add role',
  addRule: 'Add rule',
  removeRule: 'Remove',
  save: 'Save changes',
  saving: 'Saving…',
  saved: 'Saved and active now.',
  saveFailed: 'Save failed',
  reloadError: 'Saved, but reloading running roles failed:',
  nothingChanged: 'No unsaved changes.',
  validationNeedChannel: 'Enter or select a channel key first (e.g. discord:123456).',
  validationNeedRole: 'Select at least one role to deny.',
  validationDuplicate: 'A rule for this channel already exists; edit it above.',
  boundaryTitle: 'Scope and security boundaries',
  boundaryCovers: 'Covered: bridge turn admission & queue drain, /api/v1/history, sessions list/show, ctx (.scope sidecars), speaker/correction logs, team summary & lead handoff, task forum inbound, gate routing & memory push, reflection/scoring, board visibility, lead recall/chanlog/handoff/forward, peek, and wiki export/ingest/profiles.',
  boundaryLimits: 'Limits: this is application-layer isolation. Agents running under the same OS user with unrestricted shell/file tools can still read files directly on disk unless separated by OS accounts (e.g. bothouse guard) or containers. Artifacts written to external stores before enabling isolation are not scrubbed automatically.',
  rulesFileLabel: 'Rules file',
};

const ja: IsolationTexts = {
  title: 'チャンネル隔離',
  subtitle: 'チャンネル単位で指定ロールの記憶、履歴、タスク同期、Wiki 収集・出力、クロスチャンネル参照を遮断します。',
  refresh: '再読み込み',
  loading: '隔離設定を読み込み中…',
  loadFailed: '隔離設定を読み込めません',
  switchHint: '全体スイッチは「機能スイッチ」ページにあります（channel_isolation.enabled、既定オフ）。オフの間は下のルールは効きません。',
  switchLabel: 'チャンネル記憶・コンテキスト隔離',
  statusOn: 'オン',
  statusOff: 'オフ',
  openFeatures: '機能スイッチで切り替える',
  rulesTitle: 'チャンネル別ルール',
  rulesHint: 'チャンネルごとにアクセスを禁止するロールを選択します（"*" は全ロール禁止。共有ワークスペースも稼働ウィンドウ内は連動して隔離されます）。',
  emptyRules: 'チャンネル隔離ルールはまだありません。',
  addTitle: 'ルールを追加',
  channelPlaceholder: 'チャンネルキーを入力（例: discord:1234567890）',
  knownChannelsLabel: '既知のチャンネルを選択または手入力',
  customChannelOption: 'チャンネルキーを手入力…',
  allRoles: 'すべてのロール (*)',
  customRolePlaceholder: 'またはロール ID を入力して Enter',
  addCustomRole: 'ロール追加',
  addRule: 'ルールに追加',
  removeRule: '削除',
  save: '保存する',
  saving: '保存中…',
  saved: '保存して反映しました。',
  saveFailed: '保存失敗',
  reloadError: '保存しましたが実行中ロールの再読み込みに失敗：',
  nothingChanged: '未保存の変更はありません。',
  validationNeedChannel: '先にチャンネルキーを入力または選択してください。',
  validationNeedRole: '禁止するロールを 1 つ以上選択してください。',
  validationDuplicate: 'このチャンネルのルールは既にあります。上で編集してください。',
  boundaryTitle: '適用範囲とセキュリティ境界',
  boundaryCovers: '対象：ブリッジのターン受付・キュー、/api/v1/history、sessions、ctx（.scope）、発言・訂正記録、チーム概要とハンドオフ、タスクフォーラム、gate ルーティング・記憶プッシュ、省察・採点、タスクボード、lead 検索・ログ、peek、wiki 出力・取込。',
  boundaryLimits: '制約：これはアプリケーション層の隔離です。同一 OS ユーザー下でシェル／ファイル読取権限を持つ Agent はディスクを直接読めるため、強固な隔離には OS アカウント分離（bothouse guard 等）やコンテナ分離を併用してください。',
  rulesFileLabel: 'ルールファイル',
};

const all: Record<string, IsolationTexts> = { zh, en, ja };

export const isolationTexts = (lang: string): IsolationTexts => all[(lang || '').toLowerCase().split('-')[0]] ?? en;
