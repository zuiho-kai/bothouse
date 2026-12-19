import { createHash, randomUUID } from 'node:crypto'
import { fileURLToPath } from 'node:url'
import { UserError } from './input.mjs'

const examples = fileURLToPath(new URL('./examples/', import.meta.url))

export const workerDigest = token => createHash('sha256').update(token).digest('hex')

export function access(config) {
  const sessions = new Map()
  const profiles = new Map()
  const workers = new Map()
  const tokens = new Map()
  const users = Object.entries(config.users ?? { me: {} })
  if (!users.length) throw new Error('请配置至少一位用户')
  const secrets = new Set()
  function unique(token) {
    if (typeof token !== 'string' || token.length < 16 || secrets.has(token))
      throw new Error('每位成员和设备请配置独立的至少 16 位令牌')
    secrets.add(token)
    return token
  }
  for (const [owner, user] of users) {
    if (users.length > 1 || user.webToken) tokens.set(unique(user.webToken), owner)
    const profile = {
      workspace: examples, knowledge: {},
      models: {}, devices: {}, ...user,
    }
    if (users.length > 1 && (user.workspace || Object.keys(user.actions || {}).length ||
        Object.values(profile.models).some(m => m.type === 'cli')))
      throw new Error('多人共用服务时，个人工作目录、CLI 和动作请配置在各自的 worker 上')
    profile.devices = { ...profile.devices }
    profiles.set(owner, profile)
    profile.chatModels = new Map(Object.entries(profile.models))
    for (const [device, settings] of Object.entries(profile.devices)) {
      if (['local','clock'].includes(device)) throw new Error('设备名 local 与 clock 已保留')
      workers.set(workerDigest(unique(settings.token)), { owner, device })
      for (const model of settings.models ?? []) {
        const key = device + '/' + model
        if (profile.chatModels.has(key)) throw new Error('模型名称重复，请调整设备名或模型名')
        profile.chatModels.set(key, { type: 'device', device, model, owner })
      }
    }
    if (profile.defaultModel && !profile.chatModels.has(profile.defaultModel))
      throw new Error('defaultModel 未在个人模型或设备中配置')
  }
  if (config.im?.onebot) unique(config.im.onebot.inboundToken)
  for (const im of Object.values(config.im ?? {})) {
    for (const b of Object.values(im.bindings || {})) {
      if (!profiles.has(b.owner)) throw new Error('IM 绑定引用了不存在的用户')
    }
  }
  const bearer = req => req.headers.authorization?.match(/^Bearer (.+)$/)?.[1]
  const session = req => req.headers.cookie?.match(/(?:^|; *)bh_session=([a-f0-9-]+)/)?.[1]
  return {
    profiles,
    login(token) {
      const owner = tokens.get(token)
      if (!owner) throw new UserError('访问码无效', 401)
      const id = randomUUID()
      sessions.set(id, owner)
      return id
    },
    logout(req) { sessions.delete(session(req)) },
    identify(req) {
      if (tokens.size === 0) return users[0][0]
      const owner = tokens.get(bearer(req)) ?? sessions.get(session(req))
      if (!owner) throw new UserError('请使用个人访问码进入小屋', 401)
      return owner
    },
    worker(req) {
      const binding = workers.get(workerDigest(bearer(req) ?? ''))
      if (!binding) throw new UserError('设备尚未绑定', 401)
      return binding
    },
    linkWorker(owner, device, digest, settings) {
      const profile = profiles.get(owner)
      if (!profile || Object.hasOwn(profile.devices, device) || workers.has(digest) ||
          settings.models.some(m => profile.chatModels.has(device + '/' + m)))
        throw new UserError('设备或模型名称冲突，请重新配对', 409)
      workers.set(digest, { owner, device })
      profile.devices[device] = settings
      for (const model of settings.models)
        profile.chatModels.set(device + '/' + model, { type: 'device', device, model, owner })
    },
    unlinkWorker(owner, device, digest) {
      const profile = profiles.get(owner)
      workers.delete(digest)
      for (const model of profile.devices[device].models) {
        const name = device + '/' + model
        profile.chatModels.delete(name)
        if (profile.defaultModel === name) {
          profile.defaultModel = ''
          profile.clearSavedDefault?.()
        }
      }
      delete profile.devices[device]
    },
    checkOnebot(req) {
      const token = config.im?.onebot?.inboundToken
      if (!token || bearer(req) !== token) throw new UserError('需要绑定的网关', 401)
    },
    requiresLogin: tokens.size > 0,
  }
}
