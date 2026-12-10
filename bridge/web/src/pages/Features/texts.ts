/** 功能开关页 (#1861) copy. zh / en / ja like the 闸门设置 page (Gate/texts.ts); English otherwise.
 * The switches' own names and descriptions come from the bridge's registry. */

export interface FeatureTexts {
  title: string
  subtitle: string
  refresh: string
  loading: string
  loadFailed: string
  globalTitle: string
  globalHint: string
  rolesTitle: string
  rolesHint: string
  switchCol: string
  on: string
  off: string
  defaultOn: string
  defaultOff: string
  needsRestart: string
  pending: string
  pendingBanner: (n: number) => string
  saved: string
  savedRestart: string
  saveFailed: string
  reloadError: string
  inverted: string
  keyDetails: string
  configureIsolation: string
  /** #2447: the model service behind the vector / rerank switches */
  service: Record<'off' | 'installing' | 'downloading' | 'starting' | 'ready' | 'failed', string>
  resident: string
  idleUnload: string
  external: string
}

const zh: FeatureTexts = {
  title: '功能开关',
  subtitle: '这里集中开关桥的各项功能。点开或关上后会写进配置；标了「改后要重启」的，重启桥才生效。',
  refresh: '重新读一遍',
  loading: '正在读开关…',
  loadFailed: '读不到开关',
  globalTitle: '全局',
  globalHint: '对所有角色都生效。',
  rolesTitle: '各角色',
  rolesHint: '每个角色各管各的，一列一个角色。',
  switchCol: '功能',
  on: '开',
  off: '关',
  defaultOn: '默认开',
  defaultOff: '默认关',
  needsRestart: '改后要重启',
  pending: '待重启',
  pendingBanner: (n) => `有 ${n} 项已经写进配置，但运行中的桥还是旧值，重启桥以后才生效（系统页右上角可以重启）。`,
  saved: '已保存，马上生效。',
  savedRestart: '已保存。这一项要重启桥以后才生效。',
  saveFailed: '没存上',
  reloadError: '配置存上了，但运行中的角色没读进去：',
  inverted: '配置里反着写',
  keyDetails: '键名',
  configureIsolation: '配置频道规则 →',
  service: { off: '没开', installing: '正在装依赖', downloading: '正在下模型', starting: '正在启动', ready: '就绪', failed: '没起来' },
  resident: '内存够，模型常驻',
  idleUnload: '空闲 5 分钟卸载模型',
  external: '用本机已在跑的服务',
}

const en: FeatureTexts = {
  title: 'Feature switches',
  subtitle: 'All bridge feature switches in one place. A click writes the configuration; switches marked as needing a restart apply after the bridge restarts.',
  refresh: 'Reload',
  loading: 'Reading the switches…',
  loadFailed: 'Could not read the switches',
  globalTitle: 'Global',
  globalHint: 'Apply to every role.',
  rolesTitle: 'Per role',
  rolesHint: 'Each role has its own; one column per role.',
  switchCol: 'Feature',
  on: 'On',
  off: 'Off',
  defaultOn: 'default on',
  defaultOff: 'default off',
  needsRestart: 'needs a restart',
  pending: 'restart pending',
  pendingBanner: (n) => `${n} switch${n === 1 ? ' is' : 'es are'} written to config.toml but the running bridge still has the old value: restart it to apply (System page, top right).`,
  saved: 'Saved, in effect now.',
  savedRestart: 'Saved. This one takes effect after a restart.',
  saveFailed: 'Not saved',
  reloadError: 'Saved, but the running roles did not reload:',
  inverted: 'inverted in config',
  keyDetails: 'config key',
  configureIsolation: 'Configure rules →',
  service: { off: 'off', installing: 'installing dependencies', downloading: 'downloading the model', starting: 'starting', ready: 'ready', failed: 'not running' },
  resident: 'models stay loaded (enough memory)',
  idleUnload: 'models unloaded after 5 idle minutes',
  external: 'using the service already running here',
}

const ja: FeatureTexts = {
  title: '機能スイッチ',
  subtitle: 'ブリッジの機能スイッチをここでまとめて切り替えられます。クリックすると設定に保存され、「再起動が必要」のものはブリッジの再起動後に有効になります。',
  refresh: '再読み込み',
  loading: 'スイッチを読み込み中…',
  loadFailed: 'スイッチを読み込めません',
  globalTitle: '全体',
  globalHint: 'すべてのロールに適用されます。',
  rolesTitle: 'ロールごと',
  rolesHint: 'ロールごとに別々です。1 列が 1 ロール。',
  switchCol: '機能',
  on: 'オン',
  off: 'オフ',
  defaultOn: '既定オン',
  defaultOff: '既定オフ',
  needsRestart: '変更後は再起動が必要',
  pending: '再起動待ち',
  pendingBanner: (n) => `${n} 件は設定に書き込み済みですが、動作中のブリッジは古い値のままです。再起動後に有効になります（システムページ右上）。`,
  saved: '保存しました。すぐ有効です。',
  savedRestart: '保存しました。再起動後に有効になります。',
  saveFailed: '保存できません',
  reloadError: '保存しましたが、動作中のロールが再読み込みできません：',
  inverted: '設定では逆に書く',
  keyDetails: 'キー名',
  configureIsolation: 'ルールを設定 →',
  service: { off: 'オフ', installing: '依存関係をインストール中', downloading: 'モデルをダウンロード中', starting: '起動中', ready: '準備完了', failed: '起動していません' },
  resident: 'メモリが十分なのでモデル常駐',
  idleUnload: '5 分間使わないとモデルを解放',
  external: '既に動いているサービスを使用',
}

const all: Record<string, FeatureTexts> = { zh, en, ja }

/** Copy for the 功能开关 page; unknown languages get English. */
export const featureTexts = (lang: string): FeatureTexts => all[(lang || '').toLowerCase().split('-')[0]] ?? en
