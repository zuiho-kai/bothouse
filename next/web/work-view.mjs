import { el, button, field, form, request, revise, factForm } from './forms.mjs'
import { action, avatar, download, copy, heading, icon, row, stamp } from './ui.mjs'
import { tokens } from './usage.mjs'

const states = { queued:'待领取', running:'执行中', done:'已完成', cancelled:'已取消', interrupted:'设备失联', failed:'失败' }
export const ongoing = job => ['running','queued'].includes(job.status)
function stateOf(job) {
  if (job.verdict) return job.verdict.status==='accepted' ? '已通过' : '已退回'
  if (job.kind === 'reminder' && job.status === 'queued') return '等待提醒'
  if (job.kind === 'model' && job.status === 'done') return '已返回'
  return states[job.status]
}
const symbol = { model:'layers', reminder:'alarm', inventory:'file', action:'laptop' }
const badge = job => el('span', stateOf(job), 'badge ' + (job.verdict?.status==='rejected' ? 'failed' : job.status))

export function taskRow(job, open) {
  const kind = job.references ? 'share' : symbol[job.kind]
  const line = row(job.title, stamp(job.readyAt || job.updatedAt) + (job.model ? '   ·   ' + job.model : ''), icon(kind), open)
  line.append(badge(job))
  return line
}

export function recentTasks(host, { state, createTask, navigate }) {
  host.replaceChildren()
  for (const job of state.jobs.slice(0,3)) host.append(taskRow(job, () => navigate('jobs', job.id)))
  if (!state.jobs.length) {
    const start = row('设个提醒', '指定时间，到点后回到对话通知你', icon('alarm'), () => createTask('reminder'))
    start.append(icon('chevron'))
    host.append(start)
    const local = state.devices[0].actions
    const check = local.includes('运行自检')
    const run = row(check ? '检查 BotHouse 运行环境' : '查看工作目录',
      check ? '执行内置测试，生成真实回执' : '读取授权目录的文件清单',icon('laptop'),
      () => createTask(check ? 'action' : 'inventory', '运行自检'))
    run.append(icon('chevron'))
    host.append(run)
  }
}

// Open exactly the revision a receipt or a saved fact referred to, even after a rerun.
export async function showRevision(id,revision) {
  const j = await request('revision',{id,revision})
  const box = form('任务记录 · v' + j.revision, '关闭')
  box.append(el('h3',j.title),el('small',[j.model || j.device, stamp(j.updatedAt), stateOf(j)].join(' · ')))
  if (j.usage) box.append(el('small','本版 · '+tokens(j.usage)))
  if (j.input.text && j.kind !== 'reminder') box.append(el('p', j.input.text))
  if (j.error || j.result) box.append(el('pre',j.error || j.result))
  else box.append(el('p','这一版没有执行结果。'))
  if (j.verdict) box.append(el('h3','验收说明'),el('pre',j.verdict.note))
}

export function openReceipt(ctx,task) {
  const current = ctx.state.jobs.find(j=>j.id===task.id)
  if (current?.revision===task.revision) ctx.navigate('jobs',task.id)
  else return showRevision(task.id, task.revision)
}

async function update(job,op,refresh) {
  await request('change', {id:job.id, revision:job.revision, op})
  await refresh()
}

function evaluate({id,revision},status,refresh) {
  const label = status==='accepted' ? '通过' : '退回'
  const fields = form(label+'这份回执 · v'+revision, '确认'+label, async()=>{
    await request('change',{id,revision,op:'evaluate',patch:{status,note:note.value}})
    await refresh()
  })
  const note = field('验收说明','textarea')
  note.required = true
  note.maxLength = 2000
  note.placeholder = status==='accepted' ? '你核对了哪些内容？' : '还缺什么，哪里需要修改？'
  fields.append(el('p','只记录本版结论，不会自动派工或写入记忆。'))
  note.focus()
}

