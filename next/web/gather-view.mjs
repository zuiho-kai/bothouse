import { $, button, el, field, form, invite, options, request } from './forms.mjs'
import { action, avatar, heading, stamp, toast } from './ui.mjs'

// Share the complete conversation when it fits. For long replies keep both
// the premise and the conclusion, redistributing spare space from short ones.
function excerpt(state, jobs, limit) {
  const parts = [jobs[0].topic ?? jobs[0].input.text, ...jobs.map(j=>state.roles.find(r=>r.id===j.role).name + '：' + j.result)]
  let budget = limit - parts.length + 1
  const order = parts.map((_,i)=>i).sort((a,b)=>parts[a].length-parts[b].length)
  let shortened = false
  for (const [index,i] of order.entries()) {
    const size = Math.floor(budget/(parts.length-index))
    if (parts[i].length > size) {
      const mark = '…[节选]…'
      const n = Math.floor((size-mark.length)/2)
      parts[i] = (parts[i].slice(0,n) + mark + parts[i].slice(-n)).toWellFormed()
      shortened = true
    }
    budget -= parts[i].length
  }
  return { note:parts.join('\n'), shortened }
}

// A round is opt-in. The text in this box is the entire shared context.
export function gatherForm(ctx, earlier = []) {
  const { state, person, refresh } = ctx
  const selected = new Map()
  const speakers = () => [...selected].filter(([,choice])=>choice.value).map(([role,choice])=>({role,model:choice.value}))
  const requestId = crypto.randomUUID()
  const box = form('一起聊', '邀请', async () => {
    await request('gather',{requestId,text:prompt.value,previous:previous?.value.trim(),speakers:speakers()})
    await refresh()
    $('.discussion')?.scrollIntoView({block:'nearest'})
  })
  const prompt = field('话题','textarea')
  prompt.required = true
  prompt.maxLength = 1200
  prompt.rows = 4
  prompt.placeholder = '比如，周六一起去海边，你们各想带什么？'
  let previous
  if (earlier.length) {
    const prior = excerpt(state,earlier,1200)
    prompt.placeholder = '接下来想问大家什么？'
    previous = field('上一轮内容（可删改）','textarea',prior.note)
    previous.maxLength = 1200
    previous.rows = 5
    if (prior.shortened) box.append(el('small','上一轮超过 1200 字，已标出节选。请核对或改写后再邀请。','warning'))
  }
  box.append(el('p','邀请 2 到 4 位角色，每位回复一次。模型只收到上面填写的内容和各自的角色设定。私聊和私人记忆不会带入。'))
  const choices = el('div',undefined,'invite-list')
  const roles = [person,...state.roles.filter(r=>r.id!==person.id)]
  for (const [i,r] of roles.entries()) {
    const label = el('label')
    label.append(avatar(r),el('span',r.name))
    const select = el('select')
    options(select,[['','不参加'],...state.chatModels.map(m=>[m,m])])
    const last = earlier.find(j=>j.role===r.id)
    if (last) select.value = last.device==='local' ? last.model : last.device+'/'+last.model
    else if (!earlier.length && i<2) select.value = state.defaultModel || state.chatModels[0]
    selected.set(r.id,select)
    label.append(select)
    choices.append(label)
  }
  function count() {
    const n = speakers().length
    $('#confirm').textContent = '邀请 · ' + n + ' 次调用'
    $('#confirm').disabled = n<2 || n>4
  }
  choices.onchange = count
  box.append(choices)
  count()
  prompt.focus()
}

export function discussion(ctx, jobs) {
  const {state,navigate,refresh} = ctx
  const box = el('section',undefined,'discussion')
  const start = jobs[0]
  const actions = el('div',undefined,'controls')
  const people = jobs.map(j=>state.roles.find(r=>r.id===j.role))
  box.append(heading(start.topic ?? start.input.text,el('small',stamp(start.createdAt))))
  for (const [i,j] of jobs.entries()) {
    const line = button('',()=>navigate('jobs',j.id),'room-answer')
    const block = el('div')
    const status = {queued:'等待领取',running:'正在回复…',cancelled:'已取消',interrupted:'设备失联',failed:'未拿到回复'}
    block.append(el('strong',people[i].name),el('small',j.model),el('p',j.result || j.error || status[j.status]))
    line.append(avatar(people[i]),block)
    box.append(line)
  }
  if (jobs.length>1 && jobs.every(j=>j.status==='done')) {
    actions.append(action('chat','接着聊',()=>gatherForm(ctx,jobs)),
      action('bookmark','写入共同记录',()=>invite(state,people[0].id,async()=>{
        await refresh()
        toast('已保存共同记录')
      },{participants:people.map(p=>p.id),...excerpt(state,jobs,800)})))
    box.append(actions)
  }
  return box
}
