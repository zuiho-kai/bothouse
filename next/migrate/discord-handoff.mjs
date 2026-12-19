import { constants } from 'node:fs'
import { open } from 'node:fs/promises'
import { join } from 'node:path'
import { snowflake } from '../adapters/discord.mjs'

// The old bridge's restart reader checks turn-journal/<project>.json.answered.
// Do not move the channel's read position: other messages can still belong to it.
export async function legacyHandoff({ data, project, channelId, messageIds }) {
  if (typeof project !== 'string' || !project || /[\\/:\0]/.test(project) ||
      !snowflake(channelId) || typeof messageIds !== 'function')
    throw new Error('需要旧版项目名、单人私聊频道和交接编号来源。')
  // Only attach to an existing project. A misspelt project must not create another ledger.
  const path = join(data, 'turn-journal', project + '.json.answered')
  const file = await open(path, constants.O_RDWR | constants.O_APPEND | (constants.O_NOFOLLOW ?? 0))
  const pending = new Set()
  let done
  try {
    if (!(await file.stat()).isFile()) throw new Error('旧版已答记录应为普通文件。')
    const content = await file.readFile('utf8')
    if (content && !content.endsWith('\n')) throw new Error('旧版已答记录末行不完整。')
    done = new Set(content.split(/\s+/))
  } catch (error) {
    await file.close()
    throw error
  }
  return {
    channelId,
    async *messageIds(signal) {
      for await (const id of messageIds(signal)) {
        if (signal.aborted) return
        if (!snowflake(id) || done.has(id)) continue
        pending.add(id)
        yield id
      }
    },
    async answered(id) {
      if (!pending.has(id)) return
      await file.appendFile(id + '\n')
      await file.sync()
      done.add(id)
      pending.delete(id)
    },
    // The operator owns the file until the final reply has drained.
    async close() {
      await file.close()
      return [...pending]
    },
  }
}