function taskDetail(job,ctx) {
  const { state, navigate, refresh, select } = ctx
  const pane = el('article',undefined,'detail')
  const person = state.roles.find(r => r.id === job.role)
  const device = state.devices.find(d => d.id === job.device)?.name
  const bar = el('div',undefined,'meta')
  bar.append(badge(job), el('span','v' + job.revision + ' · ' + job.id.slice(0,8)))
  if (job.revision>1) bar.append(button('历史版本', async () => {
    const versions = await request('revisions',{id:job.id})
    const box = form('任务的历史版本','关闭')
    for (const v of versions) {
      const title = 'v' + v.revision + ' · ' + stamp(v.updatedAt) + ' · ' + v.title
      box.append(button(title + ' · ' + stateOf(v), () => showRevision(v.id,v.revision)))
    }
  },'ghost'))
  const by = button('', () => select(job.role),'by')
  by.append(avatar(person),el('span',person.name),icon('chevron'))
  const info = el('div',undefined,'meta')
  info.append(by, el('span',[device, job.model, stamp(job.updatedAt)].filter(Boolean).join('   ·   ')))
  pane.append(bar, el('h2',job.title),info)
  if (job.usage) pane.append(el('small','本版 · '+tokens(job.usage)))
  else if (job.kind==='model' && !ongoing(job)) pane.append(el('small','本版没有 Token 用量记录。'))
  if (job.round) pane.append(action('house','回到共居空间',()=>navigate('space'),'ghost'))
  if (job.readyAt) pane.append(el('h3','提醒时间'),el('p',stamp(job.readyAt)))
  if (job.input.text && !job.references) pane.append(el('h3','任务内容'),el('pre',job.input.text))
  if (job.group && state.jobs.some(j => j.id === job.group))
    pane.append(action('share','查看这轮汇总', () => navigate('jobs', job.group),'ghost'))
  if (job.references) {
    pane.append(el('h3','汇总依据'))
    for (const ref of job.references) {
      const title = ref.model + ' · ' + ref.id.slice(0,8) + ' v' + ref.revision
      pane.append(action('file',title, () => openReceipt(ctx,ref),'ghost'))
    }
  }
  const buttons = el('div',undefined,'controls')
  if (job.result || job.error) {
    const result = job.error || job.result
    const label = job.error ? '执行反馈' : job.verdict ? '模型回答' : job.kind === 'model' ? '模型回答 · 请核实' : '执行结果'
    pane.append(heading(label, action('copy','复制',()=>copy(result),'ghost')))
    if (job.textOnly && !job.error) pane.append(el('small','仅收到模型文本，未核验文件或测试结果。'))
    pane.append(el('pre',result,'deliverable'))
    if (job.canEvaluate) buttons.append(
      button('验收通过',()=>evaluate(job,'accepted',refresh),'primary'),
      button('退回',()=>evaluate(job,'rejected',refresh)))
    if (job.verdict) {
      pane.append(el('h3','验收说明 · '+stamp(job.verdict.at)),el('pre',job.verdict.note))
      if (job.verdict.status==='rejected')
        pane.append(el('p','未自动派工。如需补交，请点「重新安排」，把修改要求写进新内容。','subtle'))
    }
    buttons.append(action('download','导出文本',()=>download('BotHouse-' + job.id.slice(0,8) + '-v' + job.revision + '.txt',result)))
    if (job.status === 'done') buttons.append(action('bookmark','确认为记忆',() =>
      factForm(job.role, null, job, async () => { await select(job.role,'memory') })))
    if (job.status === 'done') buttons.append(action('forum','发到论坛讨论',()=>ctx.share({
      title:job.title,body:job.result,source:'委托 '+job.id.slice(0,8)+' · v'+job.revision+' · '+stamp(job.updatedAt),
    })))
  } else if (job.status === 'interrupted') pane.append(el('p','连接中断，无法确认外部操作是否生效。请核实后再安排。','warning'))
  else if (job.status === 'queued' && job.device !== 'clock') pane.append(el('p','正在等待执行设备领取。你可以先离开这个页面。','subtle'))
  else if (job.status === 'running') pane.append(el('p','已由设备领取，结束时会在对话中通知你。','subtle'))
  const canRevise = ['model','reminder'].includes(job.kind) && !job.round && !job.references && !(job.group && state.jobs.some(j=>j.id===job.group))
  if (canRevise) buttons.append(action('edit',ongoing(job) ? '修改要求' : '重新安排', () => revise(job,refresh)))
  else if (!ongoing(job) && job.kind !== 'model') buttons.append(action('run','再执行一次',() =>
    form('再次执行任务？','执行', () => update(job,'revise',refresh)).append(el('p',job.title))))
  if (ongoing(job)) buttons.append(button('取消任务', () =>
    form('取消这项任务？','确认取消', () => update(job,'cancel',refresh))
      .append(el('p','会停止后续处理。已经发生的外部操作无法撤回。')), 'danger'))
  pane.append(buttons)
  return pane
}

