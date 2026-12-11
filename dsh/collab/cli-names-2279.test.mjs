// #2279 (user 12-03「应该是codex cli和antigravity cli吧 写清楚」): CLI members carry the products' own names,
// and Antigravity CLI (command `agy`, bridge agent_type antigravity) is detected, seeded, applied and logged in.
import test from 'node:test';
import assert from 'node:assert/strict';
import { EventEmitter } from 'node:events';
import { mkdtempSync } from 'node:fs';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { Store } from './store.mjs';
import { Hub } from './hub.mjs';
import { CLIS, CLI_NAMES, Roster } from './roster.mjs';
import { detectClis, CLI_BINS } from './clis.mjs';
import { AGENT_TYPES, memberRole } from './bridge.mjs';
import { CliLogin } from './cli-login.mjs';

function roster() {
  const store = new Store(':memory:'); store.ensureRoom(1, 'general');
  const hub = new Hub(store, { warn() {}, info() {} });
  const r = new Roster(hub, { putMember(m) { hub.setMember({ ...m, kind: 'dsh' }); }, dropMember(id) { hub.removeMember(id); } }, undefined);
  r.load([]);
  return { store, hub, r };
}

test('#2279 the CLI names are the products\' full names; Antigravity CLI is one of them', () => {
  assert.deepEqual(CLIS, ['claude', 'codex', 'antigravity', 'gemini']);
  assert.deepEqual(CLI_NAMES, { claude: 'Claude Code', codex: 'Codex CLI', antigravity: 'Antigravity CLI', gemini: 'Gemini CLI' });
});

test('#2279 Antigravity CLI is looked up as agy', async () => {
  assert.equal(CLI_BINS.antigravity, 'agy');
  const asked = [];
  const found = await detectClis(async name => { asked.push(name); return { agy: '/x/agy', codex: '/x/codex' }[name]; });
  assert.ok(asked.includes('agy') && !asked.includes('antigravity'));
  assert.deepEqual(found, [{ cli: 'codex', path: '/x/codex' }, { cli: 'antigravity', path: '/x/agy' }]);
});

test('#2279 first start seeds Claude Code, Codex CLI, Antigravity CLI under their full names; the apply runs antigravity', async () => {
  const { store, r } = roster();
  const added = await r.seedDefaults(join(mkdtempSync(join(tmpdir(), 'seed-')), 'd.json'),
    async () => [{ cli: 'antigravity' }, { cli: 'codex' }, { cli: 'claude' }], undefined, undefined, { dsh: false });
  assert.deepEqual(added, ['Claude Code', 'Codex CLI', 'Antigravity CLI']);
  const agy = store.members().find(m => m.cli === 'antigravity');
  assert.equal(agy.name, 'Antigravity CLI');
  assert.equal(AGENT_TYPES.antigravity, 'antigravity');
  assert.equal(memberRole({ id: agy.id, name: agy.name, cli: 'antigravity' }).agent_type, 'antigravity');
});

test('#2279 a spaced name is only a CLI product name (and its -N); a second Codex CLI is Codex CLI-2', async () => {
  const { r } = roster();
  assert.equal((await r.create({ name: 'Codex CLI', cli: 'codex', persona: '', nameCustomized: false })).name, 'Codex CLI');
  assert.equal((await r.create({ name: 'Codex CLI', cli: 'codex', persona: '', nameCustomized: false })).name, 'Codex CLI-2');
  await assert.rejects(r.create({ name: 'My Bot', cli: 'codex', persona: '' }), /without spaces/);
});

test('#2279 Antigravity CLI has no background login: a terminal opens with agy typed in, then the check is asked', async () => {
  let logged = false;
  const opened = [];
  const login = new CliLogin({
    check: () => ({ antigravity: logged ? 'logged_in' : 'not_logged_in' }),
    spawn: () => { const c = new EventEmitter(); c.kill = () => {}; return c; },
    platform: 'darwin', pollMs: 5,
    terminal: (cmd) => { opened.push(cmd); setTimeout(() => { logged = true; }, 20); return true; },
  });
  assert.equal(await login.start('antigravity'), 'logged_in');
  assert.deepEqual(opened, ['agy']);
});

test('#2279 a friend device may not re-check or log in this machine\'s CLIs', async () => {
  const { guestMay } = await import('./plugin.mjs');
  for (const p of ['/collab/api/clis/check', '/collab/api/clis/login', '/collab/api/clis/dsh-api']) assert.equal(guestMay('POST', p, () => false), false, p);
});

