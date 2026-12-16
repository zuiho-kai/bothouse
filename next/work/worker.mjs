import { execFile } from 'node:child_process'
import { readdir, readFile } from 'node:fs/promises'
import { resolve } from 'node:path'
import { setTimeout as delay } from 'node:timers/promises'
import { parseArgs } from 'node:util'
import { receiptText } from './receipt.mjs'

export async function execute(job, config, signal) {
  signal?.throwIfAborted()
  const { workspace, actions = {}, models = {} } = config
  if (job.kind === 'inventory') {
    const files = []
    let folders = 0
    const privateName = /^\.|^worker\.json$|^id_(rsa|ed25519|ecdsa)|(?:^|[._-])(secrets?|credentials?|token|auth|env|key|pem|pfx|p12)(?:[._-]|$)/i
    for (const entry of await readdir(workspace, { withFileTypes: true })) {
      if (privateName.test(entry.name) || resolve(workspace, entry.name) === config.configFile) continue
      if (entry.isDirectory()) folders++
      if (entry.isFile()) files.push(entry.name)
    }
    return `顶层有 ${files.length} 个文件、${folders} 个文件夹。\n${files.sort().join('、')}`.trim()
  }
  if (job.kind === 'action') {
    const name = job.input?.action
    if (typeof name !== 'string' || !Object.hasOwn(actions, name)) throw new Error('本机未配置此动作')
    const { command, args = [] } = actions[name]
    // Never forward a job's command line, stdin or shell options to the child.
    return new Promise((accept, reject) => {
      const child = execFile(command, args, {
        cwd: workspace, signal, shell: false, windowsHide: true, killSignal: 'SIGKILL',
      }, (error, stdout) => {
        if (signal?.aborted) return reject(signal.reason)
        if (error) return reject(new Error(`动作执行失败（${error.code ?? error.signal}）`))
        accept(stdout.trim() || '动作已完成')
      })
      child.stdin.end()
    })
  }
  if (job.kind === 'model') {
    if (typeof job.model !== 'string' || !Object.hasOwn(models, job.model)) throw new Error('本机未配置此模型')
    const text = job.input?.text
    if (typeof text !== 'string' || !text.trim()) throw new Error('请提供模型输入')
    const { generate } = await import('../adapters/models.mjs')
    return generate({ cwd: workspace, ...models[job.model] }, { ...job.input, text, signal })
  }
  throw new Error('不支持此类任务')
}

async function work(url, config, signal, foreground = false) {
  async function post(route, body, active = signal) {
    const response = await fetch(new URL('/worker/' + route, url), {
      method: 'POST', redirect: 'error', signal: AbortSignal.any([active, AbortSignal.timeout(4500)]),
      headers: { Authorization: 'Bearer ' + config.token, 'Content-Type': 'application/json' },
      body: JSON.stringify(foreground ? { ...body, foreground: true } : body),
    })
    if (!response.ok) {
      await response.body?.cancel()
      throw new Error(`worker ${route} HTTP ${response.status}`)
    }
    return response.json()
  }

  while (!signal.aborted) {
    const { job } = await post('claim', {})
    if (!job) {
      await delay(foreground ? 350 : 1000, undefined, { signal })
      continue
    }
    const receipt = { id: job.id, revision: job.revision }
    const task = new AbortController()
    const active = AbortSignal.any([signal, task.signal])
    const timer = setInterval(async () => {
      try {
        const { accepted } = await post('heartbeat', receipt, active)
        if (!accepted) task.abort()
      } catch (error) {
        if (!active.aborted) console.error(error.message)
        task.abort()
      }
    }, 5000)
    let outcome
    try {
      outcome = { result: receiptText(await execute(job, config, active), 32000) }
    } catch (error) {
      outcome = { error: receiptText(error.message || '执行中断', 4000) }
    } finally {
      clearInterval(timer)
    }
    if (!active.aborted) await post('finish', { ...receipt, ...outcome })
  }
}

if (import.meta.main) {
  const stop = new AbortController()
  process.once('SIGINT', () => stop.abort())
  process.once('SIGTERM', () => stop.abort())
  try {
    const { values } = parseArgs({ options: { url: { type: 'string' }, config: { type: 'string' } } })
    if (!values.url || !values.config) throw new Error('用法：node next/work/worker.mjs --url URL --config FILE')
    const config = JSON.parse((await readFile(values.config, 'utf8')).replace(/^\uFEFF/, ''))
    if (!config.token || !config.workspace) throw new Error('请在 worker 配置中填写 token 和 workspace')
    config.configFile = resolve(values.config)
    const parallel = config.parallel ?? 1
    if (!Number.isSafeInteger(parallel) || parallel < 1 || parallel > 16) throw new Error('parallel 需要设置为 1 至 16 的整数')
    const lanes = Array.from({ length: parallel }, () => work(values.url, config, stop.signal))
    if (Object.keys(config.models ?? {}).length) lanes.push(work(values.url, config, stop.signal, true))
    await Promise.all(lanes)
  } catch (error) {
    if (!stop.signal.aborted) {
      console.error(error instanceof SyntaxError ? 'worker 配置或服务响应不是有效 JSON' : error.message)
      process.exitCode = 1
      stop.abort()
    }
  }
}
