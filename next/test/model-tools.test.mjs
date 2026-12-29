import assert from 'node:assert/strict'
import { once } from 'node:events'
import { createServer } from 'node:http'
import test from 'node:test'
import { generate } from '../adapters/models.mjs'

const tool = {
  name: 'propose_work', description: 'Propose a task for review.',
  parameters: { type:'object', properties:{ goal:{ type:'string' } }, required:['goal'] },
}
const args = { goal:'週末の棚卸しをまとめる' }
const turn = { text:'Have someone prepare the inventory.', persona:'Ask before starting.', tools:[tool] }
const call = { id:'one', type:'function', function:{ name:tool.name, arguments:JSON.stringify(args) } }
const block = { type:'tool_use', id:'one', name:tool.name, input:args }
const chat = (calls, reason='tool_calls') => ({
  choices:[{ finish_reason:reason, message:{ role:'assistant', content:'Do not treat this as a receipt.', tool_calls:calls } }],
})
const claude = (blocks, reason='tool_use') => ({
  stop_reason:reason, content:[{ type:'text', text:'Let me check.' }, ...blocks],
})

async function local(t, type) {
  const requests = []
  const key = crypto.randomUUID()
  let response
  const server = createServer(async (req,res) => {
    let body = ''
    for await (const chunk of req.setEncoding('utf8')) body += chunk
    requests.push({ path:req.url, body:JSON.parse(body) })
    res.writeHead(200, { 'Content-Type':'application/json' }).end(JSON.stringify(response))
  })
  server.listen(0,'127.0.0.1')
  await once(server,'listening')
  t.after(() => server.close())
  const config = { type, model:'test', baseUrl:'http://127.0.0.1:' + server.address().port + '/v1', sessionKey:()=>key }
  return { requests, key, ask(answer, input=turn) { response=answer; return generate(config,input) } }
}

test('Chat Completions offers tools on one turn and returns only the named proposal', async t => {
  const { ask, requests } = await local(t,'chat')
  assert.deepEqual(await ask(chat([call])), { tool:tool.name, args })
  assert.equal(requests.length,1)
  assert.equal(requests[0].path,'/v1/chat/completions')
  assert.deepEqual(requests[0].body.tools,[{ type:'function', function:tool }])
  const text = JSON.stringify({ tool:tool.name, args })
  const plain = { choices:[{ finish_reason:'stop', message:{ content:text } }] }
  assert.equal(await ask(plain), text)
  assert.equal(await ask(plain,{ text:turn.text, tools:[] }), text)
  assert.equal(Object.hasOwn(requests.at(-1).body,'tools'),false)
})

test('Anthropic keeps the system turn separate and maps a single tool_use block without running it', async t => {
  const { ask, requests } = await local(t,'anthropic')
  assert.deepEqual(await ask(claude([block])), { tool:tool.name, args })
  assert.equal(requests.length,1)
  assert.equal(requests[0].path,'/v1/messages')
  const { system, messages, tools } = requests[0].body
  assert.equal(system,turn.persona)
  assert.deepEqual(messages,[{ role:'user', content:turn.text }])
  assert.deepEqual(tools,[{ name:tool.name, description:tool.description, input_schema:tool.parameters }])
  assert.equal(await ask(claude([], 'end_turn')), 'Let me check.')
})

test('invalid, unoffered, multiple or incomplete operations cannot become a reply or expose arguments', async t => {
  const { ask, key } = await local(t,'chat')
  const fn = patch => ({ ...call, function:{...call.function, ...patch} })
  for (const result of [
    chat([fn({name:'other'})]), chat([call,call]), chat([]), chat([call],'stop'), chat([call],'length'),
    { choices:[...chat([], 'stop').choices,...chat([call]).choices] },
    { choices:[{ finish_reason:'function_call', message:{ content:'ok', function_call:call.function } }] },
    chat([{ ...call, type:'custom' }]), chat([fn({arguments:args})]),
    chat([fn({arguments:'{' + key})]), chat([fn({arguments:'[]'})]), chat([fn({arguments:'null'})]),
    chat([fn({arguments:JSON.stringify({ nested:[key] })})]),
  ]) await assert.rejects(ask(result), e => /工具/.test(e.message) && !e.message.includes(key))
  await assert.rejects(ask({ choices:[{message:{content:{ tool:tool.name, args }}}] }), /未返回文本/)
  await assert.rejects(ask(chat([call]),{ text:'direct' }), /工具/)
  const api = await local(t,'anthropic')
  for (const result of [
    claude([{ ...block, name:'other' }]), claude([block,block]), claude([]), claude([block],'max_tokens'),
    claude([{ ...block, input:'invalid' }]), claude([{ ...block, input:{ value:api.key } }]),
  ]) await assert.rejects(api.ask(result), e => /工具/.test(e.message) && !e.message.includes(api.key))
})
