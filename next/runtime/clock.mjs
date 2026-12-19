// Next selects the due keys. Only opaque IDs and absolute deadlines cross
// this boundary. The host owns the callbacks and one system wake-up timer.
export function createNativeClock(now = Date.now) {
  const clocks = new Map()
  return request => {
    const {name,action,key,at,restore} = JSON.parse(request.text)
    if (!name || request.op !== 'clock') return {ok:false}
    if (action === 'close') {
      clocks.delete(name)
      return {ok:true, rows:{}}
    }
    const pending = restore ? new Map(Object.entries(restore)) : clocks.get(name) ?? new Map()
    const rows = {}
    switch (action) {
      case 'set':
        if (!key || !Number.isSafeInteger(at)) return {ok:false}
        pending.set(key,at)
        break
      case 'remove':
        rows.removed = pending.delete(key)
        break
      case 'next':
        rows.at = pending.get(key)
        break
      case 'tick': {
        const cutoff = now()
        rows.due = [...pending].filter(([,at]) => at <= cutoff)
          .sort((a,b) => a[1]-b[1]).map(([key]) => key)
        for (const id of rows.due) pending.delete(id)
        break
      }
      default: return {ok:false}
    }
    clocks.set(name,pending)
    for (const deadline of pending.values())
      if (rows.wake === undefined || deadline < rows.wake) rows.wake = deadline
    return {ok:true,rows}
  }
}
