// node next/examples/file-review.mjs
// 两个本机进程通过小屋的 HTTP 接口配对。文件预先放好，模型仅模拟回复。
import { fork } from 'node:child_process'
import { createHash, randomUUID } from 'node:crypto'
import { subscribe } from 'node:diagnostics_channel'
import { once } from 'node:events'
import { mkdir, mkdtemp, readFile, realpath, writeFile } from 'node:fs/promises'
import { createServer } from 'node:http'
import { tmpdir } from 'node:os'
import { join } from 'node:path'
import { setTimeout as delay } from 'node:timers/promises'
import { start } from '../start.mjs'
import { runWorker } from '../work/worker.mjs'

const source = 'function seats(n) { return n + 1 }\n'

export async function fileReview() {
  const root = await realpath(await mkdtemp(join(tmpdir(), 'bothouse-review-')))
  const webToken = randomUUID()
  const house = await start({ port:0, config:{ life:false, users:{ me:{ webToken } } } })
  const workers = [], checks = [], models = []
  const mock = createServer(async (req, res) => {
    if (req.url !== '/v1/chat/completions' || req.method !== 'POST') return res.writeHead(404).end()
    let raw = ''
    for await (const chunk of req.setEncoding('utf8')) raw += chunk
    let model
    try { ({ model } = JSON.parse(raw)) } catch { return res.writeHead(400).end() }
    models.push(model)
    const content = model === 'draft' ? '已提供示例初稿。' : '请另行验证业务逻辑。'
    res.end(JSON.stringify({ choices:[{ message:{ content } }] }))
  })

  async function request(route, body) {
    const response = await fetch(house.url + route, {
      method:body ? 'POST' : 'GET', headers:{ Authorization:'Bearer ' + webToken, 'Content-Type':'application/json' },
      body:body && JSON.stringify(body),
    })
    const reply = await response.json()
    if (!response.ok) throw new Error(reply.error)
    return reply
  }
  async function waitFor(read) {
    const deadline = Date.now() + 15000
    do {
      if (workers.some(w => w.proc.exitCode !== null)) throw new Error('示例执行端提前退出')
      const result = read(await request('/api/state?role=gpt&view=hive'))
      if (result) return result
      await delay(50)
    } while (Date.now() < deadline)
    throw new Error('等待执行端上线或交付超时')
  }
  async function pair(name, model, file) {
    const workspace = join(root, model)
    await mkdir(workspace)
    const path = join(workspace, file)
    await writeFile(path, source, { flag:'wx' })
    const { code } = await request('/api/link', { op:'issue', name })
    const { device, token } = await request('/hive/pair', { code, models:['codex'] })
    const baseUrl = 'http://127.0.0.1:' + mock.address().port + '/v1'
    const config = {
      token, url:house.url, paired:true, workspace, models:{ codex:{ type:'chat', baseUrl, model } },
      artifact:{ path:file, action:'syntax' },
      actions:{ syntax:{ command:process.execPath, args:['--check', file] } },
    }
    const configFile = join(root, model + '.json')
    await writeFile(configFile, JSON.stringify(config), { flag:'wx', mode:0o600 })
    const proc = fork(import.meta.filename, ['--worker', configFile], {
      cwd:root, windowsHide:true, execArgv:[], silent:true,
      env:{ HOME:root, USERPROFILE:root, TEMP:root, TMP:root, TMPDIR:root, PATH:root, SystemRoot:process.env.SystemRoot },
    })
    proc.on('message', check => checks.push(check))
    workers.push({ proc, closed:once(proc, 'close') })
    const agent = await waitFor(({ hive }) => hive.agents.find(a =>
      a.device === device && a.kind === 'model' && a.artifactReady === 'check'))
    await writeFile(configFile, '{}')
    return { id:agent.id, path, file }
  }
  try {
    mock.listen(0, '127.0.0.1')
    await once(mock, 'listening')
    const author = await pair('初稿端', 'draft', 'entry.js')
    const reviewer = await pair('复核端', 'review', 'copy.js')
    const { id } = await request('/api/hive', {
      role:'gpt', op:'create', mode:'review', goal:'核对两份脚本并运行固定语法检查',
      members:[author.id, reviewer.id], artifact:true, check:true,
    })
    async function round(revision) {
      const { group, notice } = await waitFor(({ hive, messages }) => {
        const group = hive.groups.find(g => g.id === id)
        if (group.tasks.every(t => t.revision === revision && ['done','failed'].includes(t.status)))
          return { group, notice:messages.at(-1).text }
      })
      const files = []
      for (const { file, path } of [author, reviewer]) {
        const bytes = await readFile(path)
        files.push({ file, bytes:bytes.length, sha256:createHash('sha256').update(bytes).digest('hex') })
      }
      const events = group.messages.filter(m => m.revision === revision && ['claim','deliver','fail'].includes(m.type))
        .map(m => m.taskId + ' ' + m.type)
      const tasks = group.tasks.map(({ id, status, progress, results, error }) => ({
        id, status, progress, results:results.filter(r => r.revision === revision).map(r => r.text), error,
      }))
      return { revision, files, events, tasks, notice }
    }
    const match = await round(1)
    await writeFile(reviewer.path, source.replace('+ 1', '+ 2'))
    await request('/api/hive', {
      role:'gpt', op:'supplement', id, taskId:'draft', revision:1, text:'复核端副本已更改，请重新核对。',
    })
    const mismatch = await round(2)
    return { match, mismatch, models, checks }
  } finally {
    for (const { proc } of workers) if (proc.exitCode === null) proc.kill()
    await Promise.all(workers.map(w => w.closed))
    await new Promise(resolve => mock.close(resolve))
    await house.close()
  }
}

if (import.meta.main && process.argv[2] === '--worker') {
  // Observe the actual check process, independently of model replies and task receipts.
  const node = await realpath(process.execPath)
  subscribe('child_process', ({ process:child }) => child.once('exit', code => {
    const [command, flag, file] = child.spawnargs
    if (command === node && flag === '--check') process.send({ file, code })
  }))
  await runWorker(process.argv[3])
} else if (import.meta.main) {
  console.log('本机双执行端演示。文件预置，模型回复为模拟，SHA-256 和 node --check 实测。语法通过不保证逻辑正确。')
  const { match, mismatch, models, checks } = await fileReview()
  for (const round of [match, mismatch]) {
    console.log('\n第 ' + round.revision + ' 轮 · ' + (round === match ? '副本相同' : '复核端只改一个字符'))
    console.log(round.events.join(' → '))
    console.log(round.tasks.map(t => t.id + ' ' + t.status + ' ' + t.progress + '%').join(' · '))
    console.log(round.notice)
  }
  console.log('\n模拟模型调用顺序  ' + models.join(' → '))
  for (const { file, code } of checks) console.log('node --check ' + file + '  退出码 ' + code)
}
