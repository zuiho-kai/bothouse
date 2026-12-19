import { UserError } from '../input.mjs'
import { sameConversation, statusText } from './service.mjs'
import { backgroundRequest } from './intake.mjs'
import { confirmation, multipleClauses, parseReminder, readReminderTime } from './reminders.mjs'

export const instructions = [
  '/盘点 [设备名]  查看获准目录的文件清单',
  '/后台 模型名 任务内容  也可以用 设备名/模型名',
  '/分工  指定每人职责，各派一次，由你核对。单发 /分工 查看格式',
  '/确认 编号 或 /放弃 编号  在原对话核对提议。只发 /放弃 会撤下当前提议',
  '/协作 模型甲+模型乙 任务内容  固定先派两人，再由甲汇总，共三次。只要两份原答请用 /分工',
  '提醒我明天上午九点半开例会  先核对时间和内容，确认后才安排',
  '/提醒 10分钟 回电话',
  '/进度  查看蜂巢待决定事项、分工和后台任务编号',
  '/结果 编号  读取最近一次实际回执。只有一项时也可以问“刚才的任务结果是什么？”',
  '/改口 编号 新内容  修改模型任务或提醒，也可写“10分钟后提醒我回电话”',
  '只有一项进行中的委托时，也可以说“刚才的任务改为…”或“取消刚才的任务”',
  '单项测试写明了分支时，可说“测试换成 develop”，其余要求保留',
  '/取消 编号  停下指定工作',
  '/记住 主题=内容  保存一条约定',
  '/查 主题  查看有效约定',
  '/资料 关键词  查本地资料和行号',
  '/论坛 关键词  查论坛当前已确认结论',
  '/搜索 关键词  查公开百科、项目发布或天气',
  '“蜂巢里谁在忙”查设备与协作，“去钓鱼吧”安排小镇活动',
  '/小屋  查看这位住户参加过的日常',
  '/忘记 主题  移除约定',
].join('\n')

export function progressQuestion(text) {
  if (text === '/进度' || /^(任务进度|进度呢|后台怎么样了|刚才的任务怎么样了|查一下进度|现在进度如何)[？?]?$/.test(text)) return 'status'
  if (/^(?:任务)?做完了吗[？?]?$/u.test(text)) return 'done'
  if (/^(?:现在)?做到哪了[？?]?$/u.test(text)) return 'where'
  if (/^什么时候能好[？?]?$/u.test(text)) return 'eta'
}

export function applyLocalWork(work, {owner, role, source}, request) {
  const job = request.kind === 'reminder'
    ? work.submit(owner, role, request, source)
    : work.change(owner, request.id, 'revise', request.patch)
  const summary = job.kind === 'reminder' ? confirmation(job) : '“' + job.title + '”'
  const reply = request.kind === 'reminder' ? summary : '已更新到第 ' + job.revision + ' 版。' + summary
  return { reply, task: {id:job.id, revision:job.revision} }
}

