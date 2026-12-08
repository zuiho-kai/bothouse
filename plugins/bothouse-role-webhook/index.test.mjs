import { test } from 'node:test';
import assert from 'node:assert/strict';
import { once } from 'node:events';
import { createServer } from 'node:http';
import { apply, bodyFor, lineFor, name } from './index.mjs';

const ev = { type: 'error', role_key: 'bridge:deep', role: { display_name: '龙娘' } };
test('line names the role and the status', () => assert.equal(lineFor(ev), '龙娘 出错了'));
test('each format puts the line where that webhook reads it', () => {
  assert.deepEqual(bodyFor('discord', ev), { content: '龙娘 出错了' });
  assert.deepEqual(bodyFor('slack', ev), { text: '龙娘 出错了' });
  assert.deepEqual(bodyFor('feishu', ev), { msg_type: 'text', content: { text: '龙娘 出错了' } });
  assert.equal(bodyFor('json', ev).event, ev);
});

test('a stalled webhook warns and delivers the next role event', { timeout: 5000 }, async (t) => {
  const timeout = AbortSignal.timeout;
  t.mock.method(AbortSignal, 'timeout', (ms) => timeout(ms === 10_000 ? 500 : ms));

  const completed = { type: 'celebrate', role_key: 'bridge:codex', role: { display_name: '鲸鱼娘' } };
  const events = [ev, completed];
  const bindings = Object.fromEntries(events.map((event) => [
    event.role_key, [{ plugin_id: name, enabled: true }],
  ]));
  const payloads = [];
  const warnings = [];
  const { promise: delivered, resolve: finish } = Promise.withResolvers();

  const server = createServer(async (req, res) => {
    if (req.url === '/api/v1/roles/events') {
      res.writeHead(200, { 'Content-Type': 'text/event-stream' });
      res.write('event: snapshot\ndata: {"roles":[]}\n\n');
      for (const event of events) res.write(`event: ${event.type}\ndata: ${JSON.stringify(event)}\n\n`);
      return;
    }
    if (req.url === '/api/v1/plugins/role-bindings') {
      res.end(JSON.stringify({ data: { bindings } }));
      return;
    }

    req.setEncoding('utf8');
    let body = '';
    for await (const chunk of req) body += chunk;
    payloads.push(JSON.parse(body));
    if (payloads.length === 1) return; // Leave the first POST unanswered.
    res.writeHead(204).end(finish);
  });
  await once(server.listen(0, '127.0.0.1'), 'listening');

  let stop;
  t.after(() => {
    stop();
    const closed = once(server, 'close');
    server.close();
    server.closeAllConnections();
    return closed;
  });
  const bridge = `http://127.0.0.1:${server.address().port}`;
  apply({ logger: { warn: (message) => warnings.push(message) }, effect: (setup) => { stop = setup(); } }, {
    bridge, url: `${bridge}/webhook`, format: 'slack',
  });

  await delivered;
  assert.deepEqual(payloads, [{ text: '龙娘 出错了' }, { text: '鲸鱼娘 交活了' }]);
  assert.match(warnings[0] ?? '', /^bothouse-role-webhook: handler failed: .*timeout/i);
});
