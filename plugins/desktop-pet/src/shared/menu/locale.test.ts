import assert from 'node:assert/strict';
import { test } from 'node:test';
import type { Animations } from '../types.ts';
import { buildMemeBranch } from './memes.ts';
import { buildMenuTree, buildMoreBranch, displayMenuBranch } from './tree.ts';
import { languageOptions, isLocalePreference } from '../../locales/index.ts';
import { dicts, getMenuText } from '../../locales/menu/index.ts';

test('menu dictionaries have matching keys and interpolation fields', () => {
  assert.deepEqual(languageOptions.map(({ value }) => value).sort(), Object.keys(dicts).sort());
  assert.ok(languageOptions.every(({ value }) => isLocalePreference(value)));
  assert.ok(isLocalePreference('system'));
  const keys = Object.keys(dicts.zh).sort() as (keyof typeof dicts.zh)[];
  for (const [locale, copy] of Object.entries(dicts)) {
    assert.deepEqual(Object.keys(copy).sort(), keys, locale);
    for (const key of keys) {
      assert.ok(copy[key].trim(), locale + '.' + key);
      assert.deepEqual(copy[key].match(/\{\w+\}/g), dicts.zh[key].match(/\{\w+\}/g), locale + '.' + key);
    }
  }
});

test('menu language follows the preferred locale unless the user overrides it', () => {
  assert.equal(getMenuText(undefined, 'zh-TW').quit, '退出');
  assert.equal(getMenuText('system', 'zh-Hans-CN').quit, '退出');
  assert.equal(getMenuText('system', 'en-GB').quit, 'Quit');
  assert.equal(getMenuText('system', 'ja-JP').quit, 'Quit');
  assert.equal(getMenuText('en', 'zh-CN').quit, 'Quit');
  assert.equal(getMenuText('zh', 'en-US').quit, '退出');
});

test('both menu trees translate built-in labels and keep action values and supplied names', () => {
  const animations: Animations = {
    idle: ['待机动作'],
    turn: [],
    drag: [],
    clicks: [],
    moves: { default: {}, actions: [] },
    categories: [{ id: '自定义动作', weight: 1, actions: ['转一圈'] }],
    events: { workStatus: ['忙碌'] },
  };
  for (const [locale, labels] of [
    ['en', ['Animations', 'Idle', 'Work status', 'Show pet on', 'Desktop only', 'Pictures', 'Other pictures', 'More']],
    ['zh', ['动作', '待机', '工作状态', '显示位置', '仅桌面', '配图', '其他', '更多']],
  ] as const) {
    const text = getMenuText(locale);
    const [actions] = buildMenuTree(animations, text);
    assert.deepEqual(actions, {
      label: labels[0],
      children: [
        { label: labels[1], children: [{ label: '待机动作', anim: '待机动作' }] },
        { label: '自定义动作', children: [{ label: '转一圈', anim: '转一圈' }] },
        { label: labels[2], children: [{ label: '忙碌', anim: '忙碌' }] },
      ],
    });
    const display = displayMenuBranch(text);
    assert.equal(display.label, labels[3]);
    assert.ok(
      display.children.some(
        (item) =>
          'display' in item &&
          item.display === 'desktop' &&
          item.label === labels[4] &&
          item.hint === (locale === 'en' ? '2' : '2 键'),
      ),
    );
    assert.deepEqual(buildMemeBranch({ memes: { 开心: 'a happy face' } }, undefined, text), {
      label: labels[5],
      children: [{ label: labels[6], children: [{ label: '开心', action: 'whisper', image: '开心' }] }],
    });
    assert.deepEqual(buildMoreBranch([{ owner: 'toy', label: '弹弓' }], text), {
      label: labels[7],
      children: [{ owner: 'toy', label: '弹弓', action: 'third-party' }],
    });
  }
});
