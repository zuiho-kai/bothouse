// Real browser, API, scheduler and local database. Only model execution is substituted.
const assert = require('node:assert/strict')
const { before, after, test } = require('node:test')
const { chromium } = require('playwright')

let browser
before(async () => { browser = await chromium.launch({ channel:'chrome', headless:true }) })
after(() => browser?.close())
const button = (root,name) => root.getByRole('button',{ name, exact:typeof name==='string' })

async function open(t,mode,width=1280) {
  const { start } = await import('../start.mjs')
  const runs = []
  const house = await start({ port:0, config:{ life:false, users:{ me:{ models:{ Ana:{}, Bo:{}, Cy:{} } } } },
    execute(job) {
      runs.push(job)
      return '仅供内测的回执正文 ' + runs.length
    },
  })
  const errors = []
  const page = await browser.newPage({ locale:'zh-CN',viewport:{width,height:760} })
  page.on('pageerror', e => errors.push(e.message))
  t.after(async () => {
    await page.close()
    await house.close()
    assert.deepEqual(errors,[])
  })
  page.setDefaultTimeout(10000)
  const state = async () => (await (await page.request.get(house.url+'/api/state?view=hive')).json()).hive
  await page.goto(house.url+'/#hive')
  await button(page,'新建群').click()
  const dialog = page.getByRole('dialog')
  await button(dialog,mode).click()
  await dialog.getByLabel('工作目标').fill('将内部项目的 A、B 两份报告整理为对照表')
  await button(dialog,/Ana/).click()
  await button(dialog,/Bo/).click()
  const leader = (await state()).agents.find(a => a.name==='Bo').id
  const enable = async () => {
    await dialog.getByRole('checkbox',{name:'按目标验收'}).check()
    await dialog.getByLabel('验收标准').fill('对照 A、B 原文核实页码和总数')
  }
  const submit = async () => {
    await button(dialog,'创建并开始').click()
    await page.waitForURL('**/#group/*')
  }
  const group = async () => (await state()).groups[0]
  return {page,dialog,runs,leader,enable,submit,group}
}

