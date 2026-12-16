import { UserError } from '../input.mjs'
import { report } from './service.mjs'

const states = { queued: '等待中', running: '正在执行', cancelled: '已取消', interrupted: '设备失联', done: '已完成', failed: '未完成' }
export const instructions = [
  '/盘点 [设备名]  查看获准目录的文件清单',
  '/后台 模型名 任务内容  也可以用 设备名/模型名',
  '/协作 模型甲+模型乙 任务内容  分头给方案和复核，甲再汇总',
  '/提醒 10分钟 休息一下',
  '/进度  查看任务编号和进展',
  '/结果 编号  读取最近一次实际回执',
  '/改口 编号 新内容  修改模型任务或提醒',
  '/取消 编号  停下指定工作',
  '/记住 主题=内容  保存一条约定',
  '/查 主题  查看有效约定',
  '/资料 关键词  查本地资料和行号',
  '/搜索 关键词  用已配置的搜索服务查公开资料',
  '/小屋  查看这位住户参加过的日常',
  '/忘记 主题  移除约定',
].join('\n')

// Only explicit commands can change a job. A quoted message is not authority.
export function workCommand(work, { owner, role, source, text }, now) {
  if (text === '/帮助') return instructions
  if (text === '/进度' || /^(任务进度|进度呢|后台怎么样了|刚才的任务怎么样了|任务做完了吗|查一下进度|做完了吗|现在进度如何)[？?]?$/.test(text)) {
    const jobs = work.list(owner, 6)
    return jobs.map(j => [j.id.slice(0, 8), states[j.status], j.title].join(' · ')).join('\n') || '目前没有委托。'
  }
  if (!text.startsWith('/')) return
  const [cmd, arg, ...tail] = text.split(/\s+/)
  const body = tail.join(' ')
  if (['/取消', '/改口', '/结果'].includes(cmd)) {
    const job = arg?.length >= 8 && work.findByPrefix(owner, arg)
    if (!job) throw new UserError('请从 /进度 复制要操作的任务编号。')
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
  if (cmd === '/后台') {
    const [device, model] = arg?.includes('/') ? arg.split(/\/(.*)/) : ['local', arg]
    request = { kind: 'model', device, model, text: body }
  }
  if (cmd === '/协作') {
    const models = arg?.split('+') || []
    if (models.length !== 2 || !body) throw new UserError('试试“/协作 甲+乙 评估这个方案”。会使用三次模型调用。')
    request = { kind: 'group', lead: models[0], text: body, members: [
      { model: models[0], focus: '提出可执行方案和取舍' },
      { model: models[1], focus: '独立核对约束，查找反例与验证办法' },
    ] }
  }
  if (cmd === '/提醒') {
    const match = arg?.match(/^([1-9]\d{0,5})(秒|分钟|小时)$/u)
    if (!match || !body) throw new UserError('试试“/提醒 10分钟 休息一下”。')
    const delay = Number(match[1]) * ({ '秒': 1000, '分钟': 60000, '小时': 3600000 })[match[2]]
    request = { kind: 'reminder', readyAt: now() + delay, text: body }
  }
  if (!request) return
  const job = work.submit(owner, role, request, source)
  if (cmd === '/协作') return '已分给两位模型，完成后由 ' + request.lead + ' 汇总。输入 /进度 可查看分工。'
  return '记下了，' + job.title + '。有结果我会在这里告诉你。编号 ' + job.id.slice(0, 8)
}
