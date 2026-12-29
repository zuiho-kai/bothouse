import { workflowStatus } from './workflow-view.mjs'
import { textOnlyNotice } from './forms.mjs'

const states = { busy:'工作中', waiting:'待决定', idle:'空闲', offline:'离线' }
const modes = {
  chat:['群聊','点名后由成员回应'],
  review:['写作与审阅','指定作者，其余成员独立审阅'],
  proposals:['独立提案','各自提交方案供比较'],
  split:['分工协作','按目标拆分任务'],
}
const icons = {
  list:'M8 5h13M8 12h13M8 19h13M3 5h.1M3 12h.1M3 19h.1',
  search:'M19 11a8 8 0 1 1-16 0 8 8 0 1 1 16 0M17 17l5 5',
  hive:'M12 1 17 4V10L12 13 7 10V4ZM7 10 2 13V19L7 22 12 19V13M17 10 22 13V19L17 22 12 19',
  add:'M12 4v16M4 12h16', close:'M6 6l12 12M6 18 18 6',
  device:'M4 4h16v12H4zM2 20h20', next:'m9 5 7 7-7 7', arrow:'M4 12h16m-6-6 6 6-6 6',
  pulse:'M2 12h5l3-8 4 16 3-8h5',
  timer:'M21 12a9 9 0 1 1-18 0 9 9 0 0 1 18 0M12 7v5l3 2',
  stop:'M5 5h14v14H5z',
  engine:'M5 5h14v14H5zM9 9h6v6H9zM9 2v3m6-3v3M9 19v3m6-3v3M2 9h3m-3 6h3M19 9h3m-3 6h3',
  person:'M5 20a7 7 0 0 1 14 0M16 8a4 4 0 1 1-8 0 4 4 0 1 1 8 0',
  group:'M3 20a6 6 0 0 1 12 0M13 8a4 4 0 1 1-8 0 4 4 0 1 1 8 0M16 5a3 3 0 0 1 0 6m1 3q4 1 4 6',
  send:'M3 4l18 8-18 8 3-8zM6 12h15', alert:'M12 8v5m0 3v.1M12 2 1 21h22z',
  chat:'M3 5h18v13H9l-6 4zM8 10h8M8 14h5', check:'M5 12l4 4L19 6',
  review:'M4 4h13v6M4 4v16h7M8 8h5M8 12h2M14 17l3 3 5-7',
  proposals:'M2 6 12 2l10 4-10 4zM2 11l10 4 10-4M2 16l10 4 10-4',
  split:'M3 4h6v6H3zM15 14h6v6h-6zM6 10v7h9M9 7h9v7',
}

function node(tag, cls, ...children) {
  const item = document.createElement(tag)
  if (cls) item.className = cls
  item.append(...children)
  return item
}
function svg(tag, attrs, ...children) {
  const item = document.createElementNS('http://www.w3.org/2000/svg',tag)
  for (const [key,value] of Object.entries(attrs)) item.setAttribute(key,value)
  item.append(...children)
  return item
}
const icon = key => svg('svg',{class:'hv-icon',viewBox:'0 0 24 24','aria-hidden':true},svg('path',{d:icons[key]}))
function button(cls, click, ...children) {
  const item = node('button',cls,...children)
  item.type = 'button'
  item.onclick = click
  return item
}
const time = at => new Date(at).toLocaleTimeString('zh-CN',{hour:'2-digit',minute:'2-digit',hour12:false})
const capable = agent => agent.kind!=='inventory'
const tools = {read:'读取文件',edit:'写入文件',inventory:'列目录',api:'接口调用',action:'执行操作',cli:'命令行'}
function activityLabel(agent,includeName=false) {
  const {tool,mode} = agent.activity
  return [includeName && agent.name!==tool && agent.name,tool,tools[mode]].filter(Boolean).join(' · ')
}

function activityTime(agent) {
  const clock = node('span','hv-elapsed')
  clock.dataset.id = agent.id
  return clock
}

function updateClocks(ctx) {
  for (const clock of ctx.shell.querySelectorAll('.hv-elapsed')) {
    const activity = ctx.people.get(clock.dataset.id)?.activity
    if (!activity) continue
    const seconds = Math.floor((activity.elapsedMs+performance.now()-ctx.sampledAt)/1000)
    clock.textContent = seconds<60 ? seconds+' 秒' : Math.floor(seconds/60)+' 分 '+seconds%60+' 秒'
  }
}
const nameOf = (ctx,id) => id==='user' ? '我' : id==='all' ? '全体' : ctx.people.get(id)?.name || id || '系统'
function portrait(ctx,id) {
  const agent = ctx.people.get(id)
  const face = node('span','hv-face',id==='user' ? icon('person') : [...nameOf(ctx,id)][0])
  face.setAttribute('aria-hidden','true')
  if (agent?.avatar) {
    const image = node('img')
    image.alt = ''
    image.onerror = () => image.remove()
    image.src = agent.avatar
    face.append(image)
  }
  return face
}

// Point-up hexagons on a triangular lattice. The drawing uses the same pitch
// as the background, including when a narrow viewport wraps the devices.
const hex = 'M0 -32 27.7 -16V16L0 32 -27.7 16V-16Z'
function positions(count,width) {
  const n = Math.max(2,Math.min(Math.ceil(Math.sqrt(count)),1+Math.floor((width-80)/60)))
  const rows = []
  for (let left=count; left>0;) {
    const length = Math.min(left, n - Number(rows.length%2===1 && n>2))
    rows.push(length)
    left -= length
  }
  if (count===7) rows.splice(0,rows.length,2,3,2)
  return rows.flatMap((length,j)=>Array.from({length},(_,i)=>({
    x: (i-(length-1)/2)*60 + ((rows[0]+j-length)%2 ? 30 : 0),
    y: j*52,
  })))
}