export function workCommand(work, { owner, role, source, text, assignments, previous, lastTask, onTask, stop, propose,
  engine, devices, onUnassigned, legacyIntake }, now) {
  if (text === '/帮助') return instructions
  const progress = jobs => jobs.map(j =>
    [j.id.slice(0, 8), statusText(j), work.modelLabel(j), j.title,
      j.usage && '本版已报 '+(j.usage.input+j.usage.output)+' Token'].filter(Boolean).join(' · ')).join('\n')
  const question = progressQuestion(text)
  if (question) {
    const recent = work.list(owner, 6)
    if ((question==='eta' || question==='where') && !assignments &&
        !recent.some(j=>j.kind!=='reminder' && ['running','queued'].includes(j.status))) return
    const jobs = progress(recent)
    const status = assignments && jobs ? assignments + '\n\n后台任务\n' + jobs : assignments || jobs
    if (question==='eta') return status + '\n目前无法预计完成时间。'
    return status || '目前没有委托。'
  }
  const result = job => {
    if (job.status==='done') onTask?.(job)
    return ['done', 'failed', 'interrupted'].includes(job.status) ? work.receipt(job) : statusText(job)
  }
  const inquiry = text.match(/^(?:[那这][个份张])?([\p{L}\p{N}_.-]{2,40}?)(?:的?总额(?:是?多少)?|((?:弄好|做好|做完|完成)了[吗没]))[？?。]?$/u)
  const subject = inquiry?.[1]
  if (subject || /^(?:刚才的?)?(?:后台)?(?:任务|委托)的?(?:结果|回执)(?:呢|是什么|出来了吗)?[？?。]?$/u.test(text)) {
    const jobs = work.resultTargets(owner, role, source, {subject})
    if (!jobs.length) {
      if (previous?.().at(-1)?.trace?.mode === 'unassigned') return '刚才的请求没有派出，暂时没有回执。'
      return !subject ? '这段对话里还没有后台任务。'
        : inquiry[2] ? '没有找到“' + subject + '”的后台任务，无法确认完成。' : undefined
    }
    if (jobs.length > 1) return '有多项后台任务，请用 /结果 指定编号。\n' + progress(jobs)
    if (jobs[0].source.group) return work.summary(owner,jobs[0].source.group).reply
    return result(work.get(owner, jobs[0].id))
  }
  function apply(request) {
    if (propose) return propose(request)
    const {reply,task} = applyLocalWork(work,{owner,role,source},request)
    onTask?.(task)
    return reply
  }
  function change(job, cmd, body, revisedTime) {
    if (cmd === '/取消') {
      work.change(owner, job.id, 'cancel')
      onTask?.(job)
      return '已取消“' + job.title + '”。'
    }
    if (!['model', 'reminder'].includes(job.kind)) throw new UserError('这项工作没有可修改的文本。')
    let patch = { text: body }
    if (job.kind === 'reminder') {
      if (body.includes('提醒我') || body.startsWith('/提醒')) {
        patch = parseReminder(body, now)
        if (!patch) throw new UserError('请写明新的提醒时间，例如“10分钟后提醒我回电话”。原提醒未修改。')
      } else {
        const time = revisedTime ?? readReminderTime(body, now)
        if (time?.rest) throw new UserError('请写明新的提醒时间，例如“明早九点”。原提醒未修改。')
        if (time) patch = { readyAt:time.readyAt }
      }
    }
    return apply({kind:'revise', id:job.id, revision:job.revision, patch})
  }
  function changeBranch(job, name) {
    const brief = job.input.text
    // Only the direct object of an affirmative test request is editable. A
    // branch mentioned later can be a restriction, e.g. “禁止修改 main 分支”.
    const target = brief.match(/^(?:请?(?:帮我)?\s*)(?:在[\p{L}\p{N} ._-]{1,36}上\s*)?测试\s*([\w][\w.\/-]*)\s*分支(?=$|[，,。；;！!])/du)
    if (job.source.round || job.source.group || job.source.references || !target || brief.split('分支').length!==2)
      return '无法确定唯一的测试分支，原任务未修改。可在后台任务中查看并调整完整要求。'
    if (name===target[1]) {
      onTask?.(job)
      return '当前测试已指定 ' + name + ' 分支，未重复安排。'
    }
    const [from,to] = target.indices[1]
    return change(job,'/改口',brief.slice(0,from) + name + brief.slice(to))
  }
  const bare = text.match(/^换成\s*([\w][\w.\/-]*)\s*(?:分支)?[。！!]?$/u)
  if (stop || bare) {
    const [request, reply] = previous?.() ?? []
    const ref = reply?.task
    // A split request never identifies a single part, even after the other
    // workers have replied. The last active part may still be a different job.
    if (!ref && (request?.channel==='direct' || !/^\/协作\s/u.test(request?.text))) return
    const cmd = stop ? '/取消' : '/改口'
    const clarify = '未改动任何任务。请查看 /进度 并用 ' + cmd + ' 指定编号。'
    const targets = work.activeTargets(owner,role,null)
    if (targets.length !== 1 || targets[0].id !== ref?.id) return clarify
    const job = work.get(owner,ref.id)
    if (!sameConversation(job,role,source) || job.revision !== ref.revision || job.kind !== 'model' || job.source.group || job.source.round || job.source.references)
      return clarify
    return stop ? change(job,cmd) : changeBranch(job,bare[1])
  }
  const branch = text.match(/^(?:请|把|请把)?(?:测试(?:的?分支)?|分支)(?:换成|改成|改为|改用)\s*([\w][\w.\/-]*)\s*(?:分支)?[。！!]?$/u)
  if (branch) {
    const targets = work.activeTargets(owner,role,'model')
    if (!targets.length) return '没有找到进行中的模型任务，未修改测试分支。'
    if (targets.length>1) return '有多项模型任务，请用 /改口 指定编号和完整要求。\n' +
      targets.map(j=>j.id.slice(0,8) + ' · ' + j.title).join('\n')
    const job = work.get(owner,targets[0].id)
    if (!sameConversation(job,role,source)) return '未改动任务。请在原对话中用 /改口 指定编号。'
    return changeBranch(job,branch[1])
  }
  const cancel = text.match(/^请?取消(?:刚才的?|这条|这个|上一个)([\p{L}\p{N} ]{0,64}?)(提醒|任务)[。！!]?$/u)
  const edit = text.match(/^把?刚才的(提醒|任务)改[成为]\s*(.+)$/u)
  const short = text.match(/^改[成为]\s*(.+)$/u)?.[1]
  const revisedTime = short && !short.includes('提醒我') ? readReminderTime(short, now) : undefined
  const correction = edit?.[2] ?? (revisedTime || short?.includes('提醒我') ? short : undefined)
  if (cancel || correction) {
    if (correction && multipleClauses(correction)) return
    if (/[\n?？“”‘’「」『』"'\x60]|(?:吗|呢|么|好不好|行不行)[。！!]*$/u.test(text)) return
    if (/不要|不用|不必|先别|先不|暂不|等我确认|请勿|是否|是不是|能不能|会不会|怎么|如何/u.test(text)) return
    const target = cancel?.[2] ?? edit?.[1] ?? '提醒'
    const matches = work.activeTargets(owner, role, target === '提醒' ? 'reminder' : null, cancel?.[1]?.trim())
    const command = cancel ? '/取消' : '/改口'
    if (!matches.length) return '没有找到匹配的' + target + '，未改动其他任务。输入 /进度 可查看任务编号。'
    if (matches.length > 1) return '有多项' + target + '，请用 ' + command + ' 指定编号。\n' +
      matches.map(j => j.id.slice(0, 8) + ' · ' + j.title).join('\n')
    const job = work.get(owner,matches[0].id)
    // Finishing the last request must not make an earlier running job the
    // target of "刚才". A named cancellation identifies its own subject.
    const ref = short ? previous?.()[1]?.task : lastTask?.()
    if (!sameConversation(job,role,source) || (!cancel?.[1]?.trim() && (short || lastTask) &&
        (ref?.id !== job.id || ref.revision !== job.revision)))
      return '未改动任何任务。请查看 /进度 并用 ' + command + ' 指定编号。'
    const name = edit?.[1]==='任务' && correction.match(/^([\w][\w.\/-]*)\s*(?:分支)?[。！!]?$/u)
    if (name && job.kind==='model' && job.input.text.includes('分支')) return changeBranch(job,name[1])
    return change(job, command, correction, revisedTime)
  }
  const reminder = parseReminder(text, now)
  if (reminder) return apply({kind:'reminder', ...reminder})
  function enqueue(request) {
    const job = work.submit(owner, role, request, source)
    if (request.kind === 'group') return '已分给两位模型，完成后由 ' + request.lead + ' 汇总。输入 /进度 可查看分工。'
    if (request.kind === 'model') {
      onTask?.(job)
      const name = devices?.().find(d=>d.id===job.device)?.name || job.device
      return name + ' · ' + job.model + ' 已排队。编号 ' + job.id.slice(0, 8) + '。有结果我会在这里告诉你。'
    }
    return '记下了，' + job.title + '。有结果我会在这里告诉你。编号 ' + job.id.slice(0, 8)
  }
  if (!text.startsWith('/')) {
    if (!legacyIntake) return
    const handoff = backgroundRequest({text,engine,devices})
    if (!handoff) return
    if (handoff.request) return enqueue(handoff.request)
    onUnassigned()
    return handoff.prompt
  }
  // Only the command and target are tokens. The brief can contain code or tables.
  const [, cmd, arg, body = ''] = text.match(/^(\S+)(?:\s+(\S+))?(?:\s+(.+))?$/su)
  if (['/取消', '/改口', '/结果'].includes(cmd)) {
    const number = arg?.replace(/^#/, '')
    const job = number?.length >= 8 && work.findByPrefix(owner, number)
    if (!job || cmd === '/结果' && !sameConversation(job,role,source))
      throw new UserError('请从 /进度 复制要操作的任务编号。')
    if (cmd === '/结果') return result(job)
    return change(job, cmd, body)
  }

  let request
  if (cmd === '/盘点') request = { kind: 'inventory', device: arg || 'local' }
  if (cmd === '/后台') request = { kind: 'model', model: arg, text: body }
  if (cmd === '/协作') {
    const models = arg?.split('+') || []
    if (models.length !== 2 || !body) throw new UserError('试试“/协作 甲+乙 评估这个方案”。预计派发三次。')
    request = { kind: 'group', lead: models[0], text: body, members: [
      { model: models[0], focus: '提出可执行方案和取舍' },
      { model: models[1], focus: '独立核对约束，查找反例与验证办法' },
    ] }
  }
  if (request) return enqueue(request)
}
