// Optional: node --test next/test/personal-art-browser.cjs with Playwright and Chrome.
const assert = require('node:assert/strict')
const test = require('node:test')
const { chromium } = require('playwright')

test('a local portrait survives reload, keeps transparency and can be reset per account and preset', async t => {
  const { start } = await import('../start.mjs')
  const house = await start({ port: 0, config: { life: false } })
  t.after(house.close)
  const browser = await chromium.launch({ channel: 'chrome' })
  t.after(() => browser.close())
  const page = await browser.newPage()
  const writes = []
  page.on('request', request => {
    if (request.method() !== 'GET' || new URL(request.url()).origin !== house.url) writes.push(request.url())
  })
  await page.goto(house.url)
  const picker = page.locator('#art-fixture')
  const png = await page.evaluate(async () => {
    const { personalArtAccept } = await import('/personal-art.mjs')
    const input = document.createElement('input')
    input.type = 'file'
    input.id = 'art-fixture'
    input.accept = personalArtAccept
    document.body.append(input)
    const canvas = document.createElement('canvas')
    canvas.width = 1024
    canvas.height = 2048
    canvas.getContext('2d').fillRect(300, 400, 400, 1200)
    return canvas.toDataURL().split(',')[1]
  })
  assert.equal(await picker.getAttribute('accept'), 'image/jpeg,image/png,image/webp')
  await picker.setInputFiles({ name: '透明图.png', mimeType: 'image/png', buffer: Buffer.from(png, 'base64') })
  const result = await picker.evaluate(async input => {
    const { savePersonalArt, loadPersonalArt } = await import('/personal-art.mjs')
    const url = await savePersonalArt('alice', 'claude', input.files[0])
    const image = new Image()
    image.src = url
    await image.decode()
    const canvas = document.createElement('canvas')
    canvas.width = image.width
    canvas.height = image.height
    const ctx = canvas.getContext('2d')
    ctx.drawImage(image, 0, 0)
    const alpha = (x, y) => ctx.getImageData(x, y, 1, 1).data[3]
    return {
      saved: (await loadPersonalArt('alice')).claude === url,
      type: url.split(',')[0], width: image.width, height: image.height,
      corner: alpha(0, 0), center: alpha(384, 768), other: await loadPersonalArt('bob'),
    }
  })
  assert.deepEqual(result, { saved: true, type: 'data:image/webp;base64', width: 768, height: 1536,
    corner: 0, center: 255, other: {} })
  await page.reload()
  const stored = await page.evaluate(async () => {
    const { savePersonalArt, loadPersonalArt, removePersonalArt } = await import('/personal-art.mjs')
    const before = await loadPersonalArt('alice')
    const canvas = document.createElement('canvas')
    canvas.width = canvas.height = 32
    async function file(type) {
      const blob = await new Promise(resolve => canvas.toBlob(resolve, type))
      return new File([blob], 'small', { type })
    }
    const jpeg = await savePersonalArt('alice', 'gpt', await file('image/jpeg'))
    const webp = await savePersonalArt('bob', 'claude', await file('image/webp'))
    await removePersonalArt('alice', 'claude')
    const alice = await loadPersonalArt('alice')
    const bob = await loadPersonalArt('bob')
    return [Object.keys(before), Object.keys(alice), alice.gpt === jpeg, bob.claude === webp]
  })
  assert.deepEqual(stored, [['claude'], ['gpt'], true, true])
  assert.deepEqual(writes, [])

  const rejected = await page.evaluate(async () => {
    const { savePersonalArt, loadPersonalArt } = await import('/personal-art.mjs')
    const previous = (await loadPersonalArt('alice')).gpt
    const file = (type, bytes = 'bad') => new File([bytes], 'x.png', { type })
    const attempts = [
      file('video/mp4'), file('audio/mpeg'), file('image/svg+xml'), file('image/png', '<svg/>'),
      file('image/png', new Uint8Array([137,80,78,71,13,10,26,10])), file('image/png', new Uint8Array(12 * 1024 * 1024 + 1)),
    ]
    const errors = []
    for (const image of attempts) {
      try { await savePersonalArt('alice', 'gpt', image) } catch (error) { errors.push(error.message) }
    }
    return { errors, unchanged: previous === (await loadPersonalArt('alice')).gpt }
  })
  assert.equal(rejected.errors.length, 6)
  assert.match(rejected.errors.at(-1), /12/)
  assert.equal(rejected.unchanged, true)
  const localOnly = await page.evaluate(async () => {
    const { loadPersonalArt, savePersonalArt, removePersonalArt } = await import('/personal-art.mjs')
    const canvas = document.createElement('canvas')
    const blob = await new Promise(resolve => canvas.toBlob(resolve))
    const file = new File([blob], 'local.png', { type: 'image/png' })
    const replaced = await savePersonalArt('alice', 'gpt', file)
    const current = await loadPersonalArt('alice')
    const denied = []
    async function attempt(promise) {
      try { await promise } catch (error) { denied.push(error.message) }
    }
    await attempt(savePersonalArt('alice', 'custom-id', file))
    await attempt(removePersonalArt('', 'gpt'))
    Object.defineProperty(window, 'indexedDB', { get() { throw new DOMException('disabled', 'SecurityError') } })
    await attempt(savePersonalArt('alice', 'deepseek', file))
    await attempt(removePersonalArt('bob', 'claude'))
    return { denied, fallback: await loadPersonalArt('alice'), replaced: current.gpt === replaced }
  })
  assert.equal(localOnly.replaced, true)
  assert.deepEqual(localOnly.fallback, {})
  assert.equal(localOnly.denied.length, 4)
  assert.match(localOnly.denied[0], /预设角色/)
  assert.match(localOnly.denied[1], /账号/)
  assert.match(localOnly.denied[2], /无法保存/)
  assert.match(localOnly.denied[3], /无法恢复/)
  assert.deepEqual(writes, [])
})
