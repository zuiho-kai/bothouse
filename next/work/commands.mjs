import { UserError } from '../input.mjs'
import { report } from './service.mjs'

const states = { queued: '等待中', running: '正在执行', cancelled: '已取消', interrupted: '设备失联', done: '已完成', failed: '未完成' }
export const instructions = [
  '/盘点 [设备名]  查看获准目录的文件清单',
  '/后台 模型名 任务内容  交给本机已配置的模型',
  '/提醒 10分钟 休息一下',
  '/进度  查看任务编号和进展',
  '/改口 编号 新内容  修改模型任务或提醒',
  '/取消 编号  停下指定工作',
  '/记住 主题=内容  保存一条约定',
  '/查 主题  查看有效约定',
  '/忘记 主题  移除约定',
].join('\n')

// Only explicit commands can change a job. A quoted message is not authority.
export function workCommand(work, { owner, role, source, text }, now) {
  if (text === '/帮助') return instructions
  if (text === '/进度' || /^(任务进度|进度呢|后台怎么样了)[？?]?$/.test(text)) {
    const jobs = work.list(owner).slice(0, 6)
    return jobs.map(j => [j.id.slice(0, 8), states[j.status], j.title].join(' · ')).join('\n') || '目前没有委托。'
  }
  if (!text.startsWith('/')) return
  const [cmd, arg, ...tail] = text.split(/\s+/)
  const body = tail.join(' ')
  if (['/取消', '/改口', '/结果'].includes(cmd)) {
    const hits = work.list(owner).filter(j => arg?.length >= 8 && j.id.startsWith(arg))
    if (hits.length !== 1) throw new UserError('请从 /进度 复制要修改的任务编号。')
    const job = hits[0]
    if (cmd === '/结果') return ['done', 'failed', 'interrupted'].includes(job.status) ? report(job) : states[job.status]
    if (cmd === '/取消') {
      work.change(owner, job.id, 'cancel')
      return '已取消“' + job.title + '”。'
    }
    if (!['model', 'reminder'].includes(job.kind)) throw new UserError('这项工作没有可修改的文本。')
    const updated = work.change(owner, job.id, 'revise', { text: body })
    return '已更新到第 ' + updated.revision + ' 版。“' + updated.title + '”'
  }

  let request
  if (cmd === '/盘点') request = { kind: 'inventory', device: arg || 'local' }
  if (cmd === '/后台') request = { kind: 'model', model: arg, text: body }
  if (cmd === '/提醒') {
    const match = arg?.match(/^([1-9]\d{0,5})(秒|分钟|小时)$/u)
    if (!match || !body) throw new UserError('试试“/提醒 10分钟 休息一下”。')
    const delay = Number(match[1]) * ({ '秒': 1000, '分钟': 60000, '小时': 3600000 })[match[2]]
    request = { kind: 'reminder', readyAt: now() + delay, text: body }
  }
  if (!request) return
  const job = work.submit(owner, role, request, source)
  return '记下了，' + job.title + '。有结果我会在这里告诉你。编号 ' + job.id.slice(0, 8)
}
