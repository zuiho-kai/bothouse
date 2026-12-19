import assert from 'node:assert/strict'
import { spawn } from 'node:child_process'
import { createHash } from 'node:crypto'
import { once } from 'node:events'
import { mkdir, mkdtemp, realpath, writeFile } from 'node:fs/promises'
import { createServer } from 'node:http'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { DatabaseSync } from 'node:sqlite'
import test from 'node:test'
import { access } from '../access.mjs'
import { createLinks } from '../hive/links.mjs'
import { createQueue } from '../work/queue.mjs'
import { createWork } from '../work/service.mjs'

const content = 'throw Error("绝不能运行交付物正文")\n'
const sha256 = value => createHash('sha256').update(value).digest('hex')

test('two paired worker processes compare independent files and send only receipts', {timeout:30000}, async t => {
  const db = new DatabaseSync(':memory:')
  const auth = access({})
  const links = createLinks(db,{auth})
  const queue = createQueue(db)
  const work = createWork({profiles:auth.profiles,queue,started(){},deliver(){}})
  const traffic = [], processes = []
  const server = createServer(async (req,res) => {
    try {
      const binding = auth.worker(req)
      let raw = ''
      req.setEncoding('utf8')
      for await (const chunk of req) raw += chunk
      const body = JSON.parse(raw)
      links.seen(binding,body)
      const reply = body.foreground ? {job:null} : work.accept(binding,req.url.slice(8),body)
      traffic.push({body,reply})
      res.end(JSON.stringify(reply))
    } catch (error) { res.writeHead(error.status ?? 500).end() }
  })
  server.listen(0,'127.0.0.1')
  await once(server,'listening')
  t.after(async () => {
    for (const {proc} of processes) if (proc.exitCode === null) proc.kill()
    await Promise.all(processes.map(p => p.closed))
    server.closeAllConnections()
    server.close()
    db.close()
  })

  async function worker(name,folder,file,editable=false) {
    const root = await realpath(await mkdtemp(join(tmpdir(),'小屋-产物-')))
    const workspace = join(root,'workspace')
    await mkdir(join(workspace,folder),{recursive:true})
    const {code} = links.change('me',{op:'issue',name})
    const {device,token} = links.pair({code,models:['codex'],editable})
    const path = join(folder,file)
    const target = join(workspace,path)
    // The fixture Node executable sees "exec" as a script name on an edit.
    // It writes the controlled fixture only, and receives no executable input.
    if (editable) await writeFile(join(workspace,'exec'),
      'const fs=require("node:fs");fs.readFileSync(0);fs.writeFileSync(' + JSON.stringify(path) +
      ',' + JSON.stringify(content) + ');console.log("初稿完成")')
    else await writeFile(target,content)
    const model = {type:'cli',command:process.execPath,args:['-e',
      'require("node:fs").readFileSync(0);console.log("复核意见")']}
    const configFile = join(root,'private-worker.json')
    const config = {token,url:'http://127.0.0.1:' + server.address().port,paired:true,editable,workspace,
      models:{codex:model},artifact:{path,action:'local-only-check'},
      actions:{'local-only-check':{command:process.execPath,args:['--check',target]}}}
    await writeFile(configFile,JSON.stringify(config),{mode:0o600,flag:'wx'})
    const proc = spawn(process.execPath,[join(import.meta.dirname,'../work/worker.mjs'),'--config',configFile],
      {cwd:root,windowsHide:true,env:{HOME:root,USERPROFILE:root,TEMP:root,TMP:root,TMPDIR:root,
        PATH:root,SystemRoot:process.env.SystemRoot}})
    processes.push({proc,closed:once(proc,'close')})
    return {device,target,root,token}
  }
  const author = await worker('编辑端','private-author','draft.js',true)
  const reviewer = await worker('复核端','private-review','other.js')
  await t.waitFor(() => {
    for (const {device} of [author,reviewer]) assert.equal(work.artifactReady('me',device,true),true)
  },{timeout:7000})

  async function run({device},revision,expected) {
    const draft = !expected
    const task = draft ? 'draft' : 'review-0'
    const id = task + '-' + revision
    work.schedule('me','role',{ id,model:device+'/codex',text:'只核对已配置的交付物',edit:draft,
      source:{hive:{group:'group',task,revision,agent:device}},
      artifact:{role:draft?'draft':'review',check:true,expected} })
    const read = () => queue.get('me',id)
    await t.waitFor(() => assert.ok(['done','failed'].includes(read().status)),{timeout:8000})
    return read()
  }
  const draft = await run(author,1)
  assert.equal(draft.status,'done',draft.error)
  assert.match(draft.result,/已核对初稿文件。.*本机固定检查通过。/)
  const proof = work.artifact('me','group','draft',1)
  assert.deepEqual(proof,{name:'draft.js',bytes:Buffer.byteLength(content),sha256:sha256(content),checked:true})
  assert.equal(work.artifact('other','group','draft',1),null)
  assert.equal(work.artifact('me','group','draft',2),null)
  const reviewed = await run(reviewer,1,proof)
  assert.equal(reviewed.status,'done',reviewed.error)
  assert.match(reviewed.result,/核对通过，与初稿一致。/)
  assert.deepEqual(work.artifact('me','group','review-0',1),{...proof,name:'other.js'})
  const different = 'throw Error("内容不同的本地副本")\n'
  await writeFile(reviewer.target,different)
  const failed = await run(reviewer,2,proof)
  assert.equal(failed.status,'failed')
  assert.match(failed.error,/与初稿不一致/)
  for (const digest of [sha256(content),sha256(different)]) assert.ok(failed.error.includes(digest))
  assert.equal(work.artifact('me','group','review-0',2),null)
  const wire = JSON.stringify(traffic)
  assert.doesNotMatch(wire,/绝不能运行交付物正文|内容不同的本地副本|private-author|private-review|local-only-check|--check/)
  for (const {root,token} of [author,reviewer]) {
    assert.equal(wire.includes(token),false)
    assert.equal(wire.includes(JSON.stringify(root).slice(1,-1)),false)
  }
})
