import { createIM } from './im.mjs'
import { createFeishu } from './feishu.mjs'

// Each transport validates its own sender. A receipt can only return through
// the original transport, even if two platforms use the same numeric chat ID.
export function channels(config, options) {
  const im = createIM(config, {
    ...options,
    receive(message, scope) {
      if (scope) {
        message.id += ':bot:' + scope
        message.source.botId = String(scope)
      }
      return options.receive(message)
    },
  })
  const feishu = config.feishu && createFeishu(config.feishu, options)
  return {
    onebot: im.onebot,
    feishu: feishu?.event,
    start: im.start,
    send(source, text, role, isCurrent) {
      return source.platform === 'feishu' && feishu ? feishu.send(source, text) : im.send(source, text, role, { isCurrent })
    },
    async stop() {
      await Promise.all([im.stop(),feishu?.stop()])
    },
  }
}