export function showTasks(page,ctx) {
  const { state, id, createTask, navigate } = ctx
  const list = el('div',undefined,'list')
  const layout = el('div',undefined,'split')
  const title = heading('后台任务',action('plus','新建任务',() => createTask(),'primary'))
  const tabs = el('div',undefined,'filters')
  const prior = page.querySelector('.filters [aria-pressed=true]')?.textContent
  const position = page.querySelector('.list')?.scrollTop
  let chosen = id ? state.jobs.find(j=>j.id===id) : state.jobs[0]
  const missing = id && !chosen ? el('p','这项任务不在最近 80 条记录中。','warning') : null
  function reveal() {
    if (matchMedia('(max-width:760px)').matches) layout.lastChild.scrollIntoView({block:'start'})
  }
  function filter(name,match) {
    const jobs = state.jobs.filter(match)
    list.replaceChildren()
    for (const item of tabs.children) item.setAttribute('aria-pressed',String(item.textContent===name))
    const shown = chosen && (jobs.find(j=>j.id===chosen.id) || jobs[0])
    function open(job) {
      if (job) {
        missing?.remove()
        chosen = job
        history.replaceState(history.state,'','#jobs/' + job.id)
      }
      for (const line of list.children) line.setAttribute('aria-pressed',String(line.dataset.id === job?.id))
      layout.replaceChildren(list,job ? taskDetail(job,ctx) : el('p','选择一项任务查看执行结果。','quiet'))
    }
    for (const job of jobs) {
      const line = taskRow(job, () => {
        open(job)
        reveal()
      })
      line.dataset.id = job.id
      list.append(line)
    }
    if (!jobs.length) list.append(el('p','没有符合条件的任务','quiet'))
    open(shown)
  }
  const groups = [['全部',()=>true],['进行中',ongoing],['有结果',j=>j.status==='done'],
    ['需处理',j=>j.verdict?.status==='rejected' || ['failed','interrupted'].includes(j.status)]]
  for (const [name,fn] of groups) tabs.append(button(name,() => filter(name,fn)))
  page.replaceChildren(title)
  if (missing) page.append(missing)
  if (!state.jobs.length) {
    page.append(el('p','在本机或已绑定的个人设备上处理工作。关掉页面后，服务仍会继续执行。','subtle'))
    const starters = el('div',undefined,'starters')
    recentTasks(starters,ctx)
    if (state.chatModels.length) starters.append(row('交给模型','提交一项后台任务',icon('layers'),()=>createTask('model')))
    if (state.chatModels.length>1) starters.append(row('多模型分工','分别处理后，交由指定模型汇总',icon('share'),()=>createTask('group')))
    page.append(starters)
    return
  }
  page.append(tabs,layout)
  filter(...(groups.find(([label])=>label===prior) ?? groups[0]))
  if (position) list.scrollTop = position
  if (!prior && id && chosen) reveal()
}
