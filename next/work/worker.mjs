import { execFile } from 'node:child_process'
import { readdir, readFile, realpath } from 'node:fs/promises'
import { basename, resolve } from 'node:path'
import { setTimeout as delay } from 'node:timers/promises'
import { parseArgs } from 'node:util'
import { pairedArgs, workingDirectory } from './worker-workspace.mjs'
import { receiptText } from './receipt.mjs'
import { artifactCapability, prepareArtifact } from './artifact.mjs'

export async function execute(job, config, signal, onActivity, onUsage) {
  signal?.throwIfAborted()
  const { actions = {}, models = {} } = config
  const edit = job.input?.edit === true
  if (edit && (job.kind !== 'model' || !config.paired || !config.editable))
    throw new Error('这台电脑没有授权编辑。请在执行端使用 --allow-edits 重新配对并选择 CLI。')
  // Pairing records a canonical root. A replacement link cannot change that grant.
  if (config.paired && await realpath(config.workspace).catch(() => null) !== config.workspace)
    throw new Error('本机授权目录已变化，请核对后重新配对')
  const specified = job.input?.workspace !== undefined
  const workspace = specified ? await workingDirectory(config.workspace, job.input.workspace) : config.workspace
  if (job.input?.artifact && (job.kind !== 'model' || edit && job.input.artifact.role !== 'draft'))
    throw new Error('产物复核只支持只读模型任务。')
  if (job.kind === 'inventory') {
    onActivity?.('inventory')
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
    const { command, args = [], failure } = actions[name]
    // Never forward a job's command line, stdin or shell options to the child.
    return new Promise((accept, reject) => {
      const child = execFile(command, args, {
        cwd: workspace, signal, shell: false, windowsHide: true, killSignal: 'SIGKILL',
      }, (error, stdout) => {
        if (signal?.aborted) return reject(signal.reason)
        if (error) {
          // Only built-ins can supply a formatter. Never persist child stderr or argv.
          const code = error.code ?? error.signal
          const reason = typeof failure === 'function' ? failure(code, stdout) : `动作执行失败（${code}）`
          return reject(new Error(reason))
        }
        accept(stdout.trim() || '动作已完成')
      })
      child.once('spawn', () => {
        const name = basename(command).replace(/\.exe$/i, '').toLowerCase()
        onActivity?.(['git','node'].includes(name) ? name : 'action')
      })
      child.stdin.end()
    })
  }
  if (job.kind === 'model') {
    if (typeof job.model !== 'string' || !Object.hasOwn(models, job.model)) throw new Error('本机未配置此模型')
    const text = job.input?.text
    if (typeof text !== 'string' || !text.trim()) throw new Error('请提供模型输入')
    const { generate } = await import('../adapters/models.mjs')
    const model = { cwd: workspace, ...models[job.model] }
    if ((specified || job.input.artifact) && model.type === 'cli') model.cwd = workspace
    if (edit) {
      if (model.type !== 'cli') throw new Error('这项模型不支持工作区编辑。')
      model.args = pairedArgs(job.model, true)
    }
    // Only opt native executables with our exact paired arguments into a stream.
    // User-configured CLIs keep their command line and plain text output.
    if ((onActivity || onUsage) && model.type === 'cli') {
      const name = basename(model.command).replace(/\.exe$/i, '').toLowerCase()
      const native = name === 'codex' && job.model === 'codex' ||
        name === 'claude' && ['claude','claude-code'].includes(job.model)
      model.activityName = native ? name : 'cli'
      model.activityFormat = native && JSON.stringify(model.args) === JSON.stringify(pairedArgs(name, edit))
        ? name : undefined
    }
    const verify = job.input.artifact && await prepareArtifact(config,workspace,job.input.artifact,signal)
    const result = await generate(model, { ...job.input, text, signal }, onActivity, onUsage)
    return verify ? { result,artifact:await verify() } : result
  }
  throw new Error('不支持此类任务')
}

function connect(url, token, measure) {
  let latencyMs
  let offline = false
  const networkErrors = new Set(['ECONNREFUSED', 'ECONNRESET', 'EPIPE', 'EHOSTUNREACH', 'ENETUNREACH',
    'ETIMEDOUT', 'EAI_AGAIN', 'ENOTFOUND', 'UND_ERR_SOCKET'])
  return async function post(route, body, signal) {
    try {
      const started = performance.now()
      const response = await fetch(new URL('/worker/' + route, url), {
        method: 'POST', redirect: 'error', signal: AbortSignal.any([signal, AbortSignal.timeout(4500)]),
        headers: { Authorization: 'Bearer ' + token, 'Content-Type': 'application/json' },
        body: JSON.stringify(measure && latencyMs != null ? { ...body, latencyMs } : body),
      })
      if (response.ok) {
        const data = await response.json()
        // New paired workers report the previous complete round trip. Legacy hubs
        // see precisely the original request unless they opt in on a claim.
        if (data.measureLatency) measure = true
        latencyMs = Math.round(performance.now() - started)
        if (offline) console.error('已重新连接小屋。')
        offline = false
        return data
      }
      latencyMs = undefined
      await response.body?.cancel()
      if (response.status < 500 && ![408, 429].includes(response.status))
        throw new Error(`worker ${route} HTTP ${response.status}`)
    } catch (error) {
      latencyMs = undefined
      if (signal.aborted || (error.name !== 'TimeoutError' && !networkErrors.has(error.cause?.code))) throw error
    }
    if (!offline) console.error('暂时无法连接小屋，稍后重连。')
    offline = true
    return null
  }
}

