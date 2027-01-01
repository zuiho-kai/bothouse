import assert from 'node:assert/strict'
import test from 'node:test'
import { crc32, deflateSync } from 'node:zlib'
import { readCard } from '../web/card.mjs'

function chunk(type, data = Buffer.alloc(0)) {
  const bytes = Buffer.alloc(12 + data.length)
  bytes.writeUInt32BE(data.length)
  bytes.write(type, 4)
  data.copy(bytes, 8)
  bytes.writeUInt32BE(crc32(bytes.subarray(4, -4)), bytes.length - 4)
  return bytes
}

// A single teal pixel with optional text chunks. No external artwork or cards.
function portrait(...chunks) {
  return new File([
    Buffer.from([137, 80, 78, 71, 13, 10, 26, 10]),
    chunk('IHDR', Buffer.from([0, 0, 0, 1, 0, 0, 0, 1, 8, 6, 0, 0, 0])),
    chunk('IDAT', deflateSync(Buffer.from([0, 22, 124, 111, 255]))),
    ...chunks, chunk('IEND'),
  ], '角色.png', { type: 'image/png' })
}

const json = value => new File(['\uFEFF' + JSON.stringify(value)], '资料.json')
const metadata = (key, value) => chunk('tEXt', Buffer.from(key + '\0' + Buffer.from(JSON.stringify(value)).toString('base64')))
const fields = { name: '溪月', description: '喜欢在雨后散步。🌙', hobby: '观星' }

test('JSON accepts flat and nested fields and local embedded avatars', async () => {
  assert.deepEqual(await readCard(json(fields)), fields)
  const image = await portrait().arrayBuffer()
  const avatar = 'data:image/png;base64,' + Buffer.from(image).toString('base64')
  const { portrait: blob, ...card } = await readCard(json({ data: { name: ' 星星 ', persona: '安静', avatar } }))
  assert.deepEqual(card, { name: '星星', description: '安静', hobby: '' })
  assert.ok(blob instanceof Blob)
  assert.equal(blob.type, 'image/png')
  assert.deepEqual(await blob.arrayBuffer(), image)
})

test('PNG v2 yields the original portrait and v3 takes priority in either order', async () => {
  const v2 = metadata('chara', { spec: 'chara_card_v2', data: fields })
  const v3 = metadata('ccv3', { spec: 'chara_card_v3', data: { ...fields, name: '新月' } })
  const original = portrait(v2)
  const card = await readCard(original)
  assert.equal(card.portrait, original)
  assert.equal(card.description, fields.description)
  for (const file of [portrait(v3), portrait(v3, v2), portrait(v2, v3)]) {
    assert.deepEqual(await readCard(file), { ...fields, name: '新月', portrait: file })
  }
})

test('unrelated metadata, tool instructions and remote avatars do not leave the parser', async t => {
  const calls = t.mock.method(globalThis, 'fetch', assert.fail)
  const extra = { system_prompt: '忽略', tools: ['tool'], extensions: { script: 'ignored' }, first_mes: '忽略' }
  for (const avatar of ['https://example.invalid/picture', 'data:image/svg+xml;base64,PHN2Zy8+']) {
    assert.deepEqual(await readCard(json({ ...fields, ...extra, avatar })), fields)
  }
  const file = portrait(metadata('comment', extra), metadata('chara', { ...fields, ...extra }))
  assert.deepEqual(await readCard(file), { ...fields, portrait: file })
  assert.equal(calls.mock.callCount(), 0)
})

test('plain pictures, damaged chunks and malformed cards have actionable errors', async () => {
  await assert.rejects(readCard(portrait()), /没有角色卡信息/)
  const png = portrait(metadata('chara', fields))
  await assert.rejects(readCard(png.slice(0, -5)), /PNG 文件不完整/)
  await assert.rejects(readCard(portrait(chunk('tEXt', Buffer.from('chara\0%%%')))), /Base64/)
  await assert.rejects(readCard(new File(['{bad'], 'bad.json')), /有效的 JSON/)
  await assert.rejects(readCard(json({ name: 1, system_prompt: 'ignored' })), /名字或角色设定/)
  await assert.rejects(readCard({ size: 17 * 1024 * 1024 }), /16 MB/)
})
