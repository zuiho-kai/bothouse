// Supported offline edits are deliberately small. Unrecognised prose is chat,
// never a way to schedule a command or to grant a capability.
export function editFromText(text) {
  const explicit = text.match(/^\/记住\s+([^=＝\n]{1,64})[=＝](.+)$/u)
  if (explicit) return [{ key: explicit[1].trim(), value: explicit[2].trim() }]
  const edits = []
  for (const part of text.split(/[，,。；！]/u)) {
    if (!/喝|改成|换成|留到早上|喜欢/.test(part)) continue
    const drink = part.match(/^(?:请记住|记住|以后|从现在起|我|想|要|就|晚上|早上|早晨|只|改|喜欢|换成|喝|改成|再|平时|\s)*(绿茶|咖啡|牛奶|热水|红茶|乌龙茶|奶茶|柠檬水|可可|花茶)(?:留到早上|吧|了|就好|哦)?$/u)
    if (!drink) continue
    const period = /早上|早晨/.test(part) ? '早上' : part.includes('晚上') ? '晚上' : ''
    edits.push({ key: period + '饮品', value: drink[1], terms: ['饮品', '偏好', '喝什么'] })
  }
  return edits
}

export function drinkKey(when) {
  const hour = new Date(when).getHours()
  return (hour < 5 || hour >= 17 ? '晚上' : hour < 12 ? '早上' : '下午') + '饮品'
}

export function drinkFor(memory, owner, role, key) {
  return memory.recall(owner, role, '', { keys: [key, '饮品'], limit: 1 })[0]
}
