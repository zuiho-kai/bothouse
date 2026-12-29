// @ts-expect-error The project intentionally does not depend on Node type declarations.
import { readdirSync, readFileSync } from 'node:fs';
// @ts-expect-error The project intentionally does not depend on Node type declarations.
import { join, resolve } from 'node:path';
import ts from 'typescript';
import { describe, expect, it } from 'vitest';
import en from './locales/en.json';
import zh from './locales/zh.json';
import zhTW from './locales/zh-TW.json';
import ja from './locales/ja.json';
import es from './locales/es.json';
import ko from './locales/ko.json';
import ru from './locales/ru.json';

declare const __dirname: string;

// 2026-11-06 独立验收：删掉 en.json / ko.json 里新增的四个键，99 条用例照样全绿、lint 也过，
// 全仓没有语言包一致性检查。这组用例补的就是这道护栏。

type Tree = { [k: string]: string | Tree };
const dicts: Record<string, Tree> = { en, zh, 'zh-TW': zhTW, ja, es, ko, ru };

function flatten(tree: Tree, prefix = ''): string[] {
  return Object.entries(tree).flatMap(([k, v]) => {
    const key = prefix ? `${prefix}.${k}` : k;
    return typeof v === 'object' && v !== null ? flatten(v as Tree, key) : [key];
  });
}

// 额度页这轮新增/改名的键：每种语言都得有，少一个用户就会看到键名本身。
const USAGE_KEYS = [
  'usage.quickFilters',
  'usage.presetToday',
  'usage.presetThisWeek',
  'usage.presetThisMonth',
  'usage.presetLast7Days',
  'usage.presetPastYear',
  'usage.presetPastYearHint',
  'usage.tokenBreakdown',
];

// #1376: the plugins page's package-kind labels. They live in the locale files (the rest of that
// page keeps its zh/en/ja table), so all seven must carry them or a user sees the key name.
const PLUGIN_KEYS = ['plugins.stateClientUi', 'plugins.clientUiNote', 'plugins.petDownloadNote'];

