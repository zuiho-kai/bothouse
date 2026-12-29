import assert from 'node:assert/strict'
import { DatabaseSync } from 'node:sqlite'
import test from 'node:test'
import { access } from '../access.mjs'
import { createEngines } from '../adapters/engines.mjs'

const tools = (name, supportsTools) => ({ op: 'tools', name, supportsTools })

test('existing compatible connections opt in without replacing the connection or its default', async () => {
  using db = new DatabaseSync(':memory:')
  db.exec(`
    CREATE TABLE engine_connections (owner TEXT, name TEXT, provider TEXT, model TEXT, baseUrl TEXT, auth TEXT, PRIMARY KEY(owner,name)) STRICT;
    INSERT INTO engine_connections VALUES ('me','writer','compatible','writer-v1','http://127.0.0.1:8000/v1','none');
  `)
  const { profiles } = access({})
  const me = profiles.get('me')
  const { change, list } = createEngines(db, { profiles })
  assert.equal(list('me').models[0].supportsTools, false)
  await change('me', { op: 'default', name: 'writer' })
  await assert.rejects(change('me', tools('writer', 'true')), /智能接单/)
  await change('me', tools('writer', true))
  assert.equal(me.chatModels.get('writer').supportsTools, true)
  assert.equal(me.chatModels.get('writer'), me.models.writer)

  const reopened = access({})
  const restored = createEngines(db, reopened)
  assert.equal(restored.list('me').defaultModel, 'writer')
  assert.equal(reopened.profiles.get('me').chatModels.get('writer').supportsTools, true)
  await restored.change('me', { op: 'disconnect', name: 'writer' })
  await restored.change('me', { op: 'connect', name: 'writer', provider: 'compatible',
    model: 'new', baseUrl: 'http://127.0.0.1:8000/v1', auth: 'none' })
  assert.equal(createEngines(db, access({})).list('me').models[0].supportsTools, false)
})

test('startup preferences are per account and survive disabling and restoring the preset', async () => {
  using db = new DatabaseSync(':memory:')
  const models = { writer: { type: 'anthropic', model: 'sample', supportsTools: true } }
  const users = { alice: { webToken: crypto.randomUUID(), models }, bob: { webToken: crypto.randomUUID(), models } }
  const { profiles } = access({ users })
  const { change, list } = createEngines(db, { profiles })
  assert.equal(list('alice').models[0].supportsTools, true)
  await change('alice', tools('writer', false))
  assert.equal(profiles.get('alice').chatModels.get('writer').supportsTools, false)
  assert.equal(profiles.get('bob').chatModels.get('writer').supportsTools, true)
  assert.equal(models.writer.supportsTools, true)
  await change('alice', { op: 'disconnect', name: 'writer' })
  await assert.rejects(change('alice', tools('writer', true)))
  const reopened = access({ users })
  const restored = createEngines(db, reopened)
  await restored.change('alice', { op: 'enable', name: 'writer' })
  assert.equal(reopened.profiles.get('alice').chatModels.get('writer').supportsTools, false)
  assert.equal(restored.list('bob').models[0].supportsTools, true)
})

test('temporary API keys stay in memory while the selected tool preference survives restart', async () => {
  using db = new DatabaseSync(':memory:')
  const { profiles } = access({})
  const { change } = createEngines(db, { profiles })
  const key = crypto.randomUUID()
  await change('me', { op: 'connect', provider: 'anthropic', model: 'sample', auth: 'session', key, supportsTools: true })
  const me = profiles.get('me')
  assert.equal(me.chatModels.get('sample').supportsTools, true)
  await change('me', tools('sample', false))
  assert.equal(me.chatModels.get('sample').sessionKey(), key)
  await change('me', tools('sample', true))
  const reopened = access({})
  const again = createEngines(db, reopened)
  const saved = again.list('me').models[0]
  assert.equal(saved.active, false)
  assert.equal(saved.supportsTools, true)
  assert.equal(JSON.stringify(saved).includes(key), false)
  const original = me.models.sample.binding
  assert.ok(original)
  await again.change('me', { op:'connect', provider:'anthropic', model:'sample', auth:'session', key, supportsTools:true })
  assert.equal(reopened.profiles.get('me').models.sample.binding, original)
  await again.change('me',{op:'disconnect',name:'sample'})
  await again.change('me', { op:'connect', provider:'anthropic', model:'sample', auth:'session', key })
  assert.notEqual(reopened.profiles.get('me').models.sample.binding, original)
})

test('CLI and paired devices cannot enable tool requests and bundled models stay off by default', async () => {
  using db = new DatabaseSync(':memory:')
  const models = { coder: { type: 'cli' }, 'Qwen-local': { type: 'chat' }, 'MiniCPM-local': { type: 'chat' } }
  const devices = { desk: { token: crypto.randomUUID(), models: ['editor'] } }
  const { profiles } = access({ users: { me: { models, devices } } })
  const { change, list } = createEngines(db, { profiles, localAI: true })
  assert.ok(list('me').models.every(row => !row.supportsTools))
  for (const name of ['coder', 'desk/editor']) await assert.rejects(change('me', tools(name, true)))
})