// #2384 (user 12-05「DShcli大部分人都是接官方的API或者是中转站API」): a DSH CLI that is not logged in has no sign-in to run; the page's
// 接 API form posts mode + key (+ address for a relay) and the bridge's refusal text reaches the page.
test('#2384 Bridge.api passes the bridge\'s error text; the page offers 接 API for DSH CLI only', async () => {
  const { createServer } = await import('node:http');
  const { mkdtempSync, writeFileSync, readFileSync } = await import('node:fs');
  const { tmpdir } = await import('node:os');
  const { join } = await import('node:path');
  const { Bridge } = await import('./bridge.mjs');
  let got;
  const srv = createServer((req, res) => {
    let b = ''; req.on('data', d => { b += d; });
    req.on('end', () => {
      got = { url: req.url, body: b };
      res.writeHead(400, { 'content-type': 'application/json' }); res.end(JSON.stringify({ ok: false, error: 'API Key 不能为空' }));
    });
  });
  await new Promise(r => srv.listen(0, '127.0.0.1', r));
  const dir = mkdtempSync(join(tmpdir(), 'bridge-2384-'));
  const configFile = join(dir, 'config.toml');
  writeFileSync(configFile, `[management]\nenabled = true\nhost = "127.0.0.1"\nport = ${srv.address().port}\ntoken = "t"\n`);
  try {
    const b = new Bridge({ dataDir: dir, configFile, members: () => [], env: { PATH: dir, HOME: dir } });
    const r = await b.api('POST', 'setup/dsh/api', { mode: 'relay', api_key: '', base_url: 'https://x.example' });
    assert.equal(r.ok, false);
    assert.equal(r.error, 'API Key 不能为空');
    assert.equal(got.url, '/api/v1/setup/dsh/api');
  } finally { srv.close(); }
  // The channel page (client-ui-discord guide/) posts the 接 API form here.
  const guide = readFileSync(new URL('../packages/client-ui-discord/src/client/guide/cli-source.ts', import.meta.url), 'utf8');
  assert.match(guide, /collab\/api\/clis\/dsh-api/);
});

test('#3016 memberRole preserves agent_type for dsh and non-4 CLIs; hub exposes cli/model for bot members and roleQuota checks voter', async () => {
  const { createServer } = await import('node:http');
  const { writeFileSync } = await import('node:fs');
  const { Bridge } = await import('./bridge.mjs');
  const { CloudWebGateway } = await import('./cloudweb.mjs');
  for (const [cli, want] of [['dsh', 'dsh'], ['opencode', 'opencode'], ['cursor', 'cursor'], ['copilot', 'copilot'], ['kimi', 'kimi'], ['custom-cli', 'custom-cli']]) {
    assert.equal(memberRole({ id: cli, name: cli, cli }).agent_type, want);
  }

  const store = new Store(':memory:');
  store.ensureRoom(1, 'general');
  const hub = new Hub(store, { warn() {}, info() {} });
  const gw = new CloudWebGateway(hub, { token: 't', logger: { warn() {}, info() {} } });
  const fakeWs = { send() {}, close() {} };
  gw.register(
    fakeWs,
    new URL('http://127.0.0.1/cloud-web/ws?bot=bot-agy&name=Antigravity'),
    { type: 'register', project: 'proj-agy', metadata: { agent_type: 'antigravity', model: 'claude-opus-4-6-thinking' } },
    { shared: true },
  );
  const view = hub.memberView().find(m => m.id === 'bot-agy');
  assert.equal(view.kind, 'bot');
  assert.equal(view.cli, 'antigravity');
  assert.equal(view.model, 'claude-opus-4-6-thinking');
  const stored = hub.members.get('bot-agy');

  const srv = createServer((req, res) => {
    if (req.url === '/api/v1/roles') {
      res.writeHead(200, { 'content-type': 'application/json' });
      res.end(JSON.stringify({ ok: true, data: { roles: [{ name: 'proj-agy', quota: { windows: [{ name: '5h', used_percent: 25 }] } }] } }));
      return;
    }
    res.writeHead(404); res.end();
  });
  await new Promise(r => srv.listen(0, '127.0.0.1', r));
  const dir = mkdtempSync(join(tmpdir(), 'bridge-3016-'));
  const configFile = join(dir, 'config.toml');
  writeFileSync(configFile, `[management]\nenabled = true\nhost = "127.0.0.1"\nport = ${srv.address().port}\ntoken = "t"\n`);
  try {
    const b = new Bridge({ dataDir: dir, configFile, members: () => [], env: { PATH: dir, HOME: dir } });
    const quota = await b.roleQuota('bot-agy', stored.voter);
    assert.deepEqual(quota, { windows: [{ name: '5h', used_percent: 25 }] });
  } finally { srv.close(); }
});

test('member quota snapshot reads roles once and shares an account lookup across aliases', async () => {
  const { Bridge } = await import('./bridge.mjs');
  const bridge = new Bridge({ configFile: join(tmpdir(), 'unused-quota-fixture.toml') });
  const calls = [];
  const window = { name: 'weekly', used_percent: 25 };
  const balance = { kind: 'api', balance: { amount: 0, currency: 'USD' } };
  bridge.api = async (_, path) => {
    calls.push(path);
    if (path === 'roles') return { ok: true, data: { roles: [
      { name: 'relay', quota: { kind: 'api' } },
      { name: 'plan', quota: { windows: [window] } },
    ] } };
    if (path === 'roles/relay/balance') return { ok: true, data: { quota: balance } };
  };
  assert.deepEqual(await bridge.roleQuotas([
    { id: 'relay' },
    { id: 'also-relay', voter: 'relay' },
    { id: 'plan' },
    { id: 'unmeasured' },
  ]), { relay: balance, 'also-relay': balance, plan: { windows: [window] }, unmeasured: null });
  assert.deepEqual(calls, ['roles', 'roles/relay/balance']);
});
