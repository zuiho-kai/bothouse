import assert from 'node:assert/strict'
import { Server } from 'node:http'
import test from 'node:test'
import { startDualEntry } from '../examples/dual-entry.mjs'
import { start } from '../start.mjs'

test('both demo listeners discard restricted allocations before publishing their URLs', async t => {
  // Keep real sockets and HTTP. Make the OS report a blocked port on each first bind.
  const address = Server.prototype.address
  const seen = new Set()
  const discarded = new Set()
  t.mock.method(Server.prototype, 'address', function () {
    const bound = address.call(this)
    if (!bound || seen.has(this)) return bound
    seen.add(this)
    this.once('close', () => discarded.add(this))
    return { ...bound, port: seen.size === 1 ? 6000 : 4045 }
  })
  const replies = []
  const room = await startDualEntry({ deliver: reply => replies.push(reply.message) })
  t.after(() => room.close())
  assert.equal(seen.size, 2)
  assert.equal(discarded.size, 2)
  assert.notEqual(new URL(room.url).port, '4045')
  assert.notEqual(new URL(room.demoUrl).port, '6000')
  const state = await (await fetch(room.url + '/api/state?view=desk')).json()
  assert.equal(state.demoChatUrl, room.demoUrl)
  assert.ok((await (await fetch(room.demoUrl)).text()).includes(room.url + '/#chat/claude'))
  await room.send('/帮助')
  assert.match(replies[0], /进度/)
})

test('a fixed port never falls back to a different address', async t => {
  const config = { life: false }
  await assert.rejects(start({ port: 4045, config }), /4045.*浏览器/)
  const room = await start({ port: 0, config })
  const port = Number(new URL(room.url).port)
  try {
    await assert.rejects(start({ port, config }), { code: 'EADDRINUSE' })
  } finally { await room.close() }
  const fixed = await start({ port, config })
  t.after(() => fixed.close())
  assert.equal(fixed.url, room.url)
})
