import { accessSync, constants, mkdirSync, statSync } from 'node:fs'
import { delimiter, isAbsolute, join } from 'node:path'
import { tmpdir } from 'node:os'
import { randomUUID } from 'node:crypto'
import { field, UserError } from '../input.mjs'

const providers = [
  { id: 'openai', title: 'OpenAI · GPT', env: 'OPENAI_API_KEY', example: 'gpt-4.1-mini', url: 'https://api.openai.com/v1' },
  { id: 'anthropic', title: 'Anthropic · Claude', env: 'ANTHROPIC_API_KEY', example: 'claude-sonnet-4-6', url: 'https://api.anthropic.com/v1' },
  { id: 'deepseek', title: 'DeepSeek', env: 'DEEPSEEK_API_KEY', example: 'deepseek-chat', url: 'https://api.deepseek.com/v1' },
  { id: 'compatible', title: '兼容 OpenAI', env: 'BOTHOUSE_COMPATIBLE_API_KEY', example: '本机或服务商的模型 ID' },
]
const native = [
  { id: 'codex', title: 'Codex', command: 'codex', args: [
    'exec', '--disable', 'plugins', '--disable', 'multi_agent', '--disable', 'shell_tool',
    '--disable', 'goals', '--sandbox', 'read-only', '--ephemeral', '--skip-git-repo-check', '-',
  ] },
  { id: 'claude-code', title: 'Claude Code', command: 'claude', args: [
    '-p', '--output-format', 'text', '--tools', '', '--permission-mode', 'dontAsk',
    '--no-session-persistence', '--strict-mcp-config', '--disable-slash-commands', '--no-chrome',
  ] },
]

const isApiModel = config => config.type === 'chat' || config.type === 'anthropic'

function toolSetting(value) {
  if (typeof value !== 'boolean') throw new UserError('请明确选择是否开启智能接单')
  return value
}

function executable(command) {
  const file = process.platform === 'win32' ? command + '.exe' : command
  for (const dir of (process.env.PATH ?? '').split(delimiter)) {
    if (!isAbsolute(dir)) continue
    const path = join(dir, file)
    try {
      accessSync(path, constants.X_OK)
      if (statSync(path).isFile()) return path
    } catch { /* Not an executable on this PATH entry. */ }
  }
}

