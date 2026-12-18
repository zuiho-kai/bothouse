import assert from 'node:assert/strict'
import { DatabaseSync } from 'node:sqlite'
import test from 'node:test'
import { createHome } from '../home.mjs'
import { receiptGroups, renderReceiptBundle } from '../web/receipt-bundle.mjs'

const at = new Date(2026, 11, 1, 12).getTime()
const receipt = id => ({ id, role:'gpt', from:'notice', channel:'hive', group:'a', delivered:true,
  at, text:'「行程」已收到结果，待你核对。\n#' + id })

test('chat evidence groups only adjacent explicit deliveries and preserves every original row', t => {
  const db = new DatabaseSync(':memory:')
  t.after(() => db.close())
  const home = createHome(db, () => at)
  const say = (group, delivered) => home.say('me', 'gpt', 'notice', '「行程」已收到回复，待你核对。', {
    channel:'hive', evidence:[{ group, delivered }],
  })
  say('a', true)
  say('a', true)
  say('a') // A private message or a legacy notice with exactly the same wording.
  say('a', true)
  say('b', true)
  say('b', true)
  say('a', true)
  const list = home.messages('me', 'gpt')
  const grouped = receiptGroups(list)
  assert.deepEqual(grouped.map(run => run.map(m => m.id)), [[1,2],[3],[4],[5,6],[7]])
  grouped.flat().forEach((m, i) => assert.equal(m, list[i]))
})

test('failures, decisions, progress, ordinary chat, role and calendar boundaries split a run', () => {
  for (const patch of [
    { delivered:false, text:'执行失败' }, { delivered:undefined, text:'待你决定' },
    { delivered:undefined, text:'有任务接单已满 1 分钟。' }, { delivered:undefined, text:'下一步由其他人复核。' },
    { delivered:'true' }, { group:undefined }, { channel:'job' }, { from:'user' }, { from:'assistant' },
    { role:'claude' }, { at:new Date(2026, 11, 2).getTime() },
  ]) {
    const list = [receipt(1), { ...receipt(2), ...patch }, receipt(3)]
    assert.deepEqual(receiptGroups(list), list.map(m => [m]))
  }
  assert.deepEqual(receiptGroups([]), [])
})

test('a native disclosure reuses each whole message bubble and stays open across a sliding chat window', () => {
  const host = {
    ownerDocument:{ createElement:tag => ({ tag, append(...children) { this.children = children } }) },
    querySelector:() => null,
  }
  const groups = [{ id:'a', title:'行程' }]
  const rows = [receipt(1), receipt(2), receipt(3)]
  const bubbles = new Map(rows.map(m => [m, { text:m.text, group:m.group, id:m.id }]))
  const render = run => renderReceiptBundle(run, groups, host, m => bubbles.get(m))
  assert.equal(render([rows[0]]), bubbles.get(rows[0]))
  const details = render(rows)
  assert.equal(details.tag, 'details')
  assert.equal(details.open, false)
  const [summary, ...articles] = details.children
  assert.equal(summary.tag, 'summary')
  assert.equal(summary.textContent, '行程群 · 3 条结果')
  articles.forEach((node, i) => assert.equal(node, bubbles.get(rows[i])))
  assert.equal(articles.length, rows.length)
  host.querySelector = selector => selector === '.receipt-bundle[open] article[data-id="2"]'
  groups[0].title = '行程群'
  const refreshed = render(rows.slice(1))
  assert.equal(refreshed.open, true)
  assert.equal(refreshed.children[0].textContent, '行程群 · 2 条结果')
})