function cell(ctx, agent, x, y, open) {
  const user = agent.id==='user'
  const status = agent.status
  const group = svg('g',{transform:'translate('+x+' '+y+')',class:'hv-cell hv-'+status})
  const title = user ? '我' : agent.activity ? activityLabel(agent,true) : agent.name+' · '+(states[status] || status)
  const tile = user ? node('span','hv-tile',icon('person'),'我')
    : button('hv-tile',()=>open(agent.id),portrait(ctx,agent.id),node('span','hv-name',agent.name))
  tile.title = title
  if (!user) {
    tile.dataset.agent = agent.id
    tile.setAttribute('aria-label',title)
    tile.setAttribute('aria-pressed',String(ctx.selected===agent.id))
  }
  group.append(svg('path',{d:hex,class:'hv-frame'}),
    svg('foreignObject',{x:-27,y:-29,width:54,height:58},tile))
  if (status==='busy') group.append(svg('path',{d:hex,pathLength:100,class:'hv-ring'}))
  if (!user) group.append(svg('circle',{cx:17,cy:-19,r:4.4,class:'hv-signal'}))
  if (status==='waiting') group.append(svg('text',{x:17,y:-16.3,class:'hv-question'},'?'))
  return group
}

function topology(ctx, open, width) {
  const {devices,agents,events} = ctx.hive
  const clusters = devices.map(device=>{
    const members = agents.filter(a=>a.device===device.id)
    if (device.id==='local') members.unshift({id:'user',name:'我',status:'self'})
    const points = positions(members.length || 1,width)
    return {device,members,points}
  })
  const widest = Math.max(...clusters.flatMap(c=>c.points.map(p=>Math.abs(p.x))))
  const min = Math.max(154,2*widest+68)
  // Keep the 54px member control at least 43px wide when devices share a row.
  const cols = Math.min(clusters.length,Math.max(1,Math.floor(width/(min*.8))))
  const singleRow = cols===clusters.length
  const scale = clusters.length===1 && agents.length<4 ? width>480 ? 1.4 : 1.14 :
    singleRow && width/cols>=min*1.16 && width>480 ? 1.16 : 1
  const span = Math.max(min,width/cols/scale)
  const w = Math.round(span*cols)
  const coords = []
  let h = 0
  for (let i=0; i<clusters.length; i+=cols) {
    const row = clusters.slice(i,i+cols)
    const tallest = Math.max(...row.map(c=>c.points.at(-1).y))
    const step = Math.max(tallest+168,singleRow ? (agents.length<3?224:286)/scale : 0)
    for (const [j,{points}] of row.entries()) {
      coords.push({x:w/2+(j-(row.length-1)/2)*span, y:h+(step-points.at(-1).y)/2-7})
    }
    h += step
  }
  const board = svg('svg',{class:'hv-board',width:w,height:h,viewBox:'0 0 '+w+' '+h,role:'group','aria-label':'按设备查看成员'})
  const startX = coords[0].x+clusters[0].points[0].x
  let grid = ''
  for (let j=-Math.ceil(coords[0].y/52); j*52<h; j++) {
    const y = coords[0].y+j*52
    for (let x=(startX+Math.abs(j%2)*30)%60-60; x<w+60; x+=60) grid += 'M'+x+' '+(y-32)+'l27.7 16v32l-27.7 16-27.7-16v-32Z'
  }
  const links = svg('g',{class:'hv-links'})
  board.append(svg('path',{class:'hv-grid',d:grid}),links)
  const local = clusters.findIndex(c=>c.device.id==='local' && c.device.online)
  for (const [i,{device,members,points}] of clusters.entries()) {
    const {x,y} = coords[i]
    if (device.online && local>=0 && i!==local) {
      const start = coords[local]
      const mid = (x+start.x)/2
      const d = 'M'+start.x+' '+start.y+' C'+mid+' '+(start.y+56)+' '+mid+' '+(y-56)+' '+x+' '+y
      links.append(svg('path',{d}))
      if (members.some(a=>a.status==='busy')) links.append(svg('path',{class:'hv-travel',d,pathLength:100}))
    }
    const cluster = svg('g',{transform:'translate('+x+' '+y+')'})
    if (!members.length) {
      const add = button('hv-tile',()=>ctx.connect(),icon('add'),'接入')
      add.setAttribute('aria-label','在'+device.name+'接入成员')
      cluster.append(svg('path',{class:'hv-vacant',d:hex}),svg('foreignObject',{x:-27,y:-29,width:54,height:58},add))
    }
    for (const [j,m] of members.entries()) cluster.append(cell(ctx,m,points[j].x,points[j].y,open))
    const label = node('div','hv-device',node('strong','',device.name),
      node('span',device.online?'hv-on':'',device.online?'在线':'离线',
        device.online && Number.isFinite(device.latency)?' · '+Math.round(device.latency)+' ms':''))
    label.title = device.name + (device.lastSeen ? ' · 最近连接 '+new Date(device.lastSeen).toLocaleString('zh-CN') : '')
    cluster.append(svg('foreignObject',{x:-span/2+5,y:points.at(-1).y+40,width:span-10,height:44},label))
    const latest = events.find(e=>e.type==='message' && e.text && e.from!=='user' && Date.now()-e.at < 60_000 && members.some(a=>a.id===e.from))
    const working = members.find(a=>a.activity)
    if (working || latest) {
      const message = working ? activityLabel(working,true) : nameOf(ctx,latest.from)+' · '+latest.text
      const bubble = node('span',working?'hv-bubble hv-working':'hv-bubble',message)
      bubble.title = message
      cluster.append(svg('foreignObject',{x:-span/2+6,y:-68,width:span-12,height:34},bubble))
    }
    board.append(cluster)
  }
  return board
}

function showDirectory(ctx) {
  const query = ctx.search.value.trim().toLowerCase()
  const sections = []
  const focus = document.activeElement?.closest('.hv-person')?.dataset.id
  for (const device of ctx.hive.devices) {
    const agents = ctx.hive.agents.filter(a=>a.device===device.id &&
      [a.name,a.model,device.name,states[a.status],a.session?.queued?'等待领取':''].join(' ').toLowerCase().includes(query))
    if (!agents.length) continue
    const deviceState = device.online ? '在线' + (Number.isFinite(device.latency)?' · '+Math.round(device.latency)+' ms':'') : '离线'
    const section = node('section','hv-device-list',node('h3','',icon('device'),device.name,
      node('small','',deviceState)))
    for (const agent of agents) {
      const source = agent.kind==='inventory' ? '本地工具 · 查看文件列表' :
        agent.kind==='mcp' ? '外部成员 · MCP' : agent.model.toLowerCase()===agent.name.toLowerCase() ? '模型' : agent.model
      const detail = agent.activity ? activityLabel(agent) : source
      const status = agent.session?.queued ? '等待领取' : states[agent.status]
      const row = button('hv-person',()=>showMember(ctx,agent.id),portrait(ctx,agent.id),
        node('span','hv-identity',node('strong','',agent.name),node('small','',detail)),
        node('span','hv-presence hv-'+agent.status,status),icon('next'))
      row.dataset.id = agent.id
      section.append(row)
    }
    sections.push(section)
  }
  if (!sections.length) {
    const clear = button('hv-link',()=>{ctx.search.value='';showDirectory(ctx);ctx.search.focus()},'清空搜索')
    sections.push(node('div','hv-quiet',icon('search'),node('strong','',query?'没有匹配的成员':'还没有成员'),
      query ? clear : button('hv-link',()=>ctx.navigate('engines'),'添加模型')))
  }
  ctx.directory.replaceChildren(...sections)
  if (focus) [...ctx.directory.querySelectorAll('.hv-person')].find(b=>b.dataset.id===focus)?.focus({preventScroll:true})
}

