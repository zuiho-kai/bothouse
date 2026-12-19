// Shared by the browser preview and the CLI. The old wizard appends its own
// instructions after the first marker. Never skip an unrecognized boundary.
export const personaLimit = 8192
export function wizardPersona(markdown, overrideName) {
  const [before, section] = markdown.replace(/\r\n?/g, '\n').split('<!-- conest:', 2)
  if (!/^(diary|reply-language|team|hooks|tools) -->(\n|$)/.test(section))
    throw new Error('无法确认旧版向导的人设分界。请在 Next 手动填写角色。')
  const text = before.trim()
  const heading = /^# (?:角色：|Character:)[ \t]*([^\n]+)(?:\n|$)/.exec(text)
  const name = (overrideName ?? heading?.[1] ?? '').trim()
  const description = text.slice(heading?.[0].length ?? 0).trim()
  if (name.length > 24) throw new Error('角色名不能超过 24 个字符。请先缩短名字。')
  if (!description || description.length > personaLimit) throw new Error('角色设定需要填写 1 至 '+personaLimit+' 个字符。')
  return { name, description }
}
