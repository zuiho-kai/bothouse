// Both chat replies and worker receipts use this queue once ready. Finish all
// fragments for one recipient before starting the next message for them.
export function enqueueDelivery(queue, id, run) {
  const task = (queue.get(id) ?? Promise.resolve()).catch(() => {}).then(run).finally(() => {
    if (queue.get(id) === task) queue.delete(id)
  })
  queue.set(id, task)
  return task
}

// One ordered chain per private chat. Only /进度 may read while a reply is
// pending, and only after the preceding message has entered the conversation.
// Later writes and shutdown still await both replies.
export function privateTurns(receive) {
  const chats = new Map()
  function enqueue(key, text, run, onError) {
    const prior = chats.get(key)
    const progress = typeof text === 'string' && text.trim() === '/进度'
    const entered = Promise.withResolvers()
    function accept(...args) {
      const response = receive(...args)
      entered.resolve()
      return response
    }
    const task = Promise.resolve(progress ? prior?.readable : prior?.done)
      .then(() => run(accept)).catch(onError).finally(entered.resolve)
    const done = progress && prior ? Promise.all([prior.done, task]) : task
    const turn = { done, readable: progress ? task : entered.promise }
    chats.set(key, turn)
    done.then(() => {
      if (chats.get(key) === turn) chats.delete(key)
    })
  }
  return { enqueue, drain: () => Promise.all(Array.from(chats.values(), t => t.done)) }
}