function historyChart(events) {
  const now = Date.now()
  const bins = Array(60).fill(0)
  for (const e of events) {
    const index = 59-Math.floor((now-e.at)/60000)
    if (index>=0 && index<60) bins[index]++
  }
  const peak = Math.max(1,...bins)
  const count = bins.reduce((sum,n)=>sum+n,0)
  if (!count) return node('div','hv-chart hv-chart-empty',icon('pulse'),'近 1 小时暂无活动')
  const chart = svg('svg',{viewBox:'0 0 600 36',preserveAspectRatio:'none',class:'hv-bars','aria-hidden':true})
  for (const [i,count] of bins.entries()) {
    const height = count ? 6+30*count/peak : 2
    const tip = time(now-(59-i)*60000)+' 前一分钟 · '+count+' 条'
    chart.append(svg('rect',{x:i*10+1,y:36-height,width:7,rx:2,height,class:count?'hv-hit':'hv-zero'},svg('title',{},tip)))
  }
  return node('div','hv-chart',chart,node('span','', '近 1 小时 · ',node('strong','',count+' 条')))
}

function groupCard(ctx,g) {
  const tasks = g.tasks
  const done = tasks.filter(t=>t.status==='done').length
  const task = tasks.find(t=>t.status==='waiting') || tasks.find(t=>t.status==='failed') ||
    tasks.find(t=>t.status==='running') || tasks.find(t=>t.status==='open')
  const users = node('span','hv-stack',...g.members.slice(0,4).map(id=>portrait(ctx,id)))
  if (g.members.length>4) users.append(node('small','','+'+(g.members.length-4)))
  const label = g.workflow ? workflowStatus(g) : g.paused ? '已暂停' : !tasks.length ? modes[g.mode][0] : !task ? '已完成'
    : ({waiting:'等你决定',failed:'执行失败',running:'正在做',open:task.assignee?'待执行':'等人认领'})[task.status]
  const note = g.workflow?.verdict?.note || task?.blocker || task?.error || task?.update || task?.detail || task?.title || g.workflow?.criteria || g.messages.at(-1)?.text || g.goal
  const card = button('hv-group',()=>ctx.openGroup(g.id),
    node('span','hv-card-head',node('strong','',g.title),users))
  if (tasks.length) {
    const progress = node('span','hv-progress')
    for (const item of tasks) {
      const bar = node('progress','hv-'+item.status)
      bar.max = 100
      bar.value = item.status==='done' ? 100 : item.progress
      bar.title = item.title+' · '+bar.value+'%'
      bar.setAttribute('aria-label',item.title)
      progress.append(bar)
    }
    card.append(node('span','hv-meters',progress,done+'/'+tasks.length))
  }
  card.append(node('span','hv-caption',node('b','hv-'+task?.status,label),node('span','',note || '进入群聊')))
  return card
}

function eventRow(ctx,event) {
  const {at,from,to,text,type,groupId} = event
  const group = ctx.groups.get(groupId)
  const agent = ctx.people.get(from) || ctx.people.get(to)
  const open = group ? ()=>ctx.openGroup(groupId,event.taskId) : agent ? ()=>ctx.openAgent(agent.id) : null
  const people = node('span','hv-route')
  if (ctx.people.has(from) || from==='user') people.append(portrait(ctx,from))
  else people.append(icon('pulse'))
  const labels = {deliver:'已交付',block:'待决定',fail:'失败',error:'错误',progress:'进展',decide:'已决定'}
  const target = to && to!=='all' && from!==to ? ' → '+nameOf(ctx,to) : ''
  const headline = [nameOf(ctx,from)+target,labels[type],group?.session?'单聊':group?.title].filter(Boolean)
  const when = node('time','',Date.now()-at<60000?'刚刚':new Date(at).toDateString()===new Date().toDateString()?time(at):new Date(at).toLocaleDateString('zh-CN',{month:'numeric',day:'numeric'})+' '+time(at))
  when.title = new Date(at).toLocaleString('zh-CN')
  const update = type==='claim' || type==='assign'
    ? text.replace(/^(转派给 )?(\S+)(?= 认领了| · )/,(_,prefix='',id)=>prefix+nameOf(ctx,id)) : text
  const detail = node('span','hv-event-content',node('small','',headline.join(' · ')),
    node('span','',update))
  detail.title = headline.join(' · ')
  const row = open ? button('hv-event',open) : node('div','hv-event')
  row.dataset.type = type
  row.append(people,detail,when)
  return row
}

function showDialog(ctx,title) {
  const dialog = node('dialog','hv-dialog')
  const close = button('hv-icon-btn',()=>dialog.close(),icon('close'))
  close.setAttribute('aria-label','关闭')
  dialog.setAttribute('aria-label',title)
  dialog.append(node('div','hv-dialog-head',node('h2','',title),close))
  dialog.onclose = () => {
    dialog.remove()
    ctx.selected = null
    ctx.map.querySelector('[aria-pressed=true]')?.setAttribute('aria-pressed','false')
    ctx.refreshDetails = null
  }
  dialog.onclick = e => {
    if (e.target!==dialog) return
    const {left,right,top,bottom} = dialog.getBoundingClientRect()
    if (e.clientX<left || e.clientX>right || e.clientY<top || e.clientY>bottom) dialog.close()
  }
  ctx.shell.append(dialog)
  return dialog
}

