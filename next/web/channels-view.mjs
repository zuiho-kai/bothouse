import { button, el, field, form, options } from './forms.mjs'
import { action, avatar, copy, icon, stamp, toast } from './ui.mjs'
import { channelNames } from './chat-view.mjs'

const entries = {
  onebot: {
    hint: '本机 OneBot 网关',
    prepare: '在 OneBot v11 网关开启 HTTP 服务及事件上报。向本机 /im/onebot 上报，添加 Authorization 请求头，值为 Bearer 加空格和上报密钥。',
    id: '<你的 QQ 号>',
    config: { url:'http://127.0.0.1:3000', token:'<网关访问令牌>', inboundToken:'<至少 16 位的独立上报密钥>' },
  },
  telegram: {
    hint: '机器人长轮询，无需公网回调',
    prepare: '通过 @BotFather 创建机器人，准备好自己的数字用户 ID。关闭已有的 webhook 或其他轮询客户端，同一机器人只运行一份。',
    id: '<你的 Telegram 数字用户 ID>',
    config: { token:'<BotFather 机器人令牌>' },
  },
  discord: {
    hint: '机器人私信，无需公网回调',
    prepare: '在 Discord 开发者门户创建机器人，确保能给它发私信。在用户设置中开启开发者模式，右键头像复制自己的用户 ID，保留双引号。',
    id: '<你的 Discord 用户 ID>',
    config: { token:'<机器人令牌，省略 Bot 前缀>' },
  },
  feishu: {
    hint: '自建应用私聊，需要 HTTPS 回调',
    prepare: '在飞书自建应用开启机器人和单聊收发权限，设置事件加密。HTTPS 代理只公开 POST /im/feishu，保留原始请求头和正文。',
    id: '<应用内的 ou_ 开头的 Open ID>',
    config: {
      appId:'<App ID>', appSecret:'<App Secret>', verificationToken:'<Verification Token>',
      encryptKey:'<与事件订阅一致的 Encrypt Key>',
    },
  },
}

// Each mark has its own silhouette so it also works in compact lists.
const marks = {
  web: [
    ['currentColor','M6 17Q6 15 8 13L17 6Q20 4 23 6L32 13Q34 15 34 17V31Q34 35 30 35H10Q6 35 6 31Z'],
    ['white','M12 23H28A8 8 0 0 1 12 23M13 17a2 2 0 1 0 4 0 2 2 0 1 0-4 0M23 17a2 2 0 1 0 4 0 2 2 0 1 0-4 0'],
  ],
  onebot: [
    ['#f9ae29','M20 29C2 29 5 41 20 35C35 41 38 29 20 29'],
    ['#161928','M20 4C12 4 9 12 9 18C8 20 3 27 6 29Q7 30 10 27C13 36 27 36 30 27Q33 30 34 29C37 27 32 20 31 18C31 12 28 4 20 4'],
    ['white','M12 20Q20 15 28 20C32 38 8 38 12 20M14 13a2.5 3.7 0 1 0 5 0 2.5 3.7 0 1 0-5 0M21 13a2.5 3.7 0 1 0 5 0 2.5 3.7 0 1 0-5 0'],
    ['#161928','M16 14a1 1.5 0 1 0 2 0 1 1.5 0 1 0-2 0M22 14a1 1.5 0 1 0 2 0 1 1.5 0 1 0-2 0'],
    ['#f9ae29','M12 18Q20 14 28 18Q20 22 12 18'],
    ['#f04751','M9 17Q20 23 31 17L32 21Q26 25 17 24V30H12V23L8 21Z'],
  ],
  telegram: [
    ['#219edf','M20 3a17 17 0 1 1 0 34 17 17 0 1 1 0-34'],
    ['white','M9 20L28 12Q31 11 30 15L27 29Q26.5 31 24 29L17 24Q16 23 17.5 22L25 15L15 21.5Q14 22.5 12 22L9 21Q8 20.5 9 20'],
  ],
  discord: [
    ['#6064ed','M3 28Q2 18 9 10L16 8L17.5 11H22.5L24 8L31 10Q38 18 37 28Q34 31 28 33L25 29L29 27L28 26Q20 30 12 26L11 27L15 29L12 33Q6 31 3 28'],
    ['white','M11 21a3.5 4 0 1 0 7 0 3.5 4 0 1 0-7 0M22 21a3.5 4 0 1 0 7 0 3.5 4 0 1 0-7 0'],
  ],
  feishu: [
    ['#347bf3','M4 12Q15 25 25 21L36 18Q29 38 14 32C9 29 5 20 4 12'],
    ['#09caad','M11 23L26 8Q29 5 35 5L25 21Q20 28 11 23'],
    ['#1738ab','M10 18Q17 23 25 21Q18 32 10 18'],
  ],
}

export function channelIcon(platform) {
  const ns = 'http://www.w3.org/2000/svg'
  const svg = document.createElementNS(ns,'svg')
  svg.setAttribute('viewBox','0 0 40 40')
  svg.setAttribute('class','channel-icon')
  svg.setAttribute('aria-hidden','true')
  for (const [fill,d] of marks[platform]) {
    const path = document.createElementNS(ns,'path')
    path.setAttribute('fill',fill)
    path.setAttribute('d',d)
    svg.append(path)
  }
  return svg
}

