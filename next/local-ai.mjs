import { spawn, execFile } from 'node:child_process'
import { createHash, randomUUID } from 'node:crypto'
import { once } from 'node:events'
import { createReadStream, createWriteStream } from 'node:fs'
import { mkdir, open, readdir, rename, stat } from 'node:fs/promises'
import { createServer } from 'node:net'
import { homedir } from 'node:os'
import { basename, join, resolve } from 'node:path'
import { createInterface } from 'node:readline'
import { pipeline } from 'node:stream/promises'
import { parseArgs } from 'node:util'
import { start } from './start.mjs'
import { localWorkspace } from './adapters/workspace.mjs'

const program = {
  url: 'https://github.com/ggml-org/llama.cpp/releases/download/b13363/llama-b13363-bin-win-cpu-x64.zip',
  bytes: 27445877,
  runtimeSha256: 'd39266121c45a4341f3e14d608b96eb07c7022c25519de8c203731c0326738c4',
  sha256: '438b81210d0672c125bbe039350db7fc54b83bdfad95c5579111e29637a20d6b',
}
const qwen = {
  name: 'Qwen-local', alias: 'qwen2.5-0.5b-instruct',
  url: 'https://huggingface.co/Qwen/Qwen2.5-0.5B-Instruct-GGUF/resolve/9217f5db79a29953eb74d5343926648285ec7e67/qwen2.5-0.5b-instruct-q4_k_m.gguf',
  bytes: 491400032,
  sha256: '74a4da8c9fdbcd15bd1f6d01d621410d31c6fc00986f5eb687824e7b93d7a9db',
}
const mini = {
  name: 'MiniCPM-local', alias: 'MiniCPM4-0.5B-QAT-Int4',
  url: 'https://huggingface.co/openbmb/MiniCPM4-0.5B-QAT-Int4-GGUF/resolve/4d70679dbea99c0dfa7bef0c6fa1bffc25997246/MiniCPM4-0.5B-QAT-Int4_gptq_aware_q4_0.gguf',
  bytes: 265307040,
  sha256: 'fa4ad3f448355578ce5e4021204be319e5a3cb665fb173607f92bc139c96a290',
  args: ['--chat-template', 'chatml'],
}
const host = '127.0.0.1'

export async function cacheFile(cache, asset, signal, request = fetch) {
  const file = join(cache, basename(asset.url))
  const existing = await stat(file).catch(error => {
    if (error.code !== 'ENOENT') throw error
  })
  const hash = createHash('sha256')
  if (existing) {
    console.log('校验缓存  ' + basename(file))
    if (existing.size === asset.bytes) {
      for await (const chunk of createReadStream(file, { signal, highWaterMark: 1024 * 1024 })) hash.update(chunk)
      if (hash.digest('hex') === asset.sha256) return file
    }
    throw new Error('缓存 SHA-256 校验失败，请移走该文件后重试。' + file)
  }

  if (!request) throw new Error('缺少本机 AI 缓存，请先准备 ' + basename(file))
  console.log('正在下载  ' + asset.url)
  const deadline = AbortSignal.timeout(30 * 60_000)
  const download = signal ? AbortSignal.any([signal, deadline]) : deadline
  const part = file + '.' + randomUUID() + '.part'
  let bytes = 0, progress = 0
  try {
    const response = await request(asset.url, { signal: download })
    if (!response.ok) {
      await response.body?.cancel()
      throw new Error('下载失败，HTTP ' + response.status + '。' + asset.url)
    }
    await pipeline(response.body, async function* (chunks) {
      for await (const chunk of chunks) {
        bytes += chunk.length
        if (bytes > asset.bytes) throw new Error('下载超出官方文件大小，已停止。')
        hash.update(chunk)
        const pct = Math.floor(10 * bytes / asset.bytes)
        if (pct > progress) {
          progress = pct
          console.log(basename(file) + '  ' + pct * 10 + '%')
        }
        yield chunk
      }
    }, createWriteStream(part, { flags: 'wx' }), { signal: download })
  } catch (error) {
    signal?.throwIfAborted()
    throw new Error('未能下载 ' + basename(file) + '（' + error.message + '）。\n' +
      '请检查网络和可用磁盘空间后重试。\n双击同目录的 Start-IM.cmd 可先体验模拟 QQ 和客户端，无需下载模型。', { cause: error })
  }
  if (bytes !== asset.bytes || hash.digest('hex') !== asset.sha256)
    throw new Error('下载文件大小或 SHA-256 校验失败，未使用该文件。' + part)
  await rename(part, file)
  return file
}