function showMember(ctx,id) {
  const dialog = showDialog(ctx,'成员详情')
  const header = node('div','hv-profile')
  const messages = node('div','hv-history')
  const chat = button('hv-secondary',()=>open(),icon('chat'),capable(ctx.people.get(id))?'打开会话':'打开群聊')
  const activity = node('div','hv-report')
  const error = node('p','hv-error')
  error.setAttribute('role','alert')
  const input = node('input','hv-input')
  input.type = 'text'
  input.required = true
  input.maxLength = 4000
  input.value = ctx.drafts.get(id) || ''
  input.oninput = () => ctx.drafts.set(id,input.value)
  const send = node('button','hv-primary',icon('send'),'传话')
  const compose = node('form','hv-quick',input,send)
  async function open(text) {
    chat.disabled = send.disabled = true
    error.textContent = ''
    try {
      await ctx.openAgent(id,text)
      if (text) ctx.drafts.delete(id)
      dialog.close()
    } catch (e) {
      error.textContent = e.message
    } finally {
      chat.disabled = send.disabled = false
    }
  }
  compose.onsubmit = event => {
    event.preventDefault()
    if (!input.value.trim()) return input.focus()
    open(input.value.trim())
  }
  ctx.selected = id
  for (const tile of ctx.map.querySelectorAll('[data-agent]')) tile.setAttribute('aria-pressed',String(tile.dataset.agent===id))
  ctx.refreshDetails = () => {
    const person = ctx.people.get(id)
    if (!person) return dialog.close()
    const device = ctx.hive.devices.find(d=>d.id===person.device)
    const recent = ctx.hive.events.filter(e=>e.from===id || e.to===id)
    header.replaceChildren(portrait(ctx,id),node('div','',node('strong','',person.name),
      node('small','',[device?.name,states[person.status],person.model].filter(Boolean).join(' · '))),chat)
    activity.replaceChildren()
    if (person.activity) activity.append(icon('pulse'),activityLabel(person),activityTime(person))
    else if (person.session?.status==='ended') activity.append('会话已结束，发送消息即可继续。')
    else if (!capable(person)) activity.append('文件清单可以列出授权目录里的文件，不能参与写作、提案或分工。')
    messages.replaceChildren(node('h3','','最近往来 · '+recent.length+' 条'),
      ...recent.slice(0,3).map(e=>eventRow(ctx,e)))
    if (!recent.length) messages.append(node('p','hv-muted','暂无往来记录'))
    input.placeholder = '对'+person.name+'说…'
    input.setAttribute('aria-label','对'+person.name+'说')
  }
  dialog.append(header,activity,messages,error,compose)
  ctx.refreshDetails()
  updateClocks(ctx)
  dialog.showModal()
}

export function splitOriginal(root,text) {
  const ctx=views.get(root)
  if (ctx?.shell.isConnected) createGroup(ctx,'split',text)
}

