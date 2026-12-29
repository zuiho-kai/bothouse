const state = { idle: '空闲', busy: '忙碌', offline: '离线', waiting: '等待中' }
const phase = { open: '待接单', running: '执行中', waiting: '待你决定', failed: '执行失败', done: '已收到回复' }
const modes = { chat: '讨论', review: '编写与独立审阅', proposals: '分别出方案再汇总', split: '分工' }
export const reviewIntent = /背靠背|审阅|审查|复核|评审|审核|复审|审一[下审]|review/iu
export const progressFollowUp = /^(?:现在|目前)?(?:(?:进度|进展|结果|卡点|谁负责|卡在哪|汇报一下)(?:呢|如何|怎么样|了)?|有结果了吗|到哪一步了)[。！!？?]*$/u
const help = '我可以查看蜂巢成员、设备和进度，也能开群、传话、喊停和继续。\n试试“开群，让 Claude Code 写登录页，再让 Codex 审阅”或“给协议群说：先别动接口”。群通知不唤醒成员。暂停后点名传话会继续工作。'

function clean(text) {
  return text.trim().replace(/^[「“『"']|[」”』"']$/gu, '').trim()
}

function names(agent) {
  const labels = [agent.name, agent.model, agent.id]
  if (labels.some(label => /^claude\s*code$/i.test(label))) labels.push('Claude')
  return [...new Set(labels.filter(Boolean).map(label => label.toLowerCase()))]
}

const taskNumber = id => '#' + (/^[\da-f]{8}-[\da-f]{4}-/i.test(id) ? id.slice(0,8) : id)
export const taskLabel = task => task.title + ' ' + taskNumber(task.id) + ' v' + task.revision
export const receiptNumber = id => '#' + id.replace(/^receipt-(?=.)/u,'').slice(0,8)

const place = (devices,id) => id === 'local' ? '本机' : devices.find(d=>d.id===id)?.name || id

export function groupMembers(group, {agents,devices}) {
  const team = agents.filter(a=>group.members.includes(a.id))
  const members = Map.groupBy(team,a=>a.name)
  return new Map(team.map(({id,name,device})=>{
    const label = members.get(name).length > 1 ? name + '（' + place(devices,device) + '）' : name
    return [id,{name,label}]
  }))
}

function groupReport(group, name, members, replying) {
  const pendingOnly = !!replying
  const member = id => members.get(id)?.label ?? name(id)
  const titles = Map.groupBy(group.tasks, t=>t.title)
  function title(task) {
    if (titles.get(task.title).length === 1) return task.title
    const label = name(task.assignee)
    const assigned = member(task.assignee)
    if (assigned === label) return task.title
    return task.title.endsWith(' · ' + label) ? task.title.slice(0,-label.length) + assigned : task.title + ' · ' + assigned
  }
  const done = group.tasks.filter(t => t.status === 'done').length
  const header = '「' + group.title + '」' + (group.paused ? '已暂停' : '') +
    (group.tasks.length ? ' · 已收到 ' + done + '/' + group.tasks.length + ' 项回复' +
      (done === group.tasks.length ? '，待你核对' : '') : pendingOnly ? '' : ' · 暂无任务')
  const lines = [header + ' · #' + group.id.slice(0, 8)]
  if (!pendingOnly) {
    lines.push(group.members.map(member).join('、'))
    if (group.goal && group.goal !== group.title) lines.push(group.goal)
  }
  const tasks = new Map(group.tasks.map(t=>[t.id,t]))
  for (const task of group.tasks) {
    if (pendingOnly && task.status === 'done') continue
    let status = phase[task.status]
    if (task.status === 'open') {
      const unmet = task.dependsOn.map(id=>tasks.get(id)).filter(t=>t.status!=='done')
      if (group.paused) status = '已暂停'
      else if (unmet.length) status = '等待前置任务「' + unmet.map(title).join('」「') + '」'
      else if (!task.assignee) status = '等待认领'
    }
    if (task.status === 'running' && task.progress > 0) {
      status = task.progress === 100 ? '进度 100%，等待回复' : '执行中 ' + task.progress + '%'
    }
    const evidence = task.results.findLast(r => r.revision === task.revision)
    const note = evidence ? receiptNumber(evidence.id) + ' “' + evidence.text.slice(0, 180).toWellFormed() + '”'
      : task.error || task.blocker || task.update
    const heading = title(task)
    lines.push([taskLabel({...task,title:heading}), heading === task.title && member(task.assignee), status,
      note?.slice(0, 220).toWellFormed()].filter(Boolean).join(' · '))
  }
  if (!pendingOnly && !group.tasks.length) {
    const last = group.messages.findLast(m => !m.private)
    if (last) lines.push(member(last.from) + ' 说“' + last.text.slice(0, 160).toWellFormed() + '” · ' + receiptNumber(last.id))
  }
  if (replying?.length) lines.push(replying.map(a=>member(a.id)).join('、') + ' 正在回复')
  return lines.join('\n')
}

// Prefer the longest alias at each position ("Claude Code" before "Claude").
// Repeated names can refer to different computers in the same instruction.
function roster(text, agents, devices) {
  const mentions = new Map()
  const lower = text.toLowerCase()
  for (const agent of agents) {
    for (const alias of names(agent)) {
      for (let start = lower.indexOf(alias); start >= 0; start = lower.indexOf(alias, start + alias.length)) {
        const end = start + alias.length
        if (/^\w/.test(alias) && /\w/.test(text[start - 1] || '')) continue
        if (/\w$/.test(alias) && /\w/.test(text[end] || '')) continue
        const match = mentions.get(start)
        if (!match || end > match.end) mentions.set(start, { start, end, candidates:[agent] })
        else if (end === match.end) match.candidates.push(agent)
      }
    }
  }
  const selected = new Set()
  let previousEnd = 0
  for (const { start, end, candidates } of [...mentions.values()].sort((a,b) => a.start-b.start)) {
    if (start < previousEnd) continue
    // A qualified mention only selects an executor on the named device, even
    // when the same model elsewhere would otherwise be the only match.
    const before = lower.slice(previousEnd,start).trimEnd()
    const label = before.replace(/(?:上的|上|的|\/)$/u,'').trimEnd().replace(/(?:电脑|设备|机器)$/u,'').trimEnd()
    const matches = devices.filter(d => {
      const aliases = [d.id, d.name.replace(/(?:电脑|设备|机器)$/u,'')]
      if (d.id === 'local') aliases.push('本机','本地')
      return aliases.some(alias => alias && label.endsWith(alias.toLowerCase()) &&
        (label.length === alias.length || /(?:安排|[让请用由给叫和与在跟再、，,。；;：:\s])$/u.test(label.slice(0,-alias.length))))
    })
    if (matches.length > 1 || (!matches.length && /(?:电脑|设备|机器)(?:上的|上|的)?$|上的$|\/$/u.test(before))) return null
    const choices = matches.length ? candidates.filter(a => a.device === matches[0].id) : candidates
    if (choices.length !== 1) return null
    selected.add(choices[0])
    previousEnd = end
  }
  return [...selected]
}

async function create(command, agents, devices, act) {
  if (/[？?]|(?:吗|么|行不行)[。！!]?$/u.test(command)) return null
  const folder = command.match(/(?:工作目录|目录|文件夹|在)\s*(?:设为|设置为|是|用|为|[：:])?\s*(?:[“「"]([^”」"]+)[”」"]|((?:[A-Za-z]:[\\/]|\/|~\/|\.\.?\/)[^，,；;\s]+))\s*(?:目录下|文件夹下|下)?/u)
  const workspace = folder?.[1] || folder?.[2] || ''
  const request = (folder ? command.replace(folder[0], '') : command).replace(/^[，,\s]+/, '')
  const start = request.match(/^(?:新建|创建|组建|拉|建|开)(?:一?个)?(?:叫做?|名为)?(?:蜂巢)?([^，,。；:：]{0,60}?)群(?:聊|组)?(?:叫做?|名为|名字是)?/u)
  if (start && /^(?:我|我们|他|他们|她|你|大家)进/u.test(start[1])) return null
  const rest = request.slice(start?.[0].length ?? 0)
  const after = /(?:叫做?|名为|名字是)$/u.test(start?.[0]) ? rest.split(/[，,。；:：]/u)[0] : ''
  const title = clean(start?.[1]?.replace(/的$/u, '') || after)
  const goal = rest.slice(after.length).replace(/^[，,：:\s]+/, '')
  const mode = reviewIntent.test(goal) ? 'review'
    : /(?:分别|各自|独立|各出|各给|并行).*(?:方案|汇总)|方案.*汇总/u.test(goal) ? 'proposals'
    : /分工|分头|各自负责|负责.+负责/u.test(goal) ? 'split' : 'chat'
  if (!start && (mode === 'chat' || !/^(?:让|请|交给|叫|安排|用|由)/u.test(request))) return null

  const explicit = roster(goal, agents, devices)
  if (!start && !explicit?.length && explicit !== null) return null
  const member = a => a.name + '（' + (devices.find(d=>d.id === a.device)?.name || a.device) + '）'
  const choices = agents.filter(a => mode === 'chat' || a.kind !== 'inventory')
    .map(a => member(a) + ' ' + a.id).join('、')
  if (!choices) return { reply: '还没有可用成员。请先在蜂巢添加成员。' }
  if (!explicit || (!explicit.length && /^(?:请|让|叫|交给|拉|邀请)|@/u.test(goal)))
    return { reply: '请明确要邀请的成员。可选 ' + choices }
  const members = explicit.length ? explicit : agents.filter(a => a.device === 'local' && a.kind !== 'inventory')
  if (members.length < (mode === 'chat' ? 1 : 2)) return { reply: '请指定' + (mode === 'chat' ? '' : '至少两位') + '成员。可选 ' + choices }
  const payload = { op: 'create', mode, goal, members: members.map(a => a.id), workspace }
  if (title) payload.title = title
  const group = await act(payload)
  return { groupId: group.id, reply: '已建群「' + group.title + '」。' + modes[mode] + ' · ' +
    members.map(member).join('、') + (workspace ? '\n工作目录 ' + workspace : '') }
}

export async function companion(text, { groups, agents, devices, act, recentGroup }) {
  groups = groups.filter(group => !group.session)
  const command = text.trim().replace(/^(?:请你|请|麻烦你|麻烦)?(?:帮我|替我)?\s*/u, '')
  const name = id => id === 'user' ? '你' : !id ? '未认领' : agents.find(a => a.id === id)?.name || id
  if (/蜂巢/u.test(command) && /如何.*管理|怎么用|能做什么|能帮我|功能/u.test(command)) return {
    reply:act ? help : '可以查看蜂巢成员、设备和进度。在蜂巢建群可指定作者、分工、验收标准和执行次数。单项委托可用 /后台 模型名 任务内容。' }
  if (/^(?:不要|不用|别|先别|先不|暂不|请勿|怎么|如何|能不能|是否|假如|如果|[「“『"'])/u.test(command)) return null
  const line = command.replace(/[。！!？?]+$/u, '').trim()
  const member = a => [a.name, place(devices,a.device), state[a.status], a.model].filter(Boolean).join(' · ')
  const list = entries => entries.map(member).join('\n') || '还没有可用成员。'
  if (/^(?:蜂巢里?的?)?(?:现在|目前)?(?:谁在忙|谁有空|谁空闲|谁在工作|谁在干活)(?:呢|吗)?$/u.test(line)) {
    const busy = !/空/u.test(line)
    const selected = agents.filter(a => a.status === (busy ? 'busy' : 'idle'))
    return { reply: selected.length ? list(selected) : busy ? '目前没有忙碌的成员。' : '目前没有空闲的成员。' }
  }
  if (/^(?:看看|查看)?(?:蜂巢(?:里|中)?的?)?设备(?:状态|在线情况|有哪些|在线吗)$/u.test(line)) {
    return { reply: devices.map(d => d.name + ' · ' + (d.online ? '在线' + (d.latency != null ? ' ' + d.latency + ' ms' : '') : '离线')).join('\n') || '还没有绑定设备。' }
  }
  if (/^(?:(?:看看|查看|列出|看下)?蜂巢(?:里|中)?的?)?(?:成员|伙伴|智能体|都有谁|有谁)(?:名单|列表|有哪些|都有谁|有谁|在吗)?$/u.test(line)) return { reply: list(agents) }

  const created = act && await create(command, agents, devices, act)
  if (created) return created
  const relay = command.match(/^(?:给|跟|对|向|和)(.+?)(?:说一声|说(?!了)|传话|捎句话|补一句|发消息|打个招呼)\s*[，,：:]?\s*([\s\S]*)$/u)
    || command.match(/^(?:传话给|转告|告诉|发给|发到|通知|私信)(.+?)[，,：:]\s*([\s\S]+)$/u)
    || command.match(/^(?:传话给|转告|告诉|发给|发到|通知|私信)(.+?)\s+([\s\S]+)$/u)
    || command.match(/^()补一句\s*[，,：:]?\s*([\s\S]+)$/u)
  const decision = !relay && command.match(/^(?:给)?(.*?)(?:我的决定是|我决定|决定用|决定是)\s*[，,：:]?\s*([\s\S]+)$/u)
  const folder = !relay && command.match(/^(?:把|将)?(.*?)的?(?:工作目录|文件夹)(?:改为|换成|设为|设置为)\s*(.+)$/u)
  const control = line.match(/^(?:把|让)?(.*?)(?:先|都|全员)?(喊停|叫停|暂停|停一下|继续|恢复)(?:一下|工作)?$/u)
    || line.match(/^()(喊停|叫停|暂停|继续|恢复)(.+?群)$/u)
  const followUp = progressFollowUp.test(line)
  const activeGroups = /哪些群.*(?:在工作|进行中|在执行|待处理|没完成|未完成)/u.test(line)
  const status = /(?:蜂巢|群).*(?:进度|进展|卡|负责|谁|做什么|干什么|情况|汇报|结果|状态|怎么样|有啥|有哪些|多少)|(?:看看|看下|查看|汇报|盯一下|盯住|总结|列出|有哪些).*?(?:蜂巢|群)/u.test(line)
  const action = relay || folder || decision || control
  if (action && !act) return null
  if (!action && !status && !followUp && !activeGroups) return null
  const scope = action ? action[1] || action[3] || '' : line
  if (action && /不要|别|不必|先不|如果|能否|可以吗/u.test(scope)) return null
  if (!relay && !folder && !decision && control && /[?？]/u.test(command)) return null
  const matched = followUp ? [] : groups.filter(g => scope.includes(g.title) || scope.includes('#' + g.id.slice(0,8)))
  const clarify = choices => ({ reply: '请指定哪个群。' + choices.map(g => '「' + g.title + '」#' + g.id.slice(0,8)).join('、') })
  if (matched.length > 1) return clarify(matched)
  const report = g => groupReport(g, name, groupMembers(g,{agents,devices}))
  if (!action && !matched.length && activeGroups) {
    const pending = []
    for (const group of groups) {
      if (group.paused || group.mirror) continue
      const replying = agents.filter(a=>a.activities?.some(job=>job.group===group.id && !job.task))
      if (!replying.length && !group.tasks.some(t=>t.status!=='done')) continue
      pending.push(groupReport(group,name,groupMembers(group,{agents,devices}),replying))
    }
    return { reply:pending.join('\n\n') || '没有正在执行或等待处理的群任务。' }
  }
  if (!action && !matched.length && /蜂巢|所有群|各群|哪些群/u.test(line))
    return { reply: [list(agents), ...groups.map(report)].join('\n\n') }
  if (!action && !matched.length && /群/u.test(scope) && !/这个群|那个群|刚才的群|^群/u.test(scope))
    return clarify(groups)
  const focus = matched[0]?.id ?? recentGroup(followUp || !!decision)
  if (!groups.some(g=>g.id===focus)) {
    if (followUp || decision || folder) return null
    if (!scope && (relay || /^(?:继续|恢复|暂停|停一下)$/u.test(control?.[2]))) return null
  }

  let target = clean(scope)
  if (matched.length) target = target.replace(matched[0].title, '').replace('#' + matched[0].id.slice(0,8), '')
  target = target.replace(/^[“”「」\s]*(?:这个|那个|刚才的|全|大家|全员)?(?:群聊|群)?(?:里|中)?的?\s*@?/u, '').trim()
  let choices = matched.length ? matched : groups
  let to = 'all'
  const supplement = relay && scope.endsWith('任务') && command.includes('补一句')
  if (relay && target && !supplement) {
    const candidates = agents.filter(a => names(a).includes(target.toLowerCase()) && choices.some(g => g.members.includes(a.id)))
    if (candidates.length !== 1) return { reply: '无法确定“' + target + '”对应的群或成员，请写清群名和成员名。' }
    to = candidates[0].id
    choices = choices.filter(g => g.members.includes(to))
  } else if (!matched.length && control && target) return target.includes('群') ? clarify(groups) : null
  const group = choices.length === 1 ? choices[0] : choices.find(g=>g.id===focus)
  if (!group) return groups.length ? clarify(choices) : { reply: '还没有群。可以说“开个群，聊聊本周安排”。' }

  const id = group.id
  if (folder) {
    if (target) return clarify(groups)
    const workspace = clean(folder[2])
    await act({ op: 'workspace', id, workspace })
    return { groupId: id, reply: '「' + group.title + '」的工作目录已改为 ' + workspace }
  }
  if (supplement || decision) {
    const label = target.replace(/任务$/u, '').trim()
    const tasks = group.tasks.filter(task => (supplement || task.status === 'waiting') &&
      (!label || label === task.title || label === name(task.assignee) || label === taskNumber(task.id)))
    if (tasks.length !== 1) return { groupId: id, reply: '请明确是哪项任务。' +
      (tasks.length ? tasks : group.tasks).map(taskLabel).join('、') }
    const task = tasks[0]
    await act({ op: supplement ? 'supplement' : 'decide', id, taskId: task.id, revision: task.revision, text: action[2] })
    return { groupId: id, reply: '已把' + (supplement ? '补充要求' : '决定') + '交给「' + group.title + '」的' + name(task.assignee) + '。' }
  }
  if (relay) {
    const greeting = command.startsWith('和' + scope + '打个招呼') || command.startsWith('跟' + scope + '打个招呼')
    const message = greeting ? '你好！' : relay[2].trim()
    if (!message) return { reply: '想转达哪句话？', groupId: id }
    const privateMessage = command.startsWith('私信')
    if (privateMessage && to === 'all') return { groupId: id, reply: '请指定一个私信收件人。' }
    await act({ op: 'message', id, to, text: message, ...(privateMessage && { private: true }) })
    return { groupId: id, reply: '已转达给「' + group.title + '」' + (to === 'all' ? '全群' : '里的' + name(to)) + '。' +
      (!group.paused ? '' : to === 'all' ? '群仍暂停，点名传话或说“继续”即可恢复。' : '已恢复群内工作。') }
  }
  if (control) {
    if (target) return null
    const op = /继续|恢复/u.test(control[2]) ? 'resume' : 'pause'
    await act({ op, id })
    return { groupId: id, reply: '「' + group.title + '」已' +
      (op === 'pause' ? '暂停。点名传话给成员时会继续，群发通知不会恢复工作。' : '恢复。') }
  }
  return { groupId: id, reply: report(group) }
}