async function prepare(cache, selected, signal, request = fetch) {
  if (request) {
    const bytes = selected.reduce((n, asset) => n + asset.bytes, program.bytes)
    console.log('本机 AI · 首次下载约 ' + Math.round(bytes / 1e6) + ' MB。已有文件通过 SHA-256 校验后直接复用。')
    console.log(['llama.cpp  ' + program.url, ...selected.map(m => m.name + '  ' + m.url)].join('\n'))
    await mkdir(cache, { recursive: true })
  }
  const zip = await cacheFile(cache, program, signal, request)
  const models = []
  for (const asset of selected) models.push({ ...asset, file: await cacheFile(cache, asset, signal, request) })
  const bin = join(cache, 'llama-b13363')
  await prepareRuntime(bin, zip, program.runtimeSha256, signal)
  console.log('文件校验通过，正在加载模型。')
  return { bin, models }
}

// Match benchmark/portable.mjs: the sorted filenames and bytes of the server and all DLLs.
export async function prepareRuntime(bin, zip, expected, signal) {
  async function verified() {
    const hash = createHash('sha256')
    for (const name of (await readdir(bin)).sort()) {
      if (name !== 'llama-server.exe' && !/\.dll$/i.test(name)) continue
      hash.update(name)
      for await (const chunk of createReadStream(join(bin, name), { signal })) hash.update(chunk)
    }
    return hash.digest('hex') === expected
  }
  await mkdir(bin, { recursive: true })
  // Windows locks these files while another local AI window is open.
  if (await verified()) return
  const tar = join(process.env.SystemRoot, 'System32', 'tar.exe')
  // Windows tar can lose Unicode paths in argv. Use cwd and a seekable ZIP
  // handle instead: this tar also fails to read some ZIPs from a pipe.
  await using archive = await open(zip)
  const unpack = spawn(tar, ['-xf', '-'], {
    cwd: bin, stdio: [archive, 'ignore', 'inherit'], windowsHide: true, signal,
  })
  const [code] = await once(unpack, 'close')
  if (code !== 0) throw new Error(`tar.exe 解压推理程序失败（${code}）`)
  if (!await verified()) throw new Error('推理程序 SHA-256 校验失败，请移走该目录后重试。' + bin)
}

async function runModel(bin, { name, alias, file, args = [] }, signal) {
  signal.throwIfAborted()
  const apiKeyEnv = 'BOTHOUSE_LOCAL_' + randomUUID()
  const key = randomUUID()
  const { SystemRoot, TEMP } = process.env
  const child = spawn(join(bin, 'llama-server.exe'), [
    '-m', file, '--alias', alias, '--host', host, '--port', '0', ...args,
    '--offline', '--no-ui', '--no-agent', '--no-slots', '--cors-origins', 'localhost',
    '-ngl', '0', '-t', '4', '-c', '8192', '-np', '1', '--cache-ram', '0', '--temp', '0',
  ], {
    cwd: bin, windowsHide: true, stdio: ['ignore', 'ignore', 'pipe'],
    env: { SystemRoot, TEMP, USERPROFILE: bin, LLAMA_API_KEY: key },
  })
  // Let llama.cpp bind its own ephemeral port. Never attach to an existing service.
  const ready = Promise.withResolvers()
  const lines = createInterface({ input: child.stderr })
  lines.on('line', line => {
    const match = line.match(/listening on (http:\/\/127\.0\.0\.1:\d+)/)
    if (match) ready.resolve(match[1] + '/v1')
  })
  child.once('error', ready.reject)
  const ended = new Promise(resolve => child.once('close', code => {
    ready.reject(new Error(name + ' 未能启动，退出码 ' + code))
    resolve(code)
  }))
  const stop = () => { child.kill() }
  process.once('exit', stop)
  function close() {
    process.off('exit', stop)
    delete process.env[apiKeyEnv]
    stop()
    return ended
  }
  const loading = AbortSignal.any([signal, AbortSignal.timeout(90_000)])
  const cancel = () => ready.reject(loading.reason)
  loading.addEventListener('abort', cancel, { once: true })
  try {
    const baseUrl = await ready.promise
    const response = await fetch(baseUrl + '/models', {
      headers: { Authorization: 'Bearer ' + key }, signal: loading, redirect: 'error',
    })
    if (!response.ok || !(await response.json()).data.some(m => m.id === alias))
      throw new Error('模型服务未返回预期的 ' + name + ' 模型。')
    process.env[apiKeyEnv] = key
    // Both bundled CPU models can otherwise repeat an answer up to the full context window.
    return { name, config: { type: 'chat', model: alias, baseUrl, apiKeyEnv, maxTokens:384 }, close, ended, pid: child.pid }
  } catch (error) {
    await close()
    throw error
  } finally {
    loading.removeEventListener('abort', cancel)
  }
}

