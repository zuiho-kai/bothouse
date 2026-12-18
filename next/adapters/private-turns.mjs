// One ordered chain per private chat. Only /进度 may read while a reply is
// pending, and only after the preceding message has entered the conversation.
// Later writes and shutdown still await both replies.
export function privateTurns(receive) {
  const chats = new Map()
  function enqueue(key, text, run, onError) {
    const prior = chats.get(key)
    const progress = typeof text === 'string' && text.trim() === '/进度'
    const entered = Promise.withResolvers()
    const outbound = prior?.outbound ?? {}
    async function accept(...args) {
      const response = receive(...args)
      entered.resolve()
      const reply = await response
      // Whichever reply is ready first finishes all its fragments first.
      // Point to its own send, not to the chain waiting for both answers.
      const previous = outbound.last
      outbound.last = task
      await previous
      return reply
    }
    const task = Promise.resolve(progress ? prior?.readable : prior?.done)
      .then(() => run(accept)).catch(onError).finally(entered.resolve)
    const done = progress && prior ? Promise.all([prior.done, task]) : task
    const turn = { done, readable: progress ? task : entered.promise, outbound }
    chats.set(key, turn)
    done.then(() => {
      if (chats.get(key) === turn) chats.delete(key)
    })
  }
  return { enqueue, drain: () => Promise.all(Array.from(chats.values(), t => t.done)) }
}
