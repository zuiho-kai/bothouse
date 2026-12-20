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
  rulesFileSummary: string;
}

const zh: IsolationTexts = {
  title: '频道隔离',
  subtitle: '选择一个频道，指定哪些角色不能参与对话或查看这里的记录。',
  refresh: '重新读取',
  loading: '正在读取隔离配置…',
  loadFailed: '读取隔离配置失败',
  switchHint: '关闭后保留规则，但不再限制访问。',
  switchLabel: '启用频道隔离',
  statusOn: '已开',
  statusOff: '已关',
  rulesTitle: '隔离规则',
  rulesHint: '选择要屏蔽的角色，或选「所有角色」。添加规则后，打开隔离开关并保存。',
  emptyRules: '还没有配置任何频道隔离规则。',
  addTitle: '新增频道规则',
  channelPlaceholder: '输入频道标识，例如 discord:1234567890',
  knownChannelsLabel: '选择已知频道或手动填写',
  customChannelOption: '手动输入频道标识…',
  allRoles: '所有角色',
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
  boundaryTitle: '隔离能保护什么？',
  boundaryCovers: '被屏蔽的角色不能通过 Bothouse 接收这个频道的消息，也不能从会话、记忆、任务板或知识库查看相关内容。共享工作区在服务这个频道期间也受限制。',
  boundaryLimits: '隔离不会删除之前已同步到其他系统的内容。角色如果有权直接读取本机文件，仍可能看到记录。需要隔离文件时，请使用独立的系统账号或容器。',
  rulesFileLabel: '规则文件',
  rulesFileSummary: '排查用：规则存在哪个文件',
};

const en: IsolationTexts = {
  title: 'Channel isolation',
  subtitle: 'Block selected roles from accessing a channel’s memory, session history, task sync, wiki ingest/export, and cross-channel context.',
  refresh: 'Reload',
  loading: 'Loading isolation settings…',
  loadFailed: 'Could not load isolation settings',
  switchHint: 'Off by default. While it is off, the rules below do nothing.',
  switchLabel: 'Channel memory & context isolation',
  statusOn: 'On',
  statusOff: 'Off',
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
  rulesFileSummary: 'For troubleshooting: where the rules are stored',
};

const ja: IsolationTexts = {
  title: 'チャンネル隔離',
  subtitle: 'チャンネル単位で指定ロールの記憶、履歴、タスク同期、Wiki 収集・出力、クロスチャンネル参照を遮断します。',
  refresh: '再読み込み',
  loading: '隔離設定を読み込み中…',
  loadFailed: '隔離設定を読み込めません',
  switchHint: '既定オフ。オフの間は下のルールは効きません。',
  switchLabel: 'チャンネル記憶・コンテキスト隔離',
  statusOn: 'オン',
  statusOff: 'オフ',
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
  rulesFileSummary: 'トラブル対応用：ルールの保存先',
};

const all: Record<string, IsolationTexts> = { zh, en, ja };

export const isolationTexts = (lang: string): IsolationTexts => all[(lang || '').toLowerCase().split('-')[0]] ?? en;
