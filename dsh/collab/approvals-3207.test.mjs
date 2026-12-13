// #3207 C: a bridge tool's approval line is shown as the card's purpose, not as a command.
import test from 'node:test';
import assert from 'node:assert/strict';
import { ChannelApprovals, parseCard, permissionPurpose } from './approvals.mjs';

const browser = '⚠️ **权限请求**\n\nAgent 请求使用 **bothouse_browser_open**：\n\n```\n要用浏览器打开 https://example.com\n```\n\n回复 **允许** / **拒绝**';
const computer = '⚠️ **权限请求**\n\nAgent 请求使用 **bothouse_computer_click**：\n\n```\n要操作「访达」\n```\n\n回复 **允许** / **拒绝**';
const native = '⚠️ **权限请求**\n\nAgent 请求使用 **Bash**：\n\n```\nrm -rf /tmp/x\n```\n\n回复 **允许** / **拒绝**';

test('permissionPurpose reads a bridge tool approval line', () => {
  assert.equal(permissionPurpose(browser), '要用浏览器打开 https://example.com');
  assert.equal(permissionPurpose(computer), '要操作「访达」');
});

test('permissionPurpose leaves native commands and raw JSON in the code block', () => {
  assert.equal(permissionPurpose(native), undefined);
  assert.equal(permissionPurpose('x **bothouse_x**\n```\n{"app":"Finder"}\n```'), undefined);
  assert.equal(permissionPurpose(undefined), undefined);
});

test('a permission card keeps the purpose it was opened with', () => {
  const posted = [];
  const hub = {
    post(room, message) {
      const row = { id: posted.length + 1, ...message };
      posted.push(row);
      return { message: row };
    },
    store: { room: () => undefined },
  };
  ChannelApprovals.of(hub).open({ room: 1, author: { id: 'a', name: 'A' }, text: browser, purpose: permissionPurpose(browser) });
  ChannelApprovals.of(hub).open({ room: 1, author: { id: 'a', name: 'A' }, text: native });
  assert.equal(parseCard(posted[0].card).purpose, '要用浏览器打开 https://example.com');
  assert.equal(parseCard(posted[1].card).purpose, undefined);
});