function createGroup(ctx,initial='chat',original='') {
  const dialog = showDialog(ctx,'新建协作群')
  const form = node('form','hv-create')
  const modeList = node('div','hv-mode-list')
  const roster = node('div','hv-members')
  const caption = node('small','hv-muted')
  const order = []
  const goal = node('textarea','hv-input')
  goal.rows = 3
  goal.maxLength = 4096
  goal.value = original
  const title = node('input','hv-input')
  title.placeholder = '可选，留空时根据目标命名'
  title.maxLength = 64
  const workspace = node('input','hv-input')
  workspace.placeholder = '留空使用执行端授权目录，也可以填相对子目录'
  const edit = node('input')
  edit.type = 'checkbox'
  const author = node('span','')
  const permission = node('label','hv-edit',edit,node('span','',author,
    node('small','','仅限这次初稿，审阅时只读。')))
  const artifact = node('input')
  artifact.type = 'checkbox'
  artifact.setAttribute('aria-label','核对交付文件')
  const check = node('input')
  check.type = 'checkbox'
  check.setAttribute('aria-label','运行本机固定检查')
  const action = node('label','hv-edit',check,node('span','','运行本机固定检查',
    node('small','','每台电脑都会用本机权限运行预先配置的检查。')))
  const proofs = node('div','hv-proofs',
    node('label','hv-edit',artifact,node('span','','核对交付文件',
      node('small','','请先同步文件。各机回传文件名、大小和 SHA-256，仅核对副本是否一致。'))),action)
  let writer, writerDevice
  function updatePermission() {
    const first = ctx.people.get(lead.value)
    const device = first && ctx.hive.devices.find(d=>d.id===first.device)
    const allowed = mode==='review' && device?.editable===true
    if (!allowed || writer!==first?.id || writerDevice!==device?.id) edit.checked = false
    writer = first?.id
    writerDevice = device?.id
    permission.hidden = !allowed
    if (allowed) author.textContent = '允许 '+first.name+' 在'+device.name+'写入工作目录'
    const members = order.map(id=>ctx.people.get(id))
    const ready = mode==='review' && first && members.length>=2 && members.every(a=>a?.artifactReady)
      && new Set(members.map(a=>a.device)).size===members.length
    hint.hidden = mode==='chat' || ready
    proofs.hidden = !ready
    if (!ready) artifact.checked = false
    action.hidden = !artifact.checked || !members.every(a=>a.artifactReady==='check')
    if (action.hidden) check.checked = false
  }
  artifact.onchange = () => {
    error.textContent = ''
    updatePermission()
    if (!action.hidden) proofs.scrollIntoView({block:'nearest'})
  }
  check.onchange = () => { error.textContent = '' }
  const error = node('p','hv-error')
  error.setAttribute('role','alert')
  const submit = node('button','hv-primary')
  const connect = button('hv-link',()=>{dialog.close();ctx.navigate('engines')},icon('add'),'接入模型')
  const hint = node('p','hv-muted')
  const groupLabel = node('span','')
  const lead = node('select','hv-input')
  const role = node('span','')
  const roleNote = node('small','')
  const leadOnly = node('input')
  leadOnly.type = 'checkbox'
  leadOnly.onchange = update
  const leadOnlyLabel = node('label','hv-edit',leadOnly,'仅负责汇总')
  const capability = node('small','')
  const assignment = node('div','hv-assignment',node('label','',role,lead),leadOnlyLabel,roleNote,capability)
  const duties = new Map()
  const responsibilities = node('div','hv-responsibilities')
  const review = node('input')
  review.type = 'checkbox'
  review.setAttribute('aria-label','按目标验收')
  const help = node('small','')
  const reviewLabel = node('label','hv-edit',review,node('span','','按目标验收',help))
  const criteria = node('textarea','hv-input')
  criteria.required = true
  criteria.rows = 2
  criteria.maxLength = 2000
  criteria.placeholder = '怎样才算完成？例如，打开导出的文件，逐行核对金额和总数。'
  const limit = node('input','hv-input')
  limit.required = true
  limit.type = 'number'
  limit.max = '1000'
  const cost = node('small','')
  const limits = node('div','hv-workflow-fields',node('label','','验收标准',criteria),
    node('div','hv-limit',node('label','','最多执行次数',limit),cost))
  const contract = node('div','hv-contract',reviewLabel)
  if (original) {
    review.checked = true
    contract.append(limits)
  }
  review.onchange = () => {
    error.textContent = ''
    if (review.checked) {
      contract.append(limits)
      criteria.focus()
    } else limits.remove()
    configureRoles()
  }
  lead.onchange = () => {
    artifact.checked = false
    update()
  }
  const deviceName = person => ctx.hive.devices.find(d=>d.id===person.device)?.name || person.device
  function memberName(id) {
    const person = ctx.people.get(id)
    return person.name+' · '+deviceName(person)
  }
  function configureRoles() {
    const enabled = mode!=='chat' && order.length>=2
    assignment.hidden = !enabled
    responsibilities.replaceChildren()
    contract.hidden = mode==='chat'
    const external = order.some(id=>ctx.people.get(id).kind!=='model')
    review.disabled = external
    if (mode==='chat' || external) {
      review.checked = false
      limits.remove()
    }
    const chosen = lead.value || (original && review.checked ? 'user' : '')
    role.textContent = mode==='review'?'初稿作者':'汇总者'
    lead.replaceChildren(new Option('请选择'+role.textContent,''),...order.map(id=>new Option(memberName(id),id)))
    if (mode!=='review' && review.checked) lead.append(new Option('我来核对，无需模型汇总','user'))
    if ([...lead.options].some(o=>o.value===chosen)) lead.value = chosen
    const manual = lead.value==='user'
    leadOnlyLabel.hidden = mode!=='split' || manual
    leadOnly.disabled = order.length<3
    if (leadOnlyLabel.hidden || leadOnly.disabled || chosen!==lead.value) leadOnly.checked = false
    submit.disabled = enabled && !lead.value
    capability.textContent = textOnlyNotice(ctx.engines,order.map(id=>ctx.people.get(id).model))
    capability.hidden = !capability.textContent
    roleNote.textContent = !lead.value ? '请指定'+role.textContent+'，选择成员的先后顺序不决定分工。'
      : mode==='review' ? '独立审阅 · '+order.filter(id=>id!==lead.value).map(memberName).join('、')
      : manual ? '每人各交一份结果，由你对照验收。不会额外派发汇总任务。'
      : mode==='split' && leadOnly.disabled ? '至少需要另外两位成员，汇总者才可以只做汇总。'
        : leadOnly.checked ? '其他成员各提交一份结果，由汇总者合并。' : '每人先交一份结果，再由汇总者合并。'
    if (enabled && mode==='split') for (const id of order) {
      if (leadOnly.checked && id===lead.value) continue
      if (!duties.has(id)) {
        const brief = node('textarea','hv-input')
        brief.rows = 2
        brief.required = true
        brief.maxLength = 1000
        brief.placeholder = '这位成员要交付什么？'
        duties.set(id,brief)
      }
      const person = ctx.people.get(id)
      responsibilities.append(node('label','',person.name+' 的职责 · '+deviceName(person),duties.get(id)))
    }
    const calls = Math.max(2,order.length)+(mode==='review'||manual||leadOnly.checked?0:1)
    if (!limit.value || limit.value===limit.min) limit.value = String(calls)
    limit.min = String(calls)
    help.textContent = external ? '仅支持本机或配对电脑上的模型，请移除外部成员。'
      : enabled ? '首轮 '+calls+' 次。设定上限，收齐回执后由你验收。' : '设定执行上限，收齐回执后由你验收。'
    cost.textContent = '首轮至少派发 '+calls+' 次。点名、失败和重试都计数。到上限后停止派发。命令行工具一次可请求模型多次。'
  }
  let mode = initial
  function update() {
    const chat = mode==='chat'
    for (const item of roster.children) {
      const agent = ctx.people.get(item.dataset.id)
      item.hidden = !agent || (!chat && !capable(agent))
      const index = order.indexOf(item.dataset.id)
      if (item.hidden && index>=0) order.splice(index,1)
    }
    for (const item of roster.children) {
      const index = order.indexOf(item.dataset.id)
      item.setAttribute('aria-pressed',String(index>=0))
      item.lastElementChild.textContent = index>=0 ? String(index+1) : ''
    }
    hint.textContent = ctx.hive.agents.filter(capable).length<2 ? '至少需要两位模型或外部成员。请先接入模型。' : '文件清单仅限群聊使用。'
    configureRoles()
    updatePermission()
    goal.required = !chat
    goal.placeholder = chat ? '可选，写下想一起讨论的事情' : '希望大家完成什么？写清交付要求。'
    groupLabel.textContent = chat?'讨论目标':'工作目标'
    submit.textContent = chat?'创建群聊':'创建并开始'
    caption.textContent = order.length+'/16 · '+(chat?'至少选一位':'至少选两位')
    for (const option of modeList.children) option.setAttribute('aria-pressed',String(option.dataset.mode===mode))
    error.textContent = ''
  }
  for (const [key,[name,detail]] of Object.entries(modes)) {
    const option = button('hv-mode',()=>{
      if (mode!==key) lead.value=''
      mode=key
      update()
    },icon(key),node('span','',node('b','',name),node('small','',detail)))
    option.dataset.mode = key
    modeList.append(option)
  }
  for (const agent of ctx.hive.agents) {
    const option = button('hv-member',()=>{
      const i = order.indexOf(agent.id)
      const previousLeadOnly = leadOnly.checked
      const removedLead = i!==-1 && lead.value===agent.id
      if (i!==-1) order.splice(i,1)
      else if (review.checked && agent.kind!=='model') {error.textContent = '外部成员不支持按目标验收。';return}
      else if (order.length<16) order.push(agent.id)
      else {error.textContent = '每个群最多选择 16 位成员。';return}
      artifact.checked = false
      update()
      if (previousLeadOnly && !leadOnly.checked) error.textContent = '已取消“仅负责汇总”，请重新核对分工。'
      else if (removedLead && order.length>=2 && mode!=='chat') error.textContent = '成员已移除，请重新核对'+role.textContent+'。'
    },portrait(ctx,agent.id),node('span','',node('strong','',agent.name),node('small','',
      [ctx.hive.devices.find(d=>d.id===agent.device)?.name,states[agent.status]].filter(Boolean).join(' · '))),node('b','hv-index'))
    option.dataset.id = agent.id
    option.setAttribute('aria-pressed','false')
    roster.append(option)
  }
  ctx.refreshDetails = () => {
    const hadArtifact = artifact.checked, hadCheck = check.checked
    updatePermission()
    if (hadArtifact && !artifact.checked) error.textContent = '设备未就绪，已取消文件核对。'
    else if (hadCheck && !check.checked) error.textContent = '设备已关闭固定检查，仅核对文件。'
  }
  update()
  const fields = node('div','hv-form-body',modeList,node('label','',groupLabel,goal),
    node('div','hv-members-heading',node('strong','','成员'),caption,connect),roster,hint,
    assignment,responsibilities,contract,proofs,node('label','','群名称',title),node('label','','工作目录',workspace),permission)
  const requestId = crypto.randomUUID()
  form.onsubmit = async event => {
    event.preventDefault()
    if (submit.disabled) return
    if (order.length<(mode==='chat'?1:2)) {
      error.textContent = mode==='chat'?'请选择至少一位成员。':'请选择至少两位成员。'
      return
    }
    if (mode!=='chat' && !goal.value.trim()) return goal.focus()
    const roles = mode==='chat' ? {} : {lead:lead.value}
    if (mode==='split') roles.duties = Object.fromEntries(order.filter(id=>!leadOnly.checked || id!==lead.value)
      .map(id=>[id,duties.get(id).value.trim()]))
    const plan = review.checked ? {workflow:{...roles,criteria:criteria.value.trim(),limit:limit.valueAsNumber}} : roles
    submit.disabled = true
    error.textContent = ''
    try {
      const group = await ctx.act({op:'create',requestId,title:title.value.trim(),goal:goal.value.trim(),
        members:[...order],mode,...plan,workspace:workspace.value.trim(),...(edit.checked?{edit:true}:{}),
        ...(artifact.checked?{artifact:true}:{}),...(check.checked?{check:true}:{})})
      if (dialog.open) {dialog.close();ctx.openGroup(group.id)}
    } catch (e) {
      error.textContent = e.message
    } finally {submit.disabled=false}
  }
  form.append(fields,node('div','hv-form-footer',error,submit))
  dialog.append(form)
  dialog.showModal()
}

