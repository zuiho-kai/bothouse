// A real browser and two isolated accounts, with synthetic Markdown only.
const assert = require('node:assert/strict')
const { randomUUID } = require('node:crypto')
const { test } = require('node:test')
const { chromium } = require('playwright')

test('wiki links open the named article in this account without changing the source',async t=>{
  const { start } = await import('../start.mjs')
  const users = { me:{webToken:randomUUID()}, other:{webToken:randomUUID()} }
  const house = await start({port:0,config:{life:false,users}})
  const browser = await chromium.launch({channel:'chrome',headless:true})
  t.after(async ()=>{
    await browser.close()
    await house.close()
  })
  const errors = []
  const source = [
    '[缺页](../缺页.md) [自己](目录.md) [越界](../../wiki/甲/说明.md) [绝对](/甲/说明.md)',
    '[外站](https://example.invalid/说明.md) [外站](//example.invalid/说明.md) [坏编码](%XX.md)',
    '![图片](说明.md) <img src="https://example.invalid/a" onerror="alert(1)">',
    '[缺少原文](../丢失.md) [括号](../Details%20(2026).md) [括起](<../普通 文章.md>) [标题](../With%20Title.md "说明")',
    '[甲组](./说明.md) [乙组](../乙 组/说明.md#页码) [长文](../长%20文.md) [私有](../私有.md)',
  ]
  for (const [owner,user] of Object.entries(users)) {
    const page = await browser.newPage({locale:'zh-CN'})
    if (owner==='other') await page.setViewportSize({width:360,height:740})
    page.on('pageerror',error=>errors.push(error.message))
    await page.route('**/*',route=>{
      const url = route.request().url()
      if (new URL(url).origin===house.url) return route.continue()
      errors.push(url)
      return route.abort()
    })
    const post = async (path,data)=>{
      const response = await page.request.post(house.url+'/api/'+path,{data})
      assert.ok(response.ok(),await response.text())
      return response.json()
    }
    await post('login',{token:user.webToken})
    const save = (name,text)=>post('save-document',{name,text})
    const index = await save('wiki／甲／目录.md',source.join('\n'))
    await save('wiki／甲／说明.md',owner+' 的甲组')
    await save('wiki／乙 组／说明.md',owner+' 的乙组')
    await save('wiki／丢失.part-1.md','名字相似的独立文章')
    await save('wiki／Details (2026).md',owner+' 的括号文件')
    await save('wiki／普通 文章.md',owner+' 的空格文件')
    await save('wiki／With Title.md',owner+' 的带标题文件')
    await save('wiki／长 文.md',owner+' 的长文第一段')
    await save('wiki／长 文.part-2.md',owner+' 的长文第二段')
    if (owner==='me') await save('wiki／私有.md','仅 me 可见')
    if (owner==='other') for (let i=0; i<10; i++) await save('资料'+i+'.md','填满手机上的列表')
    const note = await save('便签.md','[长文](长 文.md)')
    const open = doc=>page.goto(house.url+'/#library/'+doc.id)
    const lines = page.locator('.detail .lines')
    const links = page.getByRole('navigation',{name:'文内链接'})
    await open(index)
    await lines.waitFor()
    assert.deepEqual(await lines.locator('[data-line]').allTextContents(),source)
    assert.equal(await lines.locator('img,a').count(),0)
    const labels = ['括号','括起','标题','甲组','乙组','长文']
    if (owner==='me') labels.push('私有')
    assert.deepEqual(await links.getByRole('button').allTextContents(),labels)
    for (const [label,text] of [['括号','括号文件'],['括起','空格文件'],['标题','带标题文件'],['甲组','甲组'],['乙组','乙组'],['长文','长文第一段']]) {
      await links.getByRole('button',{name:label}).click()
      await lines.getByText(owner+' 的'+text,{exact:true}).waitFor()
      const box = await lines.boundingBox()
      assert.ok(box.y < page.viewportSize().height && box.y >= 0, 'article visible at y='+box.y)
      await page.goBack()
      await links.waitFor()
    }
    await open(note)
    await lines.getByText('[长文](长 文.md)',{exact:true}).waitFor()
    assert.equal(await links.count(),0)
    await page.close()
  }
  assert.deepEqual(errors,[])
})
