// Optional: node --test next/test/artifact-browser.cjs with Playwright and local Chrome.
// Real browser, pairing, queue and receipts. Both execution endpoints are simulated.
const assert = require('node:assert/strict')
const { before, after, test } = require('node:test')
const { chromium } = require('playwright')

let browser
before(async () => { browser = await chromium.launch({ channel:'chrome', headless:true }) })
after(() => browser?.close())

async function workspace(t, capability='check', width=1280) {
  const { start } = await import('../start.mjs')
  const now = Date.now() // Control capability expiry independently of browser startup time.
  const house = await start({ port:0, config:{ life:false, users:{me:{}} }, now:()=>now })
  const page = await browser.newPage({ locale:'zh-CN', viewport:{ width, height:800 } })
  page.setDefaultTimeout(15000)
  const errors = []
  page.on('pageerror', e=>errors.push(e.message))
  page.on('response', r=>{ if (r.status()>=400) errors.push(r.status()+' '+r.url()) })
  t.after(async () => {
    await page.close()
    await house.close()
    assert.deepEqual(errors, [])
  })
  async function post(url, data, token) {
    const headers = token ? { Authorization:'Bearer '+token } : {}
    const response = await page.request.post(house.url+url,{ data, headers })
    assert.ok(response.ok(), url+' '+response.status())
    return response.json()
  }
  async function pair(name, models, mode) {
    const { code } = await post('/api/link',{ op:'issue', name })
    const { token } = await post('/hive/pair',{ code, models })
    const claim = async artifactReady => (await post('/worker/claim',{artifactReady},token)).job
    assert.equal(await claim(mode), null)
    return {
      claim,
      async finish({id,revision}, result, artifact) {
        const { accepted } = await post('/worker/finish',{ id,revision,result,artifact },token)
        assert.ok(accepted)
      },
    }
  }
  const author = await pair('初稿电脑',['claude','codex'],'check')
  const reviewer = await pair('审阅电脑',['codex'],capability)
  await page.goto(house.url+'/#hive')
  await page.getByRole('button',{name:'新建群'}).click()
  const dialog = page.getByRole('dialog')
  const pick = name => dialog.getByRole('button',{name}).click()
  const artifact = dialog.getByRole('checkbox',{name:'核对交付文件'})
  const check = dialog.getByRole('checkbox',{name:'运行本机固定检查'})
  const goal = dialog.locator('textarea')
  const chooseAuthor = () => dialog.getByLabel('初稿作者').selectOption({label:'Claude Code · 初稿电脑'})
  async function submit() {
    const request = page.waitForRequest(r=>r.url().endsWith('/api/hive') && r.postDataJSON().op==='create')
    await pick('创建并开始')
    await page.waitForURL('**/#group/*')
    return (await request).postDataJSON()
  }
  await pick(/写作与审阅/)
  await goal.fill('请核对交付文件，运行本机固定检查。')
  await pick(/Claude Code.*初稿电脑/)
  return { page, author, reviewer, pick, artifact, check, submit, goal, chooseAuthor }
}

test('verification is opt-in for different paired computers and resets when mode or membership changes', async t => {
  const { pick, artifact, check, submit, author, chooseAuthor } = await workspace(t)
  await pick(/Codex.*初稿电脑/)
  assert.equal(await artifact.count(),0)
  await pick(/Codex.*初稿电脑/)
  await pick(/Codex.*审阅电脑/)
  assert.equal(await artifact.count(),0)
  await chooseAuthor()
  assert.equal(await artifact.isChecked(),false)
  assert.equal(await check.count(),0)
  await artifact.check()
  assert.equal(await check.isChecked(),false)
  await check.check()
  await artifact.uncheck()
  await artifact.check()
  assert.equal(await check.isChecked(),false)
  await pick(/Codex.*初稿电脑/)
  assert.equal(await artifact.count(),0)
  await pick(/Codex.*初稿电脑/)
  assert.equal(await artifact.isChecked(),false)
  await artifact.check()
  await pick(/独立提案/)
  assert.equal(await artifact.count(),0)
  await pick(/写作与审阅/)
  await chooseAuthor()
  assert.equal(await artifact.isChecked(),false)
  const payload = await submit()
  assert.equal(payload.artifact,undefined)
  assert.equal(payload.check,undefined)
  assert.equal((await author.claim('check')).input.artifact,undefined)
})

test('capability changes during composition revoke the option without losing the brief', async t => {
  const { page, pick, artifact, check, reviewer, goal, submit, author, chooseAuthor } = await workspace(t)
  await pick(/Codex.*审阅电脑/)
  await chooseAuthor()
  await artifact.check()
  await check.check()
  await reviewer.claim('hash')
  await check.waitFor({state:'hidden'})
  assert.ok(await artifact.isChecked())
  await page.getByRole('alert').filter({hasText:'仅核对文件'}).waitFor()
  await reviewer.claim('')
  await artifact.waitFor({state:'hidden'})
  await page.getByRole('alert').filter({hasText:'已取消文件核对'}).waitFor()
  await reviewer.claim('hash')
  await artifact.waitFor()
  assert.equal(await artifact.isChecked(),false)
  await artifact.check()
  assert.equal(await check.count(),0)
  assert.match(await goal.inputValue(),/核对交付文件/)
  const payload = await submit()
  assert.equal(payload.artifact,true)
  assert.equal(payload.check,undefined)
  assert.equal((await author.claim('check')).input.artifact.check,false)
})

test('phone web review passes a separately approved fixed check and shows the two file receipts', async t => {
  const { page, pick, artifact, check, submit, author, reviewer, chooseAuthor } = await workspace(t,'check',390)
  await pick(/Codex.*审阅电脑/)
  await chooseAuthor()
  await artifact.check()
  await check.check()
  assert.ok(await page.getByRole('dialog').evaluate(el=>el.scrollWidth===el.clientWidth))
  const payload = await submit()
  assert.equal(payload.artifact,true)
  assert.equal(payload.check,true)
  assert.equal(payload.edit,undefined)
  const draft = await author.claim('check')
  assert.deepEqual(draft.input.artifact,{ role:'draft',check:true })
  const proof = { name:'report.txt', bytes:18, sha256:'b'.repeat(64), checked:true }
  await author.finish(draft,'初稿已交付',proof)
  const review = await reviewer.claim('check')
  assert.equal(review.input.artifact.role,'review')
  assert.equal(review.input.artifact.check,true)
  assert.equal(review.input.artifact.expected.sha256,proof.sha256)
  await reviewer.finish(review,'已收到副本',{ ...proof, name:'copy.txt' })
  const log = page.getByRole('log')
  const detail = page.getByRole('dialog')
  await log.getByRole('button',{name:/完成了「完成初稿」/}).click()
  await detail.getByText(/已核对初稿文件/).first().waitFor()
  assert.match(await detail.innerText(),/report\.txt/)
  await page.keyboard.press('Escape')
  await log.getByRole('button',{name:/完成了「独立复核」/}).click()
  await detail.getByText(/产物核对通过，与初稿一致/).first().waitFor()
  assert.match(await detail.innerText(),/本机固定检查通过/)
  assert.match(await detail.innerText(),/copy\.txt/)
})