async function work(post, config, signal, foreground = false) {
  const mode = foreground ? { foreground: true } : {}
  const artifactReady = !foreground && artifactCapability(config)
  while (!signal.aborted) {
    const poll = await post('claim', artifactReady ? {artifactReady} : mode, signal)
    if (!poll?.job) {
      await delay(poll && foreground ? 350 : 1000, undefined, { signal })
      continue
    }
    const { job } = poll
    const receipt = { ...mode, id: job.id, revision: job.revision }
    const task = new AbortController()
    const active = AbortSignal.any([signal, task.signal])
    let fatal, reporting, latest, done
    async function heartbeat(progress = false) {
      if (reporting || done || active.aborted) return
      const code = latest
      reporting = true
      try {
        const status = await post('heartbeat', code ? { ...receipt, activity: code } : receipt, active)
        // Observations are optional. A dropped progress update must not discard
        // useful work. Explicit revocations still stop it immediately.
        if (status ? !status.accepted : !progress) task.abort()
      } catch (error) {
        fatal = error
        task.abort()
      } finally {
        reporting = false
        if (latest !== code) void heartbeat(true)
      }
    }
    const timer = setInterval(heartbeat, 5000)
    const report = poll.reportActivity ? code => {
      if (active.aborted || code === latest) return
      latest = code
      void heartbeat(true)
    } : undefined
    let outcome
    try {
      const measure = poll.reportUsage ? counts => { receipt.usage = counts } : undefined
      const result = await execute(job, config, active, report, measure)
      outcome = job.input?.artifact ? { result:receiptText(result.result,32000),artifact:result.artifact }
        : { result:receiptText(result,32000) }
    } catch (error) {
      outcome = { error: receiptText(error.message || '执行中断', 4000) }
    } finally {
      done = true
      clearInterval(timer)
    }
    if (fatal) throw fatal
    // The hub accepts a running revision only once. Resend its saved outcome,
    // never re-execute. Allow for a 5s heartbeat gap and a 4.5s POST within 30s.
    const payload = { ...receipt, ...outcome }
    const retryUntil = performance.now() + 20_000
    for (let wait = 1000; !active.aborted; wait *= 2) {
      const ack = await post('finish', payload, signal)
      if (ack !== null || foreground || performance.now() + wait > retryUntil) break
      await delay(wait, undefined, { signal })
    }
  }
}

export async function runWorker(file, url) {
  const config = JSON.parse((await readFile(file, 'utf8')).replace(/^\uFEFF/, ''))
  if (!config.token || !config.workspace) throw new Error('请在 worker 配置中填写 token 和 workspace')
  if (config.paired && url && url !== config.url) throw new Error('已配对的电脑请使用原服务地址')
  url ??= config.url
  if (!url) throw new Error('请通过 --url 指定小屋地址')
  config.configFile = resolve(file)
  const parallel = config.parallel ?? 1
  if (!Number.isSafeInteger(parallel) || parallel < 1 || parallel > 16) throw new Error('parallel 需要设置为 1 至 16 的整数')
  const stop = new AbortController()
  const close = () => stop.abort()
  process.once('SIGINT', close)
  process.once('SIGTERM', close)
  try {
    const post = connect(url, config.token, !!config.paired)
    const lanes = Array.from({ length: parallel }, () => work(post, config, stop.signal))
    if (Object.keys(config.models ?? {}).length) lanes.push(work(post, config, stop.signal, true))
    await Promise.all(lanes)
  } catch (error) {
    if (!stop.signal.aborted) throw error
  } finally {
    stop.abort()
    process.off('SIGINT', close)
    process.off('SIGTERM', close)
  }
}

if (import.meta.main) {
  try {
    const { values } = parseArgs({ options: { url: { type: 'string' }, config: { type: 'string' } } })
    if (!values.config) throw new Error('用法：node next/work/worker.mjs [--url URL] --config FILE')
    await runWorker(values.config, values.url)
  } catch (error) {
    console.error(error instanceof SyntaxError ? 'worker 配置或服务响应不是有效 JSON' : error.message)
    process.exitCode = 1
  }
}