function sessionSettings(ctx,operation,session) {
  const timeout = operation==='session-timeout'
  const title = timeout ? '空闲自动结束' : session ? '结束与'+nameOf(ctx,session.agentId)+'的会话？' : '结束全部单独会话？'
  const dialog = showDialog(ctx,title)
  const form = node('form','hv-settings')
  const minutes = node('input','hv-input')
  const error = node('p','hv-error')
  error.setAttribute('role','alert')
  if (timeout) {
    minutes.type = 'number'
    minutes.min = 0
    minutes.max = 1440
    minutes.required = true
    minutes.value = String(ctx.hive.idleMinutes)
    form.append(node('label','','空闲时长（分钟）',minutes),
      node('small','','适用于全部单独会话。填 1 至 1440 分钟，填 0 关闭。工作中的会话不会因空闲结束。'))
  } else {
    form.append(node('p','',session ? '只停止这次单独会话中尚未完成的工作。其他会话和协作群不受影响。' : '将停止所有单独会话中尚未完成的工作，协作群不受影响。'))
  }
  form.append(node('p','hv-muted','结束后保留记录。回到原会话发送消息即可继续。'))
  const save = node('button',timeout?'hv-primary':'hv-danger',timeout?'保存设置':'确认结束')
  const cancel = button('hv-secondary',()=>dialog.close(),'取消')
  form.append(error,node('div','hv-choices',cancel,save))
  form.onsubmit = async event => {
    event.preventDefault()
    save.disabled = true
    error.textContent = ''
    try {
      await ctx.act({op:operation,...(timeout ? {idleMinutes:minutes.valueAsNumber} : session ? {id:session.id} : {})})
      dialog.close()
    } catch (e) {
      error.textContent = e.message
      save.disabled = false
    }
  }
  dialog.append(form)
  dialog.showModal()
}

function showSessions(ctx) {
  const {sessions,idleMinutes,agents,devices} = ctx.hive
  const active = sessions.filter(s=>s.status!=='ended')
  const ended = sessions.filter(s=>s.status==='ended')
  const timeout = button('hv-link',()=>sessionSettings(ctx,'session-timeout'),icon('timer'),
    idleMinutes ? '空闲 '+idleMinutes+' 分钟结束' : '自动结束已关闭')
  timeout.title = '设置空闲自动结束时间'
  const header = node('div','hv-section-head',node('h2','',icon('chat'),'单独会话',
    node('small','',active.length ? String(active.length) : '')),timeout)
  if (active.length) header.append(button('hv-link hv-stop',()=>sessionSettings(ctx,'end-all'),'全部结束'))
  const rows = node('div','hv-session-list')
  for (const session of ctx.history ? [...active,...ended] : active) {
    const agent = ctx.people.get(session.agentId)
    const name = agent?.name || ctx.groups.get(session.id)?.title || '已移除的成员'
    const device = devices.find(d=>d.id===agent?.device)
    const label = session.queued ? '等待领取' : {running:'工作中',idle:'空闲',ended:'已结束'}[session.status]
    const status = node('span','hv-state hv-'+session.status,label)
    const detail = node('small','')
    if (agent?.activity?.group===session.id) detail.append(activityLabel(agent),' · ',activityTime(agent))
    else {
      const last = ctx.groups.get(session.id)?.messages.at(-1)
      detail.textContent = [device?.name,last?.text || (session.status==='ended'?'发消息继续':'打开会话，发消息开始')].filter(Boolean).join(' · ')
    }
    const text = node('span','hv-session-text',node('span','',node('strong','',name),status),detail)
    const open = button('hv-open-session',()=>ctx.openGroup(session.id),portrait(ctx,session.agentId),text,icon('next'))
    open.setAttribute('aria-label','打开与'+name+'的会话')
    const row = node('div','hv-session',open)
    if (session.status!=='ended') {
      const stop = button('hv-link hv-stop',()=>sessionSettings(ctx,'end-session',session),icon('stop'),'结束')
      stop.setAttribute('aria-label','结束与'+name+'的会话')
      row.append(stop)
    }
    rows.append(row)
  }
  if (!active.length && !(ctx.history && ended.length)) {
    const choices = node('div','hv-start-chat',node('small','',ended.length?'当前没有活跃会话':'选择成员开始单聊'))
    for (const agent of agents.filter(capable).slice(0,4)) {
      choices.append(button('hv-link',()=>showMember(ctx,agent.id),portrait(ctx,agent.id),node('span','',agent.name)))
    }
    rows.append(choices)
  }
  if (ended.length) {
    const toggle = button('hv-link hv-more',()=>{ctx.history=!ctx.history;showSessions(ctx);updateClocks(ctx)},
      ctx.history?'收起已结束会话':'查看已结束会话（'+ended.length+'）')
    toggle.setAttribute('aria-expanded',String(ctx.history))
    rows.append(toggle)
  }
  ctx.sessions.replaceChildren(header,rows)
}