function endpoint(input) {
  const raw = field(input, '服务地址', 320)
  if (!URL.canParse(raw)) throw new UserError('请填写完整接口地址，例如 http://127.0.0.1:8000/v1')
  const url = new URL(raw)
  const local = ['127.0.0.1', 'localhost', '[::1]'].includes(url.hostname)
  if (url.protocol !== 'https:' && !(local && url.protocol === 'http:'))
    throw new UserError('远程模型服务需要 HTTPS，只有本机地址可以使用 HTTP')
  if (url.username || url.password || /[?#]/.test(raw) || !/^\/[\w./~-]*$/.test(url.pathname))
    throw new UserError('地址只能包含协议、主机、端口和接口路径。请勿在地址中填写密钥。')
  return url.href.replace(/\/+$/, '').replace(/\/chat\/completions$/, '')
}

function settings(body, personal) {
  const provider = body.provider
  const cli = native.find(item => item.id === provider)
  const vendor = providers.find(item => item.id === provider)
  if (!vendor && !cli) throw new UserError('请选择支持的模型服务')
  if (!personal && (cli || !vendor.url || body.auth === 'env'))
    throw new UserError('共享服务不能使用主机命令、环境变量或自定义地址', 403)
  if (['command','args','cwd','apiKeyEnv','env','path'].some(key => Object.hasOwn(body, key)))
    throw new UserError('请只选择预设的服务和凭据来源')
  const supportsTools = body.supportsTools === undefined ? false : toolSetting(body.supportsTools)
  if (cli && supportsTools) throw new UserError('智能接单只支持 API 模型')
  if (cli) return { name: cli.id, provider, auth: 'cli', model: '', baseUrl: '' }
  const model = field(body.model, '模型 ID', 150)
  if (!/^[\w][\w.:/@-]*$/.test(model)) throw new UserError('请填写服务商给出的模型 ID')
  const name = field(body.name || model.replaceAll('/', '-'), '连接名称', 64)
  if (!/^[\p{L}\p{N}][\p{L}\p{N}._:-]*$/u.test(name) || Object.hasOwn(Object.prototype, name))
    throw new UserError('连接名称请使用中文、字母、数字、点、冒号、下划线或短横线')
  const auth = body.auth ?? (body.key ? 'session' : 'env')
  if (!['env','session','none'].includes(auth) || (auth === 'none' && vendor.url))
    throw new UserError('请选择此服务支持的密钥来源')
  if (!personal && auth !== 'session') throw new UserError('共享服务只支持个人临时密钥', 403)
  if (vendor.url && body.baseUrl && body.baseUrl !== vendor.url)
    throw new UserError('官方服务的接口地址不能修改')
  const baseUrl = vendor.url ?? endpoint(body.baseUrl)
  if (body.key && (typeof body.key !== 'string' || auth !== 'session' ||
      [baseUrl, model, name].some(value => value.includes(body.key.trim()))))
    throw new UserError('请仅在临时密钥框内填写密钥')
  return { name, provider, auth, model, baseUrl, supportsTools }
}

// Only non-secret connection metadata crosses the SQLite or HTTP boundary.
export function createEngines(db, { profiles, data, publicOrigin, localAI = false }) {
  const personal = profiles.size === 1 && !publicOrigin
  const work = data || join(tmpdir(), 'bothouse-engines-' + randomUUID())
  const commands = new Map()
  function discover() {
    if (personal) for (const cli of native) commands.set(cli.id, executable(cli.command))
  }
  discover()
  db.exec('CREATE TABLE IF NOT EXISTS engine_connections (owner TEXT, name TEXT, provider TEXT, model TEXT, baseUrl TEXT, auth TEXT, PRIMARY KEY(owner,name)) STRICT;' +
    'CREATE TABLE IF NOT EXISTS engine_bindings (owner TEXT, name TEXT, id TEXT NOT NULL, PRIMARY KEY(owner,name)) STRICT;' +
    'CREATE TABLE IF NOT EXISTS engine_tools (owner TEXT, name TEXT, preset INTEGER, enabled INTEGER, PRIMARY KEY(owner,name,preset)) STRICT;' +
    'CREATE TABLE IF NOT EXISTS engine_defaults (owner TEXT PRIMARY KEY, name TEXT NOT NULL) STRICT')
  const all = db.prepare('SELECT name,provider,model,baseUrl,auth FROM engine_connections WHERE owner=? ORDER BY rowid')
  const save = db.prepare('INSERT OR REPLACE INTO engine_connections VALUES (?,?,?,?,?,?)')
  const binding = db.prepare('SELECT id FROM engine_bindings WHERE owner=? AND name=?')
  const bind = db.prepare('INSERT OR REPLACE INTO engine_bindings VALUES (?,?,?)')
  const unbind = db.prepare('DELETE FROM engine_bindings WHERE owner=? AND name=?')
  const remove = db.prepare('DELETE FROM engine_connections WHERE owner=? AND name=?')
  const savedTools = db.prepare('SELECT enabled FROM engine_tools WHERE owner=? AND name=? AND preset=?')
  const saveTools = db.prepare('INSERT OR REPLACE INTO engine_tools VALUES (?,?,?,?)')
  const removeTools = db.prepare('DELETE FROM engine_tools WHERE owner=? AND name=? AND preset=0')
  const chosen = db.prepare('SELECT name FROM engine_defaults WHERE owner=?')
  const choose = db.prepare('INSERT OR REPLACE INTO engine_defaults VALUES (?,?)')
  const states = new Map()

  function configure(row, key) {
    const cli = native.find(v => v.id === row.provider)
    if (cli) {
      const command = commands.get(cli.id)
      if (!command) throw new UserError('未在系统 PATH 找到 ' + cli.title + '，请安装后重新检测')
      const cwd = join(work, cli.id + '-work')
      mkdirSync(cwd, { recursive: true })
      return { type: 'cli', command, args: cli.args, cwd }
    }
    const vendor = providers.find(v => v.id === row.provider)
    const config = { type: vendor.id === 'anthropic' ? 'anthropic' : 'chat', baseUrl: row.baseUrl,
      model: row.model, supportsTools: row.supportsTools }
    if (row.auth === 'env') {
      // A web form cannot redirect a key from the host environment to another endpoint.
      if (!vendor.url && (!process.env.BOTHOUSE_COMPATIBLE_BASE_URL ||
          endpoint(process.env.BOTHOUSE_COMPATIBLE_BASE_URL) !== row.baseUrl))
        throw new UserError('请在启动小屋前设置匹配的 BOTHOUSE_COMPATIBLE_BASE_URL，或使用临时密钥')
      if (!process.env[vendor.env]) throw new UserError('请先设置 ' + vendor.env + ' 并重启小屋，或使用临时密钥')
      config.apiKeyEnv = vendor.env
    } else if (row.auth === 'session') {
      if (typeof key !== 'string' || !/^[!-~]{1,4096}$/.test(key.trim()))
        throw new UserError('请重新输入本次服务运行期间使用的临时密钥')
      const secret = key.trim()
      config.sessionKey = () => secret
    }
    return config
  }
  function attach(profile, name, config) {
    profile.chatModels.set(name, config)
    if (config.type !== 'device') profile.models[name] = config
  }
  function detach(profile, name) {
    profile.chatModels.delete(name)
    delete profile.models[name]
    if (profile.defaultModel === name) profile.defaultModel = ''
  }
  for (const [owner, profile] of profiles) {
    profile.clearSavedDefault = () => choose.run(owner, '')
    profile.models = { ...profile.models }
    // Only startup models can be disabled and restored here. Device bindings change at runtime.
    const initial = new Map(Object.entries(profile.models))
    const custom = new Map()
    const tested = new Set()
    states.set(owner, { profile, initial, custom, tested })
    for (const [name, config] of initial) {
      if (!isApiModel(config)) continue
      const saved = savedTools.get(owner, name, 1)
      const model = { ...config, supportsTools: saved ? saved.enabled === 1 : config.supportsTools === true }
      initial.set(name, model)
      attach(profile, name, model)
    }
    for (const row of all.all(owner)) {
      if (row.provider === 'disabled') {
        if (initial.has(row.name)) detach(profile, row.name)
        continue
      }
      if (initial.has(row.name)) continue
      row.supportsTools = savedTools.get(owner, row.name, 0)?.enabled === 1
      try {
        const safe = settings(row, personal)
        const config = configure(safe)
        config.binding = binding.get(owner,row.name)?.id
        custom.set(safe.name, safe)
        attach(profile, safe.name, config)
      } catch (error) {
        if (!(error instanceof UserError)) throw error
        if (error.status !== 403) custom.set(row.name, { ...row, issue: error.message })
      }
    }
    const preferred = chosen.get(owner)
    if (preferred) profile.defaultModel = profile.chatModels.has(preferred.name) ? preferred.name : ''
  }

  function list(owner) {
    const { profile, initial, custom, tested } = states.get(owner)
    const describe = (name, details) => ({
      name, ...details, active: profile.chatModels.has(name), tested: tested.has(name),
    })
    const models = []
    for (const [name, config] of initial) {
      const local = localAI && config.type === 'chat' && ['Qwen-local','MiniCPM-local'].includes(name)
      models.push(describe(name, {
        provider: config.type, model: config.model || '', preset: true, local,
        supportsTools: isApiModel(config) ? config.supportsTools : undefined,
      }))
    }
    for (const [name, config] of profile.chatModels) {
      if (config.type !== 'device') continue
      models.push(describe(name, {
        provider: 'device', model: config.model, deviceName: profile.devices[config.device].name || config.device,
      }))
    }
    for (const [name, details] of custom) models.push(describe(name, details))
    return {
      personal, models, defaultModel: profile.defaultModel || '',
      cli: personal ? native.map(({ id, title }) => ({ id, title, installed: !!commands.get(id) })) : [],
      providers: providers.filter(v => personal || v.url).map(({ id, title, env, example, url }) =>
        ({ id, title, example, url, env: personal ? env : undefined })),
    }
  }

  async function change(owner, body) {
    const { profile, initial, custom, tested } = states.get(owner)
    const { name, op } = body
    if (op === 'refresh') discover()
    else if (op === 'connect') {
      const row = settings(body, personal)
      if (initial.has(row.name) || profile.chatModels.has(row.name))
        throw new UserError('此名称已被占用，请换一个名称或先断开原连接')
      const config = configure(row, body.key)
      // A session key may be re-entered after a restart. Reusing a display name
      // for a different connection must never redirect work already in flight.
      const prior = custom.get(row.name)
      const resume = prior && ['provider','model','baseUrl','auth'].every(k=>prior[k]===row[k])
      config.binding = resume ? binding.get(owner,row.name)?.id : randomUUID()
      db.exec('BEGIN')
      try {
        save.run(owner, row.name, row.provider, row.model, row.baseUrl, row.auth)
        if (!resume) bind.run(owner,row.name,config.binding)
        db.exec('COMMIT')
      } catch (error) {
        db.exec('ROLLBACK')
        throw error
      }
      if (isApiModel(config)) saveTools.run(owner, row.name, 0, Number(row.supportsTools))
      else removeTools.run(owner, row.name)
      custom.set(row.name, row)
      attach(profile, row.name, config)
      if (body.makeDefault === true || chosen.get(owner)?.name === row.name) {
        choose.run(owner, row.name)
        profile.defaultModel = row.name
      }
    } else if (op === 'tools' && profile.chatModels.has(name)) {
      const config = profile.chatModels.get(name)
      if (!isApiModel(config)) throw new UserError('智能接单只支持 API 模型')
      const supportsTools = toolSetting(body.supportsTools)
      saveTools.run(owner, name, Number(initial.has(name)), Number(supportsTools))
      const model = { ...config, supportsTools }
      if (initial.has(name)) initial.set(name, model)
      else custom.get(name).supportsTools = supportsTools
      attach(profile, name, model)
    } else if (op === 'default') {
      if (name !== '' && !profile.chatModels.has(name)) throw new UserError('请先连接这个模型')
      choose.run(owner, name)
      profile.defaultModel = name
    } else if (op === 'disconnect' && (custom.has(name) || initial.has(name))) {
      if (chosen.get(owner)?.name === name || profile.defaultModel === name) profile.clearSavedDefault()
      if (initial.has(name)) save.run(owner, name, 'disabled', '', '', '')
      else {
        remove.run(owner, name)
        unbind.run(owner, name)
        removeTools.run(owner, name)
      }
      tested.delete(name)
      custom.delete(name)
      detach(profile, name)
    } else if (op === 'enable' && initial.has(name)) {
      remove.run(owner, name)
      attach(profile, name, initial.get(name))
    } else if (op === 'test' && profile.chatModels.has(name)) {
      const model = profile.chatModels.get(name)
      if (model.type === 'device') throw new UserError('请在绑定设备的对话里测试这个模型')
      if (!personal && model.type === 'cli') throw new UserError('命令行只支持个人本机服务', 403)
      const { generate } = await import('./models.mjs')
      try {
        await generate({ ...model, timeoutMs: 30_000 }, { text: 'Reply with just OK.' })
      } catch (error) {
        tested.delete(name)
        const message = error.name === 'TimeoutError' ? '等待超过 30 秒，请检查服务状态' : error.message
        throw new UserError('测试未通过。' + message, 502)
      }
      if (profile.chatModels.get(name) === model) tested.add(name)
    } else throw new UserError('请检查连接名称和操作')
    return list(owner)
  }
  return { list, change }
}