// The acceptance replay uses one pinned model in independent in-memory houses.
// Do not download missing assets or load an existing user's configuration.
export async function cachedQwen(cache, signal = new AbortController().signal) {
  if (process.platform !== 'win32' || process.arch !== 'x64')
    throw new Error('本机 AI 快捷入口需要 Windows x64 和 64 位 Node.js。')
  const { bin, models } = await prepare(cache, [qwen], signal, null)
  return runModel(bin, models[0], signal)
}

function openBrowser(url) {
  execFile(join(process.env.SystemRoot, 'System32', 'rundll32.exe'),
    ['url.dll,FileProtocolHandler', url], { windowsHide: true },
    error => { if (error) console.error('请在浏览器中打开 ' + url) })
}

export async function launchLocalAI(args, {
  root = join(homedir(), '.bothouse-next', 'local-ai'),
  open = openBrowser, signal = new AbortController().signal,
} = {}) {
  const { values } = parseArgs({ args, options: {
    port: { type: 'string', default: '4876' },
    data: { type: 'string' },
    open: { type: 'boolean' },
    duo: { type: 'boolean' },
    tour: { type: 'boolean' },
  } })
  if (!/^\d{1,5}$/.test(values.port) || Number(values.port) > 65535)
    throw new Error('请用 --port 指定 0 到 65535 的整数端口。')
  const port = Number(values.port)
  if (values.tour && (!values.duo || values.data !== undefined))
    throw new Error('示例空间仅使用双模型和临时数据，不能指定已有的资料库。')
  if (process.platform !== 'win32' || process.arch !== 'x64')
    throw new Error('本机 AI 快捷入口需要 Windows x64 和 64 位 Node.js。')
  const data = values.tour ? undefined : resolve(values.data ?? join(root, 'house'))
  const running = []
  let house, closing
  function close() {
    return closing ??= Promise.all([...running.map(model => model.close()), house?.close()])
  }
  try {
    // Detect an occupied web port before touching the cache or starting the model.
    const probe = createServer()
    probe.listen(port, host)
    await once(probe, 'listening')
    await new Promise(resolve => probe.close(resolve))
    const { bin, models } = await prepare(join(root, 'cache'), values.duo ? [qwen, mini] : [qwen], signal)
    for (const model of models) running.push(await runModel(bin, model, signal))
    signal.throwIfAborted()
    const me = { ...localWorkspace(), defaultModel: qwen.name, models: Object.fromEntries(running.map(m => [m.name, m.config])) }
    if (values.tour) {
      const { startDualEntry } = await import('./examples/dual-entry.mjs')
      house = await startDualEntry({ users: { me }, port, tour: true })
    } else {
      house = await start({ config: { users: { me } }, data, port, localAI: true })
    }
    signal.throwIfAborted()
    for (const model of running) model.ended.then(code => {
      if (!closing) {
        console.error(model.name + ' 意外退出（' + code + '），小屋已停止，请重新启动。')
        process.exitCode = 1
        return close()
      }
    })
    if (values.tour) {
      console.log('正在用本机模型处理海风影展示例。关闭服务后，本次空间的所有内容都会清空。')
      const { openTour } = await import('./examples/tour.mjs')
      await openTour(house.url)
    }
    console.log('BotHouse · ' + Object.keys(me.models).join(' + ') + '  ' + house.url + '\n小屋数据  ' + (data ?? '临时示例空间'))
    if (values.duo) console.log('普通聊天默认用 Qwen。可在「多模型分工」分派任务。两个小模型都可能答错，请核对原文。')
    if (values.open) open(house.url)
    return { url: house.url, demoChatUrl: house.demoUrl,
      modelPid: running[0].pid, modelPids: running.map(m => m.pid), close }
  } catch (error) {
    await close()
    if (error.code === 'EADDRINUSE') {
      const mode = values.tour ? ' --duo --tour' : values.duo ? ' --duo' : ''
      const retry = values.data === undefined
        ? '运行以下命令自动选取空闲端口。\nnode "' + import.meta.filename + '"' + mode + ' --port 0 --open'
        : '请保留原命令的 --data 和其他参数，使用 --port 0 自动选取空闲端口。'
      throw new Error('端口 ' + port + ' 已被占用。' + retry, { cause: error })
    }
    throw error
  }
}

if (import.meta.main) {
  const controller = new AbortController()
  let house
  function stop() {
    controller.abort()
    process.stdin.pause()
    return house?.close()
  }
  for (const event of ['SIGINT', 'SIGTERM', 'SIGHUP', 'SIGBREAK']) process.once(event, stop)
  try {
    house = await launchLocalAI(process.argv.slice(2), { signal: controller.signal })
    console.log('请保持窗口开启。按回车或 Ctrl+C 停止本次启动的小屋和模型。')
    process.stdin.once('data', stop)
    process.stdin.unref?.()
  } catch (error) {
    if (!controller.signal.aborted) {
      console.error('本机 AI 启动失败。' + error.message)
      process.exitCode = 1
    }
  }
}