const priorities = { waiting:0, failed:1, running:2 }
const taskStates = { waiting:'待决定', failed:'执行失败', running:'执行中' }
function showAttention(ctx) {
  const items = ctx.attentionItems
  ctx.attention.hidden = !items.length
  if (items.length<=3) ctx.expanded = false
  const rows = []
  for (const {group,task} of ctx.expanded ? items : items.slice(0,3)) {
    const agent = ctx.people.get(task.assignee)
    const status = node('span','hv-task-state',icon(task.status==='running'?'pulse':'alert'),taskStates[task.status])
    const source = [group.title,agent?.name].filter(Boolean).join(' · ')
    let detail = task.error
    if (task.status==='waiting') detail = task.blocker.replace(/^(?:需要决定|等你决定|待确认)[：:]\s*/u,'')
    if (task.status==='running') {
      const current = agent?.activities.find(a=>a.group===group.id && a.task===task.id)
      const note = task.update || [tools[current?.mode],current?.tool].filter(Boolean).join(' · ')
      detail = [task.progress>0 ? task.progress+'%' : '',note].filter(Boolean).join(' · ')
    }
    const row = button('hv-focus',()=>ctx.openGroup(group.id,task.id),status,
      node('strong','',task.title),node('span','hv-reason',detail),node('small','',source),icon('next'))
    row.dataset.status = task.status
    row.title = [task.title,detail,source].filter(Boolean).join(' · ')
    rows.push(row)
  }
  if (items.length>3) {
    const more = button('hv-link hv-more',()=>{ctx.expanded=!ctx.expanded;showAttention(ctx)},
      ctx.expanded?'收起任务':'查看其余 '+(items.length-3)+' 项任务')
    more.setAttribute('aria-expanded',String(ctx.expanded))
    rows.push(more)
  }
  ctx.attention.replaceChildren(...rows)
}

function showTimeline(ctx) {
  const {events,groups} = ctx.hive
  const issues = groups.flatMap(g=>g.tasks.filter(t=>t.status==='waiting' || t.status==='failed').map(t=>({
    at:t.updatedAt,from:t.assignee,to:'user',text:t.blocker || t.error || t.detail || t.title,
    groupId:g.id,taskId:t.id,type:t.status==='waiting'?'block':'fail',
  }))).sort((a,b)=>b.at-a.at)
  const list = ctx.filter ? issues : events
  const filter = button('hv-filter',()=>{ctx.filter=!ctx.filter;ctx.pageSize=12;showTimeline(ctx)},icon('alert'),'卡点 '+issues.length)
  if (!issues.length) filter.classList.add('hv-clear')
  filter.setAttribute('aria-pressed',String(ctx.filter))
  const header = node('div','hv-section-head',node('h2','',icon('pulse'),'活动记录'),filter)
  const rows = list.slice(0,ctx.pageSize).map(event=>eventRow(ctx,event))
  if (!rows.length) rows.push(node('div','hv-quiet',icon(ctx.filter?'check':'chat'),
    node('strong','',ctx.filter?'没有待处理的卡点':'还没有活动'),
    node('p','',ctx.filter?'任务遇到问题时会出现在这里。':'成员传话、任务进展和交付结果都会出现在这里。')))
  if (list.length>ctx.pageSize) rows.push(button('hv-link hv-more',()=>{ctx.pageSize+=12;showTimeline(ctx)},'查看更多'))
  ctx.timeline.replaceChildren(header,...rows)
}

function refresh(ctx) {
  const {agents,devices,events,sessions} = ctx.hive
  const groups = ctx.hive.groups.filter(g=>!g.session)
  ctx.attentionItems = groups.filter(group=>!group.mirror).flatMap(group=>
    group.tasks.filter(task=>Object.hasOwn(priorities,task.status)).map(task=>({group,task}))
  ).sort((a,b)=>priorities[a.task.status]-priorities[b.task.status] || b.task.updatedAt-a.task.updatedAt)
  showAttention(ctx)
  ctx.setup.hidden = agents.some(capable)
  if (!ctx.browser.hidden) showDirectory(ctx)
  ctx.sessions.hidden = !ctx.setup.hidden && !sessions.length
  if (!ctx.sessions.hidden) showSessions(ctx)
  ctx.activity.replaceChildren(...agents.filter(a=>a.activity).map(agent=>
    button('hv-tool',()=>showMember(ctx,agent.id),icon('pulse'),node('span','',activityLabel(agent,true)),activityTime(agent))))
  const busy = agents.filter(a=>a.status==='busy').length
  const online = devices.filter(d=>d.online).length
  const connected = online===devices.length ? String(online) : online+'/'+devices.length
  ctx.counts.textContent = agents.length+' 位成员 · '+connected+' 台设备在线'+(busy?' · '+busy+' 位工作中':'')
  ctx.legend.replaceChildren(...Object.entries(states).filter(([key])=>agents.some(a=>a.status===key))
    .map(([key,text])=>node('span','hv-'+key,text)))
  ctx.chart.replaceChildren(historyChart(events))
  const left = ctx.cards.scrollLeft
  ctx.cards.replaceChildren(...groups.map(group=>groupCard(ctx,group)))
  if (!groups.length) {
    for (const [mode,[label,detail]] of Object.entries(modes)) {
      ctx.cards.append(button('hv-starter',()=>agents.length?createGroup(ctx,mode):ctx.navigate('engines'),
        icon(mode),node('strong','',label),node('small','',detail)))
    }
  }
  ctx.cards.scrollLeft = left
  ctx.cards.classList.toggle('hv-empty',!groups.length)
  ctx.launch.hidden = !groups.length
  showTimeline(ctx)
  ctx.refreshDetails?.()
}

