import { execFile } from 'node:child_process'
import { createHash } from 'node:crypto'
import { constants } from 'node:fs'
import { lstat, open, realpath } from 'node:fs/promises'
import { basename, isAbsolute, relative, resolve, sep } from 'node:path'
import { receiptText } from './receipt.mjs'

const privateName = /^\.|^worker\.json$|^id_(rsa|ed25519|ecdsa)|(?:^|[._-])(secrets?|credentials?|passwords?|tokens?|auth|env|keys?|pem|pfx|p12)(?:[._-]|$)/i
const safeName = name => typeof name === 'string' && name.length <= 255 && !!name.trim() &&
  !/[\\/:\p{C}\p{Zl}\p{Zp}]/u.test(name) && !privateName.test(name) && !/[. ]$/.test(name)
const inside = (root,path) => {
  const rel = relative(root,path)
  return rel && !isAbsolute(rel) && rel !== '..' && !rel.startsWith('..' + sep)
}
const valid = value => Number.isSafeInteger(value?.bytes) && value.bytes >= 0 &&
  typeof value.sha256 === 'string' && /^[0-9a-f]{64}$/.test(value.sha256)
const same = (a,b) => a.bytes === b.bytes && a.sha256 === b.sha256
const describe = file => file.name + ' · ' + file.bytes + ' 字节 · SHA-256 ' + file.sha256
const mismatch = (file,expected) => '产物核对失败，本机文件与初稿不一致。\n' + describe(file) +
  '\n初稿 ' + expected.bytes + ' 字节 · SHA-256 ' + expected.sha256
const unavailable = '产物核对失败。请在本机执行端配置授权目录内的非私密文件。'

// This is all the hub learns about local configuration before an explicit job.
export function artifactCapability(config) {
  const { path,action } = config.artifact ?? {}
  if (config.paired !== true || typeof path !== 'string' || !path.split(/[\\/]/).every(safeName)) return
  if (typeof action !== 'string' || !Object.hasOwn(config.actions ?? {},action)) return 'hash'
  const {command,args=[]} = config.actions[action] ?? {}
  if (typeof command !== 'string' || !isAbsolute(command) || inside(config.workspace,command) ||
      !Array.isArray(args) || args.some(arg => typeof arg !== 'string') ||
      /^(cmd|powershell|pwsh|sh|bash|dash|zsh|fish)(\.exe)?$/i.test(basename(command)) ||
      /\.(bat|cmd|ps1)$/i.test(command)) return 'hash'
  return 'check'
}

// Run only the preselected local executable with its fixed arguments. Never
// interpolate the task or the filename. Keep diagnostics and environment local.
async function check({command,args=[]},cwd,signal) {
  const executable = await realpath(command)
  if (inside(cwd,executable) || basename(executable) !== basename(command)) return false
  return new Promise(resolve => {
    const env = process.platform === 'win32' ? {SystemRoot:process.env.SystemRoot} : {}
    const child = execFile(executable,args,{cwd,env,signal,shell:false,windowsHide:true,
      timeout:60_000,killSignal:'SIGKILL'},error => resolve(!error))
    child.stdin?.end()
  })
}

async function fingerprint(path,configFile,signal) {
  try {
    if (await realpath(path) !== path || configFile && await realpath(configFile) === path) throw new Error()
    const before = await lstat(path)
    if (!before.isFile() || before.nlink !== 1) throw new Error()
    await using file = await open(path,constants.O_RDONLY | (constants.O_NOFOLLOW ?? 0))
    const opened = await file.stat()
    if (before.dev !== opened.dev || before.ino !== opened.ino || !opened.isFile()) throw new Error()
    const hash = createHash('sha256')
    let bytes = 0
    for await (const chunk of file.createReadStream({signal,autoClose:false})) {
      bytes += chunk.length
      hash.update(chunk)
    }
    const after = await lstat(path)
    if (bytes !== after.size || before.ctimeMs !== after.ctimeMs || before.ino !== after.ino ||
        before.dev !== after.dev || after.nlink !== 1 || await realpath(path) !== path) throw new Error()
    return { name:basename(path),bytes,sha256:hash.digest('hex') }
  } catch {
    signal?.throwIfAborted()
    throw new Error('产物核对失败。文件缺失、发生变化或不在授权范围内，请先同步并检查本机配置。')
  }
}

export async function prepareArtifact(config,workspace,request,signal) {
  const capability = artifactCapability(config)
  if (!capability) throw new Error(unavailable)
  if (request.role !== 'draft' && (request.role !== 'review' || !valid(request.expected)))
    throw new Error('产物核对失败。缺少有效的初稿回执。')
  if (typeof request.check !== 'boolean' || request.check && capability !== 'check')
    throw new Error('产物核对失败。本机未授权固定检查动作。')
  const path = resolve(config.workspace,...config.artifact.path.split(/[\\/]/))
  if (!inside(workspace,path)) throw new Error(unavailable)
  async function read() {
    const file = await fingerprint(path,config.configFile,signal)
    if (request.role === 'review' && !same(file,request.expected))
      throw new Error(mismatch(file,request.expected))
    return file
  }
  // Fail before consuming a review model call on a missing or different copy.
  if (request.role === 'review') await read()
  return async () => {
    const file = await read()
    if (request.check) {
      const action = config.actions[config.artifact.action]
      const passed = await check(action,config.workspace,signal).catch(() => false)
      signal?.throwIfAborted()
      if (!passed) throw new Error('产物核对失败。本机固定检查未通过。\n' + describe(file))
      if (!same(file,await read())) throw new Error('产物核对失败。本机检查期间文件发生变化。')
    }
    return {...file,checked:request.check}
  }
}

// Recheck at the hub. Model prose and extra worker fields are never a source
// for a digest, a filename, the downstream comparison or an authorization.
export function artifactOutcome(request,body) {
  const proof = body.artifact
  if (!valid(proof) || !safeName(proof.name) || proof.checked !== request.check)
    return {error:'产物核对失败。执行端未返回有效的文件与检查回执。'}
  const {name,bytes,sha256,checked} = proof
  const artifact = {name,bytes,sha256,checked}
  if (request.role === 'review' && !same(artifact,request.expected))
    return {error:mismatch(artifact,request.expected)}
  const heading = request.role === 'review' ? '产物核对通过，与初稿一致。' : '已核对初稿文件。'
  const action = checked ? '本机固定检查通过。' : '未运行额外检查。'
  const result = receiptText(heading + action + '\n' + describe(artifact) + '\n\n模型回复\n' + body.result,32000)
  return { result,artifact }
}
