export class UserError extends Error {
  constructor(message, status = 400) {
    super(message)
    this.status = status
  }
}

export function field(value, name, max = 4000) {
  if (typeof value !== 'string' || !value.trim() || value.length > max)
    throw new UserError(name + '需要填写 1 至 ' + max + ' 个字符')
  return value.trim()
}
