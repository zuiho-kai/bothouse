import { $, el, button, form, invite, request } from './forms.mjs'
import { action, avatar, copy, heading, icon, row, stamp, toast } from './ui.mjs'
import { ongoing, taskRow } from './work-view.mjs'

export function showSpace(page, ctx) {
  const { state, person, navigate, select, refresh } = ctx
  const busy = state.jobs.filter(j => ongoing(j) && j.kind !== 'reminder')
  const notes = () => invite(state,person.id,async () => { await refresh(); toast('已加入共同记录') })
  const occupants = el('div',undefined,'residents')
  for (const r of state.roles) {
    const tasks = busy.filter(job=>job.role===r.id)
    const latest = state.events.find(e=>e.participants.includes(r.id))
    const what = tasks.length ? (tasks.some(t=>t.status === 'running') ? '执行中 · ' : '等待领取 · ') + tasks[0].title
      : latest ? '上次 · ' + latest.text : '尚无活动'
    const item = row(r.name,what,avatar(r),()=>select(r.id))
    item.append(icon('chat'))
    occupants.append(item)
  }
  const desk = () => {
    if (!state.jobs.length) return ctx.createTask()
    navigate('jobs', (busy[0] || state.jobs[0]).id)
  }
  function windowSeat() {
    const box = form('窗边 · ' + person.name,'回到对话',()=>select(person.id))
    box.append(el('p',person.description))
    for (const e of state.events.filter(e=>e.participants.includes(person.id)).slice(0,3)) {
      box.append(el('small',stamp(e.at)),el('p',e.text))
    }
    box.append(button('留一杯饮品',async ()=>{
      const event = await request('tea',{role:person.id})
      $('#sheet').close()
      await refresh()
      toast(event.text)
    }))
  }
  const scene = el('div',undefined,'studio')
  const art = el('img')
  art.src = '/art/studio.webp'
  art.alt = '夜晚的书房连着客厅和窗边的休息区'
  scene.append(art)
  const places = [
    ['desk','laptop',busy.length ? '工作中 · ' + busy.length : '书桌',desk],
    ['lounge','bookmark','共同记录',notes],
    ['rest','cup','窗边',windowSeat],
  ]
  for (const [place,key,label,click] of places) scene.append(action(key,label,click,'hotspot ' + place))
  const aside = el('aside',undefined,'people-list')
  aside.append(heading('角色',action('plus','添加角色',()=>$('#addRole').click(),'ghost')),occupants)
  if (busy.length) aside.append(heading('后台进行中'),taskRow(busy[0],desk))
  const design = el('div',undefined,'space-layout')
  design.append(scene,aside)
  const log = el('div',undefined,'activity')
  log.append(heading('活动记录', action('plus','新建共同记录',notes)))
  const entries = [
    ...state.events.map(e=>({at:e.at,event:e})),
    ...state.jobs.map(job=>({at:job.updatedAt,job})),
  ].sort((a,b)=>b.at-a.at).slice(0,24)
  if (!entries.length) log.append(el('p','还没有活动。点击书桌安排工作，或在客厅给几位角色留下一段共同记录。','subtle'))
  for (const {event,job} of entries) {
    if (job) { log.append(taskRow(job,()=>navigate('jobs',job.id))); continue }
    const people = event.participants.map(id=>state.roles.find(r=>r.id===id))
    const names = people.map(p=>p.name).join('、')
    const entry = row(event.text,names + ' · ' + stamp(event.at),avatar(people[0]),()=>{
      const box = form('活动记录','关闭')
      box.append(el('small',stamp(event.at) + ' · ' + names),el('pre',event.text))
      for (const p of people) box.append(action('chat','和' + p.name + '对话',()=>{
        $('#sheet').close()
        select(p.id)
      }))
    })
    log.append(entry)
  }
  page.replaceChildren(design,log)
}

export function connectionPanel(ctx) {
  const {state,person} = ctx
  const box = form('连接与设置','完成')
  box.append(el('h3','个人空间 · ' + state.owner))
  const line = (name,info) => {
    const p = el('div',undefined,'setting')
    p.append(el('strong',name),el('span',info))
    box.append(p)
  }
  line('当前角色',person.name)
  line('私聊渠道',state.channels.map(k=>k==='onebot'?'QQ':'Telegram').join('、') || '未配置')
  line('角色绑定 ID',person.id)
  line('默认模型',state.defaultModel || '本地工具，不调用模型')
  line('网络查证',({off:'未开启',manual:'仅用 /搜索 手动查询',auto:'时效问题会自动发送至搜索服务'})[state.knowledge.search])
  for (const device of state.devices) {
    box.append(el('h3',device.name + (device.id==='local' ? ' · 本机' : ' · 已配置')))
    line('模型',device.models.join('、') || '未配置')
    line('可用操作',['查看目录',...device.actions].join('、'))
  }
  box.append(el('p','这里列的是配置。设备实际领取任务后，任务页才会显示执行中。'))
  if (state.chatModels.includes('codex')) box.append(el('p','本机有 Codex。选择后发送消息会使用当前 CLI 账号额度，登录状态以首次回复为准。'))
  box.append(el('h3','接入本地模型'), el('p','Windows x64 可在关闭当前服务后运行 next/Start-Local-AI.cmd。首次下载约 520 MB，使用独立的本机资料库。'))
  const launch = 'node next/start.mjs --config house.json'
  box.append(el('h3','更多模型、私聊和设备'),el('p','在 next/README.md 查看配置示例。使用自己的配置文件重新启动服务。'),el('pre',launch),action('copy','复制启动命令',()=>copy(launch)))
  if (state.requiresLogin) box.append(button('退出账号',async()=>{await request('logout',{});location.reload()},'danger'))
}
