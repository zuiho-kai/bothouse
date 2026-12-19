// This child belongs to the native gateway. It never opens a listening socket,
// reads a login or sends a message. The parent owns every external effect.
import { once } from 'node:events'
import { createInterface } from 'node:readline'
import { DatabaseSync } from 'node:sqlite'
import { createNativeQueue } from './queue.mjs'

process.umask(0o077)
const db = new DatabaseSync(process.argv[2])
try {
  db.exec('PRAGMA journal_mode=WAL; PRAGMA busy_timeout=1500')
  const dispatch = createNativeQueue(db, Date.now, {recover:process.argv[3] !== '--resume'})
  for await (const line of createInterface({ input:process.stdin, crlfDelay:Infinity })) {
    let reply
    try {
      reply = dispatch(JSON.parse(line))
    } catch {
      // Transport errors and rejected commands are distinct. A storage error
      // must never be reported as an accepted order.
      reply = {ok:false}
    }
    if (!process.stdout.write(JSON.stringify(reply) + '\n')) await once(process.stdout,'drain')
  }
} finally {
  db.close()
}
