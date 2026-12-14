import { test } from 'node:test';
import assert from 'node:assert/strict';
import { join } from 'node:path';
import { resolveConfig } from './plugin.mjs';

const base = { dataDir: '/x', workspacePath: '/w' };
const scope = JSON.stringify({ version: 1, project: 'lead', session_key: '', channel: '', team_dir: '/srv/team', memory_index: '/srv/wiki/MEMORY.md' });

test('#3041: the bridge runtime scope gives the host its team dir and memory wiki', () => {
  const c = resolveConfig(base, { HOME: '/h', CC_TEAM_RUNTIME: scope });
  assert.equal(c.boardDir, '/srv/team');
  assert.equal(c.teamStatusDir, '/srv/team');
  assert.equal(c.wikiDir, '/srv/wiki');
});

test('#3041: explicit config and the older env switches still win over the scope', () => {
  const env = { HOME: '/h', CC_TEAM_RUNTIME: scope, BOARD_DIR: '/tmp/board', CONEST_WIKI_DIR: '/tmp/wiki' };
  assert.equal(resolveConfig(base, env).boardDir, '/tmp/board');
  assert.equal(resolveConfig(base, env).wikiDir, '/tmp/wiki');
  assert.equal(resolveConfig({ ...base, boardDir: '/cfg/board', wikiDir: '/cfg/wiki' }, env).boardDir, '/cfg/board');
  assert.equal(resolveConfig({ ...base, boardDir: '/cfg/board', wikiDir: '/cfg/wiki' }, env).wikiDir, '/cfg/wiki');
});

test('#3041: no scope keeps the old defaults; a bad scope is refused', () => {
  const c = resolveConfig(base, { HOME: '/h' });
  assert.equal(c.boardDir, undefined);
  assert.equal(c.wikiDir, join('/h', 'wiki'));
  assert.throws(() => resolveConfig(base, { HOME: '/h', CC_TEAM_RUNTIME: '{"version":2}' }), /version 1/);
  assert.throws(() => resolveConfig(base, { HOME: '/h', CC_TEAM_RUNTIME: '{"version":1,"team_dir":"rel"}' }), /absolute/);
});