function guide(platform, data, role) {
  const entry = entries[platform]
  const snippet = el('pre',undefined,'channel-code')
  const fields = form(channelNames[platform]+' · 接入指南','复制配置模板',()=>copy(snippet.textContent))
  const choice = field('绑定到角色','select')
  options(choice,data.roles.map(r=>[r.id,r.name]))
  choice.value = role
  choice.onchange = () => {
    const bindings = { [entry.id]: { owner:data.owner, role:choice.value } }
    const config = { im: { [platform]: {...entry.config,bindings} } }
    if (platform==='feishu') {
      config.publicOrigin='https://<你的回调域名>'
      config.users={ [data.owner]:{webToken:'<至少 16 位的独立访问码>'} }
    }
    snippet.textContent=JSON.stringify(config,null,2)
  }
  choice.onchange()
  const steps = el('ol',undefined,'channel-steps')
  steps.append(
    el('li',entry.prepare),
    el('li','将模板合并到仓库外的 house.json，保留原用户和绑定。仅在本机替换尖括号中的值，文件仅限本人读取。'),
    el('li','在仓库根目录运行下方命令重启，按需调整路径。'),
  )
  if (platform==='feishu') steps.append(el('li','在飞书验证回调，订阅 im.message.receive_v1，发布并启用应用。'))
  steps.append(el('li','向机器人私发 /帮助 测试收发。'))
  fields.append(steps,el('code','node next/start.mjs --config ../house.json','channel-launch'),snippet)
}

let demoWindow
export function openDemoChat(url) {
  if (demoWindow?.url===url && !demoWindow.peer.closed) return demoWindow.peer.focus()
  const peer=window.open(url+'#popup','qq-'+new URL(url).port,'popup,width=402,height=670')
  if (!peer) return toast('浏览器阻止了模拟 QQ 小窗。请允许此站点弹出窗口后重试。')
  demoWindow={url,peer}
  peer.focus()
}

function resume(label, role, openChat, demo) {
  const link = button('',()=>openChat(role.id),'channel-chat')
  link.setAttribute('aria-label','在客户端继续与 '+role.name+' 的对话 · '+label)
  link.title='继续与 '+role.name+' 的对话'
  link.append(avatar(role),el('span',demo?'客户端 · '+role.name:role.name),icon('upRight'))
  return link
}

export function renderChannels(root,{data,selected,openChat,navigate}) {
  const {roles,channelBindings,messages}=data
  const byId=new Map(roles.map(r=>[r.id,r]))
  const current=byId.get(selected)
  const panel=el('section',undefined,'channel-page')
  const header=el('header')
  header.append(el('h1','客户端与私聊'),action('tasks','查看任务回执',()=>navigate('jobs')))
  panel.append(header,el('p','同一角色共享记录，客户端消息不会转发到私聊。'))
  const list=el('div',undefined,'channel-list')
  for (const platform of ['web',...Object.keys(entries)]) {
    const web=platform==='web'
    const demo=platform==='onebot' && data.demoChatUrl
    const members=web ? [current] : demo ? [byId.get('claude')]
      : channelBindings.filter(b=>b.platform===platform).map(b=>byId.get(b.role))
    const row=el('section',undefined,'channel-row')
    const name=el('div',undefined,'channel-name')
    const label=web ? 'BotHouse' : channelNames[platform]
    const title=el('h2',label)
    if (demo) title.append(el('small','本机模拟','demo-label'))
    else title.append(el('small',web ? '当前入口' : members.length ? '已绑定' : '未绑定',members.length ? 'mapped' : ''))
    const last=messages.findLast(m=>m.role===selected && m.from==='user' && m.channel===platform)
    const bound=members.includes(current)
    let info=web ? '直接聊天或安排后台任务' : entries[platform].hint
    if (demo) info='只连 '+members[0].name+'，使用账号默认设置。'
    else if (last && bound) info=(members.length>1 ? current.name+' · ' : '')+stamp(last.at)+' 收到消息'
    name.append(title,el('p',info))
    const links=el('div',undefined,'channel-roles')
    for (const member of members) links.append(resume(label,member,openChat,demo))
    if (demo) links.append(action('upRight','打开模拟 QQ',()=>openDemoChat(demo),'channel-demo primary'))
    row.append(channelIcon(platform),name,links)
    if (web) row.append(action('layers','模型与设备',()=>navigate('engines'),'channel-entry'))
    else {
      const target=bound ? current : members[0] || current
      const help=action('chevron','接入指南',()=>guide(platform,data,target.id),'channel-entry')
      help.setAttribute('aria-label',label+' 接入指南')
      row.append(help)
    }
    list.append(row)
  }
  const note=el('footer')
  const tip=data.demoChatUrl ? '想用自己的账号？按接入指南完成配置，再私发 /帮助 测试收发。'
    : '已绑定只代表保存了配置。用绑定账号私发 /帮助，收到回复即表示收发正常。'
  note.append(icon('chat'),el('p',tip),action('copy','复制 /帮助',()=>copy('/帮助')))
  panel.append(list,note)
  root.replaceChildren(panel)
}