test('choose the author after the reviewer, inspect current evidence, and export only approved notes and references', async t => {
  const {page,dialog,runs,leader,enable,submit,group} = await open(t,/写作与审阅/,320)
  assert.equal(await dialog.getByRole('combobox',{name:'初稿作者'}).count(),1)
  await dialog.getByRole('combobox',{name:'初稿作者'}).selectOption(leader)
  await enable()
  assert.equal(await dialog.getByLabel('最多执行次数').inputValue(),'2')
  assert.ok(await dialog.evaluate(el => el.scrollWidth <= el.clientWidth))
  await submit()
  await button(page,/目标验收.*待验收/).click()
  assert.deepEqual(runs.map(j=>j.model),['Bo','Ana'])
  assert.equal((await group()).members[1],leader)
  assert.equal((await group()).workflow.used,2)
  await dialog.getByText('对照 A、B 原文核实页码和总数',{exact:true}).waitFor()
  await dialog.getByText('仅供内测的回执正文 2',{exact:true}).waitFor()
  await dialog.getByLabel('验收说明').fill('已核对内部记录，符合标准')
  await button(dialog,'验收通过').click()
  await button(page,/目标验收.*已通过/).waitFor()
  await page.reload()
  await button(page,/目标验收.*已通过/).click()
  assert.equal((await group()).workflow.verdict.status,'accepted')
  await button(dialog,'预览阶段简报').click()
  const preview = dialog.getByLabel('简报内容')
  const original = await preview.inputValue()
  assert.doesNotMatch(original,/内部|回执正文|原文核实/)
  assert.match(original,/回执 #/)
  const text = original+'\n下一步先核对汇总表。'
  await preview.fill(text)
  const download = page.waitForEvent('download')
  await button(dialog,'下载简报').click()
  const stream = await (await download).createReadStream()
  const data = []
  for await (const chunk of stream) data.push(chunk)
  assert.equal(Buffer.concat(data).toString('utf8'),text)
  assert.ok(await dialog.evaluate(el=>el.scrollWidth<=el.clientWidth))
})

test('split work by responsibility, reject without automatic retry, then deliberately increase the cap for a revision', async t => {
  const {page,dialog,leader,enable,submit,runs,group} = await open(t,/分工协作/)
  await dialog.getByRole('combobox',{name:'汇总者'}).selectOption(leader)
  await dialog.getByLabel(/Ana 的职责/).fill('列出 A 报告的页码')
  await dialog.getByLabel(/Bo 的职责/).fill('汇总 B 报告的开支')
  await enable()
  assert.equal(await dialog.getByLabel('最多执行次数').inputValue(),'3')
  await submit()
  await button(page,/目标验收.*待验收/).click()
  assert.equal(runs.length,3)
  assert.match(runs.find(r=>r.model==='Ana').input.text,/列出 A 报告的页码/)
  assert.match(runs.find(r=>r.model==='Bo').input.text,/汇总 B 报告的开支/)
  assert.equal(runs.at(-1).model,'Bo')
  await dialog.getByLabel('验收说明').fill('缺少第三页')
  await button(dialog,'退回').click()
  await button(page,/目标验收.*已退回/).waitFor()
  assert.equal((await group()).workflow.verdict.status,'rejected')
  assert.equal(runs.length,3)
  await button(page,'汇总交付').click()
  await button(dialog,'补一句').click()
  await dialog.getByRole('textbox').fill('补上第三页')
  await button(dialog,'提交').click()
  await button(page,/目标验收.*上限/).click()
  assert.equal(runs.length,3)
  await button(dialog,'提高上限').click()
  await dialog.getByLabel('新的执行上限').fill('4')
  await button(dialog,'确认提高').click()
  await button(page,/目标验收.*待验收/).waitFor()
  const g = await group()
  assert.equal(g.workflow.used,4)
  assert.equal(g.workflow.limit,4)
  assert.equal(g.workflow.verdict,undefined)
  assert.equal(runs.length,4)
})

test('a summary-only lead receives one dispatch, with both contributor briefs available for review', async t => {
  const {page,dialog,leader,enable,submit,runs} = await open(t,/分工协作/,360)
  await dialog.getByLabel(/Ana 的职责/).fill('核对 A 的总数')
  await button(dialog,/Cy/).click()
  await dialog.getByLabel(/Cy 的职责/).fill('核对 B 的总数')
  await dialog.getByLabel('汇总者').selectOption(leader)
  await enable()
  const cap = dialog.getByLabel('最多执行次数')
  assert.equal(await cap.inputValue(),'4')
  await dialog.getByLabel('仅负责汇总').check()
  assert.equal(await dialog.getByLabel(/Bo 的职责/).count(),0)
  assert.equal(await cap.inputValue(),'3')
  await submit()
  await button(page,/目标验收.*待验收/).click()
  assert.deepEqual(runs.slice(0,-1).map(j=>j.model).sort(),['Ana','Cy'])
  assert.equal(runs.at(-1).model,'Bo')
  await dialog.getByText('核对 A 的总数',{exact:true}).waitFor()
  await dialog.getByText('核对 B 的总数',{exact:true}).waitFor()
  assert.ok(await dialog.evaluate(el => el.scrollWidth <= el.clientWidth))
})

test('the owner can keep both original answers and save one dispatch',async t=>{
  const {page,dialog,enable,submit,group,runs}=await open(t,/分工协作/,360)
  await dialog.getByLabel(/Ana 的职责/).fill('对照 A 的总数')
  await dialog.getByLabel(/Bo 的职责/).fill('对照 B 的总数')
  await enable()
  await dialog.getByLabel('汇总者').selectOption({label:'我来核对，无需模型汇总'})
  assert.equal(await dialog.getByLabel('最多执行次数').inputValue(),'2')
  assert.equal(await dialog.getByLabel('仅负责汇总').isVisible(),false)
  await submit()
  await button(page,/目标验收.*待验收/).click()
  assert.deepEqual(runs.map(j=>j.model).sort(),['Ana','Bo'])
  assert.equal((await group()).tasks.length,2)
  await dialog.getByLabel('验收说明').fill('B 没有页码')
  await button(dialog,'退回').click()
  await button(page,/目标验收.*已退回/).waitFor()
  assert.equal(runs.length,2)
})
