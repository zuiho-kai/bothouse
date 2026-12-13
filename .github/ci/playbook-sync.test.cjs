'use strict';
// The team playbook ships in three copies (bridge/contrib/lead): PLAYBOOK.zh-CN.md is the original,
// PLAYBOOK.md its English translation, PLAYBOOK.dsh.zh-CN.md a short version for DSH members.
// A change made to one copy only went unnoticed (#2879 edited the Chinese one; #2886 caught up the
// other two by hand). This runs on every PR (the changes job) and fails, naming the section,
// when the copies' section lists drift apart. It reads the files only; nothing is added to any prompt.
const { test } = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');

const dir = path.join(__dirname, '..', '..', 'bridge', 'contrib', 'lead');
const ZH = 'PLAYBOOK.zh-CN.md';
const EN = 'PLAYBOOK.md';
const DSH = 'PLAYBOOK.dsh.zh-CN.md';

// Chinese section title -> English section title. Adding, removing or renaming a section in the
// Chinese playbook means doing the same in the English one and in this table.
const EN_TITLE = {
  '队友空着，就给她们安排活': 'If a teammate is idle, give her work',
  '多人改同一组文件：先合公共接口': 'Several people editing the same files: merge the shared interface first',
  '通知正在干活的队友：一人一个 @，写「不用停手」': 'Notifying a busy teammate: one @ per person, say "no need to stop"',
  '大活交「工作区」': 'Hand big tasks to a "workspace"',
  '隔离用的命令': 'Isolation commands',
  '审稿和合并': 'Reviews and merging',
  '长任务怎么派': 'Assigning long tasks',
  '表态和叫队友接话': 'Status line and calling a teammate',
  '常驻规则定总量，加一删一': 'Fixed budget for always-on rules: add one, remove one',
};

// Words each copy must carry as written (th matches the task-file heading 停止条件 literally).
const MUST = { [ZH]: ['## 停止条件'], [DSH]: ['「停止条件」'], [EN]: ['`## 停止条件` (Stop conditions)'] };

function sections(name) {
  const text = fs.readFileSync(path.join(dir, name), 'utf8');
  return [...text.matchAll(/^## (.*)$/gm)].map((m) => {
    const hit = /^(\d+)\.\s+(.*)$/.exec(m[1].trim());
    return hit ? { n: Number(hit[1]), title: hit[2].trim() } : { n: NaN, title: m[1].trim() };
  });
}

function numbered(name, list) {
  list.forEach((s, i) => assert.equal(s.n, i + 1,
    `${name}: section ${i + 1} is numbered "${s.n}. ${s.title}"; number sections 1, 2, 3 … in order`));
}

test('the English playbook has the same sections as the Chinese original, in order', () => {
  const zh = sections(ZH);
  const en = sections(EN);
  numbered(ZH, zh);
  numbered(EN, en);
  for (const s of zh) {
    assert.ok(s.title in EN_TITLE,
      `${ZH} §${s.n}「${s.title}」 has no English title: add the section to ${EN} and a line to EN_TITLE in ${path.basename(__filename)}`);
  }
  const want = zh.map((s) => EN_TITLE[s.title]);
  const got = en.map((s) => s.title);
  const i = want.findIndex((t, k) => t !== got[k]);
  const at = i === -1 ? want.length : i;
  assert.ok(i === -1 && got.length === want.length,
    `${EN} differs from ${ZH} at §${at + 1}: Chinese「${zh[at] ? zh[at].title : '(none)'}」 expects "${want[at] ?? '(none)'}", English has "${got[at] ?? '(none)'}"\n`
    + `  ${ZH}: ${zh.length} sections; ${EN}: ${en.length} sections`);
});

test('every section of the DSH playbook is a section of the full one, in the same order', () => {
  const zh = sections(ZH).map((s) => s.title);
  const dsh = sections(DSH);
  numbered(DSH, dsh);
  let from = 0;
  for (const s of dsh) {
    const k = zh.indexOf(s.title);
    assert.ok(k !== -1, `${DSH} §${s.n}「${s.title}」 is not a section of ${ZH}: rename it to the full version's title, or add/rename it there first`);
    assert.ok(k >= from, `${DSH} §${s.n}「${s.title}」 is out of order against ${ZH} (§${k + 1} there)`);
    from = k + 1;
  }
});

test('the fixed section words are in every copy', () => {
  for (const [name, words] of Object.entries(MUST)) {
    const text = fs.readFileSync(path.join(dir, name), 'utf8');
    for (const w of words) assert.ok(text.includes(w), `${name} lacks ${w}`);
  }
});