describe('locale files stay in step', () => {
  it.each(Object.keys(dicts))('%s covers the task board and retry action', lang => {
    const keys = new Set(flatten(dicts[lang]));
    const required = ['common.retry', ...flatten(en.globalTasks, 'globalTasks')];
    expect(required.filter(key => !keys.has(key))).toEqual([]);
  });

  it.each(Object.keys(dicts))('%s has every usage quick-filter key', lang => {
    const keys = new Set(flatten(dicts[lang]));
    expect(USAGE_KEYS.filter(k => !keys.has(k))).toEqual([]);
  });

  it.each(Object.keys(dicts))('%s has every plugin package-kind key', lang => {
    const keys = new Set(flatten(dicts[lang]));
    expect(PLUGIN_KEYS.filter(k => !keys.has(k))).toEqual([]);
  });

  // QQ 面板的三种状态各有一句标题一句提示，少一种语言就会出现键名本身。
  const QQ_STATE_KEYS = [
    'qq.stateRestart',
    'qq.stateRestartHint',
    'qq.stateOffline',
    'qq.stateOfflineHint',
    'qq.stateConnected',
    'qq.stateConnectedHint',
  ];

  it.each(Object.keys(dicts))('%s has every QQ connection-state key', lang => {
    const keys = new Set(flatten(dicts[lang]));
    expect(QQ_STATE_KEYS.filter(k => !keys.has(k))).toEqual([]);
  });

  // QQ 面板「保存了但没有改动」时显示 common.saved；这个键曾经七种语言全缺，
  // 用户看到的是键名本身（2026-11-11 隔离实例走查发现，#710）。
  it.each(Object.keys(dicts))('%s has common.saved for the QQ panel note', lang => {
    expect(flatten(dicts[lang])).toContain('common.saved');
  });

  it.each(Object.keys(dicts))('%s has nav.isolation for channel isolation page', lang => {
    expect(flatten(dicts[lang])).toContain('nav.isolation');
  });

  it.each(Object.keys(dicts))('%s has no key that en.json does not have', lang => {
    const english = new Set(flatten(dicts.en));
    expect(flatten(dicts[lang]).filter(k => !english.has(k))).toEqual([]);
  });

  it.each(Object.keys(dicts))('%s no longer offers the old "all" preset', lang => {
    // 「全部」实际只能查到一年，已改名为「近一年」；旧键留着就会有人又把它接回去。
    expect(flatten(dicts[lang]).filter(k => k.includes('presetAll'))).toEqual([]);
  });

  const PANEL_PAGE_KEYS = [
    'desktop.channels', 'desktop.inbox', 'desktop.tasks', 'desktop.team',
    'desktop.memory', 'desktop.devices', 'desktop.settings', 'desktop.nav',
    'devices.title', 'devices.subtitle', 'devices.noDevices',
    'roles.subtitle', 'roles.noRoles', 'roles.membersIntentOff', 'roles.openDeveloperPortal',
    'projects.select', 'projects.preview', 'projects.noPlatforms', 'projects.on', 'projects.off',
    'projects.connected', 'projects.disconnected', 'projects.openDetail', 'projects.searchPlaceholder',
    'projects.view', 'projects.viewGrid', 'projects.viewList', 'projects.heartbeatOn',
    'projects.withSessions', 'projects.noMatch', 'projects.noMatchHint', 'projects.unselectAll',
    'projects.selectAll', 'projects.selectedHint', 'projects.clearSelection', 'projects.deleteFailed',
    'projects.deleteNeedsRestart', 'projects.deleteBody',
    'sessions.select', 'sessions.preview', 'sessions.lastMessage', 'sessions.searchPlaceholder',
    'sessions.view', 'sessions.viewCards', 'sessions.viewRows', 'sessions.liveOnly',
    'sessions.withMessages', 'sessions.emptyHint', 'sessions.noMatch', 'sessions.noMatchHint',
    'sessions.selectedHint', 'sessions.deleteFailed', 'sessions.deleteTitle', 'sessions.deleteBody',
    'common.name', 'common.deleting', 'common.clearSearch',
    'setup.acpCommand',
    'chat.unsupportedMessage', 'chat.send', 'chat.sessionUnavailable', 'chat.user', 'chat.chat',
    'skills.global', 'skills.managed', 'skills.pending', 'skills.awaiting', 'skills.learned',
    'skills.uses', 'skills.unknown', 'skills.approve', 'skills.enabled', 'skills.view', 'skills.edit',
    'skills.delete', 'skills.deleteConfirm', 'skills.body', 'skills.installUnavailable',
    'skills.installed', 'skills.install',
  ];

  it.each(['zh-TW', 'ja', 'es', 'ko', 'ru'])('%s has every key added for the panel pages', lang => {
    const keys = new Set(flatten(dicts[lang]));
    expect(PANEL_PAGE_KEYS.filter(key => !keys.has(key))).toEqual([]);
  });

  it.each(Object.keys(dicts))('%s covers the desktop settings and quota copy', lang => {
    const keys = new Set(flatten(dicts[lang]));
    const required = flatten(dicts.en).filter(key =>
      /^(settings\.(home\.|review)|desktopQuota\.|autostart\.)/.test(key),
    );
    required.push(
      'desktop.channelsFailed', 'desktop.memoryTitle', 'roles.settings', 'common.saved',
      ...['apps', 'features', 'forum', 'gate', 'imageGen', 'isolation', 'library', 'models',
        'plugins', 'providers', 'roles', 'sessions', 'skills', 'system', 'usage', 'wikiGalaxy'].map(key => 'nav.' + key),
    );
    expect(required.filter(key => !keys.has(key))).toEqual([]);
  });

  it('en.json and zh.json cover literal translation keys in src', () => {
    const src = resolve(__dirname, '..');
    const keys = new Map<string, boolean>();
    for (const file of readdirSync(src, { recursive: true }) as string[]) {
      if (!/\.tsx?$/.test(file) || /\.test\./.test(file)) continue;
      const source = ts.createSourceFile(file, readFileSync(join(src, file), 'utf8'), ts.ScriptTarget.Latest);

      function visit(node: ts.Node) {
        if (ts.isCallExpression(node)) {
          let callee: ts.Expression = node.expression;
          while (ts.isParenthesizedExpression(callee) || ts.isAsExpression(callee)) callee = callee.expression;
          const [key, ...rest] = node.arguments;
          if (ts.isIdentifier(callee) && callee.text === 't' && key && ts.isStringLiteralLike(key)) {
            // i18next takes options as the 2nd argument, or as the 3rd after a default value.
            const hasCount = rest.slice(0, 2).some(options => ts.isObjectLiteralExpression(options) && options.properties.some(prop =>
              (ts.isPropertyAssignment(prop) || ts.isShorthandPropertyAssignment(prop)) &&
              (ts.isIdentifier(prop.name) || ts.isStringLiteral(prop.name)) && prop.name.text === 'count',
            ));
            // A single call without count requires the base key.
            keys.set(key.text, (keys.get(key.text) ?? true) && hasCount);
          }
        }
        ts.forEachChild(node, visit);
      }

      visit(source);
    }

    const used = [...keys.keys()].sort();
    const missing = Object.entries({ en, zh }).flatMap(([lang, dict]) => {
      const available = new Set(flatten(dict));
      const plurals = new Intl.PluralRules(lang).resolvedOptions().pluralCategories;
      return used
        .filter(key => !available.has(key) && !(keys.get(key) && plurals.every(form => available.has(`${key}_${form}`))))
        .map(key => `${lang}.json: ${key}`);
    });
    expect(missing.length, `Missing literal translation keys:\n${missing.join('\n')}`).toBe(0);
  });
});
