import assert from 'node:assert/strict'
import test from 'node:test'
import { start } from '../start.mjs'

async function setup(t, respond = ({ facts }) => facts[0]?.value ?? '收到') {
  const calls = []
  const house = await start({
    port: 0,
    config: { users: { me: { defaultModel: 'test', models: { test: {} } } } },
    generate(_, input) {
      const { text, history, facts } = input
      calls.push({ text, history, facts })
      return respond(input)
    },
  })
  t.after(() => house.close())

  async function chat(text, role = 'gpt') {
    const res = await fetch(house.url + '/api/chat', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      body: JSON.stringify({ role, text }),
    })
    const body = await res.json()
    assert.equal(res.status, 200, body.error)
    return body.reply
  }
  return { chat, calls }
}

for (const [change, expected] of [
  ['/记住 星湖端口=9345', ['9345']],
  ['/忘记 星湖端口', []],
]) {
  test('an answer in flight cannot restore old evidence after ' + change, async t => {
    const { chat, calls } = await setup(t, async ({ text, facts }) => {
      if (text !== '请核对星湖端口') return '收到'
      // Another request arrives after retrieval but before the model replies.
      await chat(change)
      return '星湖端口是' + facts[0].value
    })
    await chat('/记住 星湖端口=8123')
    const late = await chat('请核对星湖端口')
    await chat('现在星湖端口呢？')
    assert.equal(calls[0].facts[0].value, '8123')
    assert.doesNotMatch(late, /8123/)
    assert.doesNotMatch(JSON.stringify(calls.at(-1)), /8123/)
    assert.deepEqual(calls.at(-1).facts.map(f => f.value), expected)
  })
}

test('an explicit lookup of 饮品预算 takes precedence over a drink preference', async t => {
  const { chat, calls } = await setup(t)
  await chat('以后晚上喝绿茶，咖啡留到早上')
  await chat('/记住 饮品预算=30元')
  const lookup = await chat('/查 饮品预算')
  assert.match(lookup, /30元/)
  assert.doesNotMatch(lookup, /咖啡|绿茶/)
  assert.match(await chat('我晚上喝什么？'), /绿茶/)
  assert.equal(calls.length, 0)
})

test('a short correction applies to the drink just discussed and an exact lookup never substitutes another period', async t => {
  const { chat, calls } = await setup(t)
  await chat('以后晚上喝绿茶，咖啡留到早上')
  assert.match(await chat('我晚上喝什么？'), /绿茶/)
  assert.match(await chat('改成红茶吧'), /晚上饮品选红茶/)
  assert.match(await chat('我晚上喝什么？'), /红茶/)
  assert.match(await chat('我早上喝什么？'), /咖啡/)
  await chat('/忘记 晚上饮品')
  assert.match(await chat('/查 晚上饮品'), /没有找到/)
  assert.match(await chat('我晚上喝什么？'), /没有找到/)
  assert.equal(calls.length, 0)
})

test('forgetting a key does not let a broader keyword stand in for its value', async t => {
  const { chat } = await setup(t)
  await chat('以后晚上喝绿茶，咖啡留到早上')
  await chat('/忘记 晚上饮品')
  assert.match(await chat('/查 晚上饮品'), /没有找到/)
})

test('a correction with two possible periods changes neither, and an explicit new period is independent', async t => {
  const { chat } = await setup(t)
  await chat('以后晚上喝绿茶，咖啡留到早上')
  assert.match(await chat('改成红茶吧'), /哪一杯/)
  assert.match(await chat('我早上喝什么？'), /咖啡/)
  assert.match(await chat('我晚上喝什么？'), /绿茶/)
  assert.match(await chat('下午改喝牛奶'), /下午饮品选牛奶/)
  assert.match(await chat('我下午喝什么？'), /牛奶/)
  assert.match(await chat('我晚上喝什么？'), /绿茶/)
})

test('a longer number in a previous answer does not count as the shorter fact being visible', async t => {
  const { chat, calls } = await setup(t, () => '正式端口是8123。')
  await chat('/记住 测试端口=812')
  await chat('/记住 正式端口=8123')
  await chat('正式端口和测试端口分别是多少？')
  await chat('测试端口呢？')
  assert.deepEqual(calls[1].facts.map(f => f.value), ['812'])
  await chat('正式端口呢？')
  assert.deepEqual(calls[2].facts, [])
})

test('history keeps whole recent pairs within 8 KiB and evicted evidence is sent again', async t => {
  const report = '文'.repeat(1500)
  const { chat, calls } = await setup(t, ({ facts }) => (facts[0]?.value ?? '') + report)
  await chat('/记住 星湖端口=8123')
  await chat('核对星湖端口')
  await chat('写份报告')
  await chat('再次核对星湖端口')
  const { history, facts } = calls.at(-1)
  const bytes = history.reduce((sum, turn) => sum + Buffer.byteLength(turn.content), 0)
  assert.ok(bytes <= 8192, 'history content used ' + bytes + ' bytes')
  assert.deepEqual(history.map(h => [h.role, h.content]), [['user', '写份报告'], ['assistant', report]])
  assert.deepEqual(facts.map(f => f.value), ['8123'])
})

test('same-version evidence is sent once, corrected evidence replaces it, and forgetting clears it', async t => {
  const { chat, calls } = await setup(t)
  await chat('/记住 星湖端口=8123')
  await chat('核对星湖端口')
  await chat('再核对星湖端口')
  await chat('/记住 星湖端口=9345')
  await chat('核对星湖端口')
  await chat('/忘记 星湖端口')
  await chat('核对星湖端口')
  assert.deepEqual(calls.map(c => c.facts.map(f => f.value)), [['8123'], [], ['9345'], []])
  assert.equal(calls[0].facts[0].source.channel, 'web')
  assert.notEqual(calls[0].facts[0].source.message, calls[2].facts[0].source.message)
  assert.ok(calls[1].history.some(turn => turn.content.includes('8123')))
  assert.doesNotMatch(JSON.stringify(calls[2]), /8123/)
  assert.doesNotMatch(JSON.stringify(calls[3]), /8123|9345/)
})

test('two residents have independent facts and chat histories', async t => {
  const { chat, calls } = await setup(t)
  await chat('/记住 星湖端口=8123', 'gpt')
  await chat('核对星湖端口', 'gpt')
  await chat('核对星湖端口', 'claude')
  assert.deepEqual(calls[1].facts, [])
  assert.deepEqual(calls[1].history, [])
  await chat('/记住 星湖端口=9345', 'claude')
  assert.match(await chat('/查 星湖端口', 'claude'), /9345/)
  assert.match(await chat('/查 星湖端口', 'gpt'), /8123/)
})

test('a short follow-up resolves the last discussed fact, not an unrelated newer note', async t => {
  const { chat, calls } = await setup(t)
  await chat('/记住 集合地点=南门')
  await chat('/记住 见面时间=下午四点')
  await chat('/查 集合地点')
  assert.match(await chat('照上次说的来'), /南门/)
  assert.doesNotMatch(await chat('按上次说的来','claude'), /南门|下午四点/)
  await chat('/记住 集合地点=北门')
  assert.match(await chat('还记得上次的约定吗？'), /北门/)
  await chat('/忘记 集合地点')
  assert.doesNotMatch(await chat('上次的约定呢？'), /南门|北门|下午四点/)
  assert.equal(calls.length,0)
})