function mount(root) {
  const ctx = { drafts:new Map(),pageSize:12,filter:false }
  const join = button('hv-secondary',()=>ctx.connect(),icon('device'),'接入')
  join.title = '接入设备或成员'
  const add = button('hv-primary',()=>ctx.hive.agents.length?createGroup(ctx):ctx.connect(),icon('add'),'新建群')
  ctx.counts = node('p','hv-muted')
  const head = node('div','hv-head',node('div','',node('h1','','蜂巢'),ctx.counts),join,add)
  ctx.attention = node('section','hv-attention')
  ctx.attention.setAttribute('aria-label','协作任务')
  ctx.setup = node('div','hv-setup',icon('engine'),
    node('div','',node('strong','','让模型加入蜂巢'),node('small','','接入一个模型就能单聊，接入两个就能分工。')),
    button('hv-primary',()=>ctx.navigate('engines'),'接入模型',icon('arrow')))
  ctx.map = node('div','hv-map')
  ctx.chart = node('div')
  ctx.activity = node('div','hv-activity')
  ctx.sessions = node('section','hv-sessions')
  ctx.cards = node('div','hv-cards')
  ctx.timeline = node('section','hv-feed')
  ctx.legend = node('div','hv-legend')
  ctx.directory = node('div','hv-directory')
  ctx.search = node('input','')
  ctx.search.type = 'search'
  ctx.search.placeholder = '搜索成员、模型或设备'
  ctx.search.setAttribute('aria-label',ctx.search.placeholder)
  ctx.search.oninput = ()=>showDirectory(ctx)
  ctx.browser = node('div','hv-browser',node('label','hv-search',icon('search'),ctx.search),ctx.directory)
  ctx.browser.hidden = true
  const mapTab = button('hv-view',()=>switchView(false),icon('hive'),'蜂巢图')
  const listTab = button('hv-view',()=>switchView(true),icon('list'),'成员目录')
  mapTab.setAttribute('aria-pressed','true')
  listTab.setAttribute('aria-pressed','false')
  function switchView(list) {
    mapTab.setAttribute('aria-pressed',String(!list))
    listTab.setAttribute('aria-pressed',String(list))
    ctx.browser.hidden = !list
    ctx.map.hidden = ctx.legend.hidden = list
    if (list) showDirectory(ctx)
    else ctx.draw()
  }
  const tabs = node('div','hv-switch',mapTab,listTab)
  const screen = node('div','hv-screen',node('div','hv-toolbar',tabs,ctx.legend),ctx.map,ctx.browser,ctx.activity,ctx.chart,ctx.setup)
  ctx.launch = button('hv-link',()=>add.click(),icon('add'),'发起协作')
  const label = node('div','hv-section-head',node('h2','',icon('group'),'协作群'),
    ctx.launch)
  const stage = node('section','hv-stage',screen,node('div','hv-rooms',label,ctx.cards))
  const rail = node('div','hv-rail',ctx.sessions,ctx.timeline)
  ctx.shell = node('div','bh-hive',node('div','hv-body',head,ctx.attention,node('div','hv-content',stage,rail)))
  root.replaceChildren(ctx.shell)
  ctx.draw = () => {
    const width = ctx.map.clientWidth
    if (width===0) return
    const active = document.activeElement?.dataset.agent
    const {scrollTop,scrollLeft} = ctx.map
    ctx.map.replaceChildren(ctx.hive.devices.length ? topology(ctx,id=>showMember(ctx,id),width)
      :button('hv-blank',()=>ctx.connect(),icon('add'),'接入第一台设备'))
    ctx.map.scrollTo(scrollLeft,scrollTop)
    if (active) [...ctx.map.querySelectorAll('[data-agent]')].find(b=>b.dataset.agent===active)?.focus({preventScroll:true})
  }
  const resize = new ResizeObserver(([entry])=>{
    if (!ctx.shell.isConnected) return resize.disconnect()
    if (entry.contentRect.width!==ctx.width) {ctx.width=entry.contentRect.width;ctx.draw()}
  })
  resize.observe(ctx.map)
  return ctx
}

const views = new WeakMap()
export function renderHive(root,{ data, act, openGroup, openAgent, connect, navigate }) {
  let ctx = views.get(root)
  if (!ctx || ctx.shell.parentNode!==root || ctx.owner!==data.owner) {
    ctx = mount(root)
    views.set(root,ctx)
  }
  const hive = data.hive
  if (ctx.sample!==hive) {
    ctx.sample = hive
    ctx.sampledAt = performance.now()
  }
  const events = hive.events.toSorted((a,b)=>b.at-a.at)
  Object.assign(ctx,{ owner:data.owner,engines:data.engines,act,openGroup,openAgent,connect,navigate,hive:{...hive,events},
    people:new Map(hive.agents.map(a=>[a.id,a])),groups:new Map(hive.groups.map(g=>[g.id,g])) })
  const key = JSON.stringify([hive.devices.map(d=>[d.id,d.name,d.online,d.latency,d.editable,Math.floor(d.lastSeen/60000)]),
    hive.agents.map(a=>[a.id,a.name,a.status,a.device,a.model,a.avatar,a.activity?.tool,a.activity?.mode,a.activity?.group]),
    events.filter(e=>Date.now()-e.at<60000)])
  if (key!==ctx.key) {
    ctx.key = key
    ctx.draw()
  }
  const summary = JSON.stringify([key,hive.agents.map(a=>[a.artifactReady,a.activities.map(job=>[job.group,job.task,job.tool,job.mode])]),
    hive.sessions,hive.idleMinutes,
    hive.groups.map(g=>[g.id,g.updatedAt,g.paused,g.tasks,g.workflow]),
    events,Math.floor(Date.now()/60000)])
  if (summary!==ctx.summary) {
    ctx.summary = summary
    refresh(ctx)
  }
  updateClocks(ctx)
}
