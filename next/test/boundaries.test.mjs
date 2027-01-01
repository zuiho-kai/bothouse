import assert from 'node:assert/strict'
import { registerHooks } from 'node:module'
import { test } from 'node:test'
import { DatabaseSync } from 'node:sqlite'

// Inspect actual Node imports, including dynamic ones. This test runs in a fresh
// process so earlier imports cannot hide a dependency on an optional provider.
test('ordinary chat starts without the old bridge, worker processes, IM or model adapters', async () => {
  const base = new URL('../', import.meta.url).href
  const imports = []
  const hook = registerHooks({
    resolve(specifier, context, resolve) {
      const result = resolve(specifier, context)
      if (!result.url.startsWith('node:')) imports.push([context.parentURL, result.url])
      return result
    },
  })
  try {
    const { compose } = await import('../app.mjs')
    using db = new DatabaseSync(':memory:')
    const app = await compose(db, { life:false })
    app.start()
    try {
      const before = app.state('me').jobs
      const { reply } = await app.handle('me','chat',{ role:'gpt', text:'你好' })
      assert.match(reply, /GPT/)
      assert.deepEqual(app.state('me').jobs, before)
    } finally { await app.stop() }
    assert.ok(imports.length)
    for (const [from, to] of imports) {
      assert.ok(to.startsWith(base), from + ' imported outside the new runtime: ' + to)
      const path = to.slice(base.length)
      assert.doesNotMatch(path, /^(adapters\/|web\/|work\/worker\.mjs)/)
      if (from.startsWith(base + 'knowledge/')) assert.doesNotMatch(path, /^(work\/|app\.|conversation\.|home\.)/)
      if (from.startsWith(base + 'work/')) assert.doesNotMatch(path, /^(knowledge\/|app\.|conversation\.|home\.)/)
    }
  } finally { hook.deregister() }
})

test('HTTP state, public captions and owner configuration cannot become implicit chat content', async () => {
  const { compose } = await import('../app.mjs')
  using db = new DatabaseSync(':memory:')
  const inputs = []
  const users = { me: { models:{ writer:{} }, defaultModel:'writer',
    actions: { neverImplicit: {} }, devices: { pc: { token:'synthetic-personal-device' } } } }
  const app = await compose(db, { users }, {
    generate(_, input) { inputs.push(input); return 'ABC' },
  })
  app.start()
  try {
    await app.handle('me','stage',{role:'claude', text:'只发给直播间'})
    await app.handle('me','chat',{role:'gpt', text:'把 abc 转大写'})
    assert.equal(inputs.length,1)
    assert.doesNotMatch(JSON.stringify(inputs), /只发给直播间|neverImplicit|synthetic-personal-device|stageId/)
    assert.equal(app.state('me').jobs.length,0)
  } finally { await app.stop() }
})

test('a local inventory receives its workspace without inheriting web, IM or worker credentials', async t => {
  const { compose } = await import('../app.mjs')
  using db = new DatabaseSync(':memory:')
  let execution
  const me = { webToken:'fake-personal-token', devices:{ desk:{token:'fake-local-worker-token'} } }
  const app = await compose(db, { users:{me} }, {
    execute(job, config) { execution = { job, config }; return 'ok' },
  })
  app.start()
  try {
    await app.handle('me','jobs',{ role:'claude',kind:'inventory' })
    await t.waitFor(() => assert.ok(execution))
    assert.ok(execution.config.workspace)
    assert.doesNotMatch(JSON.stringify(execution), /fake-personal|fake-local|webToken|devices|chatId/)
  } finally { await app.stop() }
})
